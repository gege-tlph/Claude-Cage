package workbench

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// reopenFixture is a conversation whose terminal ended, in an environment
// whose control session answers (discoverWith) and whose SSH does not: the
// new terminal's process starts and soon ends by itself.
func reopenFixture(t *testing.T) (s *Server, guest *discoveringGuest, id, project string, ended *terminalSession) {
	t.Helper()
	s, id, project = metadataFixture(t)
	ended = s.terminals.get("fixture-terminal")
	guest = discoverWith(t, s)
	s.terminals.sessions = map[string]*terminalSession{ended.id: ended}
	t.Cleanup(s.terminals.close)
	if err := writePrivate(filepath.Join(s.profile, "environment.json"), map[string]string{"directory": project}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(s.instanceDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	return s, guest, id, project, ended
}

func recordedTerminal(t *testing.T, s *Server, id string) string {
	t.Helper()
	s.mobileCLI.mu.Lock()
	defer s.mobileCLI.mu.Unlock()
	record, err := s.mobileCLI.record(s.profile, id)
	if err != nil {
		t.Fatal(err)
	}
	return record.TerminalID
}

// The ended terminal stays listed while the next one is made, which takes
// seconds, and leaves once that one is there.
func TestReopenedConversationReplacesItsEndedTerminal(t *testing.T) {
	s, guest, id, project, ended := reopenFixture(t)
	asked := false
	guest.status = func(string) int {
		if s.terminals.get("fixture-terminal") != ended {
			t.Error("the ended terminal left before the new one was made")
		}
		asked = true
		return 0
	}
	terminal, err := s.createTerminal(terminalRequest{Workspace: project, Kind: "claude", sharedID: id})
	if err != nil {
		t.Fatal(err)
	}
	guest.mu.Lock()
	guest.status = nil
	guest.mu.Unlock()
	if !asked {
		t.Fatal("the environment was not asked for anything")
	}
	if terminal == ended || s.terminals.get(terminal.id) != terminal || terminal.summary()["cli_session_id"] != id {
		t.Fatalf("the conversation has no new terminal: %v", s.terminals.snapshot())
	}
	if s.terminals.get(ended.id) != nil || len(s.terminals.snapshot()) != 1 {
		t.Fatalf("the ended terminal is still listed: %v", s.terminals.snapshot())
	}
	if got := recordedTerminal(t, s, id); got != terminal.id {
		t.Fatalf("the conversation is recorded in %q", got)
	}
}

// A start that fails leaves the ended terminal, before the conversation's
// record names the next one and after; it is still the conversation's own:
// archiving closes it, and the next opening replaces it.
func TestFailedReopenKeepsTheEndedTerminal(t *testing.T) {
	for name, tc := range map[string]struct {
		status  int
		request context.Context // one the workbench no longer admits
	}{
		"the environment refuses":     {status: 1},
		"the workbench locks halfway": {request: context.Background()},
	} {
		for _, next := range []string{"archive", "open again"} {
			t.Run(name+", then "+next, func(t *testing.T) {
				s, guest, id, project, ended := reopenFixture(t)
				guest.status = func(string) int { return tc.status }
				_, err := s.createTerminal(terminalRequest{Workspace: project, Kind: "claude", sharedID: id, requestContext: tc.request})
				if err == nil || tc.request != nil && !errors.Is(err, errMobileLocked) {
					t.Fatalf("it was made: %v", err)
				}
				if s.terminals.get(ended.id) != ended || len(s.terminals.snapshot()) != 1 {
					t.Fatalf("listed after the failure: %v", s.terminals.snapshot())
				}
				if got := recordedTerminal(t, s, id); got != ended.id {
					t.Fatalf("the conversation is recorded in %q", got)
				}
				guest.mu.Lock()
				guest.status = nil
				guest.mu.Unlock()
				if next == "archive" {
					if err := s.setSessionArchived(id, true, nil); err != nil {
						t.Fatal(err)
					}
				} else if _, err := s.createTerminal(terminalRequest{Workspace: project, Kind: "claude", sharedID: id}); err != nil {
					t.Fatal(err)
				}
				if s.terminals.get(ended.id) != nil {
					t.Fatal("the ended terminal is still listed")
				}
			})
		}
	}
}

// The ended terminal about to leave takes no place: nothing else that ended
// is evicted for the one that replaces it.
func TestReopenedConversationEvictsNothingElse(t *testing.T) {
	var manager terminalManager
	t.Cleanup(manager.close)
	var sessions []*terminalSession
	for i := range terminalLimit {
		session := startControlledTerminal(t, &manager, nil, false, "claude")
		if i < 2 { // the oldest other one, then the conversation's
			_ = session.file.Close()
			awaitTerminalSignal(t, session.done)
		}
		sessions = append(sessions, session)
	}
	sessions[1].mu.Lock()
	sessions[1].sharedID = "conversation"
	sessions[1].mu.Unlock()
	reopened, _ := startControlledRequest(t, &manager, terminalRequest{sharedID: "conversation"}, "claude")
	manager.dismissConversation("conversation", reopened)
	for i, session := range sessions {
		if listed := manager.get(session.id) != nil; listed == (i == 1) {
			t.Errorf("terminal %d listed: %t", i, listed)
		}
	}
	if manager.get(reopened.id) != reopened || len(manager.snapshot()) != terminalLimit {
		t.Fatalf("listed: %v", manager.snapshot())
	}
	// Any other terminal still takes the oldest one's place.
	startControlledTerminal(t, &manager, nil, false, "shell")
	if manager.get(sessions[0].id) != nil {
		t.Fatal("nothing was evicted at the limit")
	}
}

// A page can still show a terminal that is already gone here; closing it is
// no failure.
func TestCloseTerminalAlreadyGone(t *testing.T) {
	s := testServer(t)
	if w := request(s, "DELETE", "/api/terminals/gone", s.origin, "", true); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body.String())
	}
}
