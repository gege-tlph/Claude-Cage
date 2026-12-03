package workbench

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// Widening what Claude may do on this computer (the host tools switch, host
// mode, "always allow") takes the window or a remote host's desktop client.
// The agent channel carries the window's cookie but may only narrow it:
// turning things off and taking grants back.
func TestHostToolsAgentMayOnlyNarrow(t *testing.T) {
	s := testServer(t)
	writeRemoteTestPlugin(t, s.hostPluginDir(), "clock", "1.0.0", hostbridge.KindHost, []string{"network"}, nil, "")
	window := func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: s.cookieName() + "-desktop", Value: trustedViewProof(s.token)})
	}
	remoteClient := func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: s.cookieName() + "-remote-desktop", Value: remoteDesktopProof(s.token)})
	}
	agent := func(by func(*http.Request)) func(*http.Request) {
		return func(r *http.Request) {
			by(r)
			r.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
		}
	}
	post := func(by func(*http.Request), body string) int {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/host-tools", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		by(r)
		w := httptest.NewRecorder()
		s.setHostTools(w, r)
		return w.Code
	}
	state := func() (bool, bool, bool, bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		grants := s.hostGrantStore()
		return s.preferences.HostTools, s.preferences.HostModeOn, grants.has(hostGrantPlugin + "clock"), grants.has(hostGrantPlugin + hostCommandsPlugin)
	}
	widening := []string{`{"enabled":true}`, `{"plugin":"commands","on":true}`, `{"plugin":"clock","always":true}`, `{"plugin":"commands","always":true}`}
	narrowing := []string{`{"revoke_grant":"plugin:clock"}`, `{"plugin":"commands","always":false}`, `{"plugin":"clock","always":false}`, `{"plugin":"commands","on":false}`, `{"enabled":false}`}

	// The agent, on this computer or through a remote host's desktop client.
	for _, by := range []func(*http.Request){agent(window), agent(remoteClient)} {
		for _, body := range widening {
			if code := post(by, body); code != http.StatusForbidden {
				t.Fatalf("the agent widened %s: %d", body, code)
			}
		}
	}
	if tools, hostMode, clock, commands := state(); tools || hostMode || clock || commands {
		t.Fatalf("refused requests changed something: %v %v %v %v", tools, hostMode, clock, commands)
	}

	// The window and a remote host's desktop client widen as before.
	for _, by := range []func(*http.Request){window, remoteClient} {
		for _, body := range widening {
			if code := post(by, body); code != http.StatusOK {
				t.Fatalf("%s refused: %d", body, code)
			}
		}
		if tools, hostMode, clock, commands := state(); !tools || !hostMode || !clock || !commands {
			t.Fatalf("not widened: %v %v %v %v", tools, hostMode, clock, commands)
		}
		// Anyone allowed here narrows, the agent included.
		for _, body := range narrowing {
			if code := post(agent(by), body); code != http.StatusOK {
				t.Fatalf("the agent could not narrow with %s: %d", body, code)
			}
		}
		if tools, hostMode, clock, commands := state(); tools || hostMode || clock || commands {
			t.Fatalf("not narrowed: %v %v %v %v", tools, hostMode, clock, commands)
		}
	}

	// What is already on is not widened again: the agent may say so.
	if code := post(window, `{"enabled":true}`); code != http.StatusOK {
		t.Fatal(code)
	}
	if code := post(agent(window), `{"enabled":true}`); code != http.StatusOK {
		t.Fatalf("the agent restating a switch already on: %d", code)
	}
}
