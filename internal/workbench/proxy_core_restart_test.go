package workbench

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

func TestUnresponsiveProxyCoreIsReappliedAfterItKeepsFailing(t *testing.T) {
	s, gate := appliedProxyHealthServer(t)
	s.mu.Lock()
	s.ready = true
	s.mu.Unlock()
	var restarts int
	old := restartProxyCoreJob
	restartProxyCoreJob = func(*Server) error { restarts++; return nil }
	t.Cleanup(func() { restartProxyCoreJob = old })
	dead := func(context.Context, string, managedproxy.Store) string { return "readiness.configs" }
	healthy := func(context.Context, string, managedproxy.Store) string { return "" }
	check := func(stage func(context.Context, string, managedproxy.Store) string) {
		t.Helper()
		s.checkProxyHealthWith(stage)
		if job := awaitJobIdle(t, &s.jobs); job.Error != "" {
			t.Fatal(job)
		}
	}
	due := func() {
		s.mu.Lock()
		s.coreRestart.next = time.Now().Add(-time.Second)
		s.mu.Unlock()
	}

	// The first failure closes networking and starts the wait.
	check(dead)
	if gate.Status().Mode != cage.GateClosed || restarts != 0 {
		t.Fatalf("first failure: gate=%+v restarts=%d", gate.Status(), restarts)
	}
	if !s.coreRestart.next.After(time.Now().Add(10 * time.Second)) {
		t.Fatalf("no wait before the first restart: %+v", s.coreRestart)
	}
	// A check that passes in between ends it.
	check(healthy)
	if s.coreRestart.armed {
		t.Fatal("answering core kept the restart pending")
	}

	// Still failing once the wait is over: re-applied once, next wait longer.
	check(dead)
	due()
	check(dead)
	if restarts != 1 || s.coreRestart.delay != 2*proxyCoreRestartDelay {
		t.Fatalf("restarts=%d state=%+v", restarts, s.coreRestart)
	}
	check(dead)
	if restarts != 1 {
		t.Fatalf("restarted again without waiting: %d", restarts)
	}

	// A core that fails again soon after a restart keeps the longer wait.
	check(healthy)
	check(dead)
	if s.coreRestart.delay != 4*proxyCoreRestartDelay {
		t.Fatalf("crash loop did not back off: %+v", s.coreRestart)
	}

	// Paused networking or a proxy the user stopped stays down.
	due()
	s.mu.Lock()
	s.networkPaused = true
	s.mu.Unlock()
	check(dead)
	s.mu.Lock()
	s.networkPaused = false
	s.coreRestart.stopped = true
	s.mu.Unlock()
	check(dead)
	if restarts != 1 {
		t.Fatalf("restarted while paused or stopped: %d", restarts)
	}

	// Failures other than an unresponsive core are left to the user.
	s.mu.Lock()
	s.coreRestart = proxyCoreRestart{}
	s.mu.Unlock()
	check(func(context.Context, string, managedproxy.Store) string { return "route" })
	if s.coreRestart.armed {
		t.Fatal("a route error armed a core restart")
	}
}

// The health check that finds the core gone closes the network itself, so the
// check after the core's restart is all that can bring it back. It is made
// again after a failure that can pass, and not after a refusal, a pause or the
// user's stop.
func TestFailedCheckAfterACoreRestartIsRepeated(t *testing.T) {
	for name, tc := range map[string]struct {
		state   cage.CheckState
		err     error         // without a report, when set
		before  func(*Server) // before the restart
		during  func(*Server) // while the network is checked
		recheck bool
		starts  int
	}{
		"times out": {state: cage.CheckUnknown, recheck: true, starts: 1},
		"refused":   {state: cage.CheckFailed, starts: 1},
		// The node's rules are bound first, before there is a report.
		"refused at the first binding":  {err: exitVerdict(cage.CheckFailed, "当前出口位于中国大陆"), starts: 1},
		"unknown at the first binding":  {err: exitVerdict(cage.CheckUnknown, "无法确认出口国家或地区"), recheck: true, starts: 1},
		"failed without a check's word": {err: errors.New("出口检测超时"), recheck: true, starts: 1},
		"paused meanwhile": {state: cage.CheckUnknown, starts: 1, during: func(s *Server) {
			s.mu.Lock()
			s.networkPaused = true
			s.mu.Unlock()
		}},
		"stopped by the user": {state: cage.CheckUnknown, before: func(s *Server) { s.coreRestart.stopped = true }},
	} {
		t.Run(name, func(t *testing.T) {
			s, gate := appliedProxyHealthServer(t)
			s.ready = true
			validate, start, check := validateProxyCore, startProxyCore, safetyCheckAfterApply
			t.Cleanup(func() { validateProxyCore, startProxyCore, safetyCheckAfterApply = validate, start, check })
			validateProxyCore = func(context.Context, string, managedproxy.Store) error { return nil }
			starts := 0
			startProxyCore = func(context.Context, string, managedproxy.Store) error { starts++; return nil }
			safetyCheckAfterApply = func(s *Server) error {
				if tc.during != nil {
					tc.during(s)
				}
				if tc.err != nil {
					return tc.err
				}
				s.publishReport(cage.SafetyReport{Checks: []cage.SafetyCheck{{ID: "proxy_transport", Critical: true, State: tc.state}}})
				return errors.New("出口检测超时")
			}
			dead := func(context.Context, string, managedproxy.Store) string { return "readiness.configs" }
			s.checkProxyHealthWith(dead)
			if gate.Status().Mode != cage.GateClosed {
				t.Fatal("the network stayed open without a core")
			}
			s.mu.Lock()
			s.coreRestart.next = time.Now().Add(-time.Second)
			if tc.before != nil {
				tc.before(s)
			}
			s.mu.Unlock()
			s.checkProxyHealthWith(dead)
			job := awaitJobIdle(t, &s.jobs)
			if starts != tc.starts || (job.Error == "") != (starts == 0) {
				t.Fatalf("%d core starts, job error %q", starts, job.Error)
			}
			if starts > 0 {
				s.checkProxyHealthWith(func(context.Context, string, managedproxy.Store) string { return "" })
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if tc.recheck != (s.recovery.RunID != "") {
				t.Fatalf("recheck %+v, gate %q", s.recovery, gate.Status().Reason)
			}
			if tc.recheck && s.recovery.Epoch != gate.Status().Epoch {
				t.Fatal("the recheck is for another closure")
			}
		})
	}
}
