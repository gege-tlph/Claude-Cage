package workbench

import (
	"net/http"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/proxyimport"
)

// Before any account exists, the trusted window on this computer may set up
// the Ferry first run's network (firstRunRoute) and nothing else; another
// client may not, and once the account exists the usual lock applies.
func TestFerryFirstRunRoutesBeforeTheAccount(t *testing.T) {
	s := testServer(t)
	a, err := loadLocalAccount(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.lock)
	s.account = a

	discover := discoverProxyConfigs
	t.Cleanup(func() { discoverProxyConfigs = discover })
	read := 0
	discoverProxyConfigs = func([]byte) ([]proxyimport.Config, error) { read++; return nil, nil }
	for _, path := range []string{"/api/proxy", "/api/ferry", "/api/status", "/api/proxy/local-configs"} {
		if w := desktopRequestForTest(s, "GET", path, nil); w.Code == http.StatusLocked {
			t.Errorf("first run: %s locked for the trusted window", path)
		}
	}
	if w := desktopRequestForTest(s, "POST", "/api/proxy/import-local", []byte(`{}`)); w.Code != http.StatusBadRequest && w.Code != http.StatusConflict {
		t.Errorf("first run: importing this computer's proxy software: %d", w.Code)
	}
	// Another client does not read this computer's proxy software.
	reads := read
	for _, r := range [][2]string{{"GET", "/api/proxy/local-configs"}, {"POST", "/api/proxy/import-local"}} {
		if w := request(s, r[0], r[1], s.origin, `{"id":"x"}`, true); w.Code != http.StatusLocked {
			t.Errorf("first run: an untrusted client reached %s: %d", r[1], w.Code)
		}
	}
	if read != reads || reads != 1 {
		t.Errorf("this computer's proxy software was read %d times, then %d", reads, read-reads)
	}
	if w := desktopRequestForTest(s, "POST", "/api/proxy/delay", []byte(`{"node_ids":[]}`)); w.Code == http.StatusLocked {
		t.Error("first run: measuring the relay was locked")
	}
	// Signing in to Ferry, and signing a computer out when the account's
	// computers are all signed in (the 409 dialog).
	for _, path := range []string{"/api/ferry/login", "/api/ferry/devices/revoke"} {
		if w := desktopRequestForTest(s, "POST", path, []byte(`{}`)); w.Code == http.StatusLocked {
			t.Errorf("first run: %s locked for the trusted window", path)
		}
		if w := request(s, "POST", path, s.origin, `{}`, true); w.Code != http.StatusLocked {
			t.Errorf("first run: an untrusted client reached %s: %d", path, w.Code)
		}
	}
	// Everything else waits for the account.
	for _, path := range []string{"/api/settings", "/api/proxy/route", "/api/start"} {
		method := "POST"
		if path == "/api/settings" {
			method = "GET"
		}
		if w := desktopRequestForTest(s, method, path, []byte(`{}`)); w.Code != http.StatusLocked {
			t.Errorf("first run: %s %s answered %d before the account", method, path, w.Code)
		}
	}
	// Another client (no trusted window) gets nothing.
	if w := request(s, "GET", "/api/proxy", "", "", true); w.Code != http.StatusLocked {
		t.Errorf("first run: an untrusted client read the proxy: %d", w.Code)
	}

	// The account exists and is locked: the usual lock.
	if err := a.create("张三", "ferry-password-1", ""); err != nil {
		t.Fatal(err)
	}
	a.lock()
	for _, path := range []string{"/api/proxy", "/api/proxy/local-configs"} {
		if w := desktopRequestForTest(s, "GET", path, nil); w.Code != http.StatusLocked {
			t.Errorf("a locked account's %s was read: %d", path, w.Code)
		}
	}
	for _, path := range []string{"/api/ferry/login", "/api/ferry/devices/revoke", "/api/proxy/import-local"} {
		if w := desktopRequestForTest(s, "POST", path, []byte(`{}`)); w.Code != http.StatusLocked {
			t.Errorf("a locked account reached %s: %d", path, w.Code)
		}
	}
}
