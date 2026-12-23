package workbench

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// runTestMaintenanceCommand stands in for a program an update waits for: the
// cage command, or the SSH connection its script runs over.
func runTestMaintenanceCommand(mode string) {
	switch mode {
	case "silent":
		fmt.Println("updating")
		time.Sleep(time.Minute)
	case "slow":
		// Quieter than a stall each time, and longer than one in all.
		for range 14 {
			fmt.Println("downloading")
			time.Sleep(400 * time.Millisecond)
		}
	case "display-scale":
		fmt.Println("density=" + guestDisplayScale(os.Getenv("TEST_PROFILE")))
	case "brief":
		time.Sleep(time.Second)
	}
}

// maintenanceCommandServer runs runTestMaintenanceCommand as its cage command.
func maintenanceCommandServer(t *testing.T) *Server {
	t.Helper()
	s := testServer(t)
	if err := writePrivate(filepath.Join(s.profile, "environment.json"), map[string]string{"directory": t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s.exe = exe
	return s
}

func recordMaintenanceStops(t *testing.T) *[]string {
	t.Helper()
	var stopped []string
	original := stopMaintenanceUnit
	stopMaintenanceUnit = func(profile string) { stopped = append(stopped, profile) }
	t.Cleanup(func() { stopMaintenanceUnit = original })
	return &stopped
}

// Only ticks without progress in a row end an operation, and its end stops
// the watch.
func TestMaintenanceProgressCountsQuietTicks(t *testing.T) {
	var progress maintenanceProgress
	tick, done := make(chan time.Time), make(chan struct{})
	go func() { defer close(done); progress.watch(t.Context(), tick, func() {}) }()
	for range 3 {
		progress.moved()
		for range maintenanceStallTicks - 1 {
			tick <- time.Time{}
		}
		if progress.stalled.Load() {
			t.Fatal("an operation that moved was taken for a stalled one")
		}
	}
	for ended := false; !ended; {
		select {
		case tick <- time.Time{}:
		case <-done:
			ended = true
		}
	}
	if !progress.stalled.Load() {
		t.Fatal("a stalled operation goes on")
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var ended maintenanceProgress
	ended.watch(ctx, nil, func() { t.Error("an operation that ended was stopped") })
	if ended.stalled.Load() {
		t.Fatal("an operation that ended counts as stalled")
	}
}

func TestMaintenanceStallNamesItsLength(t *testing.T) {
	if length := usererror.Duration(maintenanceStallTicks * maintenanceStallTick); !strings.Contains(maintenanceStalledReason, length) {
		t.Fatalf("a stall is %s; the failure says %s", length, maintenanceStalledReason)
	}
}

// An update runs as long as its output goes on. Once nothing moves, it ends
// with the reason and its unit in the guest is stopped.
func TestToolsUpdateEndsOnlyWhenNothingMoves(t *testing.T) {
	tick, connect := maintenanceStallTick, maintenanceSSH
	maintenanceStallTick = 150 * time.Millisecond
	t.Cleanup(func() { maintenanceStallTick, maintenanceSSH = tick, connect })
	for mode, stalls := range map[string]bool{"slow": false, "silent": true} {
		t.Run(mode, func(t *testing.T) {
			stopped := recordMaintenanceStops(t)
			var remote string
			maintenanceSSH = func(_ *Server, ctx context.Context, args ...string) *exec.Cmd {
				remote = args[len(args)-1]
				cmd := exec.CommandContext(ctx, os.Args[0])
				cmd.Env = append(os.Environ(), "TEST_MAINTENANCE_COMMAND="+mode)
				return cmd
			}
			s := testServer(t)
			err := UpdateTools(context.Background(), s.configPath, "true", io.Discard, io.Discard)
			if !stalls {
				if err != nil || len(*stopped) != 0 {
					t.Fatalf("a slow update was stopped: %v, %v", err, *stopped)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), maintenanceStalledReason) || len(*stopped) != 1 {
				t.Fatalf("a stalled update: %v, units stopped %v", err, *stopped)
			}
			// The workbench reads the reason from the command's output, also
			// after an earlier error of a download that was retried.
			shown := executionFailure("更新环境工具", errors.New("exit status 1"), "curl: (28) Operation timed out\nError: "+err.Error()).Error()
			if !strings.Contains(shown, maintenanceStalledReason) {
				t.Fatalf("shown as %q", shown)
			}
			if !strings.Contains(remote, "is-active maintenance-operation.service") {
				t.Fatalf("a unit still stopping is not waited for: %s", remote)
			}
		})
	}
}

// 更新环境工具 has no limit on its length; the commands that download
// nothing keep theirs.
func TestToolsUpdateHasNoTotalLimit(t *testing.T) {
	limit := runCageLimit
	runCageLimit = 200 * time.Millisecond
	t.Cleanup(func() { runCageLimit = limit })
	t.Setenv("TEST_MAINTENANCE_COMMAND", "brief")
	s := maintenanceCommandServer(t)
	if err := s.runCage("update-tools"); err != nil {
		t.Fatalf("a slow update was ended: %v", err)
	}
	if err := s.runCage("proxy-start"); err == nil {
		t.Fatal("a command without downloads ran past its limit")
	}
}

// Canceled, the update's command is killed and cannot stop the guest's unit
// itself: the workbench does.
func TestCanceledToolsUpdateStopsTheGuestUnit(t *testing.T) {
	stopped := recordMaintenanceStops(t)
	t.Setenv("TEST_MAINTENANCE_COMMAND", "silent")
	s := maintenanceCommandServer(t)
	t.Cleanup(s.jobs.close)
	if _, err := s.submitJob("environment-tools", func() error { return s.runCage("update-tools") }); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(20 * time.Second); !strings.Contains(s.jobs.snapshot().Log, "updating"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the update did not start: %+v", s.jobs.snapshot())
		}
	}
	s.jobs.cancelRunning()
	if job := awaitJobIdle(t, &s.jobs); !job.Canceled || job.Error != "" {
		t.Fatalf("canceled update: %+v", job)
	}
	if len(*stopped) != 1 || (*stopped)[0] != s.profile {
		t.Fatalf("guest unit stops requested: %v", *stopped)
	}
}
