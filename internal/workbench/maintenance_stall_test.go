package workbench

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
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
	case "quiet":
		quietDownload(os.Getenv("TEST_MAINTENANCE_PROXY"))
	case "display-scale":
		fmt.Println("density=" + guestDisplayScale(os.Getenv("TEST_PROFILE")))
	case "brief":
		time.Sleep(time.Second)
	}
}

// quietDownload takes a file through the installation proxy without a word.
func quietDownload(address string) {
	script, _ := io.ReadAll(os.Stdin)
	if !strings.Contains(string(script), cage.ToolsUpdateScript()) {
		os.Exit(4)
	}
	_, token, _ := strings.Cut(string(script), "http://install:")
	token, _, _ = strings.Cut(token, "@")
	proxy := &url.URL{Scheme: "http", User: url.UserPassword("install", token), Host: address}
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	response, err := client.Get("http://deb.debian.org/debian/pool/file.deb")
	if err != nil {
		os.Exit(2)
	}
	if _, err = io.Copy(io.Discard, response.Body); err != nil || response.StatusCode != 200 {
		os.Exit(3)
	}
}

// slowSource sends a file in pieces, each before a stall and all of them
// longer than one, whatever the address asked for.
func slowSource(t *testing.T) func(*cage.Egress) func(context.Context, string, string) (net.Conn, error) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for range 14 {
			_, _ = io.WriteString(w, "part")
			w.(http.Flusher).Flush()
			time.Sleep(400 * time.Millisecond)
		}
	}))
	t.Cleanup(server.Close)
	return func(*cage.Egress) func(context.Context, string, string) (net.Conn, error) {
		return func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		}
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

// An update runs as long as its output or its downloads go on: a large file
// may arrive for longer than a stall without a word. Once nothing moves, it ends
// with the reason and its unit in the guest is stopped.
func TestToolsUpdateEndsOnlyWhenNothingMoves(t *testing.T) {
	tick, connect, dial := maintenanceStallTick, maintenanceSSH, maintenanceDial
	maintenanceStallTick = 150 * time.Millisecond
	maintenanceDial = slowSource(t)
	t.Cleanup(func() { maintenanceStallTick, maintenanceSSH, maintenanceDial = tick, connect, dial })
	for mode, stalls := range map[string]bool{"slow": false, "quiet": false, "silent": true} {
		t.Run(mode, func(t *testing.T) {
			stopped := recordMaintenanceStops(t)
			var remote string
			maintenanceSSH = func(_ *Server, ctx context.Context, args ...string) *exec.Cmd {
				remote = args[len(args)-1]
				cmd := exec.CommandContext(ctx, os.Args[0])
				// -R 127.0.0.1:<guest port>:<proxy>
				_, forward, _ := strings.Cut(args[slices.Index(args, "-R")+1], ":")
				_, proxy, _ := strings.Cut(forward, ":")
				cmd.Env = append(os.Environ(), "TEST_MAINTENANCE_COMMAND="+mode, "TEST_MAINTENANCE_PROXY="+proxy)
				return cmd
			}
			s := testServer(t)
			err := UpdateTools(context.Background(), s.configPath, io.Discard, io.Discard)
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
