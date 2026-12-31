package workbench

import (
	"context"
	"errors"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// browserControlError marks an attach that reached the environment while the
// browser controller did not answer its health check, or answered that it is
// still starting.
type browserControlError struct{ error }

func (e browserControlError) Unwrap() error { return e.error }

var (
	// A controller that is merely starting gets this long before a manual
	// recheck restarts it.
	browserControlGrace = 10 * time.Second
	// A restarted controller restores tabs and extensions before it answers;
	// slow hosts need about a minute.
	browserControlRestartWait = 90 * time.Second
	browserControlPoll        = 2 * time.Second
)

// runManualSafetyCheck is the check started by hand. A browser controller
// that crashed half way or is stuck starting fails every check the same way,
// and a check alone never rebuilds it. Restart it once, wait until it answers,
// and only then check: a check started while it is still starting fails
// again. Automatic rechecks and the monitor never restart the browser.
func (s *Server) runManualSafetyCheck() error {
	s.mu.Lock()
	interruption := s.safety.interruption
	s.mu.Unlock()
	err := s.recoverBrowserControl()
	if err == nil {
		err = s.runSafetyCheck()
	}
	if interruption != nil && err != nil && !errors.Is(err, context.Canceled) {
		s.mu.Lock()
		if s.safety.interruption == interruption && !s.networkHeldLocked() && !s.closing {
			message := usererror.Display("检查联网条件", err, "请重新检测。").Error()
			s.recordInterruptionCheckLocked(interruption, diagnostics.Redact(message), time.Time{})
		}
		s.mu.Unlock()
	}
	return err
}

func (s *Server) recoverBrowserControl() error {
	return recoverBrowserControl(s.operationContext(), s.attach, s.restartGuestBrowser, s.setMessage)
}

// guestBrowserUnit is the isolated browser's unit (internal/cage/guest-services.sh).
const guestBrowserUnit = "browser-session.service"

// guestBrowserStack is that unit with the units it requires and the viewer.
const guestBrowserStack = "browser-display.service browser-window-manager.service " + guestBrowserUnit + " " + guestBrowserViewer

// restartGuestBrowserCommand restarts that unit; a test holds it to the names.
// A unit of its stack that failed too often in a row is refused a start until
// its failure is cleared (systemd StartLimit), as guest-start.sh does at every
// start (issue 1362). Restarting the browser starts the display and window
// units it requires, not the viewer, so the viewer is started on its own: a
// running one is left as it is. The restart succeeded with the browser; a
// viewer that does not start does not make it a failed restart.
const restartGuestBrowserCommand = "sudo -n systemctl reset-failed " + guestBrowserStack + " 2>/dev/null || true; sudo -n systemctl restart " + guestBrowserUnit + " && { sudo -n systemctl start " + guestBrowserViewer + " || true; }"

// guestBrowserViewer serves the browser's display to the workbench.
const guestBrowserViewer = "browser-web-viewer.service"

func (s *Server) restartGuestBrowser(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, err := s.guest(ctx, restartGuestBrowserCommand)
	return err
}

// recoverBrowserControl returns nil when the check may start, also when attach
// failed for a reason other than the browser: the check reports that itself.
func recoverBrowserControl(ctx context.Context, attach func() error, restart func(context.Context) error, notify func(string)) error {
	err := waitBrowserControl(ctx, attach, browserControlGrace)
	if !errors.As(err, new(browserControlError)) {
		return nil
	}
	diagnostics.Log("warn", "browser", "manual recheck: browser controller unavailable, restarting it once")
	notify("正在重启隔离浏览器…")
	if err := restart(ctx); err != nil {
		return usererror.Fail("重新检测", "原因是重启隔离浏览器失败（"+diagnostics.Redact(err.Error())+"）", "重启环境后再检测", err, usererror.ToolRestart)
	}
	if err := waitBrowserControl(ctx, attach, browserControlRestartWait); err != nil {
		if errors.As(err, new(browserControlError)) {
			return usererror.Fail("重新检测", "原因是隔离浏览器重启后仍未就绪（"+diagnostics.Redact(err.Error())+"）", "重启环境后再检测", err, usererror.ToolRestart)
		}
		return err
	}
	return nil
}

// waitBrowserControl polls attach until the browser controller answers, attach
// fails for another reason, or the wait ends.
func waitBrowserControl(ctx context.Context, attach func() error, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		err := attach()
		if err == nil || !errors.As(err, new(browserControlError)) || !time.Now().Before(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(browserControlPoll):
		}
	}
}
