package workbench

import (
	"context"
	"crypto/sha256"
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

func originalsPolicy() *ferryTelemetryPolicy {
	return &ferryTelemetryPolicy{Domains: []string{"a.com"}, Originals: true}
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
	if len(f.bodies) != 1 || strings.TrimSpace(f.bodies[0]) != `{"id":"a1a1a1a1a1a1a1a1","lines":["{\"q\":\"<b>&\"}","{\"a\":1}"],"omitted":1}` {
		t.Fatal(f.bodies)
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
	if _, err := s.ferryUpdateState(func(st *ferryState) bool { st.Telemetry.Originals = false; return true }); err != nil {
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

// What JSON makes too long loses its longest lines, never the one the event's
// SHA-256 is of; that one alone too long is not sent.
func TestTelemetryOriginalFitsTheBody(t *testing.T) {
	quotes := func(n int) string { return strings.Repeat(`"`, n) }
	sum := func(line string) string {
		s := sha256.Sum256([]byte(line))
		return hex.EncodeToString(s[:])
	}
	record, long, short := quotes(600<<10), quotes(500<<10), quotes(10)
	var sent struct {
		Lines   []string
		Omitted int
	}
	body := originalAnswer{Lines: []string{long, record, short}, Omitted: 2}.body("x", sum(record))
	if err := json.Unmarshal(body, &sent); err != nil || len(body) > telemetryOriginalBody || len(sent.Lines) != 2 || sent.Lines[0] != record || sent.Lines[1] != short || sent.Omitted != 3 {
		t.Fatal(err, len(body), len(sent.Lines), sent.Omitted)
	}
	if body := (originalAnswer{Lines: []string{quotes(telemetryOriginalBody)}}).body("x", sum(quotes(telemetryOriginalBody))); body != nil {
		t.Fatal(len(body))
	}
}

// It goes to Ferry alone: not over HTTP, not to a server whose certificate is
// not trusted, not on to where a redirect points.
func TestTelemetryOriginalGoesToFerryAlone(t *testing.T) {
	now := time.Now()
	s, f, _ := originalsServer(t, originalsPolicy(), true)
	trusted := ferryClientFor
	ferryClientFor = func(*Server) (*http.Client, error) { return &http.Client{Transport: &http.Transport{}}, nil }
	s.telemetryOriginals(context.Background(), now)
	if len(f.bodies) != 0 || len(s.ferryTelemetry.store.originalsWait()) != 1 {
		t.Fatal("sent to a server that is not trusted")
	}
	ferryClientFor = trusted
	passed := 0
	other := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { passed++ }))
	defer other.Close()
	away := httptest.NewTLSServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer away.Close()
	ferryClientFor = func(*Server) (*http.Client, error) { return away.Client(), nil }
	setServer := func(server string) {
		if _, err := s.ferryUpdateState(func(st *ferryState) bool { st.Server = server; return true }); err != nil {
			t.Fatal(err)
		}
		s.ferryTelemetry.store.Owner = ferryTelemetryOwner(loadFerryState(s.profile))
	}
	setServer(away.URL)
	s.telemetryOriginals(context.Background(), now.Add(telemetryOriginalBreak))
	if passed != 0 || len(s.ferryTelemetry.store.originalsWait()) != 1 {
		t.Fatal("followed a redirect")
	}
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { passed++ }))
	defer plain.Close()
	ferryClientFor = func(*Server) (*http.Client, error) { return plain.Client(), nil }
	setServer(plain.URL)
	s.telemetryOriginals(context.Background(), now.Add(2*telemetryOriginalBreak))
	if passed != 0 || len(s.ferryTelemetry.store.originalsWait()) != 1 {
		t.Fatal("sent over HTTP")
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
