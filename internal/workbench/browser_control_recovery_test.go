package workbench

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestManualRecheckRestartsAStuckBrowserOnceBeforeChecking(t *testing.T) {
	grace, wait, poll := browserControlGrace, browserControlRestartWait, browserControlPoll
	browserControlGrace, browserControlRestartWait, browserControlPoll = 30*time.Millisecond, 200*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { browserControlGrace, browserControlRestartWait, browserControlPoll = grace, wait, poll })
	starting := browserControlError{errors.New("浏览器仍在启动。请等待启动完成后再操作。")}

	for _, tc := range []struct {
		name string
		// attach answers by the number of restarts so far and the attempt
		// since the last restart.
		attach   func(restarts, attempt int) error
		restarts int
		wantErr  string
	}{
		{name: "ready", attach: func(int, int) error { return nil }},
		{name: "starting within the grace", attach: func(_, attempt int) error {
			if attempt < 2 {
				return starting
			}
			return nil
		}},
		{name: "not a browser failure", attach: func(int, int) error { return errors.New("环境尚未启动") }},
		{name: "stuck until restarted", restarts: 1, attach: func(restarts, attempt int) error {
			// A restarted controller still reports it is starting at first:
			// the check must wait for it rather than start at once.
			if restarts == 0 || attempt < 3 {
				return starting
			}
			return nil
		}},
		{name: "still stuck after the restart", restarts: 1, wantErr: "重启后仍未就绪", attach: func(int, int) error { return starting }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restarts, attempt, readyAfterRestart := 0, 0, false
			attach := func() error {
				err := tc.attach(restarts, attempt)
				attempt++
				if err == nil && restarts > 0 {
					readyAfterRestart = true
				}
				return err
			}
			restart := func(context.Context) error {
				restarts++
				attempt = 0
				return nil
			}
			err := recoverBrowserControl(context.Background(), attach, restart, func(string) {})
			if restarts != tc.restarts {
				t.Fatalf("restarts = %d, want %d", restarts, tc.restarts)
			}
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), "浏览器仍在启动")) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
			if tc.restarts > 0 && tc.wantErr == "" && !readyAfterRestart {
				t.Fatal("the check may start only after the restarted browser answered")
			}
		})
	}
}

func TestBrowserProbeErrorKeepsTheControllerReason(t *testing.T) {
	err := error(browserProbeError{errors.New("浏览器仍在启动。请等待启动完成后再操作。")})
	if !strings.Contains(err.Error(), "浏览器检测未返回完整结果：浏览器仍在启动") {
		t.Fatalf("got %v", err)
	}
}

// The restart names the browser unit the guest scripts install
// (cage-13 review F1: it named the upstream unit, which this fork has not).
func TestRestartGuestBrowserNamesTheInstalledUnit(t *testing.T) {
	services, err := os.ReadFile(filepath.Join("..", "cage", "guest-services.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(services), "/etc/systemd/system/"+guestBrowserUnit+" ") {
		t.Fatalf("guest-services.sh installs no %s", guestBrowserUnit)
	}
	for _, unit := range strings.Fields(guestBrowserStack) {
		if !strings.Contains(string(services), "/etc/systemd/system/"+unit+" ") {
			t.Fatalf("guest-services.sh installs no %s", unit)
		}
	}
	if restartGuestBrowserCommand != "sudo -n systemctl reset-failed browser-display.service browser-window-manager.service browser-session.service browser-web-viewer.service 2>/dev/null || true; sudo -n systemctl restart browser-session.service && { sudo -n systemctl start browser-web-viewer.service || true; }" {
		t.Fatal(restartGuestBrowserCommand)
	}
}

// No browser unit ever reaches its start limit: systemd counts starts in a
// fixed window from the first one, its end included, and starts come more
// than RestartSec apart, so at most interval / RestartSec + 1 fall in it. That
// stays within the burst however the unit fails (issue 1362, cage-13 review).
func TestBrowserUnitsNeverReachTheirStartLimit(t *testing.T) {
	services, err := os.ReadFile(filepath.Join("..", "cage", "guest-services.sh"))
	if err != nil {
		t.Fatal(err)
	}
	setting := func(part, key string) float64 {
		_, rest, ok := strings.Cut(part, "\n"+key+"=")
		if !ok {
			t.Fatalf("no %s in %q", key, part)
		}
		value, _, _ := strings.Cut(rest, "\n")
		n, err := strconv.ParseFloat(value, 64)
		if err != nil {
			t.Fatalf("%s=%s", key, value)
		}
		return n
	}
	for _, unit := range strings.Fields(guestBrowserStack) {
		_, rest, ok := strings.Cut(string(services), "/etc/systemd/system/"+unit+" ")
		if !ok {
			t.Fatalf("no %s", unit)
		}
		body, _, _ := strings.Cut(rest, "\n"+"UNIT"+"\n")
		unitPart, servicePart, ok := strings.Cut(body, "[Service]")
		if !ok {
			t.Fatalf("%s has no [Service]", unit)
		}
		if !strings.Contains(servicePart, "\n"+"Restart=on-failure"+"\n") {
			t.Errorf("%s does not restart on failure", unit)
		}
		interval, burst, wait := setting(unitPart, "StartLimitIntervalSec"), setting(unitPart, "StartLimitBurst"), setting(servicePart, "RestartSec")
		if interval <= 0 || wait <= 0 || math.Floor(interval/wait)+1 > burst {
			t.Errorf("%s: %gs with RestartSec=%gs lets more than %g starts in: a quick crash loop reaches the limit", unit, interval, wait, burst)
		}
	}
}
