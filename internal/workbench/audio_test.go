package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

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
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), http.Header{"Origin": {server.URL}})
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
	go func() { _, _ = writer.Write(packet[:13]); _, _ = writer.Write(packet[13:]) }()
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

// The capture command reads the monitor of the profile's sink. Only a player
// that asks for compact silence gets it through the filter.
func TestAudioCaptureCommandFollowsProfile(t *testing.T) {
	s := &Server{profile: t.TempDir()}
	if _, err := guestprofile.Create(s.profile, guestprofile.Options{AudioName: "speakers"}); err != nil {
		t.Fatal(err)
	}
	plain, err := s.audioCommand(false)
	if err != nil || !strings.HasPrefix(plain, "exec /usr/bin/parec ") || !strings.Contains(plain, " --device=speakers.monitor ") || strings.Contains(plain, "null.monitor") {
		t.Fatal(plain, err)
	}
	compact, err := s.audioCommand(true)
	if err != nil || !strings.HasPrefix(compact, "exec /usr/bin/python3 -I -c ") || !strings.HasSuffix(compact, " "+strings.TrimPrefix(plain, "exec ")) {
		t.Fatal(compact, err)
	}
}

// audioFilter runs the silence filter with a Python program in parec's place.
func audioFilter(t *testing.T, recorder string) *exec.Cmd {
	t.Helper()
	for _, candidate := range []string{"python3", "python"} {
		python, err := exec.LookPath(candidate)
		if err == nil && exec.Command(python, "-c", "import sys; raise SystemExit(0 if sys.version_info[0] == 3 else 1)").Run() == nil {
			return exec.Command(python, "-I", "-c", inlinePython("audio_silence.py", audioSilenceFilter), python, "-I", "-c", recorder)
		}
	}
	t.Skip("python3 not found")
	return nil
}

// A sound after a long silence leaves the environment without waiting for
// what follows it. When the connection ends during a silence, neither the
// filter nor the recorder stays behind.
func TestAudioSilenceFilterSendsSoundAtOnceAndEndsWithItsReader(t *testing.T) {
	cmd := audioFilter(t, `
import os, time
os.write(1, bytes(3840 * 120))
time.sleep(1)
os.write(1, b"\1" * 1000)
os.write(1, b"\1" * 2840)
time.sleep(2)
while True:
    os.write(1, bytes(3840))
    time.sleep(0.02)
`)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	// Both processes hold it: it ends once both are gone.
	held, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	sound := make(chan error, 1)
	silent := 0
	go func() {
		packet := make([]byte, audioTestPacketBytes)
		for {
			if _, err := io.ReadFull(out, packet); err != nil {
				sound <- err
				return
			}
			if packet[0] != 0 {
				var changed error
				if !bytes.Equal(packet, bytes.Repeat([]byte{1}, len(packet))) {
					changed = errors.New("the sound was changed")
				}
				sound <- changed
				return
			}
			silent++
		}
	}()
	select {
	case err := <-sound:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the sound did not arrive")
	}
	if silent != 52 {
		t.Errorf("2.4 seconds of silence crossed in %d packets, want the first second and one for each after it", silent)
	}
	_ = out.Close()
	gone := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, held); close(gone) }()
	select {
	case <-gone:
	case <-time.After(10 * time.Second):
		t.Fatal("the filter or the recorder outlived the connection")
	}
}
