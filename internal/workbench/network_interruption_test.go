package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

func TestNetworkInterruptionSurvivesRechecksOnlyOnTheSameRoute(t *testing.T) {
	s, gate := failedMonitoringServer(t)
	type interruption struct {
		Reason        string
		ClosedAt      time.Time `json:"closed_at"`
		LastError     string    `json:"last_error"`
		LastCheckedAt time.Time `json:"last_checked_at"`
		Next          time.Time
	}
	status := func() *interruption {
		t.Helper()
		w := httptest.NewRecorder()
		s.status(w, httptest.NewRequest("GET", "/api/status", nil))
		var v struct {
			Outage *interruption `json:"network_interruption"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v.Outage
	}
	first := status()
	if first == nil || first.Reason != "guest observation timed out" || first.ClosedAt.IsZero() {
		t.Fatalf("missing actual first closure: %+v", first)
	}
	// attach can fail before BeginCheck. The gate then has no new reason.
	err := s.runNetworkRecovery(s.recovery, func() error { return errors.New("DNS 没有响应 at 203.0.113.8") })
	latest := status()
	if err == nil || latest == nil || !latest.ClosedAt.Equal(first.ClosedAt) || latest.Reason != first.Reason ||
		!strings.Contains(latest.LastError, "DNS 没有响应") || strings.Contains(latest.LastError, "203.0.113.8") || latest.LastCheckedAt.IsZero() || !latest.Next.Equal(s.recovery.Next) {
		t.Fatalf("recheck lost origin or leaked the endpoint: %+v", latest)
	}
	if err := gate.BeginCheck(); err != nil {
		t.Fatal(err)
	}
	s.publishGate(gate.Status())
	grantTestGate(t, gate)
	s.publishGate(gate.Status())
	if status() != nil {
		t.Fatal("reopened gate retained active interruption")
	}
	records, err := diagnostics.New(s.profile).EventsSince(first.ClosedAt.Add(-time.Second), "network-interruption")
	if err != nil || len(records) < 3 {
		t.Fatalf("missing closure, recheck or recovery evidence: %d (%v)", len(records), err)
	}
	gate.Close("another failure")
	s.publishGate(gate.Status())
	if status() == nil {
		t.Fatal("second interruption missing")
	}
	if err := s.pauseNetworkNow("manual pause"); err != nil {
		t.Fatal(err)
	}
	if status() != nil {
		t.Fatal("manual pause retained an outage")
	}
	if err := s.resumeNetworkIntentAt(s.safety.pauseVersion); err != nil {
		t.Fatal(err)
	}
	if status() != nil {
		t.Fatal("resume revived a superseded outage")
	}
	if err := gate.BeginCheck(); err != nil {
		t.Fatal(err)
	}
	grantTestGate(t, gate)
	s.publishGate(gate.Status())
	gate.Close("third failure")
	s.publishGate(gate.Status())
	if status() == nil {
		t.Fatal("expected current route interruption")
	}
	replacement := gate.Status()
	replacement.Mode, replacement.Configuration = cage.GateChecking, "replacement-route"
	replacement.Epoch++
	s.publishGate(replacement)
	if status() != nil {
		t.Fatal("new route carried old evidence")
	}

}

// shownInterruption is the outage a status poll tells of now.
func shownInterruption(t *testing.T, s *Server) *networkInterruption {
	t.Helper()
	w := httptest.NewRecorder()
	s.status(w, httptest.NewRequest("GET", "/api/status", nil))
	var v struct {
		Outage *networkInterruption `json:"network_interruption"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return v.Outage
}

// stubReapply has a node applied without a core, and the check after it end as
// check says.
func stubReapply(t *testing.T, check func(*Server) error) {
	t.Helper()
	validate, start, checked := validateProxyCore, startProxyCore, safetyCheckAfterApply
	t.Cleanup(func() { validateProxyCore, startProxyCore, safetyCheckAfterApply = validate, start, checked })
	validateProxyCore = func(context.Context, string, managedproxy.Store) error { return nil }
	startProxyCore = func(context.Context, string, managedproxy.Store) error { return nil }
	safetyCheckAfterApply = check
}

// Applying the node in use again gives the gate another revision. The outage
// it is to end goes on through it, with its first reason, the attempt's
// result and the next attempt's time.
func TestInterruptionGoesOnThroughAnAutomaticRebind(t *testing.T) {
	s, gate := interfaceMonitorServer(t)
	grantTestGate(t, gate)
	s.publishGate(gate.Status())
	physical := physicalProxyInterface
	t.Cleanup(func() { physicalProxyInterface = physical })
	uplink, missing := "en7", error(nil)
	physicalProxyInterface = func(context.Context) (string, error) { return uplink, missing }
	var during *networkInterruption
	passes := false
	stubReapply(t, func(s *Server) error {
		during = shownInterruption(t, s)
		if !passes {
			return errors.New("出口检测超时")
		}
		if err := gate.BeginCheck(); err != nil {
			return err
		}
		grantTestGate(t, gate)
		s.publishGate(gate.Status())
		return nil
	})
	tick := func() {
		s.op.Lock()
		s.applyProxyInterfaceObservation(s.observeProxyInterface(t.Context()))
		s.op.Unlock()
	}
	const reason = "物理网卡已变化，正在重新绑定代理并检查出口"
	before := gate.Status().Configuration
	for attempt := range 2 {
		during = nil
		tick()
		if job := awaitJobIdle(t, &s.jobs); job.Kind != "proxy-network" || job.Error == "" {
			t.Fatalf("attempt %d: %+v", attempt, job)
		}
		s.op.Lock()
		s.op.Unlock()
		if gate.Status().Configuration == before {
			t.Fatal("the fixture did not apply the node again")
		}
		if during == nil || during.Reason != reason || during.ClosedAt == nil {
			t.Fatalf("attempt %d: the outage was over during the check: %+v", attempt, during)
		}
		after := shownInterruption(t, s)
		if after == nil || after.Reason != reason || !after.ClosedAt.Equal(*during.ClosedAt) || !strings.Contains(after.LastError, "出口检测超时") || after.LastCheckedAt == nil {
			t.Fatalf("attempt %d: %+v", attempt, after)
		}
		if after.Next == nil || !after.Next.Equal(s.proxyNetworkRetry) {
			t.Fatalf("attempt %d: next %v, the rebind is made again at %v", attempt, after.Next, s.proxyNetworkRetry)
		}
		s.mu.Lock()
		s.proxyNetworkRetry = time.Now().Add(-time.Second)
		s.mu.Unlock()
	}
	// No attempt is on its way while there is no uplink at all.
	missing = errors.New("physical network unavailable")
	s.mu.Lock()
	s.proxyNetworkRetry = time.Now().Add(time.Minute)
	s.mu.Unlock()
	tick()
	if shown := shownInterruption(t, s); shown == nil || shown.Reason != reason || shown.Next != nil {
		t.Fatalf("without an uplink: %+v", shown)
	}
	missing, passes = nil, true
	s.mu.Lock()
	s.proxyNetworkRetry = time.Time{}
	s.mu.Unlock()
	tick()
	if job := awaitJobIdle(t, &s.jobs); job.Error != "" {
		t.Fatal(job.Error)
	}
	if shown := shownInterruption(t, s); shown != nil {
		t.Fatalf("the open network has an outage: %+v", shown)
	}
}

// The same for a core that stopped answering. A node the user applies is
// another route: what closed the network before says nothing about it.
func TestInterruptionGoesOnThroughACoreRestartOnly(t *testing.T) {
	for _, kind := range []string{"proxy-network", "proxy", "proxy-update"} {
		t.Run(kind, func(t *testing.T) {
			s, gate := appliedProxyHealthServer(t)
			s.ready = true
			var during *networkInterruption
			stubReapply(t, func(s *Server) error {
				during = shownInterruption(t, s)
				return errors.New("出口检测超时")
			})
			dead := func(context.Context, string, managedproxy.Store) string { return "readiness.configs" }
			s.checkProxyHealthWith(dead)
			if gate.Status().Mode != cage.GateClosed || shownInterruption(t, s) == nil {
				t.Fatal("the fixture has no outage")
			}
			if kind == "proxy-network" {
				s.mu.Lock()
				s.coreRestart.next = time.Now().Add(-time.Second)
				s.mu.Unlock()
				s.checkProxyHealthWith(dead)
			} else if _, err := s.submitJob(kind, s.restartProxyCore); err != nil {
				t.Fatal(err)
			}
			if job := awaitJobIdle(t, &s.jobs); job.Kind != kind || job.Error == "" {
				t.Fatalf("%+v", job)
			}
			if kind != "proxy-network" {
				if during != nil {
					t.Fatalf("a new route carried old evidence: %+v", during)
				}
				return
			}
			after := shownInterruption(t, s)
			if during == nil || during.Reason != proxyNotReadyReason || after == nil || after.Reason != during.Reason || after.Next == nil {
				t.Fatalf("during the restart: %+v, after it: %+v", during, after)
			}
		})
	}
}
