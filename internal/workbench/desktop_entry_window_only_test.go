package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/remotehost"
)

// rememberedController is this computer's controller with its account
// unlocked by 记住我 after a restart: granted to the window alone.
func rememberedController(t *testing.T) *Server {
	t.Helper()
	s := testServer(t)
	devices := t.TempDir()
	previous := trustedLocalDir
	trustedLocalDir = func() (string, error) { return devices, nil }
	t.Cleanup(func() { trustedLocalDir = previous })
	a, err := loadLocalAccount(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.createAccount("窗口测试", "window-test-password", ""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.lock)
	if err = a.trustedLogin("enable", "window-test-password", devices); err != nil {
		t.Fatal(err)
	}
	a.lock()
	if err = a.trustedLogin("resume", "", devices); err != nil {
		t.Fatal(err)
	}
	s.account = a
	return s
}

// entryShowing is the desktop entry, showing this computer's controller c
// through the local transport the way desktopLocal.localSession builds it:
// session and window proof on every request it carries. It returns the
// entry and a count of the requests c received.
func entryShowing(t *testing.T, c *Server) (*Server, *atomic.Int32) {
	t.Helper()
	var reached atomic.Int32
	controller := httptest.NewUnstartedServer(nil)
	c.origin = fmt.Sprintf("http://localhost:%d", controller.Listener.Addr().(*net.TCPAddr).Port)
	inner := c.handler()
	controller.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		inner.ServeHTTP(w, r)
	})
	controller.Start()
	t.Cleanup(controller.Close)
	jar, _ := cookiejar.New(nil)
	u, _ := url.Parse(c.origin)
	jar.SetCookies(u, []*http.Cookie{
		{Name: c.cookieName(), Value: c.session, Path: "/"},
		{Name: c.cookieName() + "-desktop", Value: trustedViewProof(c.token), Path: "/"},
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	session, err := remotehost.LocalSession(ctx, c.origin, remotehost.PublicManifest{Platform: runtime.GOOS, InstanceID: strings.Repeat("c", 64)}, jar)
	if err != nil {
		t.Fatal(err)
	}
	g := testServer(t)
	g.token, g.session = strings.Repeat("e", 64), strings.Repeat("f", 64)
	g.desktopEntry = true
	g.remote = newDesktopGateway(g.profile, &gatewayLocalFixture{endpoint: controller})
	t.Cleanup(g.remote.close)
	d := g.remote.desktop
	d.mu.Lock()
	d.active = &desktopTarget{id: "conn-1", mode: "local", ctx: ctx, cancel: cancel, session: session}
	d.generation = "conn-1"
	d.mu.Unlock()
	return g, &reached
}

func entryRequest(s *Server, method, path, body string, cookies []*http.Cookie, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, s.origin+path, strings.NewReader(body))
	r.Header.Set("Origin", s.origin)
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set(connectionHeader, "conn-1")
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, r)
	return w
}

// A web browser no longer uses this computer's workbench through the
// desktop entry (user 12-14): with a session from a plain launch ticket it is
// refused before anything is forwarded or served, the account unlocked by
// 记住我 included.
func TestDesktopEntryRefusesABrowser(t *testing.T) {
	c := rememberedController(t)
	g, reached := entryShowing(t, c)
	browser := launchWindowSession(t, g, `{"token":"`+g.token+`"}`)
	if cookiesTrusted(g, browser) {
		t.Fatal("a plain launch ticket gave the window proof")
	}
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/settings", ""},
		{"GET", "/api/status", ""},
		{"GET", "/api/account", ""},
		{"POST", "/api/account/recovery-generate", `{"password":"window-test-password"}`},
		{"GET", "/api/vault", ""},
		{"GET", "/api/terminals", ""},
		{"GET", "/api/mobile/status", ""},
		{"GET", "/api/diagnostics/export", ""},
		{"POST", "/api/diagnostics/events", `{"source":"frontend","message":"x"}`},
		{"GET", "/api/client/context", ""},
		{"GET", "/api/client/local-status", ""},
		{"POST", "/api/client/trusted-login", `{"action":"enable","connection_id":"conn-1","password":"window-test-password"}`},
		{"GET", "/api/client/about", ""},
		{"GET", "/api/client/approvals/events", ""},
		{"GET", "/api/agent/routes", ""},
		{"GET", "/api/agent/native/window", ""},
		{"GET", "/api/host-tools/approvals/events", ""},
	} {
		w := entryRequest(g, tc.method, tc.path, tc.body, browser)
		if w.Code != http.StatusForbidden || strings.TrimSpace(w.Body.String()) != errProofLocalOnly.Error() {
			t.Errorf("browser %s %s: %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
	if n := reached.Load(); n != 0 {
		t.Fatalf("%d browser requests reached this computer's controller", n)
	}
	// Without a session it stays the earlier answer.
	if w := entryRequest(g, "GET", "/api/settings", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("no session: %d", w.Code)
	}
	// The mark a caller sets itself only takes the proof away.
	window := launchWindowSession(t, g, `{"token":"`+g.token+`","trusted_view":true}`)
	if w := entryRequest(g, "GET", "/api/client/context", "", window, notWindowHeader, "1"); w.Code != http.StatusForbidden {
		t.Fatalf("window marked not-window: %d", w.Code)
	}
}

// The native window keeps its bootstrap and its whole API, the account
// unlocked by 记住我 included.
func TestDesktopEntryServesItsWindow(t *testing.T) {
	c := rememberedController(t)
	g, reached := entryShowing(t, c)
	// Bootstrap: the launcher's owner registration and trusted-view ticket.
	if w := request(g, http.MethodPost, "/api/desktop-owner", g.origin, `{"token":"`+g.token+`","pid":`+strconv.Itoa(os.Getpid())+`}`, false); w.Code != http.StatusOK {
		t.Fatalf("desktop owner: %d %s", w.Code, w.Body.String())
	}
	window := launchWindowSession(t, g, `{"token":"`+g.token+`","trusted_view":true}`)
	if !cookiesTrusted(g, window) {
		t.Fatal("window ticket gave no window proof")
	}
	var current ClientContext
	if w := entryRequest(g, "GET", "/api/client/context", "", window); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &current) != nil || current.ConnectionID != "conn-1" || current.Mode != "local" {
		t.Fatalf("client context: %d %s", w.Code, w.Body.String())
	}
	if w := entryRequest(g, "GET", "/api/client/about", "", window); w.Code != http.StatusOK {
		t.Fatalf("client about: %d %s", w.Code, w.Body.String())
	}
	if w := entryRequest(g, "GET", "/api/settings", "", window); w.Code != http.StatusOK {
		t.Fatalf("settings through the entry: %d %s", w.Code, w.Body.String())
	}
	var account accountView
	if w := entryRequest(g, "GET", "/api/account", "", window); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &account) != nil || !account.Unlocked || !account.TrustedLogin {
		t.Fatalf("account through the entry: %d %s", w.Code, w.Body.String())
	}
	if w := entryRequest(g, "POST", "/api/account/recovery-generate", `{"password":"window-test-password"}`, window); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "recovery_key") {
		t.Fatalf("account action through the entry: %d %s", w.Code, w.Body.String())
	}
	if reached.Load() == 0 {
		t.Fatal("nothing reached the controller")
	}
}

// Defense in depth for a request still forwarded without the window proof
// (an entry from before 12-14, or any path that slips through): the
// controller does not take a request marked not-window for the window, so
// 记住我 does not open the account to it.
func TestControllerRefusesRememberedAccessToANotWindowRequest(t *testing.T) {
	c := rememberedController(t)
	send := func(path string, marked bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", c.origin+path, nil)
		r.AddCookie(&http.Cookie{Name: c.cookieName(), Value: c.session})
		r.AddCookie(&http.Cookie{Name: c.cookieName() + "-desktop", Value: trustedViewProof(c.token)})
		if marked {
			r.Header.Set(notWindowHeader, "1")
		}
		w := httptest.NewRecorder()
		c.handler().ServeHTTP(w, r)
		return w
	}
	if w := send("/api/settings", false); w.Code != http.StatusOK {
		t.Fatalf("window: %d %s", w.Code, w.Body.String())
	}
	if w := send("/api/settings", true); w.Code != http.StatusLocked {
		t.Fatalf("not-window under 记住我: %d %s", w.Code, w.Body.String())
	}
	var account accountView
	if w := send("/api/account", true); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &account) != nil || account.Unlocked {
		t.Fatalf("not-window account view: %d %s", w.Code, w.Body.String())
	}
	// The same through a gateway that still forwards a browser (as an entry
	// before 12-14 did): marked on the way, refused by the controller.
	g, reached := entryShowing(t, c)
	g.desktopEntry = false
	browser := launchWindowSession(t, g, `{"token":"`+g.token+`"}`)
	if w := entryRequest(g, "GET", "/api/settings", "", browser); w.Code != http.StatusLocked {
		t.Fatalf("forwarded browser under 记住我: %d %s", w.Code, w.Body.String())
	}
	if reached.Load() == 0 {
		t.Fatal("the forwarded request did not reach the controller")
	}
}

// helperEntry is a desktop entry published the way serve-desktop publishes
// it (private record, held lock, root/desktop-entry/config.json), showing
// this computer through upstream.
func helperEntry(t *testing.T, upstream http.Handler) (entry *Server, root string) {
	t.Helper()
	root = settledTempDir(t)
	profile := filepath.Join(root, "desktop-entry")
	if err := os.MkdirAll(profile, 0700); err != nil {
		t.Fatal(err)
	}
	s := testServer(t)
	s.profile, s.configPath = profile, filepath.Join(profile, "config.json")
	s.desktopEntry = true
	identity, err := currentController()
	if err != nil {
		t.Fatal(err)
	}
	s.identity = identity
	shown := httptest.NewServer(upstream)
	t.Cleanup(shown.Close)
	s.remote = newDesktopGateway(profile, &gatewayLocalFixture{endpoint: shown, status: DesktopLocalStatus{Known: true}})
	t.Cleanup(s.remote.close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	d := s.remote.desktop
	d.mu.Lock()
	d.active = &desktopTarget{id: "conn-1", mode: "local", ctx: ctx, cancel: cancel, session: &remotehost.Session{
		Origin: shown.URL, Client: shown.Client(), Transport: shown.Client().Transport, Context: ctx,
		Manifest: remotehost.PublicManifest{Platform: runtime.GOOS, InstanceID: strings.Repeat("c", 64)},
	}}
	d.generation = "conn-1"
	d.mu.Unlock()
	listener := httptest.NewServer(s.handler())
	t.Cleanup(listener.Close)
	u, _ := url.Parse(listener.URL)
	port, _ := strconv.Atoi(u.Port())
	s.origin = "http://localhost:" + u.Port()
	lock, err := openControllerLock(profile, os.O_CREATE|os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	if err = lockController(lock); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unlockController(lock); lock.Close() })
	if err = writePrivate(filepath.Join(profile, "control.json"), controlFile{Port: port, Token: s.token, PID: os.Getpid(), Controller: identity}); err != nil {
		t.Fatal(err)
	}
	return s, root
}

// This computer's own processes that hold the entry's private record keep
// working through it: the native helpers the window runs (file open, download
// save; clipboard, upload, project share and diagnostics open their session
// the same way, controllerClient.openSession) and cage agent. They reach the
// controller as the window, never marked. A browser and a process that skips
// the proof are refused.
func TestDesktopEntryKeepsThisComputersHelpers(t *testing.T) {
	type seen struct {
		path, initiator string
		marked          bool
	}
	var mu sync.Mutex
	var requests []seen
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, seen{r.URL.Path, r.Header.Get(jobInitiatorHeader), r.Header.Get(notWindowHeader) != ""})
		mu.Unlock()
		switch {
		case r.URL.Path == "/api/input/files/desktop/open":
			jsonReply(w, desktopFileOpen{Handled: true})
		case r.URL.Path == "/api/browser/files/downloads/"+testBrowserFileID:
			jsonReply(w, browserDownloadInfo{ID: testBrowserFileID, Name: "report.txt", State: "complete", Path: "/home/dev/Downloads/report.txt"})
		case r.URL.Path == "/api/browser/files/downloads/"+testBrowserFileID+"/content":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("entry helper download"))
		default:
			jsonReply(w, map[string]bool{"ok": true})
		}
	})
	g, root := helperEntry(t, upstream)
	forwarded := func() []seen {
		mu.Lock()
		defer mu.Unlock()
		return append([]seen(nil), requests...)
	}

	// A browser, and a process that opens a plain session without the proof.
	browser := launchWindowSession(t, g, `{"token":"`+g.token+`"}`)
	for _, path := range []string{"/api/browser/files/downloads/" + testBrowserFileID, "/api/client/context"} {
		if w := entryRequest(g, "GET", path, "", browser); w.Code != http.StatusForbidden {
			t.Fatalf("browser %s: %d", path, w.Code)
		}
	}
	plain, err := connectController(filepath.Join(root, "desktop-entry"))
	if err != nil {
		t.Fatal(err)
	}
	ticket, _ := url.Parse(plain.launch.URL)
	if code, err := plain.call("POST", "/api/session", map[string]string{"token": ticket.Fragment}, nil); err != nil || code != http.StatusOK {
		t.Fatal("plain session", code, err)
	}
	if code, _ := plain.call("GET", "/api/client/context", nil, nil); code != http.StatusForbidden {
		t.Fatalf("a session without the proof: %d", code)
	}
	plain.close()
	if n := len(forwarded()); n != 0 {
		t.Fatalf("%d refused requests were forwarded", n)
	}

	// `cage desktop-file`, `cage browser-file` and cage agent.
	config := filepath.Join(root, "desktop-entry", "config.json")
	opened, err := DesktopFileForConnection(config, "conn-1", testBrowserFileID)
	if err != nil || opened["handled"] != true {
		t.Fatal("desktop-file through the entry", opened, err)
	}
	destination := filepath.Join(t.TempDir(), "report.txt")
	saved, err := BrowserFileForConnection(config, "conn-1", "save", testBrowserFileID, destination)
	if err != nil || saved.Name != "report.txt" {
		t.Fatal("browser-file through the entry", saved, err)
	}
	if data, err := os.ReadFile(destination); err != nil || string(data) != "entry helper download" {
		t.Fatalf("saved download: %q %v", data, err)
	}
	result, err := AgentRequest(context.Background(), filepath.Join(root, "config.json"), AgentTarget{Scope: "selected", Connection: "conn-1"}, "GET", "/api/settings", nil, "", "")
	if err != nil || result.HTTPStatus != http.StatusOK {
		t.Fatal("agent through the entry", result, err)
	}
	got := forwarded()
	want := map[string]bool{"/api/input/files/desktop/open": false, "/api/browser/files/downloads/" + testBrowserFileID: false, "/api/browser/files/downloads/" + testBrowserFileID + "/content": false, "/api/settings": false}
	for _, r := range got {
		if r.marked {
			t.Errorf("%s reached the controller marked not-window", r.path)
		}
		if _, ok := want[r.path]; ok {
			want[r.path] = true
		}
		if r.path == "/api/settings" && r.initiator != jobInitiatorAgent {
			t.Errorf("the agent's request reached the controller as %q", r.initiator)
		}
	}
	for path, ok := range want {
		if !ok {
			t.Errorf("%s was not forwarded: %+v", path, got)
		}
	}
}

// openSession carries the window proof only at the desktop entry: a
// workload controller's native helpers keep their plain session.
func TestOpenSessionCarriesTheWindowProofOnlyAtTheEntry(t *testing.T) {
	for _, entry := range []bool{true, false} {
		s := agentTestController(t)
		s.desktopEntry = entry
		c, err := connectController(s.profile)
		if err != nil {
			t.Fatal(err)
		}
		if code, err := c.openSession(); err != nil || code != http.StatusOK {
			t.Fatal(entry, code, err)
		}
		u, _ := url.Parse(c.origin)
		proof := false
		for _, cookie := range c.client.Jar.Cookies(u) {
			proof = proof || cookie.Name == s.cookieName()+"-desktop"
		}
		c.close()
		if proof != entry {
			t.Fatalf("entry=%v: window proof %v", entry, proof)
		}
	}
}
