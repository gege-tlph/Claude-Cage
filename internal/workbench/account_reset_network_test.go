package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"go.yaml.in/yaml/v3"
)

// openEnvironmentServer has a running environment that answers, with its
// network open and nothing to clear, and a persisted account.
func openEnvironmentServer(t *testing.T) (*Server, *cage.EgressGate) {
	t.Helper()
	s, gate := grantedToolUpdateServer(t)
	s.setJobForTest(Job{})
	devices := t.TempDir()
	previous := trustedLocalDir
	trustedLocalDir = func() (string, error) { return devices, nil }
	t.Cleanup(func() { trustedLocalDir = previous })
	a, err := loadLocalAccount(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.createAccount("林间工作室", "initial-test-password", ""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.lock)
	s.account = a
	s.attachGuest = func() error { s.mu.Lock(); s.ready = true; s.mu.Unlock(); return nil }
	s.accountWipeGuest = func(context.Context) error { return nil }
	if gate.Status().Mode != cage.GateOpen {
		t.Fatal("fixture gate is not open")
	}
	stopStartedChecks(t, s)
	return s, gate
}

// stopStartedChecks ends each full check once it has begun: the fixture's exit
// never answers, and these tests only ask whether the check begins.
func stopStartedChecks(t *testing.T, s *Server) {
	t.Helper()
	done, ended := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(done); <-ended })
	go func() {
		defer close(ended)
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
			}
			s.mu.Lock()
			// Published once the gate has answered: ended before that, the
			// request is lost and the gate stays in the check it began.
			if s.safety.Gate != nil && s.safety.Gate.Mode == cage.GateChecking && s.checkCancel != nil {
				s.checkCancel()
			}
			s.mu.Unlock()
		}
	}()
}

func oweGuestWipe(t *testing.T, s *Server) {
	t.Helper()
	if err := s.saveAccountWipe(&accountWipe{Scope: accountWipeReset, HostDone: true, Guest: true, Created: time.Now().Unix()}); err != nil {
		t.Fatal(err)
	}
}

// networkChecks are the ways the full check is run. The guest of the fixture
// answers no probe, so a check that begins fails later on.
var networkChecks = map[string]func(*Server) error{
	"recheck by hand":     (*Server).runManualSafetyCheck,
	"component update":    (*Server).checkNetworkIfWanted,
	"node applied":        safetyCheckAfterApply,
	"subscription update": safetyCheckAfterUpdate,
	"automatic recheck": func(s *Server) error {
		s.scheduleRecheck(*s.safety.Gate)
		return s.runNetworkRecovery(s.recovery, s.runSafetyCheck)
	},
}

func TestEveryNetworkCheckClearsPendingSignInsFirst(t *testing.T) {
	for name, run := range networkChecks {
		t.Run(name, func(t *testing.T) {
			s, gate := openEnvironmentServer(t)
			gate.Close("closed before the check")
			s.publishGate(gate.Status())
			oweGuestWipe(t, s)
			before, cleared := gate.Status().Epoch, 0
			s.accountWipeGuest = func(context.Context) error {
				cleared++
				if state := gate.Status(); state.Mode != cage.GateClosed || state.Epoch != before {
					t.Errorf("sign-ins cleared with the check already begun: %s, epoch %d, was %d", state.Mode, state.Epoch, before)
				}
				return nil
			}
			_ = run(s)
			if cleared != 1 || s.loadAccountWipe() != nil {
				t.Fatalf("pending sign-ins: cleared %d times, record %+v", cleared, s.loadAccountWipe())
			}
			if gate.Status().Epoch == before {
				t.Fatal("the check did not begin after the clearing")
			}
			// Nothing is owed any more.
			_ = run(s)
			if cleared != 1 {
				t.Fatal("sign-ins cleared again")
			}
		})
	}
}

func TestNetworkCheckDoesNotBeginWhileSignInsRemain(t *testing.T) {
	for name, run := range networkChecks {
		t.Run(name, func(t *testing.T) {
			s, gate := openEnvironmentServer(t)
			gate.Close("closed before the check")
			s.publishGate(gate.Status())
			oweGuestWipe(t, s)
			before := gate.Status()
			s.accountWipeGuest = func(context.Context) error { return errors.New("ssh: guest unreachable") }
			err := run(s)
			if after := gate.Status(); after.Mode != cage.GateClosed || after.Epoch != before.Epoch {
				t.Fatalf("the check went on: %s, epoch %d, was %d", after.Mode, after.Epoch, before.Epoch)
			}
			f, ok := usererror.AsFailure(err)
			if !ok || f.Lead != "联网检查未通过" || !strings.Contains(f.Reason, "环境内的登录尚未清除（ssh: guest unreachable）") || !slices.Contains(f.Tools, usererror.ToolRecheck) {
				t.Fatalf("failure: %+v", err)
			}
			if s.safety.Error != f.Error() {
				t.Fatalf("network state does not say why: %q", s.safety.Error)
			}
			if wipe := s.loadAccountWipe(); wipe == nil || !wipe.Guest {
				t.Fatalf("clearing record lost: %+v", wipe)
			}
			if name == "automatic recheck" && (s.recovery.Epoch != before.Epoch || s.recovery.Attempts != 1 || !s.recovery.Next.After(time.Now())) {
				t.Fatalf("no further automatic recheck: %+v", s.recovery)
			}
		})
	}
}

func TestNetworkCheckClosesAnOpenNetworkBeforeClearing(t *testing.T) {
	for _, fail := range []bool{false, true} {
		s, gate := openEnvironmentServer(t)
		oweGuestWipe(t, s)
		var during cage.GateStatus
		s.accountWipeGuest = func(context.Context) error {
			during = gate.Status()
			if fail {
				return errors.New("ssh: connection reset")
			}
			return nil
		}
		err := s.checkNetworkIfWanted()
		if during.Mode != cage.GateClosed || during.Reason != guestWipePendingReason {
			t.Fatalf("network while clearing: %s %q", during.Mode, during.Reason)
		}
		if fail && (err == nil || gate.Status().Mode != cage.GateClosed) {
			t.Fatalf("network after a failed clearing: %s, %v", gate.Status().Mode, err)
		}
		if !fail && (s.safety.Error == guestWipePendingReason || s.safety.monitorError == guestWipePendingReason) {
			t.Fatal("cleared sign-ins still reported")
		}
	}
}

// A record that is there but cannot be read may name sign-ins to clear.
func TestUnreadableClearingRecordKeepsTheNetworkClosed(t *testing.T) {
	s, gate := openEnvironmentServer(t)
	if err := os.Mkdir(s.accountWipePath(), 0o700); err != nil {
		t.Fatal(err)
	}
	err := s.runManualSafetyCheck()
	if err == nil || !strings.Contains(err.Error(), "无法读取待清除登录的记录") || !strings.Contains(err.Error(), "确认 Cage lite 配置目录可以读写，再重新检测") || gate.Status().Mode != cage.GateClosed {
		t.Fatalf("check with an unreadable record: %s, %v", gate.Status().Mode, err)
	}
	// Once it can be read again the check goes on.
	if err := os.Remove(s.accountWipePath()); err != nil {
		t.Fatal(err)
	}
	before := gate.Status().Epoch
	_ = s.runManualSafetyCheck()
	if gate.Status().Epoch == before {
		t.Fatal("the check did not begin")
	}
}

// A clearing that cannot be recorded would run again later and take the
// sign-ins made since.
func TestClearingThatCannotBeRecordedStopsTheCheck(t *testing.T) {
	s, gate := openEnvironmentServer(t)
	oweGuestWipe(t, s)
	s.accountWipeGuest = func(context.Context) error {
		if err := os.Remove(s.accountWipePath()); err != nil {
			return err
		}
		return os.MkdirAll(s.accountWipePath()+"/kept", 0o700)
	}
	err := s.checkNetworkIfWanted()
	if err == nil || !strings.Contains(err.Error(), "环境内的登录已清除，但记录未能更新") || gate.Status().Mode != cage.GateClosed {
		t.Fatalf("%s, %v", gate.Status().Mode, err)
	}
}

func TestStoppedJobEndsTheClearingAsCanceled(t *testing.T) {
	s, gate := openEnvironmentServer(t)
	oweGuestWipe(t, s)
	started := make(chan struct{})
	s.accountWipeGuest = func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		return errors.New("signal: killed")
	}
	result := make(chan error, 1)
	if _, err := s.submitJob("environment-update", func() error {
		err := s.checkNetworkIfWanted()
		result <- err
		return err
	}); err != nil {
		t.Fatal(err)
	}
	awaitJobSignal(t, started)
	s.jobs.cancelRunningBy(jobInitiatorDesktop)
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if wipe := s.loadAccountWipe(); wipe == nil || !wipe.Guest || gate.Status().Mode != cage.GateClosed {
		t.Fatalf("after the stop: %s, %+v", gate.Status().Mode, wipe)
	}
}

// startReadyServer lets startEnvironment find the environment of
// openEnvironmentServer running, its core and binding as applied.
func startReadyServer(t *testing.T) (*Server, *cage.EgressGate) {
	t.Helper()
	// macOS's own TMPDIR is too long for the environment's sockets.
	t.Setenv("TMPDIR", "/tmp")
	s, gate := openEnvironmentServer(t)
	// The shared folder moves out of the profile; the instance stays the same.
	instance := s.instanceDir()
	shared, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = writePrivate(filepath.Join(s.profile, "environment.json"), cage.EnvironmentRecord{Directory: shared, IdentityDirectory: s.environmentDir()}); err != nil {
		t.Fatal(err)
	}
	if s.instanceDir() != instance {
		t.Fatalf("instance moved: %s, was %s", s.instanceDir(), instance)
	}
	share, err := yaml.Marshal(map[string]any{"mountType": "reverse-sshfs", "networks": []any{}, "mounts": []any{map[string]any{
		"location": s.environmentDir(), "mountPoint": guestPath(s.environmentDir()), "writable": true, "sshfs": map[string]any{"sftpDriver": "builtin"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(s.instanceDir(), "lima.yaml"), share, 0o600); err != nil {
		t.Fatal(err)
	}
	physical, validate, start, probe := physicalProxyInterface, validateProxyCore, startProxyCore, probeEnvironmentLocation
	t.Cleanup(func() {
		physicalProxyInterface, validateProxyCore, startProxyCore, probeEnvironmentLocation = physical, validate, start, probe
	})
	physicalProxyInterface = func(context.Context) (string, error) { return "test-uplink", nil }
	validateProxyCore = func(context.Context, string, managedproxy.Store) error { return nil }
	startProxyCore = func(context.Context, string, managedproxy.Store) error { return nil }
	probeEnvironmentLocation = func(context.Context, cage.Config, exitpolicy.LookupOptions) (Location, error) {
		return Location{}, errors.New("exit not reachable")
	}
	return s, gate
}

func TestStartClearsPendingSignInsOnce(t *testing.T) {
	for _, tc := range []struct {
		name         string
		paused, fail bool
		cleared      int
	}{
		{name: "then checks the network", cleared: 1},
		{name: "network paused", paused: true, cleared: 1},
		{name: "clearing fails", fail: true, cleared: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, gate := startReadyServer(t)
			if tc.paused {
				pauseProxyNetwork(t, s)
			}
			oweGuestWipe(t, s)
			cleared := 0
			s.accountWipeGuest = func(context.Context) error {
				cleared++
				if tc.fail {
					return errors.New("ssh: guest unreachable")
				}
				return nil
			}
			err := s.startEnvironment(false)
			if cleared != tc.cleared || gate.Status().Mode != cage.GateClosed {
				t.Fatalf("cleared %d times, network %s, %v", cleared, gate.Status().Mode, err)
			}
			if tc.paused && err != nil {
				t.Fatal(err)
			}
			if tc.fail {
				if f, ok := usererror.AsFailure(err); !ok || f.Lead != "启动环境失败" || !strings.Contains(f.Reason, "环境内的登录尚未清除") {
					t.Fatalf("failure: %v", err)
				}
			} else if s.loadAccountWipe() != nil {
				t.Fatal("clearing record kept")
			}
		})
	}
}

// A reset or a deletion that could not clear the running environment closes
// its network, whatever the account call answers.
func TestSignInsLeftByAResetCloseTheNetwork(t *testing.T) {
	reset := func(ctx context.Context, s *Server) error {
		key, err := s.resetWithoutKey(ctx, "another-test-password")
		if err == nil && len(key) != 71 {
			return errors.New("no recovery key")
		}
		return err
	}
	remove := func(scope string) func(context.Context, *Server) error {
		return func(ctx context.Context, s *Server) error { return s.deleteAccount(ctx, scope) }
	}
	failing := func(s *Server) {
		s.accountWipeGuest = func(context.Context) error { return errors.New("ssh: connection reset") }
	}
	for _, tc := range []struct {
		name          string
		run           func(context.Context, *Server) error
		set           func(*Server)
		open, recheck bool
	}{
		{name: "reset, clearing fails", run: reset, set: failing, recheck: true},
		// The browser does not answer for a while, so nothing is tried yet.
		{name: "reset, environment not ready", run: reset, set: func(s *Server) { s.accountWipeGuest, s.ready = nil, false }, recheck: true},
		{name: "account deleted, clearing fails", run: remove(accountWipeAccount), set: failing, recheck: true},
		// The environment stops and goes next.
		{name: "everything deleted, clearing fails", run: remove(accountWipeAll), set: failing},
		{name: "reset, cleared", run: reset, set: func(*Server) {}, open: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, gate := openEnvironmentServer(t)
			tc.set(s)
			// As the account endpoint: with the operation lock held.
			s.op.Lock()
			err := tc.run(context.Background(), s)
			s.op.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			state := gate.Status()
			if tc.open {
				if state.Mode != cage.GateOpen || s.recovery.RunID != "" {
					t.Fatalf("network after a finished clearing: %s %q", state.Mode, state.Reason)
				}
				return
			}
			if state.Mode != cage.GateClosed || state.Reason != guestWipePendingReason || s.safety.monitorError != guestWipePendingReason {
				t.Fatalf("network with sign-ins left: %s %q, shown %q", state.Mode, state.Reason, s.safety.monitorError)
			}
			if scheduled := s.recovery.RunID != ""; scheduled != tc.recheck || tc.recheck && s.recovery.Epoch != state.Epoch {
				t.Fatalf("automatic recheck: %+v", s.recovery)
			}
			if !tc.recheck {
				return
			}
			// The recheck clears them, then checks.
			cleared := 0
			s.accountWipeGuest = func(context.Context) error { cleared++; return nil }
			s.ready = true
			_ = s.runNetworkRecovery(s.recovery, s.runSafetyCheck)
			if cleared != 1 || s.loadAccountWipe() != nil || gate.Status().Epoch == state.Epoch {
				t.Fatalf("recheck: cleared %d times, record %+v", cleared, s.loadAccountWipe())
			}
		})
	}
}

// Each try ends the browser, Claude Desktop and Claude in the environment, so
// a clearing that keeps failing is not tried without end. Other failures in
// between start the count again, and the user's own check still tries.
func TestAutomaticRechecksStopWhenSignInsCannotBeCleared(t *testing.T) {
	s, gate := openEnvironmentServer(t)
	tried := 0
	var failure error
	s.accountWipeGuest = func(context.Context) error { tried++; return failure }
	failure = errors.New("no space left on device")
	s.op.Lock()
	_, err := s.resetWithoutKey(context.Background(), "another-test-password")
	s.op.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	attempt := func(recheck func() error) {
		t.Helper()
		if s.recovery.RunID == "" {
			t.Fatal("no recheck is scheduled")
		}
		_ = s.runNetworkRecovery(s.recovery, recheck)
	}
	tried = 0
	attempt(s.runSafetyCheck)
	attempt(s.runSafetyCheck)
	attempt(func() error { return errors.New("出口检测超时") })
	if s.recovery.wipeFailures != 0 {
		t.Fatalf("%d failures counted after another one", s.recovery.wipeFailures)
	}
	for range guestWipeRechecks {
		attempt(s.runSafetyCheck)
	}
	if s.recovery.RunID != "" || tried != guestWipeRechecks+2 {
		t.Fatalf("still scheduled after %d tries: %+v", tried, s.recovery)
	}
	state := gate.Status()
	if state.Mode != cage.GateClosed || s.loadAccountWipe() == nil || !strings.Contains(s.safety.monitorError, "尚未清除") {
		t.Fatalf("network %s, shown %q", state.Mode, s.safety.monitorError)
	}
	shown := s.interruptionStatusLocked(time.Now())
	if shown == nil || shown.Next != nil || !strings.Contains(shown.LastError, "尚未清除") {
		t.Fatalf("the interruption shows %+v", shown)
	}

	failure = nil
	_ = s.runManualSafetyCheck()
	if s.loadAccountWipe() != nil {
		t.Fatal("the user's check did not clear the sign-ins")
	}
}

func TestSignInsLeftWhilePausedScheduleNothing(t *testing.T) {
	s, gate := openEnvironmentServer(t)
	pauseProxyNetwork(t, s)
	paused := gate.Status()
	s.accountWipeGuest = func(context.Context) error { return errors.New("ssh: connection reset") }
	if err := s.deleteAccount(context.Background(), accountWipeAccount); err != nil {
		t.Fatal(err)
	}
	if after := gate.Status(); after.Mode != cage.GateClosed || after.Epoch != paused.Epoch || s.recovery.RunID != "" || !s.networkPaused {
		t.Fatalf("paused network: %s %q, recheck %+v", after.Mode, after.Reason, s.recovery)
	}
}

// Closing needs the locks the network operations share; the account endpoint
// holds the operation lock meanwhile, and its answer carries the new key.
func TestForgotResetAnswersWithTheKeyWhenClearingFails(t *testing.T) {
	s, gate := openEnvironmentServer(t)
	s.accountWipeGuest = func(context.Context) error { return errors.New("ssh: connection reset") }
	s.account.lock()
	w := windowRequest(s, "POST", "/api/account/forgot-reset", `{"password":"new-test-password","confirm_password":"new-test-password","system_proof":"`+s.systemProofs.mint()+`"}`, "")
	var reply struct {
		RecoveryKey string `json:"recovery_key"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); w.Code != http.StatusOK || err != nil || len(reply.RecoveryKey) != 71 {
		t.Fatal(w.Code, w.Body.String())
	}
	if gate.Status().Mode != cage.GateClosed {
		t.Fatal("network left open with the old sign-ins")
	}
}

func TestMonitorClosesANetworkWithSignInsLeft(t *testing.T) {
	probed := 0
	probe := func(context.Context, cage.Config) (string, error) { probed++; return "", errors.New("not needed") }
	for _, tc := range []struct {
		name string
		set  func(t *testing.T, s *Server)
		want string
	}{
		{name: "record", set: oweGuestWipe, want: cage.GateClosed},
		{name: "unreadable record", want: cage.GateClosed, set: func(t *testing.T, s *Server) {
			if err := os.Mkdir(s.accountWipePath(), 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		// The clearing decides itself when it ends.
		{name: "being cleared", want: cage.GateOpen, set: func(t *testing.T, s *Server) {
			oweGuestWipe(t, s)
			s.accountWiping.Store(true)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probed = 0
			s, gate := openEnvironmentServer(t)
			tc.set(t, s)
			before := gate.Status()
			s.monitorSafetyWithProbe(probe)
			after := gate.Status()
			if after.Mode != tc.want || probed != 0 {
				t.Fatalf("network %s %q after %d exit probes", after.Mode, after.Reason, probed)
			}
			if tc.want == cage.GateOpen {
				if !after.Until.Equal(before.Until) || s.recovery.RunID != "" {
					t.Fatal("lease renewed while sign-ins are being cleared")
				}
				return
			}
			if after.Reason != guestWipePendingReason || s.recovery.Epoch != after.Epoch {
				t.Fatalf("closed for %q, recheck %+v", after.Reason, s.recovery)
			}
		})
	}
	// What is not owed by the environment does not close it: this computer's
	// part, and a clearing for a change that never happened.
	for name, wipe := range map[string]*accountWipe{
		"this computer's part": {Scope: accountWipeReset, Guest: false},
		"never happened":       {For: strings.Repeat("f", 64), Scope: accountWipeReset, Guest: true},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := openEnvironmentServer(t)
			if err := writePrivate(s.accountWipePath(), wipe); err != nil {
				t.Fatal(err)
			}
			probed = 0
			s.monitorSafetyWithProbe(probe)
			if probed != 1 {
				t.Fatal("the monitor did not go on to the exit")
			}
		})
	}
}
