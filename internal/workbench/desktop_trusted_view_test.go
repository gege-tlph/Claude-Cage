package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/remotehost"
)

// launchWindowSession performs /api/launch then /api/session the way a
// desktop shell does and returns the cookies the window receives.
func launchWindowSession(t *testing.T, s *Server, launchBody string) []*http.Cookie {
	t.Helper()
	w := request(s, http.MethodPost, "/api/launch", s.origin, launchBody, false)
	if w.Code != http.StatusOK {
		t.Fatalf("launch %s = %d: %s", launchBody, w.Code, w.Body.String())
	}
	var launched launchResponse
	if err := json.Unmarshal(w.Body.Bytes(), &launched); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(launched.URL)
	if err != nil || u.Fragment == "" {
		t.Fatalf("launch URL = %q, %v", launched.URL, err)
	}
	w = request(s, http.MethodPost, "/api/session", s.origin, `{"token":"`+u.Fragment+`"}`, false)
	if w.Code != http.StatusOK {
		t.Fatalf("session = %d: %s", w.Code, w.Body.String())
	}
	return w.Result().Cookies()
}

func cookiesTrusted(s *Server, cookies []*http.Cookie) bool {
	r := httptest.NewRequest(http.MethodGet, s.origin+"/", nil)
	for _, c := range cookies {
		r.AddCookie(c)
	}
	return s.hasTrustedView(r)
}

func TestTrustedViewTicketIsOnlyIssuedToDesktopEntryWindows(t *testing.T) {
	s := testServer(t)
	trusted := `{"token":"` + s.token + `","trusted_view":true}`
	if w := request(s, http.MethodPost, "/api/launch", s.origin, trusted, false); w.Code != http.StatusBadRequest {
		t.Fatalf("workload controller issued a trusted-view ticket: %d", w.Code)
	}
	s.desktopEntry = true
	if w := request(s, http.MethodPost, "/api/launch", s.origin, `{"token":"`+s.token+`","trusted_view":true,"remote_desktop":true}`, false); w.Code != http.StatusBadRequest {
		t.Fatalf("trusted view combined with remote desktop: %d", w.Code)
	}
	if w := request(s, http.MethodPost, "/api/launch", s.origin, `{"token":"wrong","trusted_view":true}`, false); w.Code != http.StatusUnauthorized {
		t.Fatalf("trusted view without the launcher token: %d", w.Code)
	}

	window := launchWindowSession(t, s, trusted)
	if !cookiesTrusted(s, window) {
		t.Fatalf("desktop window session is not trusted: %+v", window)
	}
	for _, c := range window {
		if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Domain != "" {
			t.Fatalf("unsafe cookie attributes: %+v", c)
		}
	}
	// A browser opened by `cage desktop` and remote-desktop tickets stay untrusted.
	if browser := launchWindowSession(t, s, `{"token":"`+s.token+`"}`); cookiesTrusted(s, browser) {
		t.Fatal("plain launch ticket received the trusted-view proof")
	}
	if ssh := launchWindowSession(t, s, `{"token":"`+s.token+`","remote_desktop":true}`); cookiesTrusted(s, ssh) {
		t.Fatal("remote-desktop ticket received the trusted-view proof")
	}
}

func TestDesktopEntryWindowCanManageRemotePlugins(t *testing.T) {
	var forwarded atomic.Int32
	var initiator sync.Map // path -> X-Cage-Initiator as the remote host saw it
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/host-tools" {
			forwarded.Add(1)
		}
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/host-tools") {
			initiator.Store(r.URL.Path, r.Header.Get(jobInitiatorHeader))
		}
		jsonReply(w, map[string]bool{"enabled": true})
	}))
	defer upstream.Close()

	s := testServer(t)
	s.desktopEntry = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	session := &remotehost.Session{
		Origin:    upstream.URL,
		Client:    upstream.Client(),
		Transport: upstream.Client().Transport,
		Context:   ctx,
		Manifest:  remotehost.PublicManifest{Platform: "linux", InstanceID: strings.Repeat("c", 64)},
	}
	s.remote = newDesktopGateway(s.profile, &gatewayLocalFixture{endpoint: upstream})
	t.Cleanup(s.remote.close)
	d := s.remote.desktop
	d.mu.Lock()
	d.active = &desktopTarget{id: "conn-remote-1", mode: "remote", ctx: ctx, cancel: cancel, session: session}
	d.generation = "conn-remote-1"
	d.mu.Unlock()

	post := func(path string, cookies []*http.Cookie, headers ...string) int {
		r := httptest.NewRequest(http.MethodPost, s.origin+path, strings.NewReader(`{"enabled":true}`))
		r.Header.Set("Origin", s.origin)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(connectionHeader, "conn-remote-1")
		for i := 0; i+1 < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, r)
		return w.Code
	}
	enable := func(cookies []*http.Cookie, headers ...string) int {
		return post("/api/host-tools", cookies, headers...)
	}
	if code := enable(launchWindowSession(t, s, `{"token":"`+s.token+`"}`)); code != http.StatusForbidden || forwarded.Load() != 0 {
		t.Fatalf("untrusted browser session enabled remote plugins: %d, forwarded=%d", code, forwarded.Load())
	}
	if code := enable(launchWindowSession(t, s, `{"token":"`+s.token+`","trusted_view":true}`)); code != http.StatusOK || forwarded.Load() != 1 {
		t.Fatalf("desktop window could not enable remote plugins: %d, forwarded=%d", code, forwarded.Load())
	}
	// The agent channel says who it is on the way to the remote host, which
	// lets it only narrow (TestHostToolsAgentMayOnlyNarrow,
	// TestPluginWideningIsRefusedToTheAgent and the draft, sync and sharing
	// tests next to it).
	window := launchWindowSession(t, s, `{"token":"`+s.token+`","trusted_view":true}`)
	if code := post("/api/host-tools", window, jobInitiatorHeader, jobInitiatorAgent); code != http.StatusOK {
		t.Fatalf("the agent's host tools request did not reach the remote host: %d", code)
	}
	if seen, _ := initiator.Load("/api/host-tools"); seen != jobInitiatorAgent {
		t.Fatalf("the agent's host tools request reached the remote host as %q", seen)
	}
	// Installing a draft and syncing a plugin only widen: the gateway refuses
	// the agent itself, so a remote host from before its own check is safe
	// too (cage-13 R3). The window's requests still go through.
	for path, next := range map[string]string{
		"/api/host-tools/drafts/install": "在 Cage lite 窗口的「待审核草稿」里安装",
		"/api/host-tools/sync":           "从连着这台主机的 Cage lite 窗口同步",
	} {
		r := httptest.NewRequest(http.MethodPost, s.origin+path, strings.NewReader(`{}`))
		r.Header.Set("Origin", s.origin)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(connectionHeader, "conn-remote-1")
		r.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
		for _, c := range window {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, r)
		refusedToAgent(t, w, "reach "+path+" on the remote host", next)
		if seen, ok := initiator.Load(path); ok {
			t.Fatalf("the agent's request to %s was forwarded as %q", path, seen)
		}
		if code := post(path, window); code != http.StatusOK {
			t.Fatalf("the window's request to %s did not reach the remote host: %d", path, code)
		}
		if seen, _ := initiator.Load(path); seen == jobInitiatorAgent {
			t.Fatalf("the window's request to %s reached the remote host as the agent", path)
		}
	}
}

// The local transport authenticates to the controller for the gateway: an
// approval request is forwarded only from the trusted window, never from a
// browser or the agent channel (upstream dda5db38). A remote host's window
// streams are not reached through the gateway at all.
func TestLocalGatewayChecksApprovalWindowBeforeForwarding(t *testing.T) {
	var forwarded atomic.Int32
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		forwarded.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer stub.Close()

	s := testServer(t)
	s.desktopEntry = true
	s.remote = newDesktopGateway(s.profile, &gatewayLocalFixture{endpoint: stub})
	t.Cleanup(s.remote.close)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	target := &desktopTarget{id: "local-test", mode: "local", ctx: ctx, cancel: cancel, session: &remotehost.Session{
		Origin: stub.URL, Context: ctx, Transport: stub.Client().Transport,
	}}
	s.remote.desktop.active = target
	s.remote.desktop.generation = target.id
	browser := launchWindowSession(t, s, `{"token":"`+s.token+`"}`)
	window := launchWindowSession(t, s, `{"token":"`+s.token+`","trusted_view":true}`)

	send := func(method, path, connection, initiator string, cookies []*http.Cookie) int {
		r := httptest.NewRequest(method, s.origin+path, nil)
		r.Header.Set("Origin", s.origin)
		r.Header.Set(connectionHeader, connection)
		r.Header.Set(jobInitiatorHeader, initiator)
		for _, cookie := range cookies {
			r.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		s.handler().ServeHTTP(rec, r)
		return rec.Code
	}
	for _, path := range []string{"events", "example"} {
		method := http.MethodGet
		if path != "events" {
			method = http.MethodPost
		}
		for _, tc := range []struct {
			name      string
			cookies   []*http.Cookie
			initiator string
			want      int
		}{
			{"browser", browser, "", http.StatusForbidden},
			{"agent", window, jobInitiatorAgent, http.StatusForbidden},
			{"window", window, "", http.StatusNoContent},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				if code := send(method, "/api/host-tools/approvals/"+path, target.id, tc.initiator, tc.cookies); code != tc.want {
					t.Fatalf("status = %d, want %d", code, tc.want)
				}
			})
		}
	}
	if got := forwarded.Load(); got != 2 {
		t.Fatalf("forwarded %d requests, want only the two window requests", got)
	}

	remoteTarget := &desktopTarget{id: "conn-remote-1", mode: "remote", ctx: ctx, cancel: cancel, session: &remotehost.Session{
		Origin: stub.URL, Context: ctx, Transport: stub.Client().Transport, Client: stub.Client(),
		Manifest: remotehost.PublicManifest{Platform: "linux", InstanceID: strings.Repeat("c", 64)},
	}}
	d := s.remote.desktop
	d.mu.Lock()
	d.active, d.generation = remoteTarget, remoteTarget.id
	d.mu.Unlock()
	for _, path := range []string{"events", "example"} {
		method := http.MethodGet
		if path != "events" {
			method = http.MethodPost
		}
		if code := send(method, "/api/host-tools/approvals/"+path, remoteTarget.id, "", window); code != http.StatusNotFound {
			t.Fatalf("remote %s: status = %d, want 404", path, code)
		}
	}
	if got := forwarded.Load(); got != 2 {
		t.Fatalf("a remote host's approval stream was forwarded (%d)", got)
	}
}
