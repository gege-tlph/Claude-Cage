package workbench

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// A transient guest SSH failure (exit 255) can end a full recheck whose
// checking authorization a newer transition already replaced. The cleanup must
// keep the superseded sentinel and leave the newer gate and status untouched,
// while the job shows the first real failure in its own three lines and the
// diagnostics keep it too. When the check still owns its authorization, the
// transient failure closes only that check and the automatic recheck stays
// scheduled. (Upstream 29b5c6e7, on our Failure instead of usererror.Coded.)
func TestSafetyCheckCleanupKeepsFirstFailureAndRecovers(t *testing.T) {
	transient := func() error {
		return usererror.Fail("连接环境控制通道", "原因是与环境的 SSH 连接中断（退出码 255）", "重新连接，仍失败时保存工作后重启环境", errors.New("exit status 255"), usererror.ToolRestart)
	}
	supersede := func(t *testing.T, s *Server, gate *cage.EgressGate, returned error) (cage.GateStatus, error) {
		var newer cage.GateStatus
		err := s.runNetworkRecovery(s.recovery, func() error {
			client, err := s.gateClient()
			if err != nil {
				return err
			}
			owned, err := client.BeginCheck(t.Context())
			if err != nil {
				return err
			}
			s.publishGate(owned)
			// Another fail-closed transition replaces the check before its cleanup.
			gate.Close("环境组件需要更新")
			newer = gate.Status()
			s.publishGate(newer)
			s.mu.Lock()
			s.safety.Error = "newer failure"
			s.mu.Unlock()
			return s.finishSafetyCheck(client, owned, false, returned)
		})
		return newer, err
	}

	t.Run("superseded cleanup", func(t *testing.T) {
		s, gate := failedMonitoringServer(t)
		started := time.Now()
		newer, err := supersede(t, s, gate, transient())
		if !errors.Is(err, cage.ErrObservationSuperseded) {
			t.Fatalf("cleanup lost the superseded sentinel: %v", err)
		}
		if err.Error() != transient().Error() {
			t.Fatalf("job error lost the initial SSH failure: %s", err)
		}
		if displayed := usererror.Display("检查联网条件", err, "请重新检测。").Error(); displayed != transient().Error() {
			t.Fatalf("displayed error lost the initial SSH failure: %s", displayed)
		}
		if f, ok := usererror.AsFailure(err); !ok || f.Lead != "连接环境控制通道失败" || len(f.Tools) != 1 || f.Tools[0] != usererror.ToolRestart {
			t.Fatalf("first failure lost its three lines: %+v", f)
		}
		if after := gate.Status(); after.Mode != cage.GateClosed || after.Epoch != newer.Epoch || after.Reason != newer.Reason {
			t.Fatalf("stale cleanup mutated the newer gate: newer=%+v after=%+v", newer, after)
		}
		s.mu.Lock()
		published, errText, recovery := s.safety.Gate, s.safety.Error, s.recovery
		s.mu.Unlock()
		if published == nil || published.Epoch != newer.Epoch || errText != "newer failure" {
			t.Fatalf("stale cleanup replaced newer status: gate=%+v error=%q", published, errText)
		}
		if recovery.RunID != "" {
			t.Fatalf("superseded recheck adopted another closure: %+v", recovery)
		}
		events, err := diagnostics.New(s.profile).EventsSince(started.Add(-time.Second), "safety")
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, event := range events {
			found = found || (strings.Contains(event.Message, "stage=cleanup superseded=true") && strings.Contains(event.Message, "退出码 255"))
		}
		if !found {
			t.Fatalf("first substantive failure missing from diagnostics: %+v", events)
		}
	})

	// A check canceled by the newer transition has no failure of its own: it
	// keeps returning the bare sentinel, as before.
	t.Run("superseded cancellation", func(t *testing.T) {
		s, gate := failedMonitoringServer(t)
		_, err := supersede(t, s, gate, context.Canceled)
		if err != cage.ErrObservationSuperseded {
			t.Fatalf("canceled check reported a failure of its own: %v", err)
		}
	})

	t.Run("owned cleanup keeps recovery", func(t *testing.T) {
		s, gate := failedMonitoringServer(t)
		expected := s.recovery
		err := s.runNetworkRecovery(expected, func() error {
			client, err := s.gateClient()
			if err != nil {
				return err
			}
			owned, err := client.BeginCheck(t.Context())
			if err != nil {
				return err
			}
			s.publishGate(owned)
			return s.finishSafetyCheck(client, owned, false, transient())
		})
		if _, ok := usererror.AsFailure(err); errors.Is(err, cage.ErrObservationSuperseded) || !ok {
			t.Fatalf("owned cleanup replaced the transient failure: %v", err)
		}
		after := gate.Status()
		if after.Mode != cage.GateClosed || !strings.Contains(after.Reason, "退出码 255") {
			t.Fatalf("owned check was not closed with its failure: %+v", after)
		}
		s.mu.Lock()
		recovery, errText := s.recovery, s.safety.Error
		s.mu.Unlock()
		if recovery.RunID == "" || recovery.Attempts != 1 || recovery.Epoch != after.Epoch || !strings.Contains(errText, "退出码 255") {
			t.Fatalf("transient failure dropped the scheduled recheck: recovery=%+v error=%q", recovery, errText)
		}
		// Once the environment answers again, the next recheck is admitted from
		// the exact closure this check left behind.
		s.recovery.Next = time.Now().Add(-time.Second)
		err = s.runNetworkRecovery(s.recovery, func() error {
			if gate.Status().Mode != cage.GateClosed {
				t.Fatal("recovery opened the gate before the next full check")
			}
			if err := gate.BeginCheck(); err != nil {
				return err
			}
			grantTestGate(t, gate)
			return nil
		})
		if err != nil || gate.Status().Mode != cage.GateOpen || s.recovery.RunID != "" {
			t.Fatalf("full recheck did not recover: mode=%s err=%v", gate.Status().Mode, err)
		}
	})
}
