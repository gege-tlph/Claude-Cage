package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

func nativeClaimServer(items ...*agentNativeItem) *Server {
	s := &Server{}
	s.agentNativeQueue.windows = map[string]time.Time{"proof": time.Now().Add(time.Hour)}
	s.agentNativeQueue.items = items
	return s
}

// A window that disconnected while its long poll waited must not take the
// request: the reply would be lost and the request stuck in running.
func TestNativeClaimSkipsDisconnectedWindow(t *testing.T) {
	item := &agentNativeItem{ID: "a", Connection: "local", Status: "pending", Request: json.RawMessage(`{"action":"x"}`), created: time.Now()}
	s := nativeClaimServer(item)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, wait := range []string{"5", "0"} {
		r := httptest.NewRequestWithContext(ctx, "GET", "/api/agent/native?consumer=window&connection=local&wait="+wait, nil)
		r.Header.Set("X-Cage-Agent-Window", "proof")
		s.claimAgentNative(httptest.NewRecorder(), r)
		if item.Status != "pending" || item.Request == nil {
			t.Fatalf("wait=%s: disconnected window claimed the request: %+v", wait, item)
		}
	}
	// A live window still receives it.
	r := httptest.NewRequest("GET", "/api/agent/native?consumer=window&connection=local", nil)
	r.Header.Set("X-Cage-Agent-Window", "proof")
	w := httptest.NewRecorder()
	s.claimAgentNative(w, r)
	var got agentNativeItem
	if json.Unmarshal(w.Body.Bytes(), &got) != nil || got.ID != "a" || item.Status != "running" || item.claimed.IsZero() {
		t.Fatalf("live window did not claim: %s %+v", w.Body, item)
	}
}

// A claimed request whose result never arrives is failed after a bound, not
// left running forever, and never handed out a second time.
func TestNativeRunningRequestExpires(t *testing.T) {
	item := &agentNativeItem{ID: "b", Connection: "local", Status: "running", Request: json.RawMessage(`{"action":"x"}`), created: time.Now().Add(-agentNativeRunTimeout - 2*time.Minute), claimed: time.Now().Add(-agentNativeRunTimeout / 2)}
	item.expireLocked(time.Now())
	if item.Status != "running" {
		t.Fatal("a request still within its run bound expired")
	}
	item.claimed = time.Now().Add(-agentNativeRunTimeout - time.Second)
	s := nativeClaimServer(item)
	r := httptest.NewRequest("GET", "/api/agent/native?consumer=window&connection=local", nil)
	r.Header.Set("X-Cage-Agent-Window", "proof")
	w := httptest.NewRecorder()
	s.claimAgentNative(w, r)
	if w.Body.String() != "{}\n" && w.Body.String() != "{}" {
		t.Fatalf("expired running request was handed out again: %s", w.Body)
	}
	if item.Status != "failed" || item.Request != nil || item.Error == "" {
		t.Fatalf("stuck running request not failed: %+v", item)
	}
}

// While a plugin's page has a call under way, the window's long wait ends at
// once and a new one does not begin; afterwards it waits again.
func TestNativeClaimMakesWayForAPageCall(t *testing.T) {
	s := nativeClaimServer()
	claim := func(wait string) <-chan time.Duration {
		done := make(chan time.Duration, 1)
		go func() {
			start := time.Now()
			r := httptest.NewRequest("GET", "/api/agent/native?consumer=window&connection=local&wait="+wait, nil)
			r.Header.Set("X-Cage-Agent-Window", "proof")
			s.claimAgentNative(httptest.NewRecorder(), r)
			done <- time.Since(start)
		}()
		return done
	}
	waiting := claim("5")
	time.Sleep(100 * time.Millisecond)
	finish := s.agentNativeQueue.pageCall()
	if took := <-waiting; took > 2*time.Second {
		t.Fatalf("the wait held its connection for %v into the call", took)
	}
	if took := <-claim("5"); took > 2*time.Second {
		t.Fatalf("a wait begun during the call took %v", took)
	}
	finish()
	if took := <-claim("1"); took < 900*time.Millisecond {
		t.Fatalf("after the call the wait ended after %v", took)
	}
}

// Any other request of the window ends the long wait once it has run for a
// while, until it is answered. The event streams, which last as long as the
// window does, never end it.
func TestNativeClaimMakesWayForASlowRequest(t *testing.T) {
	s := testServer(t)
	s.agentNativeQueue.windows = map[string]time.Time{"proof": time.Now().Add(time.Hour)}
	life, end := context.WithCancel(context.Background())
	defer end()
	send := func(method, path, body string) <-chan time.Duration {
		done := make(chan time.Duration, 1)
		r := httptest.NewRequestWithContext(life, method, s.origin+path, strings.NewReader(body))
		r.Header.Set("Origin", s.origin)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Cage-Agent-Window", "proof")
		r.AddCookie(&http.Cookie{Name: s.cookieName(), Value: s.session})
		r.AddCookie(&http.Cookie{Name: s.cookieName() + "-desktop", Value: trustedViewProof(s.token)})
		go func() {
			start := time.Now()
			s.handler().ServeHTTP(httptest.NewRecorder(), r)
			done <- time.Since(start)
		}()
		return done
	}
	claim := func(wait string) <-chan time.Duration {
		return send("GET", "/api/agent/native?consumer=window&connection=local&wait="+wait, "")
	}
	stream := send("GET", "/api/notifications/events", "")
	if took := <-claim("3"); took < 2900*time.Millisecond {
		t.Fatalf("an event stream ended the wait after %v", took)
	}
	select {
	case took := <-stream:
		t.Fatalf("the event stream ended after %v", took)
	default:
	}
	answer := make(chan struct{})
	measure := measureProxyDelay
	t.Cleanup(func() { measureProxyDelay = measure })
	measureProxyDelay = func(context.Context, string, string) (int, string, error) {
		<-answer
		return 40, proxyDelayPrimaryURL, nil
	}
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	waiting := claim("10")
	slow := send("POST", "/api/proxy/delay", `{"node_id":"`+p.Selected+`"}`)
	if took := <-waiting; took < slowRequest-100*time.Millisecond || took > slowRequest+2*time.Second {
		t.Fatalf("the wait held its connection for %v beside a slow request", took)
	}
	if took := <-claim("5"); took > 2*time.Second {
		t.Fatalf("a wait begun beside a slow request took %v", took)
	}
	close(answer)
	<-slow
	if took := <-claim("1"); took < 900*time.Millisecond {
		t.Fatalf("after the slow request the wait ended after %v", took)
	}
}

func TestOnlyStreamsStayOpen(t *testing.T) {
	for _, c := range []struct {
		method, path, upgrade string
		want                  bool
	}{
		{"GET", "/api/host-tools/approvals/events", "", true},
		{"GET", "/api/notifications/events", "", true},
		{"GET", "/api/browser/events", "", true},
		{"GET", "/api/terminals/a/stream", "websocket", true},
		{"GET", "/api/clipboard", "WebSocket", true},
		{"POST", "/api/host-tools/approvals/channel", remoteApprovalProtocol, true},
		{"GET", "/api/audio", "", false},
		{"POST", "/api/proxy/delay", "", false},
		{"POST", "/api/diagnostics/events", "", false},
	} {
		r := httptest.NewRequest(c.method, c.path, nil)
		if c.upgrade != "" {
			r.Header.Set("Upgrade", c.upgrade)
		}
		if got := staysOpen(r); got != c.want {
			t.Errorf("%s %s: %t", c.method, c.path, got)
		}
	}
}
