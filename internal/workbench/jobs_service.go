package workbench

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

func (s *Server) busy() bool { return s.jobs.snapshot().Running }

// Completion can race the short background status probes even when no job is
// running. Wait briefly for those probes instead of rejecting a user's click.
// Callers still recheck readiness and network evidence under the acquired lock.
func (s *Server) lockCompletion(parent context.Context) error {
	ctx, cancel := context.WithTimeoutCause(parent, 15*time.Second, errors.New("后台检查仍在进行，尚未进入工作台，请稍后重试；持续出现时请导出诊断包"))
	defer cancel()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for ctx.Err() == nil {
		if s.busy() {
			return errJobBusy
		}
		if s.op.TryLock() {
			return nil
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
	return context.Cause(ctx)
}

// submitJob keeps network intent and account policy in the workbench. The
// manager owns admission, execution, cancellation and published job state.
func (s *Server) submitJob(kind string, run func() error) (Job, error) {
	return s.submitJobWithInitiator(jobInitiatorDesktop, kind, run)
}

func (s *Server) submitJobWithInitiator(initiator, kind string, run func() error) (Job, error) {
	return s.submitJobWithTarget(initiator, kind, "", run)
}

func (s *Server) submitJobWithTarget(initiator, kind, target string, run func() error) (Job, error) {
	return s.submitJobWithIntent(initiator, kind, target, kind == "safety" || kind == "start" || kind == "restore", run)
}

// submitJobKeepingPause is submitJobWithInitiator for a job Cage starts by
// itself: a pause of the network stays, whatever the kind.
func (s *Server) submitJobKeepingPause(initiator, kind string, run func() error) (Job, error) {
	return s.submitJobWithIntent(initiator, kind, "", false, run)
}

// submitJobWithIntent: resume ends a pause of the network once the job is
// admitted.
func (s *Server) submitJobWithIntent(initiator, kind, target string, resume bool, run func() error) (Job, error) {
	agentInstall := initiator == jobInitiatorAgent && (kind == "guest-install" || kind == "start" && s.localVMStorage() && !s.limaPrepared())
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return Job{}, errJobsClosed
	}
	if s.storageRecoveryError != "" && kind != "storage-recovery" {
		err := fmt.Errorf("环境存储待恢复，请在设置中恢复后继续。%s", s.storageRecoveryError)
		s.mu.Unlock()
		return Job{}, err
	}
	var afterSuccess func() error
	intentFailed := false
	// The Claude Desktop install holds the operation lock shared, so the short
	// operations of op_shared.go run beside it; every other job exclusively.
	operation := sync.Locker(&s.op)
	if sharedJobKind(kind) {
		operation = s.op.RLocker()
	}
	job, err := s.jobs.submitWithInitiatorTarget(operation, kind, target, initiator, s.safety.pauseVersion, func() error {
		if resume {
			if err := s.saveNetworkIntentLocked(false); err != nil {
				intentFailed = true
				return err
			}
		}
		if s.monitorCancel != nil {
			s.monitorCancel()
		}
		return nil
	}, afterSuccess, func() error {
		// Whatever a job did may have changed what is installed: the kept
		// version reading is read anew (environment_versions.go).
		defer s.versionsRevision.Add(1)
		return s.describeFailure(kind, initiator, run())
	})
	if err == nil && agentInstall {
		// A window opened after admission may follow this job. Its polls must
		// not take the Agent's lease, including while the Agent handles a retry.
		s.releaseDesktopOnboardingLocked()
	}
	s.mu.Unlock()
	if intentFailed {
		_ = s.closeProxyGate("网络恢复意图无法保存")
	}
	return job, err
}

// setMessage, operationContext and jobs.execution() reach the running job
// from any goroutine, which is right while the job holds the lock
// exclusively: nothing else runs then. The shared install's execution is not
// reached this way (execution()): a short operation beside it gets the
// lifetime context and writes into no job; the install uses its own
// execution (installClaudeDesktop).
func (s *Server) setMessage(message string) { s.jobs.execution().message(message) }

func (s *Server) operationContext() context.Context {
	execution := s.jobs.execution()
	if execution.id != "" {
		return execution.ctx
	}
	return s.lifetimeContext()
}
