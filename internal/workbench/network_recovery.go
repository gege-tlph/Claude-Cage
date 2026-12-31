package workbench

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// staticExitStage is set for a network closed because the exit left its bound
// static IP. The exit is then only sampled, with the network closed, and a full
// check runs once the bound address is back.
type staticExitStage uint8

const (
	_ staticExitStage = iota // Other closures go directly to the full check.
	waitForBoundIP
	boundIPObserved
)

// staticExitReturn is the last time a returned static IP reopened the network.
// An exit that leaves its address again within staticExitUnstable continues the
// retry delays where they were: a line that jumps between two addresses would
// otherwise reopen the network every half minute, and each time use the wrong
// address until the next sample.
type staticExitReturn struct {
	configuration string
	at            time.Time
	attempts      int
}

const staticExitUnstable = 10 * time.Minute

type networkRecovery struct {
	staticExit           staticExitStage
	RunID, Configuration string
	PauseVersion         uint64
	Epoch                uint64
	Next                 time.Time
	Attempts             int
	coreUnavailable      bool
	coreRecoveryAdvanced bool
	pressureLogged       bool
	// pressureSince is when the wait for memory began, the host's or the
	// environment's: when pressure first postponed the first attempt, or when
	// the attempt before this one failed. The wait then runs alongside the
	// retry delay instead of after it.
	pressureSince time.Time
	// pressureBackoff: the last full recheck failed while memory was under
	// pressure. Once a fresh sample shows the pressure gone, the next attempt
	// runs before Next, once per recovery (pressureAdvanced).
	pressureBackoff  bool
	pressureAdvanced bool
	// wipeFailures counts the attempts in a row that could not clear the
	// sign-ins a reset left in the environment (guestWipeRechecks).
	wipeFailures int
}

// guestWipeRechecks is how many automatic rechecks in a row may fail to clear
// the sign-ins a reset left in the environment. Each one ends the browser,
// Claude Desktop and Claude there, so after these the network stays closed
// until the user checks again or restarts the environment.
const guestWipeRechecks = 3

// hostPressureMaxWait bounds how long host memory pressure alone postpones an
// automatic recheck. A Windows host running a large guest can stay below 10%
// free memory for hours while a full check still passes (#955), so the first
// recheck does not wait for it at all.
const hostPressureMaxWait = 2 * time.Minute

// guestPressureMaxWait bounds the wait for the environment's own memory. The
// check runs there, so it gets longer to recover. One whose memory keeps
// growing can stay short of it until it restarts. Without a bound, recovery
// then never checked by itself (2026-12-01: closed at 15:00:57, reopened at
// 15:25:25 only because another job ran the full check).
const guestPressureMaxWait = 5 * time.Minute

// Called with s.mu held. Reuse the ordinary network status text on every
// platform; no independent timer or cached permission is introduced.
func (s *Server) networkRecoveryMessageLocked(now time.Time) string {
	message, _ := s.networkRecoveryStatusLocked(now)
	return message
}

func (s *Server) networkRecoveryStatusLocked(now time.Time) (string, *time.Time) {
	r := s.recovery
	if r.RunID == "" || s.networkHeldLocked() || s.closing || s.safety.pauseVersion != r.PauseVersion || s.safety.Gate == nil || s.safety.Gate.RunID != r.RunID || s.safety.Gate.Configuration != r.Configuration || s.safety.Gate.Mode == cage.GateOpen {
		return "", nil
	}
	if s.safety.Gate.Mode == cage.GateClosed && s.safety.Gate.Epoch != r.Epoch {
		return "", nil // A newer closure must not promise this recovery will run.
	}
	job := s.jobs.snapshot()
	if s.safety.Gate.Mode != cage.GateClosed && (!job.Running || job.Kind != "network-recovery") {
		return "", nil // A manual check owns the next transition.
	}
	if job.Running {
		if job.Kind == "network-recovery" {
			return "正在执行自动完整重检，通过后恢复联网", nil
		}
		return "自动重检正在等待当前操作完成", nil
	}
	if !s.ready {
		return "自动重检正在等待环境就绪", nil
	}
	if r.coreUnavailable {
		return "自动重检正在等待内置代理就绪", nil
	}
	if r.staticExit == waitForBoundIP {
		return "等待绑定的静态 IP 恢复", &r.Next
	}
	if now.Before(r.Next) {
		seconds := (r.Next.Sub(now) + time.Second - 1) / time.Second
		return fmt.Sprintf("自动重检将在 %d 秒后尝试", seconds), &r.Next
	}
	if r.pressureLogged {
		return "自动重检正在等待内存压力缓解", nil
	}
	return "自动重检正在等待后台调度", nil
}

func recoveryDelay(attempts int) time.Duration {
	return time.Duration(min(300, 15<<min(attempts, 5))) * time.Second
}

func (s *Server) scheduleNetworkRecovery(state cage.GateStatus) {
	s.scheduleRecovery(state, state.Reason == exitpolicy.StaticIPMismatch)
}

func (s *Server) scheduleRecovery(state cage.GateStatus, staticMismatch bool) {
	if state.Report == nil {
		return
	}
	s.scheduleRecheck(state)
	if !staticMismatch {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.recovery.RunID == state.RunID && s.recovery.Epoch == state.Epoch && s.recovery.Configuration == state.Configuration {
		s.recovery.staticExit = waitForBoundIP
		if last := s.staticReturn; last.configuration == state.Configuration && time.Since(last.at) < staticExitUnstable {
			s.recovery.Attempts = last.attempts + 1
		}
		s.recovery.Next = time.Now().Add(recoveryDelay(s.recovery.Attempts + 1))
	}
}

// scheduleRecheck has a closed network checked again by itself. The caller
// knows the network was open, or waiting for this, and closed for a reason
// that can pass.
func (s *Server) scheduleRecheck(state cage.GateStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.networkHeldLocked() || s.closing || state.Mode != cage.GateClosed {
		return
	}
	// A newer transition may already own the gate (a manual check reopened
	// it) and may have scheduled its own recheck.
	if gate := s.safety.Gate; gate != nil && gate.RunID == state.RunID && gate.Epoch > state.Epoch {
		return
	}
	s.recovery = networkRecovery{RunID: state.RunID, Configuration: state.Configuration, Epoch: state.Epoch, PauseVersion: s.safety.pauseVersion, Next: time.Now().Add(15 * time.Second)}
	diagnostics.Log("warn", "network", "temporary monitoring failure; full recheck scheduled: "+state.Reason)
}

func recoveryMatches(r networkRecovery, state cage.GateStatus, configuration string, paused bool, generation uint64) bool {
	return r.RunID != "" && !paused && generation == r.PauseVersion && state.RunID == r.RunID && state.Configuration == r.Configuration && configuration == r.Configuration && state.Epoch == r.Epoch && state.Mode == cage.GateClosed
}

// recoveryDue reads the gate and says whether r still has the closed network
// to recheck. It drops r when that closure is over, but never a newer record.
func (s *Server) recoveryDue(r networkRecovery) (bool, error) {
	client, err := s.gateClient()
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(s.operationContext(), 5*time.Second)
	state, err := client.Status(ctx)
	cancel()
	if err != nil {
		return false, err
	}
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		return false, err
	}
	return s.keepRecovery(r, state, cfg.Fingerprint()), nil
}

func (s *Server) keepRecovery(r networkRecovery, state cage.GateStatus, configuration string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.recovery != r {
		return false
	}
	if s.closing || !recoveryMatches(r, state, configuration, s.networkHeldLocked(), s.safety.pauseVersion) {
		s.recovery = networkRecovery{}
		return false
	}
	return true
}

// Reuse the safety monitor's serialized, cancellable probe. Until the bound
// address returns there is no foreground job, permission or guest traffic.
func (s *Server) probeBoundExit(ctx context.Context, client *cage.GateClient, state cage.GateStatus, probe func(context.Context, cage.Config) (string, error)) {
	s.mu.Lock()
	r := s.recovery
	paused, generation := s.networkHeldLocked(), s.safety.pauseVersion
	blocked := !s.ready || s.networkMonitorBlockedLocked()
	s.mu.Unlock()
	if blocked || r.staticExit != waitForBoundIP || r.coreUnavailable || time.Now().Before(r.Next) {
		return
	}
	cfg, err := loadConfig(s.configPath)
	policy := cfg.ExitPolicy.Normalized()
	if err != nil || policy.Mode != "static" || policy.IP == "" || !recoveryMatches(r, state, cfg.Fingerprint(), paused, generation) {
		s.mu.Lock()
		if s.recovery == r {
			s.recovery = networkRecovery{}
		}
		s.mu.Unlock()
		return
	}
	ip, err := probe(ctx, cfg)
	if errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	observationErr := client.CheckObservation(ctx, state)
	// The proxy, manual pause or a replacement check can change while the
	// host request is in flight. Never transfer a hit to a different route.
	current, readErr := loadConfig(s.configPath)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.recovery != r || !s.ready || s.networkMonitorBlockedLocked() {
		return
	}
	if errors.Is(observationErr, cage.ErrObservationSuperseded) || readErr != nil || !recoveryMatches(r, state, current.Fingerprint(), s.networkHeldLocked(), s.safety.pauseVersion) {
		s.recovery = networkRecovery{}
		return
	}
	now := time.Now()
	if err == nil && observationErr == nil && ctx.Err() == nil {
		s.safety.ExitIP = ip
		if ip == policy.IP {
			s.recovery.staticExit = boundIPObserved
			s.recovery.Next = now
			return
		}
	}
	s.recovery.Attempts++
	s.recovery.Next = now.Add(recoveryDelay(s.recovery.Attempts + 1))
}

// Called with s.op held. Admission uses the ordinary job queue and never changes
// saved network intent. The worker rechecks after acquiring s.op as well.
func (s *Server) recoverNetwork() {
	s.mu.Lock()
	r := s.recovery
	closing, paused, ready, jobRunning := s.closing, s.networkHeldLocked(), s.ready, s.jobs.snapshot().Running
	s.mu.Unlock()
	if r.RunID == "" {
		return
	}
	timing := s.startMonitorTiming()
	defer s.recordMonitorTiming("recovery", timing)
	switch {
	case closing || paused:
		timing.result = "cancelled"
		return
	case !ready:
		timing.result = "environment_not_ready"
		return
	case jobRunning:
		timing.result = "job_running"
		return
	case r.staticExit == waitForBoundIP:
		timing.result = "waiting_static_exit"
		return
	case r.coreUnavailable:
		timing.result = "proxy_not_ready"
		return
	case time.Now().Before(r.Next):
		if !r.pressureBackoff || r.pressureAdvanced || time.Until(r.Next) < 15*time.Second || !s.memoryPressureCleared() {
			timing.result = "retry_not_due"
			return
		}
		// The last attempt failed under memory pressure, which is gone now:
		// try again at once instead of sitting out the backoff (#1605; open
		// upstream PR #1641).
		s.mu.Lock()
		if s.recovery != r {
			s.mu.Unlock()
			timing.result = "superseded"
			return
		}
		s.recovery.pressureAdvanced = true
		s.recovery.Next = time.Now()
		r = s.recovery
		s.mu.Unlock()
		diagnostics.Log("info", "network", "memory pressure cleared; pending full recheck advanced")
	}
	// The resource manager refreshes UpdatedAt even when a sample fails.
	// Only a recent pressure measurement should postpone the full gate check.
	resources, err := cage.ReadResourceStatus(s.instanceDir())
	guestPressure := resources.Pressure && time.Since(resources.ObservedAt) <= 10*time.Second
	hostPressure := resources.HostPressure && time.Since(resources.UpdatedAt) <= 10*time.Second
	if hostPressure && r.Attempts == 0 && resources.Guest != nil && !resources.Pressure && time.Since(resources.ObservedAt) <= 10*time.Second {
		// The check runs in the environment, which has room by its own fresh
		// sample. Only a failed check makes the next one wait for the host.
		hostPressure = false
	}
	if err == nil && !r.pressureSince.IsZero() {
		waited := time.Since(r.pressureSince)
		switch {
		case guestPressure && waited >= guestPressureMaxWait:
			guestPressure, hostPressure = false, false
			diagnostics.Log("info", "network", "automatic recheck no longer waiting for memory pressure in the environment after "+guestPressureMaxWait.String())
		case hostPressure && !guestPressure && waited >= hostPressureMaxWait:
			// The guest, where the check runs, has room; staying offline
			// longer protects nothing.
			hostPressure = false
			diagnostics.Log("info", "network", "automatic recheck no longer waiting for host memory pressure after "+hostPressureMaxWait.String())
		}
	}
	if err == nil && (guestPressure || hostPressure) {
		timing.result = "memory_pressure"
		s.mu.Lock()
		logWait := s.recovery == r && !r.pressureLogged
		if s.recovery == r {
			s.recovery.pressureLogged = true
			if r.pressureSince.IsZero() {
				s.recovery.pressureSince = time.Now()
			}
		}
		s.mu.Unlock()
		if logWait {
			diagnostics.Log("info", "network", fmt.Sprintf("automatic recheck waiting for memory pressure to subside (guest=%t, host=%t)", guestPressure, hostPressure))
		}
		return
	}
	// Queuing a job stops the running monitor, so one that would only find its
	// closure over, or the gate unreachable, must not be queued.
	due, err := s.recoveryDue(r)
	if err != nil {
		timing.result = "gate_unavailable"
		_ = s.finishNetworkRecovery(r, err)
		return
	}
	if !due {
		timing.result = "superseded"
		return
	}
	_, _ = s.submitJob("network-recovery", func() error { return s.runNetworkRecovery(r, s.runSafetyCheck) })
}

// memoryPressureCleared: a fresh sample of the environment shows no memory
// pressure, and the host shows none either. A missing or stale sample is no
// evidence that the pressure is gone.
func (s *Server) memoryPressureCleared() bool {
	resources, err := cage.ReadResourceStatus(s.instanceDir())
	if err != nil || resources.Guest == nil || time.Since(resources.ObservedAt) > 10*time.Second || time.Since(resources.UpdatedAt) > 10*time.Second {
		return false
	}
	return !resources.Pressure && !resources.HostPressure
}

// memoryPressureNow: a fresh sample shows memory pressure in the environment
// or on the host.
func (s *Server) memoryPressureNow() bool {
	resources, err := cage.ReadResourceStatus(s.instanceDir())
	if err != nil {
		return false
	}
	return resources.Pressure && time.Since(resources.ObservedAt) <= 10*time.Second ||
		resources.HostPressure && time.Since(resources.UpdatedAt) <= 10*time.Second
}

func (s *Server) runNetworkRecovery(expected networkRecovery, recheck func() error) error {
	s.mu.Lock()
	stopped := s.closing || s.networkHeldLocked() || s.safety.pauseVersion != expected.PauseVersion
	// An obsolete job may only drop its own retry. A later closure can have
	// scheduled a newer one while this job waited in the queue.
	if stopped && s.recovery == expected {
		s.recovery = networkRecovery{}
	}
	s.mu.Unlock()
	if stopped {
		return context.Canceled
	}
	due, err := s.recoveryDue(expected)
	if err != nil {
		return s.finishNetworkRecovery(expected, err)
	}
	if !due {
		return context.Canceled
	}
	if err := s.operationContext().Err(); err != nil {
		return err
	}
	s.setMessage("正在重新检查环境与出口，通过后自动恢复联网…")
	err = recheck()
	return s.finishNetworkRecovery(expected, err)
}

// recoveryTakesRule keeps an automatic recheck going when its check binds the
// exit rule, which changes the configuration the recheck was scheduled for.
func (s *Server) recoveryTakesRule(before, after cage.GateStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.recovery.RunID == before.RunID && s.recovery.Configuration == before.Configuration {
		s.recovery.Configuration = after.Configuration
	}
}

func (s *Server) finishNetworkRecovery(expected networkRecovery, err error) error {
	// A failed full check changes the gate epoch. Keep that exact epoch for the
	// next attempt, while preserving user/configuration changes as cancellation.
	var current cage.GateStatus
	pressure := false
	if err != nil {
		if client, e := s.gateClient(); e == nil {
			ctx, cancel := context.WithTimeout(s.lifetimeContext(), 3*time.Second)
			current, _ = client.Status(ctx)
			cancel()
		}
		pressure = s.memoryPressureNow()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	bound := expected
	bound.Configuration = s.recovery.Configuration
	if s.recovery == bound {
		expected = bound // At most the check bound the exit rule (recoveryTakesRule).
	}
	if s.recovery != expected {
		return err
	}
	if err == nil || s.closing || s.networkHeldLocked() || s.safety.pauseVersion != expected.PauseVersion || errors.Is(err, context.Canceled) || errors.Is(err, cage.ErrObservationSuperseded) {
		s.recovery = networkRecovery{}
		return err
	}
	if current.RunID != "" {
		if current.RunID != expected.RunID || current.Configuration != expected.Configuration || current.Mode != cage.GateClosed {
			s.recovery = networkRecovery{}
			return err
		}
		s.recovery.Epoch = current.Epoch
	}
	if _, left := errors.AsType[*guestWipeError](err); left {
		s.recovery.wipeFailures++
	} else {
		s.recovery.wipeFailures = 0
	}
	if s.recovery.wipeFailures >= guestWipeRechecks {
		s.recovery = networkRecovery{}
		s.safety.monitorError = diagnostics.Redact(err.Error())
		if s.safety.interruption == nil {
			s.safety.interruption = &networkInterruption{runID: expected.RunID, configuration: expected.Configuration}
		}
		s.recordInterruptionCheckLocked(s.safety.interruption, s.safety.monitorError, time.Time{})
		diagnostics.Log("warn", "network", fmt.Sprintf("no further automatic recheck: sign-ins in the environment were not cleared in %d attempts", guestWipeRechecks))
		return err
	}
	s.recovery.Attempts++
	delay := recoveryDelay(s.recovery.Attempts)
	if expected.staticExit == boundIPObserved {
		s.recovery.staticExit = waitForBoundIP
	}
	now := time.Now()
	s.recovery.Next = now.Add(delay)
	s.recovery.pressureLogged = false
	s.recovery.pressureSince = now
	s.recovery.pressureBackoff = pressure
	// Show the latest full-check failure rather than the initial monitoring
	// error, which may describe a different missing sample by this point.
	s.safety.monitorError = diagnostics.Redact(usererror.Display("自动完整重检", err, "等待下一次重检；仍失败时导出诊断包。").Error())
	if s.safety.interruption == nil {
		s.safety.interruption = &networkInterruption{runID: expected.RunID, configuration: expected.Configuration}
	}
	s.recordInterruptionCheckLocked(s.safety.interruption, s.safety.monitorError, s.recovery.Next)
	diagnostics.Log("warn", "network", fmt.Sprintf("automatic recheck attempt %d failed; next attempt in %s", s.recovery.Attempts, delay))
	return err
}
