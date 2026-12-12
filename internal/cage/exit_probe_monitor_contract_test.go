package cage

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

func dialFailureRecord(stage, cause, hop string) string {
	record := managedproxy.DialFailureMarker + stage + "/" + cause
	if hop != "" {
		record += " hop=" + hop
	}
	if stage == managedproxy.DialStageResolve {
		record += " server=domain"
	}
	return record
}

// The live monitor keeps its lease only when ExitProbeTransient accepts the
// probe's error, and closes the gate at once otherwise. Feed it the errors the
// probe really returns, through the same classification the monitor meets:
// diagnostics store attached, core dial log read, reachability followed up.
// A new return branch in probeExitIPServices that drops or wrongly gains the
// timeout marker breaks this test instead of the monitor (upstream aa4165a3,
// checked here by cause, as our failures carry no codes).
func TestExitProbeErrorsMeetTheMonitorRetryContract(t *testing.T) {
	stalledReachability := func(t *testing.T) string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		t.Cleanup(func() { close(done); ln.Close() })
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				go func() { <-done; conn.Close() }()
			}
		}()
		return "http://" + ln.Addr().String()
	}
	logging := func(records ...string) func(*testing.T, *diagnostics.Store) ([]exitProbeService, string) {
		return func(t *testing.T, store *diagnostics.Store) ([]exitProbeService, string) {
			services := stallingTLSServices(t, func() {
				for _, record := range records {
					_ = store.Record("warn", "proxy", record)
				}
			})
			return services, stalledReachability(t)
		}
	}
	single := managedproxy.RouteHopSingle
	for _, tc := range []struct {
		name     string
		services func(*testing.T, *diagnostics.Store) ([]exitProbeService, string)
		cause    error
		retry    bool
	}{
		{name: "every request timed out", services: logging(), cause: ErrExitProbeTimeout, retry: true},
		{name: "core logged handshake timeouts", services: logging(dialFailureRecord(managedproxy.DialStageHandshake, "timeout", single)), cause: ErrProxyHandshakeFailed, retry: true},
		{name: "core logged connect timeouts", services: logging(dialFailureRecord(managedproxy.DialStageConnect, "timeout", single)), cause: ErrProxyConnectFailed, retry: true},
		{name: "node rejected authentication", services: logging(dialFailureRecord(managedproxy.DialStageHandshake, "rejected", single)), cause: ErrProxyHandshakeFailed},
		{name: "REALITY authentication failed", services: logging(dialFailureRecord(managedproxy.DialStageHandshake, "reality", single)), cause: ErrRealityAuthFailed},
		{name: "a rejection among timeouts", services: logging(
			dialFailureRecord(managedproxy.DialStageHandshake, "timeout", single),
			dialFailureRecord(managedproxy.DialStageHandshake, "rejected", single),
			dialFailureRecord(managedproxy.DialStageHandshake, "timeout", single),
		), cause: ErrProxyHandshakeFailed},
		{name: "target certificate refused", services: func(t *testing.T, _ *diagnostics.Store) ([]exitProbeService, string) {
			untrusted := httptest.NewTLSServer(http.NotFoundHandler())
			t.Cleanup(untrusted.Close)
			reachable := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
			t.Cleanup(reachable.Close)
			return []exitProbeService{{id: "a", name: "主检测服务", endpoint: untrusted.URL}}, reachable.URL
		}},
		{name: "node closed the stream", services: func(t *testing.T, _ *diagnostics.Store) ([]exitProbeService, string) {
			unreachable := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hj, _ := w.(http.Hijacker)
				conn, _, _ := hj.Hijack()
				conn.Close()
			}))
			t.Cleanup(unreachable.Close)
			return []exitProbeService{{id: "a", name: "主检测服务", endpoint: "https://" + closingTLSListener(t, func() {})}}, unreachable.URL
		}, cause: ErrProxyConnectFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := useDiagnosticStore(t)
			services, reachability := tc.services(t, store)
			ctx := context.WithValue(context.Background(), selectedRouteProbe{}, true)
			ip, err := probeExitIPServices(ctx, &http.Client{Timeout: 150 * time.Millisecond}, services, time.Minute, reachability)
			if ip != "" || err == nil || (tc.cause != nil && !errors.Is(err, tc.cause)) {
				t.Fatalf("ip=%q err=%v, want cause %v", ip, err, tc.cause)
			}
			if got := ExitProbeTransient(err); got != tc.retry {
				t.Fatalf("monitor retry within the lease = %t, want %t: %v", got, tc.retry, err)
			}
		})
	}
}
