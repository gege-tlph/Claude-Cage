package workbench

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/desktop"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// Ported from upstream 0a89cd51, 28fe7ad9, dda5db38 and 70de0628, with the
// system dialog's "always" argument and our request fields.

func TestHostApprovalPrefersWindowAndFallsBackToSystemDialog(t *testing.T) {
	var broker uiApprovalBroker
	broker.grace = 60 * time.Millisecond
	defer broker.close()

	var nativeAsked atomic.Int32
	approvals := newHostApprovals()
	approvals.allowAnyDir = true
	approvals.uiAsk, approvals.uiWait = broker.ask, broker.wait
	approvals.ask = func(context.Context, string, string, bool) (desktop.Scope, bool) {
		nativeAsked.Add(1)
		return desktop.Once, true
	}

	req := hostbridge.CommandRequest{Command: "wc -c", Stdin: "sample input", Env: map[string]string{"LANG": "fr_FR.UTF-8"}, TimeoutSeconds: 45, Timeout: 45 * time.Second, Background: true, Dir: "/p/game", Project: "/p/game", Shell: "zsh"}

	// Without a window, the system dialog asks at once.
	if err := approvals.approve(context.Background(), req); err != nil {
		t.Fatalf("fallback approve failed: %v", err)
	}
	if nativeAsked.Load() != 1 {
		t.Fatalf("expected 1 system dialog, got %d", nativeAsked.Load())
	}

	// With a window, the question goes there and never to the system dialog.
	events, unsub := broker.subscribe()
	defer unsub()

	done := make(chan error, 1)
	go func() {
		done <- approvals.approve(context.Background(), req)
	}()

	select {
	case ev := <-events:
		if ev.kind != "request" || ev.request == nil {
			t.Fatalf("unexpected event: %+v", ev)
		}
		got := ev.request
		if got.Kind != "command" || got.Target != "local" || got.Command != req.Command || got.Stdin != req.Stdin || !slices.Equal(got.Permissions, hostCommandsPermissions) ||
			got.Dir != req.Dir || got.Shell != hostbridge.ShellName("zsh") || got.ProjectName != "game" || !got.Background || got.TimeLimit != 45 || got.ForceAsk || got.Queued != 0 {
			t.Fatalf("unexpected request payload: %+v", got)
		}
		var options struct {
			Env            map[string]string `json:"env"`
			Background     bool              `json:"background"`
			TimeoutSeconds int               `json:"timeout_seconds"`
		}
		if err := json.Unmarshal([]byte(got.Options), &options); err != nil || !options.Background || options.TimeoutSeconds != 45 || options.Env["LANG"] != "fr_FR.UTF-8" {
			t.Fatalf("unexpected command options: %q (%v)", got.Options, err)
		}
		if err := broker.respond(got.ID, desktop.Once); err != nil {
			t.Fatalf("respond failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the window's request")
	}

	if err := <-done; err != nil {
		t.Fatalf("window approve failed: %v", err)
	}
	if nativeAsked.Load() != 1 {
		t.Fatalf("the system dialog was shown though the window answered: %d", nativeAsked.Load())
	}
}

// "Deny" in the window refuses that one call: the next one is asked about
// again.
func TestWindowDenyRefusesOnlyThatCall(t *testing.T) {
	var broker uiApprovalBroker
	defer broker.close()
	approvals := newHostApprovals()
	approvals.allowAnyDir = true
	approvals.grants = &hostGrants{path: filepath.Join(t.TempDir(), "host-grants.json")}
	approvals.uiAsk, approvals.uiWait = broker.ask, broker.wait
	approvals.ask = func(context.Context, string, string, bool) (desktop.Scope, bool) {
		t.Error("unexpected system dialog")
		return desktop.Deny, false
	}
	events, unsub := broker.subscribe()
	defer unsub()
	for range 2 {
		done := make(chan error, 1)
		go func() {
			done <- approvals.approve(context.Background(), hostbridge.CommandRequest{Command: "ls", Dir: "/p/a"})
		}()
		ev := <-events
		if err := broker.respond(ev.request.ID, desktop.Deny); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err == nil || !strings.Contains(err.Error(), "did not approve") {
			t.Fatalf("a refusal: %v", err)
		}
		if resolved := <-events; resolved.kind != "resolved" {
			t.Fatalf("expected resolved, got %+v", resolved)
		}
	}
	if _, err := os.Stat(approvals.grants.path); !os.IsNotExist(err) {
		t.Fatalf("a refusal was written down: %v", err)
	}
}

func TestUIApprovalBrokerForceAskRejectsAlways(t *testing.T) {
	var broker uiApprovalBroker
	defer broker.close()

	approvals := newHostApprovals()
	approvals.uiAsk = broker.ask
	approvals.ask = func(context.Context, string, string, bool) (desktop.Scope, bool) {
		t.Error("unexpected system dialog")
		return desktop.Deny, false
	}
	approvals.neverAlways["use-cage/workspace_manage_extension"] = true

	events, unsub := broker.subscribe()
	defer unsub()

	done := make(chan error, 1)
	go func() {
		done <- approvals.approveTool(context.Background(), hostbridge.ToolRequest{
			Plugin:    "use-cage",
			Tool:      "workspace_manage_extension",
			Arguments: `{"action":"reload"}`,
		})
	}()

	var id string
	select {
	case ev := <-events:
		if ev.kind != "request" || ev.request == nil || !ev.request.ForceAsk {
			t.Fatalf("expected ForceAsk request, got %+v", ev)
		}
		id = ev.request.ID
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ForceAsk request")
	}

	if err := broker.respond(id, desktop.Always); err != errApprovalAlwaysNotAllowed {
		t.Fatalf("expected errApprovalAlwaysNotAllowed, got %v", err)
	}
	if err := broker.respond(id, desktop.Once); err != nil {
		t.Fatalf("expected once to succeed after always rejected: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("approveTool failed: %v", err)
	}
}

func TestUIApprovalBrokerReconnectReplaysAndDisconnectFallsBack(t *testing.T) {
	var broker uiApprovalBroker
	broker.grace = 120 * time.Millisecond
	defer broker.close()

	// 1. Reconnect within grace period replays active prompt and succeeds.
	events1, unsub1 := broker.subscribe()
	resultCh := make(chan approvalReply, 1)
	go func() {
		scope, ok := broker.ask(context.Background(), uiApprovalRequest{Kind: "command", Target: "local", Command: "echo hi"})
		resultCh <- approvalReply{scope: scope, answered: ok}
	}()
	ev1 := <-events1
	if ev1.kind != "request" || ev1.request == nil {
		t.Fatalf("expected initial request, got %+v", ev1)
	}
	unsub1()

	time.Sleep(30 * time.Millisecond)
	events2, unsub2 := broker.subscribe()
	defer unsub2()
	ev2 := <-events2
	if ev2.kind != "request" || ev2.request == nil || ev2.request.ID != ev1.request.ID {
		t.Fatalf("expected replayed request %s, got %+v", ev1.request.ID, ev2)
	}
	if err := broker.respond(ev2.request.ID, desktop.Once); err != nil {
		t.Fatal(err)
	}
	got := <-resultCh
	if !got.answered || got.scope != desktop.Once {
		t.Fatalf("unexpected reply after reconnect: %+v", got)
	}
	unsub2()

	// 2. Permanent disconnect falls back (answered=false) after grace period.
	events3, unsub3 := broker.subscribe()
	go func() {
		scope, ok := broker.ask(context.Background(), uiApprovalRequest{Kind: "command", Target: "local", Command: "echo bye"})
		resultCh <- approvalReply{scope: scope, answered: ok}
	}()
	<-events3
	_, unsub4 := broker.subscribe()
	unsub3()
	unsub4()

	select {
	case got := <-resultCh:
		if got.answered || got.scope != desktop.Deny {
			t.Fatalf("expected disconnect fallback (Deny, false), got %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for disconnect fallback")
	}
}

func TestUIApprovalBrokerTimeoutResolvesWithoutFallback(t *testing.T) {
	var broker uiApprovalBroker
	defer broker.close()

	events, unsub := broker.subscribe()
	defer unsub()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()

	scope, answered := broker.ask(ctx, uiApprovalRequest{Kind: "command", Target: "local", Command: "sleep 1"})
	if !answered || scope != desktop.Deny {
		t.Fatalf("expected timeout to return (Deny, true), got (%v, %v)", scope, answered)
	}
	ev1 := <-events
	ev2 := <-events
	if ev1.kind != "request" || ev2.kind != "resolved" || ev2.resolved == nil || ev2.resolved.Reason != "expired" {
		t.Fatalf("expected request then expired resolved, got %+v then %+v", ev1, ev2)
	}
}

// The end of a question names the terminal whose session asked, by the ID the
// model gave the tool call: the call brings it as Claude Code sends it, and the
// terminal says which calls it made, here after the question came. A call no
// open terminal made names none.
func TestQuestionNamesTheTerminalThatAsked(t *testing.T) {
	s, approvals, _ := lockableApprovals(t)
	s.terminals.sessions = map[string]*terminalSession{
		"a1b2c3d4e5f60708": {id: "a1b2c3d4e5f60708", connectionID: "conn-1", kind: "claude"},
		"b1b2c3d4e5f60708": {id: "b1b2c3d4e5f60708", connectionID: "conn-2", kind: "claude", closed: true},
	}
	token, err := hostbridge.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bridge, err := hostbridge.Start(token, hostbridge.Command{AllowAnyDir: true, DefaultDir: func() string { return dir }, Approve: approvals.approve})
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	events, closeWindow := s.uiApprovals.subscribe()
	defer closeWindow()
	for _, call := range []struct{ name, meta, tab string }{
		{"an open terminal", `"_meta":{"claudecode/toolUseId":"toolu_1","progressToken":2},`, "terminal:a1b2c3d4e5f60708"},
		{"a closed terminal", `"_meta":{"claudecode/toolUseId":"toolu_2"},`, ""},
		{"not from a terminal", `"_meta":{"claudecode/toolUseId":"toolu_3"},`, ""},
		{"another client", "", ""},
	} {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+bridge.Addr(), strings.NewReader(
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{`+call.meta+`"name":"run_command","arguments":{"command":"ls"}}}`))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		request.Header.Set("MCP-Protocol-Version", "2025-06-18")
		answered := make(chan struct{})
		go func() {
			defer close(answered)
			if response, err := http.DefaultClient.Do(request); err == nil {
				response.Body.Close()
			}
		}()
		asked := nextApprovalEvent(t, events, "request").request
		s.dispatchGuestNotification(guestChannelEvent{ID: "conn-1:call:toolu_1", Event: "tool_call", Connection: "conn-1", ToolUseID: "toolu_1"})
		s.dispatchGuestNotification(guestChannelEvent{ID: "conn-2:call:toolu_2", Event: "tool_call", Connection: "conn-2", ToolUseID: "toolu_2"})
		if err := s.uiApprovals.respond(asked.ID, desktop.Deny); err != nil {
			t.Fatal(err)
		}
		if resolved := nextApprovalEvent(t, events, "resolved").resolved; resolved.ID != asked.ID || resolved.TabID != call.tab {
			t.Errorf("%s: %+v, want tab %q", call.name, resolved, call.tab)
		}
		<-answered
	}

	// Nobody answered in time.
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Millisecond)
	defer cancel()
	s.uiApprovals.ask(ctx, uiApprovalRequest{Kind: "command", Target: "local", Command: "ls", toolUse: "toolu_1"})
	resolved := nextApprovalEvent(t, events, "resolved").resolved
	if payload, err := json.Marshal(resolved); err != nil || resolved.Reason != "expired" || !strings.Contains(string(payload), `"tab_id":"terminal:a1b2c3d4e5f60708"`) {
		t.Errorf("expired: %s %v", payload, err)
	}
}

// The window shows how many requests wait behind the one it shows ("+N"),
// and is told again when that changes.
func TestUIApprovalBrokerCountsWaitingRequests(t *testing.T) {
	var broker uiApprovalBroker
	defer broker.close()
	events, unsub := broker.subscribe()
	defer unsub()

	first := broker.wait()
	reply := make(chan approvalReply, 1)
	go func() {
		scope, ok := broker.ask(context.Background(), uiApprovalRequest{Kind: "command", Target: "local", Command: "echo 1"})
		reply <- approvalReply{scope: scope, answered: ok}
	}()
	shown := <-events
	if shown.kind != "request" || shown.request.Queued != 0 {
		t.Fatalf("first request: %+v", shown.request)
	}
	second, third := broker.wait(), broker.wait()
	for want := 1; want <= 2; want++ {
		if ev := <-events; ev.kind != "request" || ev.request.ID != shown.request.ID || ev.request.Queued != want {
			t.Fatalf("after %d more: %+v", want, ev.request)
		}
	}
	third()
	if ev := <-events; ev.request.Queued != 1 {
		t.Fatalf("after one left: %+v", ev.request)
	}
	if err := broker.respond(shown.request.ID, desktop.Once); err != nil {
		t.Fatal(err)
	}
	first()
	second()
	if got := <-reply; !got.answered || got.scope != desktop.Once {
		t.Fatalf("reply %+v", got)
	}
}

func TestHostApprovalHTTPEndpointsRequireTrustedView(t *testing.T) {
	s := &Server{
		token:   "test-token-12345678901234567890123456789012",
		session: "test-session",
		origin:  "http://localhost:12345",
	}
	defer s.uiApprovals.close()

	// Untrusted request to SSE endpoint must be forbidden.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/host-tools/approvals/events", nil)
	s.hostApprovalEvents(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("untrusted SSE status = %d, want 403", rec.Code)
	}

	// Untrusted respond must be forbidden.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/host-tools/approvals/abc", bytes.NewBufferString(`{"scope":"once"}`))
	req.SetPathValue("id", "abc")
	s.hostApprovalRespond(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("untrusted respond status = %d, want 403", rec.Code)
	}

	// The host agent channel holds the trusted cookie too; it must not see or
	// answer a prompt.
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(method, "/api/client/approvals/abc", bytes.NewBufferString(`{"scope":"once"}`))
		req.SetPathValue("id", "abc")
		req.AddCookie(&http.Cookie{Name: s.cookieName() + "-desktop", Value: trustedViewProof(s.token)})
		req.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
		if method == http.MethodGet {
			s.hostApprovalEvents(rec, req)
		} else {
			s.hostApprovalRespond(rec, req)
		}
		if rec.Code != http.StatusForbidden {
			t.Fatalf("agent %s status = %d, want 403", method, rec.Code)
		}
	}
	// Agent routes count as the agent channel without the header too.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/agent/approvals/abc", bytes.NewBufferString(`{"scope":"once"}`))
	req.SetPathValue("id", "abc")
	req.AddCookie(&http.Cookie{Name: s.cookieName() + "-desktop", Value: trustedViewProof(s.token)})
	s.hostApprovalRespond(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("agent path status = %d, want 403", rec.Code)
	}

	// Trusted SSE + HTTP respond round-trip.
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/client/approvals/events", s.hostApprovalEvents)
	mux.HandleFunc("POST /api/client/approvals/{id}", s.hostApprovalRespond)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	streamCtx, cancelStream := context.WithCancel(context.Background())
	defer cancelStream()
	sseReq, err := http.NewRequestWithContext(streamCtx, http.MethodGet, ts.URL+"/api/client/approvals/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	cookie := &http.Cookie{Name: s.cookieName() + "-desktop", Value: trustedViewProof(s.token)}
	sseReq.AddCookie(cookie)

	resp, err := ts.Client().Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d, want 200", resp.StatusCode)
	}

	reader := bufio.NewReader(resp.Body)
	line, err := reader.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, ": connected") {
		t.Fatalf("expected connected comment, got %q (%v)", line, err)
	}
	_, _ = reader.ReadString('\n') // blank line

	replyCh := make(chan approvalReply, 1)
	go func() {
		scope, ok := s.uiApprovals.ask(context.Background(), uiApprovalRequest{
			Kind:        "tool",
			Target:      "remote_to_local",
			HostName:    "build-box",
			Plugin:      "unity",
			Tool:        "run_tests",
			Arguments:   `{"mode":"EditMode"}`,
			Permissions: []string{"commands"},
		})
		replyCh <- approvalReply{scope: scope, answered: ok}
	}()

	var eventName, dataLine string
	for {
		l, readErr := reader.ReadString('\n')
		if readErr != nil {
			t.Fatalf("reading SSE event: %v", readErr)
		}
		l = strings.TrimSpace(l)
		if l == "" && dataLine != "" {
			break
		}
		if v, ok := strings.CutPrefix(l, "event: "); ok {
			eventName = v
		}
		if v, ok := strings.CutPrefix(l, "data: "); ok {
			dataLine = v
		}
	}
	if eventName != "request" {
		t.Fatalf("event = %q, want request", eventName)
	}
	var gotReq uiApprovalRequest
	if err := json.Unmarshal([]byte(dataLine), &gotReq); err != nil {
		t.Fatalf("unmarshal SSE payload: %v", err)
	}
	if gotReq.ID == "" || gotReq.Plugin != "unity" || gotReq.Target != "remote_to_local" || gotReq.HostName != "build-box" {
		t.Fatalf("unexpected SSE payload: %+v", gotReq)
	}

	postReq, err := http.NewRequest(http.MethodPost, ts.URL+"/api/client/approvals/"+gotReq.ID, bytes.NewBufferString(`{"scope":"always"}`))
	if err != nil {
		t.Fatal(err)
	}
	postReq.Header.Set("Content-Type", "application/json")
	postReq.AddCookie(cookie)
	postResp, err := ts.Client().Do(postReq)
	if err != nil {
		t.Fatal(err)
	}
	defer postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK {
		t.Fatalf("respond status = %d, want 200", postResp.StatusCode)
	}

	got := <-replyCh
	if !got.answered || got.scope != desktop.Always {
		t.Fatalf("got reply %+v, want (Always, true)", got)
	}
}

// A host-mode file operation shows in the window with its path and the text
// it writes, each as it is; "always" is host mode's grant.
func TestHostFileApprovalUsesWindowAndRemembersGrant(t *testing.T) {
	a := newHostApprovals()
	a.allowAnyDir = true
	a.grants = &hostGrants{path: filepath.Join(t.TempDir(), "host-grants.json")}
	var gotReq uiApprovalRequest
	uiCalls, nativeCalls := 0, 0
	a.uiAsk = func(_ context.Context, req uiApprovalRequest) (desktop.Scope, bool) {
		uiCalls++
		gotReq = req
		return desktop.Always, true
	}
	a.ask = func(context.Context, string, string, bool) (desktop.Scope, bool) {
		nativeCalls++
		return desktop.Deny, true
	}

	req := hostbridge.FileRequest{
		Tool:    "edit_local_file",
		Path:    "/tmp/example.txt",
		Summary: "edit /tmp/example.txt (1 replacement(s), 1 -> 9 bytes)",
		OldText: "a",
		NewText: "b\r\nsecond",
		Bytes:   9,
		Write:   true,
	}
	if err := a.approveFile(context.Background(), req); err != nil {
		t.Fatalf("first approveFile: %v", err)
	}
	if uiCalls != 1 || nativeCalls != 0 {
		t.Fatalf("calls: ui=%d native=%d, want 1/0", uiCalls, nativeCalls)
	}
	if gotReq.Kind != "tool" || gotReq.Target != "local" || gotReq.Plugin != hostCommandsPlugin || gotReq.Tool != "edit_local_file" ||
		gotReq.Path != req.Path || gotReq.Summary != req.Summary || gotReq.OldText != "a" || gotReq.NewText != "b\nsecond" || gotReq.ForceAsk ||
		!slices.Equal(gotReq.Permissions, hostCommandsPermissions) {
		t.Fatalf("unexpected window request: %+v", gotReq)
	}
	// The computer-wide grant covers the next call.
	if err := a.approveFile(context.Background(), req); err != nil {
		t.Fatalf("second approveFile: %v", err)
	}
	if uiCalls != 1 || nativeCalls != 0 || !a.grants.allowed(hostGrantPlugin+hostCommandsPlugin, hostCommandsPermissions) {
		t.Fatalf("second call prompted again: ui=%d native=%d", uiCalls, nativeCalls)
	}
}

// A remote host's request is asked about in this computer's window first,
// named by this computer's record of the host; the system dialog is not
// shown while the window answers.
func TestRemoteRequestIsAskedInTheWindow(t *testing.T) {
	remote := testServer(t)
	session, cancel := startTestRemoteSession(t, remote, true)
	defer cancel()

	var broker uiApprovalBroker
	defer broker.close()
	events, unsub := broker.subscribe()
	defer unsub()
	clientCtx, stopClient := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		runRemoteApprovalClient(clientCtx, session, "prod-vps", remoteApprovalAsks{
			ui:   broker.ask,
			wait: broker.wait,
			native: func(context.Context, string, string, bool) (desktop.Scope, bool) {
				t.Error("unexpected system dialog")
				return desktop.Deny, false
			},
		})
	}()
	defer func() {
		stopClient()
		<-done
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !remote.remoteApprovals.connected() {
		if time.Now().After(deadline) {
			t.Fatal("remote approval channel did not connect")
		}
		time.Sleep(15 * time.Millisecond)
	}

	approvals := newHostApprovals()
	approvals.allowAnyDir = true
	approvals.remoteAsk = remote.remoteApprovals.ask
	approvals.grants = remote.hostGrantStore()
	approvals.ask = func(context.Context, string, string, bool) (desktop.Scope, bool) {
		t.Error("the remote host showed its own dialog")
		return desktop.Deny, false
	}
	result := make(chan error, 1)
	go func() {
		result <- approvals.approve(context.Background(), hostbridge.CommandRequest{Command: "git pull", Stdin: "y", Dir: "/srv/app", Project: "/srv/app"})
	}()
	ev := <-events
	if ev.kind != "request" || ev.request.Target != "remote" || ev.request.HostName != "prod-vps" || ev.request.Kind != "command" ||
		ev.request.Command != "git pull\n\n标准输入\ny" || ev.request.ProjectName != "app" || ev.request.ForceAsk {
		t.Fatalf("the window was asked about %+v", ev.request)
	}
	if err := broker.respond(ev.request.ID, desktop.Always); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	// "Always" is the remote host's own host-mode grant.
	if !remote.hostGrantStore().allowed(hostGrantPlugin+hostCommandsPlugin, hostCommandsPermissions) {
		t.Fatal("the remote host did not remember the answer")
	}
}

// A remote host using a plugin of this computer is asked about in this
// computer's window; "always" is that use's own grant, apart from this
// computer's use of the plugin.
func TestRemoteUseOfALocalPluginIsAskedInTheWindow(t *testing.T) {
	profile := t.TempDir()
	writeRemoteTestPlugin(t, filepath.Join(profile, "plugins"), "local-echo", "1.0.0", hostbridge.KindHost, []string{"network"}, nil, "")
	var window uiApprovalRequest
	m := &clientPluginBridgeManager{
		hostName: " dev-vps ",
		ask: func(context.Context, string, string, bool) (desktop.Scope, bool) {
			t.Error("unexpected system dialog")
			return desktop.Deny, false
		},
		uiAsk: func(_ context.Context, request uiApprovalRequest) (desktop.Scope, bool) {
			window = request
			return desktop.Always, true
		},
		grants: &hostGrants{path: filepath.Join(profile, "host-grants.json")},
	}
	approve := m.localApprove(hostbridge.Manifest{Name: "local-echo", Permissions: []string{"network"}})
	if err := approve(context.Background(), hostbridge.ToolRequest{Plugin: "local-echo", Tool: "echo", Arguments: `{"text":"hi"}`}); err != nil {
		t.Fatal(err)
	}
	if window.Target != "remote_to_local" || window.HostName != "dev-vps" || window.Plugin != "local-echo" || !slices.Equal(window.Permissions, []string{"network"}) {
		t.Fatalf("the window was asked about %+v", window)
	}
	if !m.grants.allowed(hostGrantRemotePlugin+"local-echo", []string{"network"}) || m.grants.allowed(hostGrantPlugin+"local-echo", nil) {
		t.Fatal("the answer was not remembered as the remote host's use")
	}
}
