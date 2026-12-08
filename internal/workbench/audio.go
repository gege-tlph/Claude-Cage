package workbench

import (
	"compress/flate"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/gorilla/websocket"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

// The guest bridge (internal/cage/guest-audio-output.py, from open PR #1644)
// waits in pactl subscribe until something plays, and only then runs parec.
// A parec left running for the life of the socket woke the guest 50 times a
// second and kept the host audio device busy with silence (#1637).
// linuxTemplate rewrites the monitor name for the guest profile.
const audioOutputDevice = "--device=null.monitor"

// audioOutputCommand reads the bridge from stdin by its exact length and
// runs it. stdin then stays open for the life of the connection: sshd sends
// no signal to a command without a terminal when the client goes away, and
// an idle bridge writes nothing that could fail, so stdin EOF is what ends it.
func audioOutputCommand(device string) string {
	loader := fmt.Sprintf(`import sys;exec(compile(sys.stdin.buffer.read(%d),"audio-output","exec"))`, len(cage.GuestAudioOutputScript()))
	return "exec /usr/bin/python3 -I -c " + shellescape.Quote(loader) + " " + device
}

const (
	audioFrameDemand byte = 1
	audioFramePCM    byte = 2
	// One 20 ms stereo packet. A playing stream still sends each of these,
	// including digital silence, so quiet gaps keep their place in the timeline.
	audioFrameMax = 48000 * 2 * 2 / 50
)

var audioFormat = struct {
	Format     string `json:"format"`
	SampleRate int    `json:"sample_rate"`
	Channels   int    `json:"channels"`
}{"s16le", 48000, 2}

// Audio is a local output stream. It does not grant guest Internet access and
// cannot select a microphone, arbitrary guest command, or host audio source.
func (s *Server) audio(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	available := !s.closing && !s.guestUpdateRequired
	s.mu.Unlock()
	if !available || !s.vmRunning() {
		http.Error(w, "请先启动并更新环境", http.StatusConflict)
		return
	}
	if !websocket.IsWebSocketUpgrade(r) {
		jsonReply(w, audioFormat)
		return
	}
	s.mu.Lock()
	if s.audioClients >= 4 {
		s.mu.Unlock()
		http.Error(w, "声音连接过多，请关闭重复的工作台窗口", http.StatusConflict)
		return
	}
	s.audioClients++
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.audioClients--; s.mu.Unlock() }()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	device, renderErr := s.linuxTemplate(audioOutputDevice)
	if renderErr != nil {
		http.Error(w, "音频创建配置无效", http.StatusConflict)
		return
	}
	cmd := s.sshCommand(ctx, "-T", s.sshTarget(), "--", audioOutputCommand(device))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		http.Error(w, "声音连接未能建立", http.StatusBadGateway)
		return
	}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		http.Error(w, "声音连接未能建立", http.StatusBadGateway)
		return
	}
	if err = cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = pipe.Close()
		http.Error(w, "声音连接未能建立", http.StatusBadGateway)
		return
	}
	// Closing stdin is what ends the guest bridge (see audioOutputCommand).
	defer func() { cancel(); _ = stdin.Close(); _ = pipe.Close(); _ = cmd.Wait() }()
	if _, err = io.WriteString(stdin, cage.GuestAudioOutputScript()); err != nil {
		http.Error(w, "声音连接未能建立", http.StatusBadGateway)
		return
	}
	s.streamAudio(w, r.WithContext(ctx), pipe)
}

func (s *Server) streamAudio(w http.ResponseWriter, r *http.Request, source io.ReadCloser) {
	defer source.Close()
	// Only a page that asks for them gets the demand messages. An older page
	// (another computer's Cage lite connected here) closes the socket on any
	// text message without a format, so it gets PCM alone, which now arrives
	// only while something plays (12-09).
	demandAware := r.URL.Query().Get("demand") == "1"
	ws, err := s.upgradeWithCompression(w, r, true)
	if err != nil {
		return
	}
	defer ws.Close()
	ws.SetReadLimit(1024)
	if err := ws.SetCompressionLevel(flate.BestSpeed); err != nil {
		return
	}
	ws.EnableWriteCompression(false)
	_ = ws.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if ws.WriteJSON(audioFormat) != nil {
		return
	}
	// Reading is necessary to observe the client disconnect. The client sends
	// no audio or commands; any data message closes this output-only stream.
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer ws.Close()
		_ = sendAudioPCM(ws, source, demandAware)
	}()
	defer func() { _ = source.Close(); _ = ws.Close(); <-done }()
	// The stream is output-only. Do not read/decompress incoming data: a wire
	// read limit alone does not bound the expanded size of a compressed message.
	_, _, _ = ws.NextReader()
}

func writeAudioFrame(w io.Writer, kind byte, payload []byte) error {
	if (kind != audioFrameDemand && kind != audioFramePCM) || len(payload) > 0xFFFFFF {
		return errors.New("invalid audio frame")
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(kind)<<24|uint32(len(payload)))
	if _, err := w.Write(header[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

// readAudioFrame reads one frame of the guest bridge: a big-endian word with
// the kind in its top byte and the payload length below, then the payload.
func readAudioFrame(r io.Reader) (byte, []byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	word := binary.BigEndian.Uint32(header[:])
	kind, n := byte(word>>24), int(word&0xFFFFFF)
	if kind == audioFrameDemand && n > 64 || kind == audioFramePCM && n > audioFrameMax || kind != audioFrameDemand && kind != audioFramePCM {
		return 0, nil, errors.New("invalid audio frame")
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	return kind, payload, nil
}

func sendAudioPCM(ws *websocket.Conn, source io.Reader, demandAware bool) error {
	for {
		kind, payload, err := readAudioFrame(source)
		if err != nil {
			return err
		}
		if kind == audioFrameDemand {
			// The page suspends its audio device while nothing plays.
			var demand struct {
				Demand *bool `json:"demand"`
			}
			if json.Unmarshal(payload, &demand) != nil || demand.Demand == nil {
				return errors.New("invalid audio demand")
			}
			if !demandAware {
				continue
			}
			ws.EnableWriteCompression(false)
			_ = ws.SetWriteDeadline(time.Now().Add(2 * time.Second))
			if err := ws.WriteJSON(struct {
				Demand bool `json:"demand"`
			}{*demand.Demand}); err != nil {
				return err
			}
			continue
		}
		payload = payload[:len(payload)-len(payload)%4]
		if len(payload) == 0 {
			continue
		}
		// Preserve every packet of a playing stream, including quiet gaps and
		// very soft sounds. Dropping silent packets changes the player's
		// timeline. Only exact zeroes are compressed, avoiding codec cost for
		// music or noise; clients without the extension still receive
		// identical PCM. An idle guest sends no packets at all.
		ws.EnableWriteCompression(audioPCMSilent(payload))
		_ = ws.SetWriteDeadline(time.Now().Add(2 * time.Second))
		if err := ws.WriteMessage(websocket.BinaryMessage, payload); err != nil {
			return err
		}
	}
}

func audioPCMSilent(packet []byte) bool {
	for _, b := range packet {
		if b != 0 {
			return false
		}
	}
	return true
}
