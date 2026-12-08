package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
)

func TestAudioBoundary(t *testing.T) {
	s := testServer(t)
	if w := request(s, "GET", "/api/audio", "", "", false); w.Code != 401 {
		t.Fatal("audio allowed without session", w.Code)
	}
	s.account.lock()
	if w := request(s, "GET", "/api/audio", "", "", true); w.Code != 423 {
		t.Fatal("audio allowed while locked", w.Code)
	}
	r := httptest.NewRequest("GET", s.origin+"/api/audio", nil)
	r.Header.Set("Upgrade", "websocket")
	r.Header.Set("Origin", "https://other.example")
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("cross-origin audio allowed", w.Code)
	}
}

func TestAudioStreamsWholeFramesAndClosesOnCancellation(t *testing.T) {
	s := testServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	finished := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(finished)
		s.streamAudio(w, r.WithContext(ctx), reader)
	}))
	defer server.Close()
	s.origin = server.URL
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/?demand=1", http.Header{"Origin": {server.URL}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	_, header, err := ws.ReadMessage()
	var format map[string]any
	if err != nil || json.Unmarshal(header, &format) != nil || format["sample_rate"] != float64(48000) {
		t.Fatal("missing audio format", err)
	}
	packet := bytes.Repeat([]byte{0, 128, 255, 127}, 960)
	framed := new(bytes.Buffer)
	if err := writeAudioFrame(framed, audioFramePCM, packet); err != nil {
		t.Fatal(err)
	}
	raw := framed.Bytes()
	go func() { _, _ = writer.Write(raw[:13]); _, _ = writer.Write(raw[13:]) }()
	kind, data, err := ws.ReadMessage()
	if err != nil || kind != websocket.BinaryMessage || !bytes.Equal(data, packet) {
		t.Fatal("PCM frame changed", err)
	}
	cancel()
	_ = ws.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err = ws.ReadMessage(); err == nil {
		t.Fatal("cancelled stream stayed open")
	}
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("audio handler leaked")
	}
}

// Open PR #1644: an idle guest sends one demand:false and then nothing; the
// page suspends its audio device. Playback starts with demand:true.
func TestAudioIdleDemandDoesNotForwardPCM(t *testing.T) {
	s := testServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	finished := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(finished)
		s.streamAudio(w, r.WithContext(ctx), reader)
	}))
	defer server.Close()
	s.origin = server.URL
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/?demand=1", http.Header{"Origin": {server.URL}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	if _, _, err = ws.ReadMessage(); err != nil {
		t.Fatal("missing audio format", err)
	}
	type audioMessage struct {
		kind int
		data []byte
		err  error
	}
	incoming := make(chan audioMessage, 4)
	go func() {
		for {
			kind, data, err := ws.ReadMessage()
			incoming <- audioMessage{kind, append([]byte(nil), data...), err}
			if err != nil {
				return
			}
		}
	}()
	read := func() audioMessage {
		t.Helper()
		select {
		case message := <-incoming:
			return message
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for an audio message")
			return audioMessage{}
		}
	}
	var demand struct {
		Demand bool `json:"demand"`
	}
	if err = writeAudioFrame(writer, audioFrameDemand, []byte(`{"demand":false}`)); err != nil {
		t.Fatal(err)
	}
	message := read()
	if message.err != nil || message.kind != websocket.TextMessage || json.Unmarshal(message.data, &demand) != nil || demand.Demand {
		t.Fatalf("idle demand was not forwarded: kind=%d data=%q err=%v", message.kind, message.data, message.err)
	}
	select {
	case message = <-incoming:
		t.Fatalf("idle audio produced a message: kind=%d bytes=%d err=%v", message.kind, len(message.data), message.err)
	case <-time.After(150 * time.Millisecond):
	}
	packet := bytes.Repeat([]byte{1, 2, 3, 4}, 8)
	if err = writeAudioFrame(writer, audioFrameDemand, []byte(`{"demand":true}`)); err != nil {
		t.Fatal(err)
	}
	if err = writeAudioFrame(writer, audioFramePCM, packet); err != nil {
		t.Fatal(err)
	}
	message = read()
	if message.err != nil || message.kind != websocket.TextMessage || json.Unmarshal(message.data, &demand) != nil || !demand.Demand {
		t.Fatalf("playback demand was not forwarded: kind=%d data=%q err=%v", message.kind, message.data, message.err)
	}
	message = read()
	if message.err != nil || message.kind != websocket.BinaryMessage || !bytes.Equal(message.data, packet) {
		t.Fatal("playing stream did not forward PCM", message.err)
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("audio handler leaked")
	}
}

// A page from before 12-09 (another computer's Cage lite) closes the socket on
// any text message without a format. It does not ask for demand messages, so
// it gets PCM alone.
func TestAudioWithoutDemandQueryForwardsPCMOnly(t *testing.T) {
	s := testServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	finished := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(finished)
		s.streamAudio(w, r.WithContext(ctx), reader)
	}))
	defer server.Close()
	s.origin = server.URL
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), http.Header{"Origin": {server.URL}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	if _, _, err = ws.ReadMessage(); err != nil {
		t.Fatal("missing audio format", err)
	}
	packet := bytes.Repeat([]byte{5, 6, 7, 8}, 8)
	go func() {
		_ = writeAudioFrame(writer, audioFrameDemand, []byte(`{"demand":false}`))
		_ = writeAudioFrame(writer, audioFrameDemand, []byte(`{"demand":true}`))
		_ = writeAudioFrame(writer, audioFramePCM, packet)
	}()
	_ = ws.SetReadDeadline(time.Now().Add(time.Second))
	kind, data, err := ws.ReadMessage()
	if err != nil || kind != websocket.BinaryMessage || !bytes.Equal(data, packet) {
		t.Fatalf("expected PCM alone: kind=%d data=%q err=%v", kind, data, err)
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("audio handler leaked")
	}
}

func TestAudioFramesRejectOversizeAndUnknownKinds(t *testing.T) {
	for _, frame := range [][]byte{
		{3, 0, 0, 0},                   // unknown kind
		{audioFrameDemand, 0, 0, 65},   // demand larger than 64 bytes
		{audioFramePCM, 0, 0x0f, 0x01}, // PCM larger than one 20 ms packet
	} {
		if _, _, err := readAudioFrame(bytes.NewReader(frame)); err == nil {
			t.Fatalf("frame header %v accepted", frame)
		}
	}
}

// The monitor name follows the guest profile; the bridge program itself is
// read from stdin by its exact length, so stdin can stay open afterwards.
func TestAudioOutputCommandFollowsProfileAndReadsExactLength(t *testing.T) {
	profile, err := guestprofile.New(guestprofile.Options{AudioName: "speakers"})
	if err != nil {
		t.Fatal(err)
	}
	command := audioOutputCommand(profile.Linux(audioOutputDevice))
	if !strings.HasSuffix(command, " --device=speakers.monitor") || !strings.HasPrefix(command, "exec /usr/bin/python3 -I -c ") {
		t.Fatal(command)
	}
	if !strings.Contains(command, fmt.Sprintf("sys.stdin.buffer.read(%d)", len(cage.GuestAudioOutputScript()))) {
		t.Fatal("the loader does not read exactly the bridge program", command)
	}
}
