package workbench

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/remotehost"
)

const lockedHostText = "请先解锁 Cage lite"

func lockTestHost(name, user string) string {
	return fmt.Sprintf(`{"name":%q,"host":"example.invalid","port":22,"user":%q,"platform":"linux","auth":{"kind":"agent"}}`, name, user)
}

func savedLockTestHost(t *testing.T, s *Server) string {
	t.Helper()
	host, err := s.remote.store.Upsert(remotehost.HostProfile{Name: "saved", Host: "example.invalid", Port: 22, User: "cage", Platform: "linux", Auth: remotehost.AuthConfig{Kind: "agent"}})
	if err != nil {
		t.Fatal(err)
	}
	return host.ID
}

// lockTestSSHHome gives the import a config of its own, never this user's.
func lockTestSSHHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
		t.Setenv("USERNAME", "local-user")
	} else {
		t.Setenv("HOME", home)
	}
	if err := os.Mkdir(filepath.Join(home, ".ssh"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte("Host dev\n HostName dev.example\n User remote\n"), 0600); err != nil {
		t.Fatal(err)
	}
}

// checkHostWrites tries every write of this computer's lists and every read
// the lock's page still needs.
func checkHostWrites(t *testing.T, s *Server, id string, refused bool) {
	t.Helper()
	for _, path := range []string{"hosts", "context", "ssh-config", "plugins/grants"} {
		if w := windowRequest(s, "GET", "/api/client/"+path, "", ""); w.Code != http.StatusOK {
			t.Errorf("GET %s: %d %s", path, w.Code, w.Body.String())
		}
	}
	before, err := s.remote.store.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, write := range []struct {
		method, path, body string
		allowed            int
	}{
		{"POST", "hosts", lockTestHost("typed", "account-password"), http.StatusOK},
		{"PUT", "hosts/" + id, lockTestHost("saved", "account-password"), http.StatusOK},
		{"DELETE", "hosts/" + id, "", http.StatusOK},
		// Past the lock each says what is wrong with the request itself.
		{"POST", "ssh-config", `{"aliases":["dev"],"revision":"old"}`, http.StatusConflict},
		{"POST", "plugins/grants", `{"revoke":"none"}`, http.StatusNotFound},
	} {
		w := windowRequest(s, write.method, "/api/client/"+write.path, write.body, "")
		if !refused {
			if w.Code != write.allowed {
				t.Errorf("%s %s: %d %s", write.method, write.path, w.Code, w.Body.String())
			}
			continue
		}
		if w.Code != http.StatusLocked || strings.TrimSpace(w.Body.String()) != lockedHostText {
			t.Errorf("%s %s under the lock: %d %s", write.method, write.path, w.Code, w.Body.String())
		}
	}
	after, err := s.remote.store.List()
	if err != nil {
		t.Fatal(err)
	}
	if refused && fmt.Sprint(before) != fmt.Sprint(after) {
		t.Errorf("the lock let the host list change: %v, then %v", before, after)
	}
}

func TestLockedWorkbenchRefusesHostWrites(t *testing.T) {
	lockTestSSHHome(t)
	for _, test := range []struct {
		name    string
		prepare func(t *testing.T, s *Server)
		refused bool
	}{
		{"unlocked", func(*testing.T, *Server) {}, false},
		{"locked", func(_ *testing.T, s *Server) { s.account.lock() }, true},
		{"no account", func(_ *testing.T, s *Server) { s.account.lock(); s.account.record = nil }, false},
		{"passwordless workspace", func(_ *testing.T, s *Server) {
			s.account.record.TrustedDevice = strings.Repeat("c", 64)
			s.account.trustedSession = true
		}, false},
		{"passwordless workspace opening again", func(_ *testing.T, s *Server) {
			s.account.record.TrustedDevice = strings.Repeat("c", 64)
			s.account.lock()
		}, false},
		{"thin client", func(_ *testing.T, s *Server) { s.clientOnly, s.remote.clientOnly, s.account = true, true, nil }, false},
		// A remote host's workbench does not use this computer's account.
		{"remote workbench", func(_ *testing.T, s *Server) { s.account.lock(); s.remote.setRemote(true) }, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := testServer(t)
			s.remote = newRemoteGateway(s.profile)
			t.Cleanup(s.remote.close)
			id := savedLockTestHost(t, s)
			account := s.account
			test.prepare(t, s)
			checkHostWrites(t, s, id, test.refused)
			s.account = account
		})
	}
}

// In the app the window talks to the desktop entry, which has no account: it
// asks this computer's backend while that one's workbench is on screen.
func TestDesktopEntryRefusesHostWritesUnderTheLocalLock(t *testing.T) {
	lockTestSSHHome(t)
	workload := testServer(t)
	account := workload.account
	answering := true
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !answering {
			http.Error(w, "stopped", http.StatusBadGateway)
			return
		}
		// The local session's own cookies (desktopLocal.localSession).
		r.Host = strings.TrimPrefix(workload.origin, "http://")
		r.Header.Set("Origin", workload.origin)
		r.AddCookie(&http.Cookie{Name: workload.cookieName(), Value: workload.session})
		r.AddCookie(&http.Cookie{Name: workload.cookieName() + "-desktop", Value: trustedViewProof(workload.token)})
		workload.handler().ServeHTTP(w, r)
	}))
	t.Cleanup(backend.Close)
	s := testServer(t)
	s.account, s.desktopEntry = nil, true
	s.remote = newDesktopGateway(s.profile, &gatewayLocalFixture{endpoint: backend, status: DesktopLocalStatus{Known: true, Available: true}})
	t.Cleanup(s.remote.close)
	d := s.remote.desktop
	check := func(name string, refused bool) {
		t.Helper()
		t.Run(name, func(t *testing.T) { checkHostWrites(t, s, savedLockTestHost(t, s), refused) })
	}

	account.lock()
	check("no environment chosen, locked account", false)
	generation := chooseLocal(t, d, d.context().ConnectionID)
	check("locked", true)
	answering = false
	check("backend not answering", false)
	answering = true
	account.setKey(make([]byte, 32))
	check("unlocked", false)
	// Signed in by 记住我: only the window's own proof opens it.
	account.trustedSession = true
	check("remembered", false)
	account.lock()
	check("locked again", true)
	record := account.record
	account.record = nil
	check("no account", false)
	account.record = record

	// Quitting the lock, or leaving for another environment, needs no unlock.
	if err := d.disconnect(context.Background(), switchRequest{ConnectionID: generation}); err != nil {
		t.Fatal(err)
	}
	check("left the environment", false)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d.mu.Lock()
	d.active = &desktopTarget{id: d.generation, mode: "remote", ctx: ctx, cancel: cancel, session: &remotehost.Session{Origin: backend.URL, Client: backend.Client(), Transport: backend.Client().Transport, Context: ctx}}
	d.mu.Unlock()
	check("remote workbench, this computer's account locked", false)
}
