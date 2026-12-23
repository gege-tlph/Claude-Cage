package workbench

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/desktop"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// lockableApprovals asks as the served tools do. The system dialog answers
// "always allow" and counts.
func lockableApprovals(t *testing.T) (*Server, *hostApprovals, *atomic.Int32) {
	t.Helper()
	s := testServer(t)
	s.uiApprovals.grace = 50 * time.Millisecond
	approvals := s.hostToolsApprovals(t.Context())
	approvals.permissions = map[string][]string{}
	dialogs := &atomic.Int32{}
	approvals.ask = func(context.Context, string, string, bool) (desktop.Scope, bool) {
		dialogs.Add(1)
		return desktop.Always, true
	}
	return s, approvals, dialogs
}

func unlockTestAccount(s *Server) {
	s.account.mu.Lock()
	s.account.setKey(make([]byte, 32))
	s.account.mu.Unlock()
}

// While the account is locked a request that needs an answer is refused, in
// the window, in a remote client and in a system dialog alike. What the user
// always allows still runs, and after unlocking the questions come again.
func TestLockedAccountRefusesWhatNeedsAnAnswer(t *testing.T) {
	s, approvals, dialogs := lockableApprovals(t)
	approvals.remoteAsk = func(context.Context, remoteApprovalPrompt) (desktop.Scope, bool) {
		t.Error("a remote client was asked")
		return desktop.Once, true
	}
	requests := map[string]func() error{
		"command": func() error {
			return approvals.approve(t.Context(), hostbridge.CommandRequest{Command: "ls", Dir: "/p"})
		},
		"file": func() error {
			return approvals.approveFile(t.Context(), hostbridge.FileRequest{Tool: "read_local_file", Path: "/p/a", Summary: "/p/a"})
		},
		"plugin": func() error {
			return approvals.approveTool(t.Context(), hostbridge.ToolRequest{Plugin: "notes", Tool: "save", Arguments: "{}"})
		},
		"asked every time": func() error {
			return approvals.approveTool(t.Context(), hostbridge.ToolRequest{Plugin: workspaceControlPlugin, Tool: workspaceControlManageTool, Arguments: "{}"})
		},
	}
	if err := s.account.lockAccess(false); err != nil {
		t.Fatal(err)
	}
	for name, request := range requests {
		if err := request(); !errors.Is(err, errAccountLocked) || !strings.Contains(err.Error(), "locked") || !strings.Contains(err.Error(), "nothing was run") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if dialogs.Load() != 0 {
		t.Errorf("%d system dialogs", dialogs.Load())
	}
	if s.hostGrantStore().has(hostGrantPlugin + hostCommandsPlugin) {
		t.Error("something was allowed for good")
	}

	for _, plugin := range []string{hostCommandsPlugin, "notes", workspaceControlPlugin} {
		if err := s.hostGrantStore().grant(hostGrantPlugin+plugin, hostCommandsPermissions); err != nil {
			t.Fatal(err)
		}
	}
	for name, request := range requests {
		if err := request(); (err == nil) != (name != "asked every time") {
			t.Errorf("%s, always allowed: %v", name, err)
		}
	}
	for _, plugin := range []string{hostCommandsPlugin, "notes"} {
		if err := s.hostGrantStore().revokePlugin(plugin); err != nil {
			t.Fatal(err)
		}
	}
	approvals.remoteAsk = nil
	unlockTestAccount(s)
	if err := requests["command"](); err != nil || dialogs.Load() != 1 {
		t.Errorf("after unlocking: %v, %d system dialogs", err, dialogs.Load())
	}
}

// Locking ends the question in the window, and the ones behind it. The window
// going away with the lock does not bring up a system dialog. Signing in again
// while unlocked ends nothing.
func TestLockingEndsAQuestionInTheWindow(t *testing.T) {
	s, approvals, dialogs := lockableApprovals(t)
	events, closeWindow := s.uiApprovals.subscribe()
	defer closeWindow()
	results := make(chan error, 2)
	for range 2 {
		go func() {
			results <- approvals.approve(t.Context(), hostbridge.CommandRequest{Command: "ls", Dir: "/p"})
		}()
	}
	event := nextApprovalEvent(t, events, "request")
	for event.request.Queued != 1 {
		event = nextApprovalEvent(t, events, "request")
	}
	unlockTestAccount(s)
	time.Sleep(50 * time.Millisecond)
	select {
	case err := <-results:
		t.Fatalf("signing in ended the question: %v", err)
	default:
	}
	if err := s.account.lockAccess(false); err != nil {
		t.Fatal(err)
	}
	if resolved := nextApprovalEvent(t, events, "resolved").resolved; resolved.ID != event.request.ID {
		t.Errorf("resolved %+v", resolved)
	}
	closeWindow()
	for range 2 {
		if err := <-results; !errors.Is(err, errAccountLocked) {
			t.Error(err)
		}
	}
	if err := s.uiApprovals.respond(event.request.ID, desktop.Once); !errors.Is(err, errApprovalNotFound) {
		t.Errorf("answering afterwards: %v", err)
	}
	if dialogs.Load() != 0 {
		t.Errorf("%d system dialogs", dialogs.Load())
	}
}

// Locking takes a system dialog down, and an answer given to it all the same
// allows nothing, now or for good.
func TestLockingEndsASystemDialog(t *testing.T) {
	s, approvals, _ := lockableApprovals(t)
	shown := make(chan struct{})
	approvals.ask = func(ctx context.Context, _, _ string, _ bool) (desktop.Scope, bool) {
		close(shown)
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
			t.Error("the dialog stayed")
		}
		return desktop.Always, true
	}
	result := make(chan error, 1)
	go func() {
		result <- approvals.approve(t.Context(), hostbridge.CommandRequest{Command: "ls", Dir: "/p"})
	}()
	<-shown
	if err := s.account.lockAccess(false); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, errAccountLocked) {
		t.Error(err)
	}
	if s.hostGrantStore().has(hostGrantPlugin + hostCommandsPlugin) {
		t.Error("allowed for good")
	}
}

// Only an account that is there and locked counts: a computer trusted without
// a password and one with no account yet ask as before.
func TestQuestionsWithoutALock(t *testing.T) {
	for name, prepare := range map[string]func(*Server){
		"trusted computer": func(s *Server) { s.account.trustedSession = true },
		"no account":       func(s *Server) { s.account = &localAccount{path: s.account.path} },
		"no store":         func(s *Server) { s.account = nil },
	} {
		t.Run(name, func(t *testing.T) {
			s, approvals, dialogs := lockableApprovals(t)
			prepare(s)
			if err := approvals.approve(t.Context(), hostbridge.CommandRequest{Command: "ls", Dir: "/p"}); err != nil || dialogs.Load() != 1 {
				t.Errorf("%v, %d system dialogs", err, dialogs.Load())
			}
		})
	}
}
