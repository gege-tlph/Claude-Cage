package workbench

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func testPNG(t *testing.T) string {
	t.Helper()
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewNRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(data.Bytes())
}

func testPNGWithMetadata(t *testing.T) []byte {
	t.Helper()
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewNRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	raw := encoded.Bytes()
	payload := []byte("Language\x00zh-CN\x00GPSLatitude=31.23")
	chunk := make([]byte, 8+len(payload)+4)
	binary.BigEndian.PutUint32(chunk[:4], uint32(len(payload)))
	copy(chunk[4:8], "tEXt")
	copy(chunk[8:8+len(payload)], payload)
	binary.BigEndian.PutUint32(chunk[8+len(payload):], crc32.ChecksumIEEE(chunk[4:8+len(payload)]))
	out := append([]byte{}, raw[:len(raw)-12]...)
	out = append(out, chunk...)
	out = append(out, raw[len(raw)-12:]...)
	return out
}

func TestInputImageValidation(t *testing.T) {
	valid := testPNG(t)
	if _, err := decodeInputImage(valid); err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{"", "!", base64.StdEncoding.EncodeToString([]byte("not PNG")), valid[:len(valid)-16], strings.Repeat("A", base64.StdEncoding.EncodedLen(maxImageBytes)+4)} {
		if _, err := decodeInputImage(input); err == nil {
			t.Fatal("invalid image accepted")
		}
	}
	oversized, _ := base64.StdEncoding.DecodeString(valid)
	binary.BigEndian.PutUint32(oversized[16:20], 40_000_001)
	binary.BigEndian.PutUint32(oversized[29:33], crc32.ChecksumIEEE(oversized[12:29]))
	if _, err := decodeInputImage(base64.StdEncoding.EncodeToString(oversized)); err == nil {
		t.Fatal("oversized dimensions accepted")
	}
}

func TestInputImageRemovesMetadata(t *testing.T) {
	original := testPNGWithMetadata(t)
	cleaned, err := decodeInputImage(base64.StdEncoding.EncodeToString(original))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(cleaned, []byte("GPSLatitude")) || bytes.Contains(cleaned, []byte("zh-CN")) {
		t.Fatal("image metadata survived")
	}
	if _, err := png.Decode(bytes.NewReader(cleaned)); err != nil {
		t.Fatal("cleaned PNG is invalid", err)
	}
}

func TestImageInputAuthenticationAndDestination(t *testing.T) {
	s := testServer(t)
	s.ready = true
	s.credentials.Token = "guest-test-token"
	calls := 0
	s.browserControl = browserClientForTest(t, s, browserTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != "/paste-image" || r.Header.Get("Authorization") != "Bearer guest-test-token" {
			t.Fatal("wrong destination or credentials")
		}
		var input map[string]string
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input["id"] != "tab-1" || input["png"] != testPNG(t) {
			t.Fatal("image or target changed", err)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
	}))
	body := `{"target":"browser","id":"tab-1","png":"` + testPNG(t) + `"}`
	path := "/api/input/image"
	if w := request(s, "POST", path, s.origin, body, false); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := request(s, "POST", path, "https://example.com", body, true); w.Code != 403 {
		t.Fatal(w.Code)
	}
	for _, bad := range []string{`{"target":"browser","png":"` + testPNG(t) + `"}`, `{"target":"host","id":"tab-1"}`, `{"target":"terminal","id":"missing","png":"` + testPNG(t) + `"}`, `{"target":"browser","id":"tab-1","png":"broken"}`} {
		if w := request(s, "POST", path, s.origin, bad, true); w.Code < 400 {
			t.Fatal("invalid image accepted")
		}
	}
	if calls != 0 {
		t.Fatal("invalid input reached guest")
	}
	if w := request(s, "POST", path, s.origin, body, true); w.Code != 200 || calls != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
	s.ready = false
	if w := request(s, "POST", path, s.origin, body, true); w.Code != 409 || calls != 1 {
		t.Fatal("offline input accepted")
	}
	s.ready = true
	s.account.lock()
	if w := request(s, "POST", path, s.origin, body, true); w.Code != 423 || calls != 1 {
		t.Fatal("locked account accepted an image")
	}
}

// The Desktop's file service refuses an upload without a name, and an image
// has none of its own.
func TestImageForTheDesktopIsUploadedWithAName(t *testing.T) {
	if _, err := os.Stat(sshExecutable()); err != nil {
		t.Skip("OpenSSH unavailable")
	}
	s := testServer(t)
	s.ready = true
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(signer)
	const transfer = "11111111-1111-4111-8111-111111111111"
	requested := regexp.MustCompile(`http://localhost(/[^'"\s]*)`)
	// Answers as desktop-files.py does.
	answer := func(command string, body []byte) string {
		match := requested.FindStringSubmatch(command)
		if match == nil {
			return "no request\nCAGE_FILE_HTTP:400"
		}
		target, err := url.Parse(match[1])
		if err != nil {
			return "bad request\nCAGE_FILE_HTTP:400"
		}
		switch query := target.Query(); {
		case target.Path == "/upload" && query.Get("name") == "":
			return "文件名无效\nCAGE_FILE_HTTP:400"
		case target.Path == "/upload" && query.Get("id") == transfer && base64.StdEncoding.EncodeToString(body) == testPNG(t):
			return fmt.Sprintf("{\"ok\":true,\"name\":%q}\nCAGE_FILE_HTTP:200", query.Get("name"))
		case target.Path == "/finish-image" && string(body) == `{"id":"`+transfer+`"}`:
			return "{\"ok\":true}\nCAGE_FILE_HTTP:200"
		}
		return "unexpected request\nCAGE_FILE_HTTP:400"
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				server, channels, requests, err := ssh.NewServerConn(conn, config)
				if err != nil {
					_ = conn.Close()
					return
				}
				defer server.Close()
				go ssh.DiscardRequests(requests)
				for incoming := range channels {
					ch, reqs, err := incoming.Accept()
					if err != nil {
						return
					}
					for req := range reqs {
						if req.Type != "exec" {
							_ = req.Reply(false, nil)
							continue
						}
						_ = req.Reply(true, nil)
						body, _ := io.ReadAll(ch)
						_, _ = ch.Write([]byte(answer(string(req.Payload[4:]), body)))
						_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
						break
					}
					_ = ch.Close()
				}
			}()
		}
	}()
	if err := os.MkdirAll(s.instanceDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	client := fmt.Sprintf("Host *\n HostName 127.0.0.1\n Port %d\n User cage\n StrictHostKeyChecking no\n UserKnownHostsFile %s\n", listener.Addr().(*net.TCPAddr).Port, os.DevNull)
	if err := os.WriteFile(filepath.Join(s.instanceDir(), "ssh.config"), []byte(client), 0o600); err != nil {
		t.Fatal(err)
	}
	body := `{"target":"desktop","transfer":"` + transfer + `","png":"` + testPNG(t) + `"}`
	if w := request(s, "POST", "/api/input/image", s.origin, body, true); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"ok":true}` {
		t.Fatal(w.Code, w.Body.String())
	}
}
