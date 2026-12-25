package workbench

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A batch restore stops the browser, Desktop and editor services in the
// environment; the controller starts them again as 「恢复浏览器」 does, or the
// environment stays 「浏览器待恢复」 with the network closed (cage-4d,
// 2026-11-30).
func TestBatchRestoreStartsTheEnvironmentServicesAgain(t *testing.T) {
	s := testServer(t)
	s.ready = true
	var restored, started atomic.Bool
	s.deviceReset = deviceResetHooks{
		runGuestReset: func(_ context.Context, req map[string]any) ([]byte, error) {
			if req["action"] != "restore" {
				t.Errorf("guest action = %v", req["action"])
			}
			if !s.op.TryLock() {
				// The restore itself holds the environment.
				restored.Store(true)
			} else {
				s.op.Unlock()
			}
			return []byte(`{"status":"ok","batch_id":"` + strings.Repeat("a", 32) + `","replaced_batch_id":"","outcomes":[]}`), nil
		},
		startEnv: func(bool) error { started.Store(true); return nil },
	}
	w := desktopRequestForTest(s, http.MethodPost, "/api/environment/device-reset/restore",
		[]byte(`{"kind":"batch","id":"`+strings.Repeat("a", 32)+`"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("restore batch = %d: %s", w.Code, w.Body.String())
	}
	if !restored.Load() {
		t.Fatal("the restore ran without holding the environment")
	}
	deadline := time.Now().Add(5 * time.Second)
	for !started.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !started.Load() {
		t.Fatalf("the environment services were not started after the restore (job %+v)", s.jobs.snapshot())
	}
	if job := waitDeviceResetJob(t, s); job.Kind != "start" {
		t.Fatalf("job after the restore = %+v, want a start", job)
	}
}

// The start after a batch restore leaves a pause of the network as it was.
func TestBatchRestoreKeepsTheNetworkPause(t *testing.T) {
	for _, paused := range []bool{true, false} {
		s := testServer(t)
		var during atomic.Bool
		s.deviceReset = deviceResetHooks{startEnv: func(bool) error {
			s.mu.Lock()
			during.Store(s.networkPaused)
			s.mu.Unlock()
			return nil
		}}
		s.mu.Lock()
		err := s.saveNetworkIntentLocked(paused)
		s.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		s.restartAfterRestore()
		if job := waitDeviceResetJob(t, s); job.Kind != "start" || job.Error != "" {
			t.Fatalf("job = %+v", job)
		}
		s.mu.Lock()
		after := s.networkPaused
		s.mu.Unlock()
		if during.Load() != paused || after != paused {
			t.Fatalf("paused %v before the restore, %v during the start, %v after it", paused, during.Load(), after)
		}
	}
}
