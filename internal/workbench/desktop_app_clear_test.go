package workbench

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// 清除数据 holds the application from the moment it is asked for: an
// opening in flight is canceled and its guest unit stopped before the clear
// runs, and no opening starts until the clear has ended.
func TestDesktopAppClearHoldsTheApplication(t *testing.T) {
	s := testServer(t)
	installTestDesktopAppPlugin(t, s, "codex-app", "codex", "Codex")
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var steps []string
	step := func(name string) {
		mu.Lock()
		steps = append(steps, name)
		mu.Unlock()
	}
	opened := make(chan struct{})
	s.desktopAppOpRunner = func(ctx context.Context, _ desktopAppTarget, action string) error {
		step(action)
		if action == "start" {
			close(opened)
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	const path = "/api/desktop-apps/codex-app/codex/"
	if w := request(s, "POST", path+"start", s.origin, "{}", true); w.Code != http.StatusOK {
		t.Fatalf("start: %d %s", w.Code, w.Body.String())
	}
	<-opened
	clearing, finish := make(chan struct{}), make(chan struct{})
	s.desktopAppRunner = func(_ context.Context, _ desktopAppTarget, action string) error {
		step(action)
		close(clearing)
		<-finish
		// Ends the job before the guest's clear, which needs the environment.
		return errors.New("fixture")
	}
	if w := request(s, "POST", path+"clear", s.origin, `{"data":true}`, true); w.Code != http.StatusOK {
		t.Fatalf("clear: %d %s", w.Code, w.Body.String())
	}
	select {
	case <-clearing:
	case <-time.After(5 * time.Second):
		t.Fatal("the clear did not run")
	}
	mu.Lock()
	got := strings.Join(steps, ",")
	mu.Unlock()
	if got != "start,abort,clear" {
		t.Fatalf("steps %s: the opening's unit was not stopped before the clear", got)
	}
	id := desktopAppInstance("codex-app", "codex")
	if op := s.desktopAppOps.snapshot(id); op.busy || op.failure != nil {
		t.Fatalf("the canceled opening left %+v", op)
	}
	// An opening asked for during the clear, outside the job queue's own
	// check, is refused by the hold.
	_, code, err := s.desktopAppOps.start(s, desktopAppTarget{id: id, app: hostbridge.DesktopApp{Title: "Codex"}}, "start", func(context.Context) error {
		t.Error("an opening ran beside the clear")
		return nil
	}, nil)
	if code != http.StatusConflict || err == nil || err.Error() != "正在清除 Codex 的数据，请稍候" {
		t.Fatalf("opening during the clear: %d %v", code, err)
	}
	close(finish)
	awaitJobIdle(t, &s.jobs)
	s.desktopAppOpRunner = func(context.Context, desktopAppTarget, string) error { return nil }
	if w := request(s, "POST", path+"start", s.origin, "{}", true); w.Code != http.StatusOK {
		t.Fatalf("start after the clear: %d %s", w.Code, w.Body.String())
	}
}

// The environment stopping cancels an opening without stopping its unit
// again: only a job on the application does.
func TestDesktopAppCancelAllDoesNotAbort(t *testing.T) {
	s := testServer(t)
	installTestDesktopAppPlugin(t, s, "codex-app", "codex", "Codex")
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	aborted := make(chan string, 2)
	opened := make(chan struct{})
	s.desktopAppOpRunner = func(ctx context.Context, _ desktopAppTarget, action string) error {
		if action == "abort" {
			aborted <- action
			return nil
		}
		close(opened)
		<-ctx.Done()
		return ctx.Err()
	}
	if w := request(s, "POST", "/api/desktop-apps/codex-app/codex/start", s.origin, "{}", true); w.Code != http.StatusOK {
		t.Fatalf("start: %d %s", w.Code, w.Body.String())
	}
	<-opened
	s.desktopAppOps.cancelAll()
	id := desktopAppInstance("codex-app", "codex")
	waitDesktopAppOp(t, s, id, func(op desktopAppOpStatus) bool { return !op.busy })
	select {
	case <-aborted:
		t.Fatal("the environment's stop stopped the unit on its own")
	default:
	}
}

// The clear script in the guest: it takes the opener's lock first, and
// every unit state but inactive and failed keeps the data.
func TestDesktopAppClearScriptWaitsForTheOpener(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	target := desktopAppTarget{plugin: "p", app: hostbridge.DesktopApp{ID: "a", Title: "A"}, id: "0123456789abcdef01234567"}.dataTarget()
	script, err := desktopAppDataScript(target, true, true)
	if err != nil {
		t.Fatal(err)
	}
	stubs := t.TempDir()
	for name, body := range map[string]string{
		"systemctl": "#!/bin/sh\nprintf '%s\\n' \"$TEST_STATE\"\n",
		"flock":     "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$HOME/flock-calls\"\ntest -z \"$TEST_LOCK_BUSY\"\n",
	} {
		if err := os.WriteFile(filepath.Join(stubs, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		state, busy, marker string
		cleared             bool
	}{
		{state: "inactive", cleared: true},
		{state: "failed", cleared: true},
		{state: "activating", marker: "desktop-app-running state=activating"},
		{state: "active", marker: "desktop-app-running state=active"},
		{state: "deactivating", marker: "desktop-app-running state=deactivating"},
		{state: "inactive", busy: "1", marker: "desktop-app-opening"},
	} {
		home := t.TempDir()
		input := filepath.Join(home, ".local", "share", "desktop-apps", target.unit[len("desktop-"):], "input")
		if err := os.MkdirAll(input, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(input, "state"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(bash, "-s")
		cmd.Stdin = strings.NewReader(script)
		cmd.Env = append(os.Environ(), "HOME="+home, "PATH="+stubs+string(os.PathListSeparator)+os.Getenv("PATH"), "TEST_STATE="+tc.state, "TEST_LOCK_BUSY="+tc.busy)
		out, err := cmd.CombinedOutput()
		_, statErr := os.Stat(input)
		if tc.cleared != os.IsNotExist(statErr) || (err == nil) != tc.cleared || !strings.Contains(string(out), tc.marker) {
			t.Fatalf("%s busy=%q: %v\n%s", tc.state, tc.busy, err, out)
		}
		calls, _ := os.ReadFile(filepath.Join(home, "flock-calls"))
		if strings.TrimSpace(string(calls)) != "-w 60 9" {
			t.Fatalf("%s: lock taken as %q", tc.state, calls)
		}
		if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(target.lock))); err != nil {
			t.Fatalf("%s: the opener's lock file: %v", tc.state, err)
		}
	}
	reading, err := desktopAppDataScript(target, false, false)
	if err != nil || strings.Contains(reading, "flock") {
		t.Fatalf("reading the sizes waits for the opener: %v\n%s", err, reading)
	}
	claude, err := desktopAppDataScript(claudeDesktopDataTarget(), true, true)
	if err != nil || strings.Contains(claude, "flock") || !strings.Contains(claude, "desktop-session.service") {
		t.Fatalf("Claude Desktop's clear: %v\n%s", err, claude)
	}
}

func TestDesktopAppClearFailureNamesTheState(t *testing.T) {
	cause := errors.New("exit status 1")
	for _, tc := range []struct{ text, reason, next string }{
		{"desktop-app-opening", "原因是 A 仍在打开（等待 60 秒未结束）", "关闭 A 后重试清除数据"},
		{"desktop-app-running state=activating", "原因是 A 正在打开", "关闭 A 后重试清除数据"},
		{"desktop-app-running state=deactivating", "原因是 A 正在关闭", "等关闭结束后重试清除数据"},
		{"desktop-app-running state=active", "原因是 A 正在运行", "关闭 A 后重试清除数据"},
	} {
		f, ok := usererror.AsFailure(desktopAppClearFailure("清除 A 的数据", "A", tc.text, cause))
		if !ok || f.Reason != tc.reason || f.Next != tc.next {
			t.Fatalf("%s: %+v", tc.text, f)
		}
	}
}
