package remotehost

import (
	"context"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLocalSessionMarksRefusedControllerLostButAllowsRequestCancellation(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	origin := "http://localhost:" + strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	u, _ := url.Parse(origin)
	jar, _ := cookiejar.New(nil)
	jar.SetCookies(u, []*http.Cookie{{Name: "private", Value: "test", Path: "/"}})
	s, err := LocalSession(context.Background(), origin, PublicManifest{}, jar)
	if err != nil {
		l.Close()
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", origin+"/api/account", nil)
	if _, err = s.Client.Do(req); err == nil || s.Context.Err() != nil {
		l.Close()
		t.Fatal("cancelled request invalidated view", err)
	}
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Client.Get(origin + "/api/account"); err == nil {
		t.Fatal("closed controller accepted request")
	}
	select {
	case <-s.Context.Done():
	case <-time.After(time.Second):
		t.Fatal("closed controller retained a ready view")
	}
}

// longAnswerSession is a local session on a server that takes 100 ms to
// answer, with an ordinary wait of 20 ms in place of the 30 s.
func longAnswerSession(t *testing.T) (*Session, string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(100 * time.Millisecond):
			w.WriteHeader(http.StatusNoContent)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(server.Close)
	origin := "http://localhost:" + strconv.Itoa(server.Listener.Addr().(*net.TCPAddr).Port)
	u, _ := url.Parse(origin)
	jar, _ := cookiejar.New(nil)
	jar.SetCookies(u, []*http.Cookie{{Name: "private", Value: "test", Path: "/"}})
	s, err := LocalSession(context.Background(), origin, PublicManifest{}, jar)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	s.Transport.(localViewTransport).base.base.ResponseHeaderTimeout = 20 * time.Millisecond
	return s, origin
}

// The requests whose answer comes only after the work they ask for are
// waited for; every other one keeps the usual limit.
func TestSessionWaitsForLongAnswersOnly(t *testing.T) {
	s, origin := longAnswerSession(t)
	for _, path := range []string{
		"/api/host-tools/call", "/api/desktop-apps/chrome-app/chrome/check", "/api/claude-desktop/check",
		"/api/environment/cache/inventory", "/api/environment/cache/clean", "/api/environment/cache/restore",
		"/api/environment/device-reset/restore", "/api/environment/disk-space", "/api/ferry/devices/revoke",
		"/api/settings/dns-check",
	} {
		res, err := s.Client.Post(origin+path, "application/json", strings.NewReader("{}"))
		if err != nil {
			t.Errorf("%s was given up before its answer: %v", path, err)
			continue
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNoContent {
			t.Errorf("%s: %s", path, res.Status)
		}
	}
	for _, request := range [][2]string{
		{http.MethodPost, "/api/status"},
		{http.MethodPost, "/api/host-tools"},
		{http.MethodPost, "/api/host-tools/call/other"},
		{http.MethodPost, "/api/desktop-apps/chrome-app/chrome/install"},
		{http.MethodPost, "/api/desktop-apps/chrome-app/check"},
		{http.MethodPost, "/api/environment/device-reset/execute"},
		{http.MethodGet, "/api/host-tools/call"},
		{http.MethodGet, "/api/desktop-apps/chrome-app/chrome/check"},
	} {
		req, _ := http.NewRequest(request[0], origin+request[1], nil)
		if res, err := s.Client.Do(req); err == nil {
			res.Body.Close()
			t.Errorf("%s %s lost the usual limit", request[0], request[1])
		}
	}
	if s.Context.Err() != nil {
		t.Fatal("a request without an answer closed the session")
	}
}

// Closing the session, or giving the request up, ends a long wait at once.
func TestLongAnswerEndsWithTheSession(t *testing.T) {
	for _, end := range []string{"session", "request"} {
		t.Run(end, func(t *testing.T) {
			reached := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				close(reached)
				<-r.Context().Done()
			}))
			defer server.Close()
			origin := "http://localhost:" + strconv.Itoa(server.Listener.Addr().(*net.TCPAddr).Port)
			u, _ := url.Parse(origin)
			jar, _ := cookiejar.New(nil)
			jar.SetCookies(u, []*http.Cookie{{Name: "private", Value: "test", Path: "/"}})
			s, err := LocalSession(context.Background(), origin, PublicManifest{}, jar)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				<-reached
				if end == "session" {
					s.Close()
				} else {
					cancel()
				}
			}()
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/api/host-tools/call", nil)
			done := make(chan error, 1)
			go func() {
				res, err := s.Client.Do(req)
				if err == nil {
					res.Body.Close()
				}
				done <- err
			}()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("answered")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("still waiting")
			}
		})
	}
}
