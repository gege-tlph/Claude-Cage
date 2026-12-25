package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/desktop"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type hostToolsBearer struct{ token string }

func (b hostToolsBearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// servedHostTools serves host mode as startHostTools does, without the
// environment's end, to a client and a window. A system dialog fails the test.
func servedHostTools(t *testing.T, s *Server, dir string) (*mcp.ClientSession, *hostApprovals, <-chan uiApprovalEvent) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	calls, endCalls := context.WithCancelCause(ctx)
	approvals := s.hostToolsApprovals(calls)
	approvals.ask = func(context.Context, string, string, bool) (desktop.Scope, bool) {
		t.Error("a system dialog was shown")
		return desktop.Once, true
	}
	token, err := hostbridge.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	jobs := hostbridge.NewJobs()
	bridge, err := hostbridge.StartWithin(calls, token, hostbridge.Command{DefaultDir: func() string { return dir }, Approve: approvals.approve,
		ApproveFile: approvals.approveFile, Jobs: jobs, AllowAnyDir: true, ProtectedDirs: s.hostProtectedDirs})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	close(done)
	s.hostTools = &hostTools{bridge: bridge, jobs: jobs, serving: true, done: done, ctx: ctx, cancel: cancel, endCalls: endCalls}
	t.Cleanup(s.closeHostTools)
	events, stop := s.uiApprovals.subscribe()
	t.Cleanup(stop)
	session, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "1"}, nil).Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: "http://" + bridge.Addr(), HTTPClient: &http.Client{Transport: hostToolsBearer{token}}, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return session, approvals, events
}

// callHostCommand calls run_command; the channel gives the text of the answer.
func callHostCommand(session *mcp.ClientSession, command string) <-chan string {
	answer := make(chan string, 1)
	go func() {
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "run_command", Arguments: map[string]any{"command": command}})
		if err != nil {
			answer <- "error: " + err.Error()
			return
		}
		text, _ := json.Marshal(result.Content)
		answer <- string(text)
	}()
	return answer
}

func nextApprovalEvent(t *testing.T, events <-chan uiApprovalEvent, kind string) uiApprovalEvent {
	t.Helper()
	for {
		select {
		case event := <-events:
			if event.kind == kind {
				return event
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("no %s event", kind)
		}
	}
}

func awaitHostAnswer(t *testing.T, answer <-chan string) string {
	t.Helper()
	select {
	case text := <-answer:
		return text
	case <-time.After(20 * time.Second):
		t.Fatal("no answer")
		return ""
	}
}

// A question still open when the tools close leaves the window, with those
// waiting behind it, and answering it afterwards runs nothing.
func TestQuestionsEndWhenHostToolsClose(t *testing.T) {
	dir := t.TempDir()
	s := testServer(t)
	session, approvals, events := servedHostTools(t, s, dir)
	first := callHostCommand(session, "echo x > first.txt")
	id := nextApprovalEvent(t, events, "request").request.ID
	second := callHostCommand(session, "echo x > second.txt")
	// A plugin's page asks too, on a request the tools do not serve.
	page := make(chan error, 1)
	go func() {
		page <- approvals.approveTool(context.Background(), hostbridge.ToolRequest{Plugin: "notes", Tool: "save", Arguments: "{}", FromView: true})
	}()
	for nextApprovalEvent(t, events, "request").request.Queued != 2 {
	}
	started := time.Now()
	s.closeHostTools()
	if took := time.Since(started); took > 2*time.Second {
		t.Errorf("closing took %v", took)
	}
	if resolved := nextApprovalEvent(t, events, "resolved").resolved; resolved.ID != id {
		t.Errorf("resolved %+v", resolved)
	}
	if err := s.uiApprovals.respond(id, desktop.Once); !errors.Is(err, errApprovalNotFound) {
		t.Errorf("answering afterwards: %v", err)
	}
	for _, answer := range []<-chan string{first, second} {
		if text := awaitHostAnswer(t, answer); !strings.Contains(text, "nothing was run") || !strings.Contains(text, "turned off or started again") {
			t.Errorf("the caller read %s", text)
		}
	}
	if err := <-page; err == nil || !errors.Is(err, hostbridge.ErrToolsClosed) {
		t.Errorf("the page's call: %v", err)
	}
	if err := approvals.approve(context.Background(), hostbridge.CommandRequest{Command: "ls", Dir: dir}); err == nil {
		t.Error("allowed after the tools closed")
	}
	if names, _ := filepath.Glob(filepath.Join(dir, "*.txt")); len(names) != 0 {
		t.Errorf("ran: %v", names)
	}
}

// Taking back "always allow" ends the command it let run.
func TestTakingBackAlwaysAllowEndsTheRunningCommand(t *testing.T) {
	dir := t.TempDir()
	s := testServer(t)
	if err := s.hostGrantStore().grant(hostGrantPlugin+hostCommandsPlugin, hostCommandsPermissions); err != nil {
		t.Fatal(err)
	}
	session, _, _ := servedHostTools(t, s, dir)
	started, finished := filepath.Join(dir, "started"), filepath.Join(dir, "finished")
	command := "echo x > started; sleep 4; echo x > finished"
	if runtime.GOOS == "windows" {
		command = "echo x > started; Start-Sleep 4; echo x > finished"
	}
	answer := callHostCommand(session, command)
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the command did not start")
		}
	}
	if err := s.setHostPluginAlways(hostCommandsPlugin, "", false); err != nil {
		t.Fatal(err)
	}
	// Ending the command can take longer than closing waits for its answer.
	if text := awaitHostAnswer(t, answer); !strings.Contains(text, "stopped before it finished") && !strings.HasPrefix(text, "error: ") {
		t.Errorf("the caller read %s", text)
	}
	time.Sleep(4500 * time.Millisecond)
	if _, err := os.Stat(finished); err == nil {
		t.Fatal("the command ran to its end")
	}
}
