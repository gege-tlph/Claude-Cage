package workbench

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hpke"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

type originalsFerry struct {
	*httptest.Server
	status int
	reply  string
	bodies []string
}

// originalsServer has one severe refusal, reported already unless waiting.
func originalsServer(t *testing.T, policy *ferryTelemetryPolicy, reported bool) (*Server, *originalsFerry, *[]originalRequest) {
	t.Helper()
	const file = `"file":"0123456789abcdef0123456789abcdef",`
	s, _ := refusalServer(t, policy, `{"version":1,"now":100}`, `{"version":1,"now":200,"refusals":[`+strings.Replace(refused("a1a1a1a1a1a1a1a1", "default", ""), "{", "{"+file, 1)+`]}`)
	f := &originalsFerry{status: http.StatusOK, reply: `{"kept":true}`}
	f.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/cage/v1/telemetry/original" || r.Header.Get("Authorization") == "" {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		f.bodies = append(f.bodies, string(body))
		w.WriteHeader(f.status)
		_, _ = io.WriteString(w, f.reply)
	}))
	t.Cleanup(f.Close)
	oldClient, oldRead := ferryClientFor, readOriginal
	t.Cleanup(func() { ferryClientFor, readOriginal = oldClient, oldRead })
	ferryClientFor = func(*Server) (*http.Client, error) { return f.Client(), nil }
	asked := &[]originalRequest{}
	readOriginal = func(_ context.Context, _ Guest, request originalRequest) (originalAnswer, error) {
		*asked = append(*asked, request)
		return originalAnswer{Version: 1, Lines: []string{`{"q":"<b>&"}`, `{"a":1}`}, Omitted: 1}, nil
	}
	if _, err := s.ferryUpdateState(func(st *ferryState) bool { st.Server = f.URL; return true }); err != nil {
		t.Fatal(err)
	}
	setTelemetryAccounts(t, s, telemetryAccount("a", "work@a.com"))
	now := time.Now()
	s.ferryTelemetryLook(now)
	s.telemetryRefusals(context.Background(), now)
	s.telemetryRefusals(context.Background(), now.Add(telemetryRefusalsEvery))
	if reported {
		q := s.ferryTelemetry.store
		q.next(now)
		q.done(now)
	}
	return s, f, asked
}

var auditorKeys = func() (keys []hpke.PrivateKey) {
	for range 2 {
		key, err := hpke.DHKEM(ecdh.X25519()).GenerateKey()
		if err != nil {
			panic(err)
		}
		keys = append(keys, key)
	}
	return keys
}()

func readerOf(key hpke.PrivateKey) originalReader {
	public := key.PublicKey().Bytes()
	sum := sha256.Sum256(public)
	return originalReader{ID: hex.EncodeToString(sum[:8]), Key: public}
}

func originalsPolicy() *ferryTelemetryPolicy {
	return &ferryTelemetryPolicy{Domains: []string{"a.com"}, Originals: &originalReaders{Keys: []originalReader{readerOf(auditorKeys[0]), readerOf(auditorKeys[1])}}}
}

// openOriginal is what the auditor's page does, by the interface's words.
func openOriginal(t *testing.T, body string, reader int) string {
	t.Helper()
	var sent struct {
		ID          string
		Keys        []struct{ ID, Key string }
		Nonce, Data []byte
	}
	if err := json.Unmarshal([]byte(body), &sent); err != nil || len(sent.Keys) != 2 || sent.Keys[reader].ID != readerOf(auditorKeys[reader]).ID {
		t.Fatal(err, body)
	}
	info := []byte("ferry-original/1/" + sent.ID)
	sealed, err := base64.StdEncoding.DecodeString(sent.Keys[reader].Key)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := hpke.Open(auditorKeys[reader], hpke.HKDFSHA256(), hpke.AES256GCM(), info, sealed)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := aes.NewCipher(secret)
	aead, _ := cipher.NewGCM(block)
	text, err := aead.Open(nil, sent.Nonce, sent.Data, info)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func TestTelemetryOriginalReadersAreChecked(t *testing.T) {
	good, other := readerOf(auditorKeys[0]), readerOf(auditorKeys[1])
	swapped := originalReader{ID: good.ID, Key: other.Key}
	if got := (&originalReaders{Keys: []originalReader{swapped, good, good, {ID: "x", Key: []byte("short")}}}).clean(); got == nil || len(got.Keys) != 1 || !bytes.Equal(got.Keys[0].Key, good.Key) {
		t.Fatal(got)
	}
	if (&originalReaders{Keys: []originalReader{swapped}}).clean() != nil || (*originalReaders)(nil).clean() != nil {
		t.Fatal("asked without a key that can be used")
	}
	var report ferryReport
	if err := json.Unmarshal([]byte(`{"telemetry":{"domains":["a.com"],"originals":{"keys":[{"id":"`+good.ID+`","key":"`+base64.StdEncoding.EncodeToString(good.Key)+`"}]}}}`), &report); err != nil || report.Telemetry.clean().Originals == nil {
		t.Fatal(err)
	}
}

func originalShown(t *testing.T, s *Server) string {
	t.Helper()
	w := httptest.NewRecorder()
	s.ferryTelemetryView(w, httptest.NewRequest(http.MethodGet, "/api/ferry/telemetry", nil))
	var view struct {
		Originals bool
		Events    []struct{ K, Original string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	for _, event := range view.Events {
		if event.K == "refusal" {
			return event.Original
		}
	}
	return "no event"
}

func TestTelemetrySendsTheOriginalOfASevereRefusal(t *testing.T) {
	s, f, asked := originalsServer(t, originalsPolicy(), false)
	now := time.Now()
	s.telemetryOriginals(context.Background(), now)
	if len(f.bodies) != 0 || originalShown(t, s) != "waiting" {
		t.Fatal("before its event", f.bodies)
	}
	raw, _ := os.ReadFile(telemetryFile(s))
	if strings.Contains(string(raw), `"q"`) || !strings.Contains(string(raw), "0123456789abcdef0123456789abcdef") {
		t.Fatalf("%s", raw)
	}
	s.ferryTelemetry.store.next(now)
	s.ferryTelemetry.store.done(now)
	s.telemetryOriginals(context.Background(), now)
	s.telemetryOriginals(context.Background(), now.Add(time.Hour))
	if len(f.bodies) != 1 || strings.Contains(f.bodies[0], "<b>") || !strings.Contains(f.bodies[0], `"id":"a1a1a1a1a1a1a1a1"`) || !strings.Contains(f.bodies[0], `"lines":2,"omitted":1`) {
		t.Fatal(f.bodies)
	}
	for reader := range auditorKeys {
		if text := openOriginal(t, f.bodies[0], reader); text != "{\"q\":\"<b>&\"}\n{\"a\":1}\n" {
			t.Fatalf("%q", text)
		}
	}
	if (*asked)[0].Record != programHash || originalShown(t, s) != "sent" {
		t.Fatal(*asked, originalShown(t, s))
	}
}

func TestTelemetryOriginalsKeepToWhatWasAsked(t *testing.T) {
	s, f, asked := originalsServer(t, &ferryTelemetryPolicy{Domains: []string{"a.com"}}, true)
	s.telemetryOriginals(context.Background(), time.Now())
	if len(f.bodies)+len(*asked) != 0 || originalShown(t, s) != "" {
		t.Fatal("sent though not asked for")
	}
	// Turned off while one waits.
	s, f, asked = originalsServer(t, originalsPolicy(), true)
	if _, err := s.ferryUpdateState(func(st *ferryState) bool { st.Telemetry.Originals = nil; return true }); err != nil {
		t.Fatal(err)
	}
	s.telemetryOriginals(context.Background(), time.Now())
	if len(f.bodies)+len(*asked) != 0 || len(s.ferryTelemetry.store.Originals) != 0 {
		t.Fatal("not dropped")
	}
	// Not one of an account that is not known, nor of what is not severe.
	q := newTelemetryQueue("x")
	for _, event := range []telemetryEvent{{ID: "1", Record: programHash, Severe: true}, {ID: "2", Record: programHash, agentLogin: agentLogin{Email: "work@a.com"}}} {
		q.original(event, strings.Repeat("a", 32))
	}
	if len(q.Originals) != 0 {
		t.Fatal(q.Originals)
	}
}

func TestTelemetryOriginalAnswers(t *testing.T) {
	for name, test := range map[string]struct {
		status       int
		reply        string
		again, waits int // requests after a while, and what waits then
	}{
		"not kept":      {200, `{"kept":false}`, 0, 0},
		"another page":  {200, `<html>`, 1, 1},
		"malformed":     {400, `{"error":"bad_request"}`, 0, 0},
		"no event yet":  {404, `{"error":"unknown_event"}`, 1, 1},
		"an older one":  {404, `404 page not found`, 0, 1},
		"a full disk":   {503, `{"error":"disk_full"}`, 1, 1},
		"a new key":     {409, `{"error":"unknown_key"}`, 1, 1},
		"session ended": {401, `{"error":"unauthorized"}`, 1, 1},
	} {
		s, f, _ := originalsServer(t, originalsPolicy(), true)
		f.status, f.reply = test.status, test.reply
		now := time.Now()
		s.telemetryOriginals(context.Background(), now)
		s.telemetryOriginals(context.Background(), now.Add(time.Second))
		if len(f.bodies) != 1 {
			t.Fatalf("%s: %d requests at once", name, len(f.bodies))
		}
		s.telemetryOriginals(context.Background(), now.Add(telemetryOriginalBreak))
		if again, waits := len(f.bodies)-1, len(s.ferryTelemetry.store.originalsWait()); again != test.again || waits != test.waits {
			t.Errorf("%s: %d more requests, %d wait", name, again, waits)
		}
	}
	// One Ferry never hears of does not wait for ever, nor hold up the others.
	s, f, _ := originalsServer(t, originalsPolicy(), true)
	f.status, f.reply = 404, `{"error":"unknown_event"}`
	q := s.ferryTelemetry.store
	q.Originals = append(q.Originals, telemetryOriginal{ID: "other", T: time.Now().Unix(), Record: programHash})
	now := time.Now()
	s.telemetryOriginals(context.Background(), now)
	if q.Originals[0].ID != "other" {
		t.Fatal(q.Originals)
	}
	for i := range 2 * telemetryOriginalTries {
		s.telemetryOriginals(context.Background(), now.Add(time.Duration(i+1)*telemetryOriginalBreak))
	}
	if len(q.Originals) != 0 {
		t.Fatal(q.Originals)
	}
}

// A record that is gone is left; a sign-out keeps what waits, and never text.
func TestTelemetryOriginalOutlastsTheSignOut(t *testing.T) {
	s, f, _ := originalsServer(t, originalsPolicy(), true)
	s.ferryTelemetryForget()
	s.ferryTelemetryLook(time.Now())
	if len(s.ferryTelemetry.store.originalsWait()) != 1 {
		t.Fatal("lost by the sign-out")
	}
	readOriginal = func(context.Context, Guest, originalRequest) (originalAnswer, error) {
		return originalAnswer{Version: 1}, nil
	}
	s.telemetryOriginals(context.Background(), time.Now())
	if len(f.bodies) != 0 || len(s.ferryTelemetry.store.Originals) != 0 {
		t.Fatal(f.bodies, s.ferryTelemetry.store.Originals)
	}
}

// The program as the environment runs it answers for an original too.
func TestTelemetryOriginalHelper(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		python, err = exec.LookPath("python")
	}
	if err != nil {
		t.Skip("Python unavailable")
	}
	cmd := exec.Command(python, "-I", "-c", refusalsProgram)
	cmd.Stdin = strings.NewReader(`{"original":{"file":"x","record":"y"}}`)
	home := t.TempDir()
	cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home)
	output, err := cmd.Output()
	var answer originalAnswer
	if err != nil || json.Unmarshal(output, &answer) != nil || answer.Version != 1 || len(answer.Lines) != 0 {
		t.Fatalf("%v %s", err, output)
	}
}
