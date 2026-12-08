package workbench

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

// Upstream open PR #1641 (not merged upstream), adapted (#1605).

func writeMemoryPressure(t *testing.T, s *Server, guestPressure, hostPressure bool) {
	t.Helper()
	now := time.Now()
	available := uint64(6 << 30)
	if guestPressure {
		available = 200 << 20
	}
	status := cage.ResourceStatus{
		Version: 1, UpdatedAt: now, ObservedAt: now,
		Pressure: guestPressure, HostPressure: hostPressure,
		Guest: &cage.ResourceSample{Total: 8 << 30, Available: available, SwapTotal: 1900 << 20, SwapFree: 20 << 20, Stall: 2, IOStall300: 50},
	}
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-resources.json"), status); err != nil {
		t.Fatal(err)
	}
}

// A full recheck that failed while memory was short runs again as soon as a
// fresh sample shows the pressure gone, instead of after the backoff, and
// only once per recovery.
func TestNetworkRecoveryRunsEarlyOnceMemoryPressureClears(t *testing.T) {
	s, gate := failedMonitoringServer(t)
	writeMemoryPressure(t, s, true, false)
	if err := s.runNetworkRecovery(s.recovery, func() error { return errors.New("browser settings could not be read") }); err == nil ||
		!s.recovery.pressureBackoff || !s.recovery.Next.After(time.Now().Add(20*time.Second)) {
		t.Fatalf("a check that failed under pressure kept no backoff: %v %+v", err, s.recovery)
	}
	s.op.Lock()
	s.recoverNetwork()
	if s.jobs.snapshot().Running {
		s.op.Unlock()
		t.Fatal("ran early while the environment was short of memory")
	}
	writeMemoryPressure(t, s, false, true)
	s.recoverNetwork()
	if s.jobs.snapshot().Running {
		s.op.Unlock()
		t.Fatal("ran early while the host was short of memory")
	}
	// A sample that is not fresh says nothing about the pressure now.
	stale := cage.ResourceStatus{Version: 1, UpdatedAt: time.Now().Add(-time.Minute), ObservedAt: time.Now().Add(-time.Minute), Guest: &cage.ResourceSample{Total: 8 << 30, Available: 6 << 30}}
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-resources.json"), stale); err != nil {
		t.Fatal(err)
	}
	s.recoverNetwork()
	if s.jobs.snapshot().Running {
		s.op.Unlock()
		t.Fatal("ran early on a stale sample")
	}
	writeMemoryPressure(t, s, false, false)
	s.recoverNetwork()
	job := s.jobs.snapshot()
	advanced := s.recovery
	if job.Running {
		s.jobs.cancelRunning()
	}
	s.op.Unlock()
	s.jobs.close()
	if !job.Running || job.Kind != "network-recovery" || gate.Status().Mode != cage.GateClosed || !advanced.pressureAdvanced {
		t.Fatalf("cleared pressure did not bring the recheck forward: %+v %+v", job, advanced)
	}
}

func TestNetworkRecoveryRunsEarlyOnlyOnce(t *testing.T) {
	s, _ := failedMonitoringServer(t)
	writeMemoryPressure(t, s, true, false)
	s.recovery.pressureAdvanced = true // already brought forward once
	if err := s.runNetworkRecovery(s.recovery, func() error { return errors.New("check failed") }); err == nil || !s.recovery.pressureBackoff {
		t.Fatalf("the check did not fail under pressure: %v %+v", err, s.recovery)
	}
	next := s.recovery.Next
	writeMemoryPressure(t, s, false, false)
	s.op.Lock()
	s.recoverNetwork()
	running := s.jobs.snapshot().Running
	s.op.Unlock()
	s.jobs.close()
	if running || !s.recovery.Next.Equal(next) {
		t.Fatalf("a second early recheck ran: running=%t next=%s want %s", running, s.recovery.Next, next)
	}
}

func TestNetworkRecoveryKeepsBackoffWhenMemoryWasFine(t *testing.T) {
	s, _ := failedMonitoringServer(t)
	writeMemoryPressure(t, s, false, false)
	if err := s.runNetworkRecovery(s.recovery, func() error { return errors.New("check failed") }); err == nil ||
		s.recovery.pressureBackoff || !s.recovery.Next.After(time.Now().Add(20*time.Second)) {
		t.Fatalf("a failure without pressure changed the backoff: %v %+v", err, s.recovery)
	}
	next := s.recovery.Next
	s.op.Lock()
	s.recoverNetwork()
	running := s.jobs.snapshot().Running
	s.op.Unlock()
	s.jobs.close()
	if running || !s.recovery.Next.Equal(next) {
		t.Fatalf("the backoff was skipped: running=%t next=%s", running, s.recovery.Next)
	}
}

// A browser sample that closes the network leaves its fixed cause and the
// memory of that moment in the log, never the controller's text.
func TestFailedBrowserSampleLogsCauseAndMemory(t *testing.T) {
	s, gate := tabOpenMonitorServer(t)
	writeMemoryPressure(t, s, true, false)
	attachBrowserFixture(t, s, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":"secret-token","stage":"read_settings","code":"cdp_timeout"}`))
	})
	s.monitorSafetyWithProbe(func(context.Context, cage.Config) (string, error) { return "8.8.8.8", nil })
	if gate.Status().Mode != cage.GateClosed {
		t.Fatal("a failed sample outside a tab open kept the network open")
	}
	data, err := os.ReadFile(filepath.Join(s.profile, "logs", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"stage=browser_settings result=observation_failed cause=cdp_timeout", "guest_pressure=true", "guest_available_mib=200", "io_stall_avg300=50.00"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("log lacks %q", want)
		}
	}
	if strings.Contains(string(data), "secret-token") {
		t.Fatal("the controller's text reached the log")
	}
}
