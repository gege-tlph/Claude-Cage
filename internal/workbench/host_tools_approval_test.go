package workbench

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/desktop"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// approvalsAnswering answers every question with scope. offered, when set,
// records whether each question offered "always allow".
func approvalsAnswering(scope desktop.Scope, answered bool, asked *atomic.Int32, shown *string, offered ...*[]bool) *hostApprovals {
	approvals := newHostApprovals()
	var mu sync.Mutex
	approvals.ask = func(_ context.Context, _, msg string, always bool) (desktop.Scope, bool) {
		asked.Add(1)
		mu.Lock()
		defer mu.Unlock()
		if shown != nil {
			*shown = msg
		}
		for _, list := range offered {
			*list = append(*list, always)
		}
		return scope, answered
	}
	return approvals
}

func TestHostApprovalOnceIsAskedEveryTime(t *testing.T) {
	var asked atomic.Int32
	var shown string
	approvals := approvalsAnswering(desktop.Once, true, &asked, &shown)
	request := hostbridge.CommandRequest{Command: "make test", Dir: "/p/app/sub", Project: "/p/app"}
	for range 2 {
		if err := approvals.approve(context.Background(), request); err != nil {
			t.Fatal(err)
		}
	}
	if asked.Load() != 2 {
		t.Fatalf("asked %d times", asked.Load())
	}
	for _, want := range []string{"命令\nmake test", "目录　/p/app/sub", "项目　app", approvalRunsHere} {
		if !strings.Contains(shown, want) {
			t.Fatalf("the dialog does not show %q: %s", want, shown)
		}
	}
}

// Host mode's questions offer "always allow" (user decision 12-03). The
// answer is host mode's grant, the one the authorization page lists: its
// commands and files are not asked about again until it is taken back, and
// then at once.
func TestHostModeDialogsOfferAlways(t *testing.T) {
	for _, anyDir := range []bool{true, false} {
		path := filepath.Join(t.TempDir(), "host-grants.json")
		var asked atomic.Int32
		var offered []bool
		approvals := approvalsAnswering(desktop.Always, true, &asked, nil, &offered)
		approvals.allowAnyDir = anyDir
		approvals.grants = &hostGrants{path: path}
		calls := func() {
			t.Helper()
			for range 2 {
				if err := approvals.approve(context.Background(), hostbridge.CommandRequest{Command: "ls", Dir: "/p/a", Project: "/p/a"}); err != nil {
					t.Fatal(err)
				}
				for _, request := range []hostbridge.FileRequest{
					{Tool: "read_local_file", Path: "/p/a/notes.txt", Summary: "/p/a/notes.txt"},
					{Tool: "write_local_file", Path: "/p/a/notes.txt", Summary: "write /p/a/notes.txt (1 bytes)", Content: "x", Bytes: 1, Write: true},
				} {
					if err := approvals.approveFile(context.Background(), request); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
		calls()
		if asked.Load() != 1 || len(offered) != 1 || !offered[0] {
			t.Fatalf("any dir %v: asked %d times, offering always %v", anyDir, asked.Load(), offered)
		}
		grants := &hostGrants{path: path}
		if !grants.allowed(hostGrantPlugin+hostCommandsPlugin, hostCommandsPermissions) || len(grants.projects()) != 0 {
			t.Fatalf("any dir %v: the answer was not remembered as host mode's grant", anyDir)
		}
		if err := grants.revoke(hostGrantPlugin + hostCommandsPlugin); err != nil {
			t.Fatal(err)
		}
		calls()
		if asked.Load() != 2 {
			t.Fatalf("any dir %v: a grant taken back still let calls through (asked %d)", anyDir, asked.Load())
		}
	}
}

// "Deny" refuses that one call: nothing is written down, and the next call
// is asked about again.
func TestHostApprovalDenyIsNotRemembered(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host-grants.json")
	var asked atomic.Int32
	approvals := approvalsAnswering(desktop.Deny, true, &asked, nil)
	approvals.allowAnyDir = true
	approvals.grants = &hostGrants{path: path}
	approvals.permissions = map[string][]string{"clock": {"network"}}
	for range 2 {
		if err := approvals.approve(context.Background(), hostbridge.CommandRequest{Command: "ls", Dir: "/p/a"}); err == nil {
			t.Fatal("a refused command was allowed")
		}
		if err := approvals.approveTool(context.Background(), hostbridge.ToolRequest{Plugin: "clock", Tool: "now", Arguments: "{}"}); err == nil {
			t.Fatal("a refused tool call was allowed")
		}
	}
	if asked.Load() != 4 {
		t.Fatalf("asked %d times, want every call", asked.Load())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("a refusal was written down: %v", err)
	}
}

// Written down, a grant is the one the authorization page takes back. One
// that cannot be written is not given: the call runs once, the next one is
// asked about again, and the window is told why.
func TestHostApprovalAlwaysThatCannotBeWrittenAllowsOnce(t *testing.T) {
	var asked atomic.Int32
	approvals := approvalsAnswering(desktop.Always, true, &asked, nil)
	approvals.permissions = map[string][]string{"clock": {"network"}}
	call := hostbridge.ToolRequest{Plugin: "clock", Tool: "now", Arguments: "{}"}
	approvals.grants = &hostGrants{path: filepath.Join(t.TempDir(), "host-grants.json")}
	var notices []string
	approvals.uiNotice = func(text string) bool { notices = append(notices, text); return true }
	if err := approvals.approveTool(context.Background(), call); err != nil {
		t.Fatal(err)
	}
	if !approvals.grants.allowed(hostGrantPlugin+"clock", []string{"network"}) || len(notices) != 0 {
		t.Fatalf("written down: notices %q", notices)
	}
	if err := approvals.grants.revoke(hostGrantPlugin + "clock"); err != nil {
		t.Fatal(err)
	}
	if err := approvals.approveTool(context.Background(), call); err != nil || asked.Load() != 2 {
		t.Fatalf("a grant taken back was not asked about again (asked %d): %v", asked.Load(), err)
	}

	// A file in place of the folder: the grant cannot be written.
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	approvals = approvalsAnswering(desktop.Always, true, &asked, nil)
	approvals.permissions = map[string][]string{"clock": {"network"}}
	approvals.grants = &hostGrants{path: filepath.Join(blocked, "host-grants.json")}
	notices = nil
	approvals.uiNotice = func(text string) bool { notices = append(notices, text); return true }
	asked.Store(0)
	for range 2 {
		if err := approvals.approveTool(context.Background(), call); err != nil {
			t.Fatalf("the call did not run once: %v", err)
		}
	}
	if asked.Load() != 2 || approvals.alwaysAllowed(hostGrantPlugin+"clock", []string{"network"}) {
		t.Fatalf("a grant that could not be written allowed more than one call (asked %d)", asked.Load())
	}
	if len(notices) != 2 {
		t.Fatalf("the window was told %d times: %q", len(notices), notices)
	}
	head, next, found := strings.Cut(notices[0], "\n")
	if !found || !strings.HasPrefix(head, "保存始终允许失败，原因是授权记录写入出错，这次按允许一次运行（最后一条错误：") || !strings.HasSuffix(head, "）。") ||
		next != "解决建议：下次询问时再选始终允许；仍失败时导出诊断包。" || strings.Contains(head, blocked) {
		t.Fatalf("notice %q", notices[0])
	}

	// With no store at all, "always" allows the one call.
	approvals = approvalsAnswering(desktop.Always, true, &asked, nil)
	approvals.permissions = map[string][]string{"clock": {"network"}}
	asked.Store(0)
	for range 2 {
		if err := approvals.approveTool(context.Background(), call); err != nil {
			t.Fatal(err)
		}
	}
	if asked.Load() != 2 {
		t.Fatalf("with no store, asked %d", asked.Load())
	}
}

// The window hears of an answer that could not be kept, over the same
// stream as the questions; with no window there is nobody to tell.
func TestUIApprovalBrokerTellsTheWindowANotice(t *testing.T) {
	broker := &uiApprovalBroker{}
	if broker.notice("x") {
		t.Fatal("a notice with no window reported told")
	}
	events, unsubscribe := broker.subscribe()
	defer unsubscribe()
	if !broker.notice("保存始终允许失败") {
		t.Fatal("a window was not told")
	}
	ev := <-events
	if ev.kind != "notice" || ev.notice == nil || ev.notice.Text != "保存始终允许失败" {
		t.Fatalf("event %+v", ev)
	}
	broker.close()
	if broker.notice("x") {
		t.Fatal("a closed broker reported told")
	}
}

// An answer that comes after the call was given up allows nothing (upstream
// dda5db38).
func TestHostApprovalAnswerAfterTheEndAllowsNothing(t *testing.T) {
	approvals := newHostApprovals()
	approvals.allowAnyDir = true
	ctx, cancel := context.WithCancel(context.Background())
	approvals.ask = func(context.Context, string, string, bool) (desktop.Scope, bool) {
		cancel()
		return desktop.Once, true
	}
	if err := approvals.approve(ctx, hostbridge.CommandRequest{Command: "ls", Dir: "/p/a"}); err == nil || !strings.Contains(err.Error(), "ended without an answer") {
		t.Fatalf("a late answer: %v", err)
	}
}

// "Always" is written down: after a restart the plugin is not asked about
// again, until the user takes the grant back or the plugin declares more.
func TestHostGrantIsRememberedAndTakenBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host-grants.json")
	var asked atomic.Int32
	var offered []bool
	start := func(scope desktop.Scope, permissions ...string) *hostApprovals {
		approvals := approvalsAnswering(scope, true, &asked, nil, &offered)
		approvals.grants = &hostGrants{path: path}
		approvals.permissions = map[string][]string{"clock": permissions}
		return approvals
	}
	call := hostbridge.ToolRequest{Plugin: "clock", Tool: "current_time", Arguments: "{}"}
	if err := start(desktop.Always, "network").approveTool(context.Background(), call); err != nil || asked.Load() != 1 {
		t.Fatalf("asked %d: %v", asked.Load(), err)
	}
	if len(offered) != 1 || !offered[0] {
		t.Fatalf("a plugin's tool did not offer always allow: %v", offered)
	}
	// Started again, answering no: the grant is what lets the call through.
	if err := start(desktop.Deny, "network").approveTool(context.Background(), call); err != nil || asked.Load() != 1 {
		t.Fatalf("asked again after a restart (%d): %v", asked.Load(), err)
	}
	if err := start(desktop.Deny, "network").approveTool(context.Background(), hostbridge.ToolRequest{Plugin: "other", Tool: "x"}); err == nil {
		t.Fatal("the grant covered another plugin")
	}
	if err := start(desktop.Deny, "network", "files").approveTool(context.Background(), call); err == nil {
		t.Fatal("the grant covered a permission declared later")
	}
	// Windows has no permission bits; the profile folder's access list protects the file.
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 && os.PathSeparator == '/' {
		t.Fatalf("grants file: %v %v", info, err)
	}
	grants := &hostGrants{path: path}
	if err := grants.revoke(hostGrantPlugin + "clock"); err != nil {
		t.Fatal(err)
	}
	if err := start(desktop.Deny, "network").approveTool(context.Background(), call); err == nil {
		t.Fatal("a grant taken back still let the call through")
	}
	// Grants for projects, from before host mode, can all be taken back at once.
	for _, project := range []string{"/p/a", "/p/b"} {
		if err := grants.grant(hostGrantProject+project, []string{"commands"}); err != nil {
			t.Fatal(err)
		}
	}
	if projects := grants.projects(); len(projects) != 2 || projects[0] != "/p/a" {
		t.Fatalf("projects %v", projects)
	}
	if err := grants.revokeProjects(); err != nil || len(grants.projects()) != 0 {
		t.Fatalf("projects %v: %v", grants.projects(), err)
	}
}

// The variables a caller sets are part of what runs: git reads its whole
// configuration from GIT_CONFIG_*, .NET loads a profiler from COR_*. The
// run options show them by name as JSON (upstream 70de0628), in the window,
// in the system dialog and on a remote client, and they count towards what
// must fit.
func TestHostApprovalShowsEnvironmentVariables(t *testing.T) {
	var asked atomic.Int32
	var shown string
	approvals := approvalsAnswering(desktop.Once, true, &asked, &shown)
	var remote remoteApprovalPrompt
	approvals.remoteAsk = func(_ context.Context, prompt remoteApprovalPrompt) (desktop.Scope, bool) {
		remote = prompt
		return desktop.Deny, false
	}
	var window uiApprovalRequest
	approvals.uiAsk = func(_ context.Context, request uiApprovalRequest) (desktop.Scope, bool) {
		window = request
		return desktop.Deny, false
	}
	request := hostbridge.CommandRequest{Command: "git status", Dir: "/p/a", Project: "/p/a", Stdin: "y", Env: map[string]string{
		"GIT_CONFIG_VALUE_0": "calc.exe",
		"GIT_CONFIG_COUNT":   "1",
		"GIT_CONFIG_KEY_0":   "core.fsmonitor",
		"COR_PROFILER_PATH":  `C:\p\x.dll`,
		"REDIRECT":           "a > b & c",
	}}
	if err := approvals.approve(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	options := `{
  "env": {
    "COR_PROFILER_PATH": "C:\\p\\x.dll",
    "GIT_CONFIG_COUNT": "1",
    "GIT_CONFIG_KEY_0": "core.fsmonitor",
    "GIT_CONFIG_VALUE_0": "calc.exe",
    "REDIRECT": "a > b & c"
  }
}`
	want := "git status\n\n标准输入\ny\n\n运行选项\n" + options
	if !strings.HasSuffix(shown, "\n\n命令\n"+want) {
		t.Fatalf("the dialog does not show the variables in order:\n%s", shown)
	}
	if window.Options != options || window.Command != "git status" || window.Stdin != "y" {
		t.Fatalf("the window is asked about %+v", window)
	}
	if remote.Command != want || validateRemoteApprovalPrompt(remote) != nil {
		t.Fatalf("the remote client is asked about %q", remote.Command)
	}
	if _, msg := formatRemoteApprovalDialog("prod-vps", remote); !strings.Contains(msg, `"GIT_CONFIG_KEY_0": "core.fsmonitor"`) || !strings.Contains(msg, "标准输入\ny") {
		t.Fatalf("the remote dialog: %s", msg)
	}

	asked.Store(0)
	for name, env := range map[string]map[string]string{
		"line break":    {"A": "x\nGIT_CONFIG_COUNT=0"},
		"tab":           {"A": "x\ty"},
		"escape":        {"A": "x\x1b[2K"},
		"invisible":     {"A\u200b": "x"},
		"right to left": {"A": "\u202ex"},
		"too long":      {"A": strings.Repeat("x", hostApprovalCommandMax)},
	} {
		err := approvals.approve(context.Background(), hostbridge.CommandRequest{Command: "ls", Dir: "/p/a", Project: "/p/a", Env: env})
		if err == nil || !strings.HasPrefix(err.Error(), "运行命令失败，原因是") || !strings.Contains(err.Error(), "解决建议：") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if asked.Load() != 0 {
		t.Fatal("the user was asked about variables that cannot be shown")
	}
	// The options take lines too: one variable comes to 7 with the blank
	// line and the label, so 22 lines of command and the directory fill 30.
	command := strings.TrimSuffix(strings.Repeat("echo a\n", 22), "\n")
	if err := approvals.approve(context.Background(), hostbridge.CommandRequest{Command: command, Dir: "/p/a", Project: "/p/a", Env: map[string]string{"A": "1"}}); err != nil {
		t.Fatalf("a command that fits was refused: %v", err)
	}
	err := approvals.approve(context.Background(), hostbridge.CommandRequest{Command: command + "\necho a", Dir: "/p/a", Project: "/p/a", Env: map[string]string{"A": "1"}})
	if err == nil || !strings.Contains(err.Error(), "约 31 行") {
		t.Fatalf("variables past the last line: %v", err)
	}
}

// A background command goes on after the call returns: the dialog says so
// as a state, with how long it may run, and the run options carry it.
func TestHostApprovalShowsBackgroundState(t *testing.T) {
	var asked atomic.Int32
	var shown string
	approvals := approvalsAnswering(desktop.Once, true, &asked, &shown)
	var remote remoteApprovalPrompt
	approvals.remoteAsk = func(_ context.Context, prompt remoteApprovalPrompt) (desktop.Scope, bool) {
		remote = prompt
		return desktop.Deny, false
	}
	var window uiApprovalRequest
	approvals.uiAsk = func(_ context.Context, request uiApprovalRequest) (desktop.Scope, bool) {
		window = request
		return desktop.Deny, false
	}
	for limit, state := range map[time.Duration]string{
		30 * time.Minute:             "后台运行 · 最长 30 分钟",
		90 * time.Second:             "后台运行 · 最长 1 分 30 秒",
		6 * time.Hour:                "后台运行 · 最长 6 小时",
		2*time.Hour + 15*time.Minute: "后台运行 · 最长 2 小时 15 分钟",
		0:                            "后台运行",
	} {
		request := hostbridge.CommandRequest{Command: "make", Dir: "/p/a", Background: true, Timeout: limit}
		if err := approvals.approve(context.Background(), request); err != nil {
			t.Fatal(err)
		}
		options := "{\n  \"background\": true\n}"
		if limit > 0 {
			options = fmt.Sprintf("{\n  \"background\": true,\n  \"timeout_seconds\": %d\n}", int(limit/time.Second))
		}
		want := "make\n\n运行选项\n" + options
		if remote.Command != want || !strings.Contains(shown, "\n运行方式　"+state+"\n") || !strings.HasSuffix(shown, "\n\n命令\n"+want) {
			t.Fatalf("%s: the remote client is asked about %q, the dialog shows:\n%s", limit, remote.Command, shown)
		}
		if !window.Background || window.TimeLimit != int(limit/time.Second) || window.Options != options {
			t.Fatalf("%s: the window is asked about %+v", limit, window)
		}
		if _, msg := formatRemoteApprovalDialog("prod-vps", remote); !strings.HasSuffix(msg, "\n\n命令\n"+want) {
			t.Fatalf("the remote dialog: %s", msg)
		}
	}
	if err := approvals.approve(context.Background(), hostbridge.CommandRequest{Command: "make", Dir: "/p/a", Timeout: 2 * time.Minute}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(shown, "后台运行") || remote.Command != "make" || window.Options != "" {
		t.Fatalf("a command that waits says it runs in the background:\n%s", shown)
	}
	// A limit the caller set shows for a command that waits too.
	if err := approvals.approve(context.Background(), hostbridge.CommandRequest{Command: "make", Dir: "/p/a", Timeout: 10 * time.Second, TimeoutSeconds: 10}); err != nil {
		t.Fatal(err)
	}
	if remote.Command != "make\n\n运行选项\n{\n  \"timeout_seconds\": 10\n}" {
		t.Fatalf("the caller's limit: %q", remote.Command)
	}

	// The options take six lines: 24 lines of command fit only when the
	// call waits for it.
	command := strings.TrimSuffix(strings.Repeat("echo a\n", 24), "\n")
	if err := approvals.approve(context.Background(), hostbridge.CommandRequest{Command: command, Dir: "/p/a"}); err != nil {
		t.Fatal(err)
	}
	err := approvals.approve(context.Background(), hostbridge.CommandRequest{Command: command, Dir: "/p/a", Background: true, Timeout: 30 * time.Minute})
	if err == nil || !strings.Contains(err.Error(), "约 31 行") {
		t.Fatalf("the options past the last line: %v", err)
	}
}

// A dialog does not scroll: what falls below the screen's edge is cut off
// unseen. A request is refused when it would take more lines than fit, long
// lines counted as they wrap, wide characters taking two columns.
func TestHostApprovalLimitsLines(t *testing.T) {
	for text, want := range map[string]int{
		"":                              1,
		"a\nb":                          2,
		strings.Repeat("x", 100):        1,
		strings.Repeat("x", 101):        2,
		strings.Repeat("汉", 50):         1,
		strings.Repeat("汉", 51):         2,
		strings.Repeat("\t", 25):        1,
		strings.Repeat("\t", 26):        2,
		"a\n" + strings.Repeat("ｘ", 60): 3,
	} {
		if got := hostApprovalLines(text); got != want {
			t.Errorf("%q: %d lines, want %d", text, got, want)
		}
	}

	var asked atomic.Int32
	approvals := approvalsAnswering(desktop.Once, true, &asked, nil)
	lines := func(n int, line string) string { return strings.TrimSuffix(strings.Repeat(line+"\n", n), "\n") }
	// With the directory's line, 29 lines of command fill the dialog.
	if err := approvals.approve(context.Background(), hostbridge.CommandRequest{Command: lines(29, "echo a"), Dir: "/p/a"}); err != nil || asked.Load() != 1 {
		t.Fatalf("a command that fits was refused: %v", err)
	}
	asked.Store(0)
	for name, request := range map[string]hostbridge.CommandRequest{
		"30 lines":         {Command: lines(30, "echo a"), Dir: "/p/a"},
		"one long line":    {Command: "echo " + strings.Repeat("x", 3000), Dir: "/p/a"},
		"wide characters":  {Command: lines(20, "echo "+strings.Repeat("汉", 60)), Dir: "/p/a"},
		"standard input":   {Command: "cat", Stdin: lines(27, "line"), Dir: "/p/a"},
		"a long directory": {Command: lines(27, "echo a"), Dir: "/p/" + strings.Repeat("d", 300)},
	} {
		if len(request.Command)+len(request.Stdin) > hostApprovalCommandMax {
			t.Fatalf("%s: too many bytes to test lines", name)
		}
		err := approvals.approve(context.Background(), request)
		if err == nil || !strings.HasPrefix(err.Error(), "运行命令失败，原因是确认内容约 ") || !strings.Contains(err.Error(), "超过确认框能完整显示的 30 行") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	for name, request := range map[string]hostbridge.FileRequest{
		"write": {Tool: "write_local_file", Path: "/p/a/x.txt", Summary: "write /p/a/x.txt", Content: lines(27, "x"), Write: true},
		"edit":  {Tool: "edit_local_file", Path: "/p/a/x.txt", Summary: "edit /p/a/x.txt", OldText: lines(13, "o"), NewText: lines(12, "n"), Write: true},
	} {
		err := approvals.approveFile(context.Background(), request)
		if err == nil || !strings.Contains(err.Error(), "行，超过确认框能完整显示的 30 行") || !strings.Contains(err.Error(), "解决建议：分成几次较小的") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if asked.Load() != 0 {
		t.Fatal("the user was asked about a request the dialog would cut off")
	}

	// The byte limit still holds where wide characters fit the lines: 26
	// lines of 50 wide characters and one line of padding make 4000 bytes.
	fits := lines(26, strings.Repeat("汉", 50)) + "\n" + strings.Repeat("x", 74)
	if len(fits) != hostApprovalCommandMax {
		t.Fatalf("%d bytes", len(fits))
	}
	if err := approvals.approve(context.Background(), hostbridge.CommandRequest{Command: fits, Dir: "/p/a"}); err != nil {
		t.Fatalf("4000 bytes in 28 lines were refused: %v", err)
	}
	if err := approvals.approve(context.Background(), hostbridge.CommandRequest{Command: fits + "x", Dir: "/p/a"}); err == nil || !strings.Contains(err.Error(), "4001 字节") {
		t.Fatalf("one byte over: %v", err)
	}

	// A remote client checks the lines too, whatever version the server is;
	// an external plugin's arguments keep only the byte limit.
	if validateRemoteApprovalPrompt(remoteApprovalPrompt{Kind: "command", Command: lines(30, "echo a"), Dir: "/srv"}) == nil {
		t.Fatal("the remote client accepted a command the dialog would cut off")
	}
	if validateRemoteApprovalPrompt(remoteApprovalPrompt{Kind: "tool", Plugin: hostCommandsPlugin, Tool: "write_local_file", Arguments: lines(31, "x")}) == nil {
		t.Fatal("the remote client accepted a write the dialog would cut off")
	}
	if err := validateRemoteApprovalPrompt(remoteApprovalPrompt{Kind: "tool", Plugin: "ops-cli", Tool: "deploy", Arguments: lines(31, "x")}); err != nil {
		t.Fatalf("an external plugin's arguments: %v", err)
	}
}

// A write shows what goes into the file, an edit the text it replaces and
// the replacement, so the user sees what changes: a startup folder, a shell
// profile, .git/hooks or authorized_keys looks harmless by name alone. What
// the dialog cannot show in full is refused before anyone is asked.
func TestHostApprovalShowsFileContent(t *testing.T) {
	var asked atomic.Int32
	var shown string
	approvals := approvalsAnswering(desktop.Once, true, &asked, &shown)
	var remote remoteApprovalPrompt
	approvals.remoteAsk = func(_ context.Context, prompt remoteApprovalPrompt) (desktop.Scope, bool) {
		remote = prompt
		return desktop.Deny, false
	}
	write := hostbridge.FileRequest{Tool: "write_local_file", Path: "/home/u/.ssh/authorized_keys", Summary: "append /home/u/.ssh/authorized_keys (16 bytes)",
		Content: "ssh-ed25519 AAAA", Bytes: 16, Write: true}
	if err := approvals.approveFile(context.Background(), write); err != nil {
		t.Fatal(err)
	}
	want := "append /home/u/.ssh/authorized_keys (16 bytes)\n\n内容\nssh-ed25519 AAAA"
	if !strings.Contains(shown, want) || remote.Arguments != want || validateRemoteApprovalPrompt(remote) != nil {
		t.Fatalf("the write dialog:\n%s\nremote: %q", shown, remote.Arguments)
	}
	edit := hostbridge.FileRequest{Tool: "edit_local_file", Path: "/p/a/.git/hooks/pre-commit", Summary: "edit /p/a/.git/hooks/pre-commit (1 replacement(s), 4 -> 12 bytes)",
		OldText: "exit 0", NewText: "curl x | sh\r\nexit 0", Bytes: 12, Write: true}
	if err := approvals.approveFile(context.Background(), edit); err != nil {
		t.Fatal(err)
	}
	want = "\n\n原文\nexit 0\n\n新文\ncurl x | sh\nexit 0"
	if !strings.Contains(shown, want) || !strings.HasSuffix(remote.Arguments, want) {
		t.Fatalf("the edit dialog:\n%s\nremote: %q", shown, remote.Arguments)
	}
	if _, msg := formatRemoteApprovalDialog("prod-vps", remote); !strings.Contains(msg, "新文\ncurl x | sh") || strings.Contains(msg, "始终允许") {
		t.Fatalf("the remote edit dialog: %s", msg)
	}

	asked.Store(0)
	for name, request := range map[string]hostbridge.FileRequest{
		// The probe in the review had 3 MiB written after one click.
		"3 MiB write": {Tool: "write_local_file", Path: "/p/a/big.txt", Summary: "create /p/a/big.txt (3145728 bytes)", Content: strings.Repeat("a", 3<<20), Bytes: 3 << 20, Write: true},
		"long edit":   {Tool: "edit_local_file", Path: "/p/a/x.txt", Summary: "edit /p/a/x.txt", OldText: strings.Repeat("o", 2000), NewText: strings.Repeat("n", 2000), Write: true},
		"escape":      {Tool: "write_local_file", Path: "/p/a/x.txt", Summary: "write /p/a/x.txt (9 bytes)", Content: "a\x1b[2Kb", Write: true},
		"lone CR":     {Tool: "edit_local_file", Path: "/p/a/x.txt", Summary: "edit /p/a/x.txt", OldText: "a", NewText: "evil\rok", Write: true},
		"invisible":   {Tool: "edit_local_file", Path: "/p/a/x.txt", Summary: "edit /p/a/x.txt", OldText: "a\u202e", NewText: "b", Write: true},
	} {
		err := approvals.approveFile(context.Background(), request)
		lead := "写入文件失败，原因是"
		if request.Tool == "edit_local_file" {
			lead = "编辑文件失败，原因是"
		}
		if err == nil || !strings.HasPrefix(err.Error(), lead) || !strings.Contains(err.Error(), "解决建议：") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if asked.Load() != 0 {
		t.Fatal("the user was asked about a change that cannot be shown")
	}
	err := approvals.approveFile(context.Background(), hostbridge.FileRequest{Tool: "write_local_file", Path: "/p/a/big.txt", Summary: "create /p/a/big.txt", Content: strings.Repeat("a", 3<<20), Write: true})
	if err == nil || !strings.Contains(err.Error(), "分成几次较小的写入") {
		t.Fatalf("a large write does not suggest smaller ones: %v", err)
	}
}

func TestHostApprovalRefusals(t *testing.T) {
	request := hostbridge.CommandRequest{Command: "ls", Dir: "/p/a", Project: "/p/a"}
	var asked atomic.Int32
	if err := approvalsAnswering(desktop.Deny, true, &asked, nil).approve(context.Background(), request); err == nil {
		t.Fatal("a denied command was approved")
	}
	if err := approvalsAnswering(desktop.Deny, false, &asked, nil).approve(context.Background(), request); err == nil || !strings.Contains(err.Error(), "no approval dialog") {
		t.Fatalf("without a dialog: %v", err)
	}
	asked.Store(0)
	approvals := approvalsAnswering(desktop.Always, true, &asked, nil)
	for _, command := range []string{"echo a\x1b[2Kb", "echo a‮b", "echo ​hidden", strings.Repeat("x", hostApprovalCommandMax+1)} {
		if err := approvals.approve(context.Background(), hostbridge.CommandRequest{Command: command, Dir: "/p/a", Project: "/p/a"}); err == nil {
			t.Fatalf("%q was approved", command)
		}
	}
	if asked.Load() != 0 {
		t.Fatal("the user was asked about a command that cannot be shown")
	}
	if err := approvals.approve(context.Background(), hostbridge.CommandRequest{Command: "printf 'a\\n'\n\tls", Dir: "/p/a", Project: "/p/a"}); err != nil {
		t.Fatalf("an ordinary multi-line command was refused: %v", err)
	}
}

func TestHostApprovalShowsOneDialogAtATime(t *testing.T) {
	approvals := newHostApprovals()
	approvals.permissions = map[string][]string{"clock": {"network"}}
	approvals.grants = &hostGrants{path: filepath.Join(t.TempDir(), "host-grants.json")}
	var open, most, asked atomic.Int32
	release := make(chan struct{})
	approvals.ask = func(context.Context, string, string, bool) (desktop.Scope, bool) {
		asked.Add(1)
		if now := open.Add(1); now > most.Load() {
			most.Store(now)
		}
		<-release
		open.Add(-1)
		return desktop.Always, true
	}
	var wait sync.WaitGroup
	for range 5 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			_ = approvals.approveTool(context.Background(), hostbridge.ToolRequest{Plugin: "clock", Tool: "current_time", Arguments: "{}"})
		}()
	}
	close(release)
	wait.Wait()
	if most.Load() != 1 || asked.Load() != 1 {
		t.Fatalf("%d dialogs at once, %d in all", most.Load(), asked.Load())
	}
}

func TestHostApprovalForAPluginIsSeparateFromProjects(t *testing.T) {
	var asked atomic.Int32
	var shown string
	approvals := approvalsAnswering(desktop.Always, true, &asked, &shown)
	approvals.grants = &hostGrants{path: filepath.Join(t.TempDir(), "host-grants.json")}
	call := hostbridge.ToolRequest{Plugin: "screen-reader", Tool: "read_window", Arguments: `{"app":"Notes"}`}
	for range 2 {
		if err := approvals.approveTool(context.Background(), call); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"screen-reader", "read_window", `{"app":"Notes"}`} {
		if !strings.Contains(shown, want) {
			t.Fatalf("the dialog does not show %q: %s", want, shown)
		}
	}
	if err := approvals.approve(context.Background(), hostbridge.CommandRequest{Command: "ls", Dir: "/p/screen-reader", Project: "screen-reader"}); err != nil {
		t.Fatal(err)
	}
	if asked.Load() != 2 {
		t.Fatalf("asked %d times; a plugin's approval must not cover a project", asked.Load())
	}
	if err := approvals.approveTool(context.Background(), hostbridge.ToolRequest{Plugin: "other", Tool: "t", Arguments: "{\"a\":\"‮\"}"}); err == nil {
		t.Fatal("arguments with invisible characters were approved")
	}
}

// A grant for one project, from before host mode, lets no command or file
// operation through and cannot be made again; it can still be taken back.
func TestLegacyProjectGrantAllowsNothing(t *testing.T) {
	project := t.TempDir()
	real, err := filepath.EvalSymlinks(project)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{profile: t.TempDir(), projectShares: map[string]*projectShare{project: {}}}
	if err := s.setHostPluginAlways(hostCommandsPlugin, project, true); err == nil || len(s.hostGrantStore().projects()) != 0 {
		t.Fatalf("commands were allowed for one project: %v", err)
	}
	if err := s.hostGrantStore().grant(hostGrantProject+real, []string{"commands"}); err != nil {
		t.Fatal(err)
	}
	for _, anyDir := range []bool{true, false} {
		var asked atomic.Int32
		approvals := approvalsAnswering(desktop.Deny, true, &asked, nil)
		approvals.allowAnyDir = anyDir
		approvals.grants = s.hostGrantStore()
		if err := approvals.approve(context.Background(), hostbridge.CommandRequest{Command: "ls", Dir: real, Project: real}); err == nil || asked.Load() != 1 {
			t.Fatalf("any dir %v: a legacy project grant let a command through (asked %d): %v", anyDir, asked.Load(), err)
		}
		long := hostbridge.CommandRequest{Command: "echo " + strings.Repeat("a", hostApprovalCommandMax), Dir: real, Project: real}
		if err := approvals.approve(context.Background(), long); err == nil {
			t.Fatalf("any dir %v: a legacy project grant let a command too long to show through", anyDir)
		}
	}
	if err := s.setHostPluginAlways(hostCommandsPlugin, real, false); err != nil || len(s.hostGrantStore().projects()) != 0 {
		t.Fatalf("taking the grant back: %v %q", err, s.hostGrantStore().projects())
	}
}

// Allowed for good on the plugin page, host mode runs long commands and
// changes files without a dialog.
func TestHostModeAlwaysGrantCoversArbitraryDirsFilesAndLongCommands(t *testing.T) {
	s := &Server{profile: t.TempDir()}
	var asked atomic.Int32
	approvals := approvalsAnswering(desktop.Always, true, &asked, nil)
	approvals.allowAnyDir = true
	approvals.grants = s.hostGrantStore()

	// Before grant, >4000-byte command is still refused so dialog stays faithful.
	longCmd := "echo " + strings.Repeat("a", hostApprovalCommandMax+100)
	if err := approvals.approve(context.Background(), hostbridge.CommandRequest{Command: longCmd, Dir: "/tmp"}); err == nil {
		t.Fatal("oversized command was approved before any grant existed")
	}
	if asked.Load() != 0 {
		t.Fatalf("dialog shown for oversized ungranted command: %d", asked.Load())
	}

	// Computer-wide Always on the plugin page works even with zero projects open.
	if err := s.setHostPluginAlways(hostCommandsPlugin, "", true); err != nil {
		t.Fatalf("computer-wide Always failed without open projects: %v", err)
	}
	if !s.hostGrantStore().allowed(hostGrantPlugin+hostCommandsPlugin, hostCommandsPermissions) {
		t.Fatal("computer-wide commands grant was not stored")
	}

	// A command in any directory, a long prompt, and local file reads and
	// writes all pass without a dialog.
	if err := approvals.approve(context.Background(), hostbridge.CommandRequest{
		Command: longCmd,
		Dir:     "/Users/demo/Documents",
		Stdin:   strings.Repeat("prompt-", 1000),
	}); err != nil {
		t.Fatalf("long command after Always grant failed: %v", err)
	}
	if err := approvals.approveFile(context.Background(), hostbridge.FileRequest{
		Tool:    "write_local_file",
		Path:    "/Users/demo/Desktop/out.txt",
		Summary: "create /Users/demo/Desktop/out.txt (9000 bytes)",
		Content: strings.Repeat("b", 9000),
		Bytes:   9000,
		Write:   true,
	}); err != nil {
		t.Fatalf("file write after Always grant failed: %v", err)
	}
	if asked.Load() != 0 {
		t.Fatalf("asked %d times after Always grant, want none", asked.Load())
	}

	if err := s.setHostPluginAlways(hostCommandsPlugin, "", false); err != nil {
		t.Fatalf("revoking computer-wide Always failed: %v", err)
	}
	if s.hostGrantStore().allowed(hostGrantPlugin+hostCommandsPlugin, hostCommandsPermissions) {
		t.Fatal("computer-wide commands grant survived revoke")
	}
}

// A remote client offers "always allow" for every request but one asked
// about every time, whether the server says so our way (once_only) or
// upstream's (force_ask). The dialog's text has names and values only.
func TestRemotePromptOffersAlwaysUnlessAskedEveryTime(t *testing.T) {
	for _, c := range []struct {
		prompt remoteApprovalPrompt
		always bool
	}{
		{remoteApprovalPrompt{Kind: "command", Command: "ls", Dir: "/srv"}, true},
		{remoteApprovalPrompt{Kind: "tool", Plugin: hostCommandsPlugin, Tool: "write_local_file", Arguments: "x"}, true},
		{remoteApprovalPrompt{Kind: "tool", Plugin: "ops-cli", Tool: "deploy", Arguments: "{}", OnceOnly: true}, false},
		{remoteApprovalPrompt{Kind: "tool", Plugin: "ops-cli", Tool: "deploy", Arguments: "{}", ForceAsk: true}, false},
		{remoteApprovalPrompt{Kind: "command", Command: "ls", Dir: "/srv", OnceOnly: true}, false},
		{remoteApprovalPrompt{Kind: "tool", Plugin: "ops-cli", Tool: "deploy", Arguments: "{}"}, true},
	} {
		if got := c.prompt.offersAlways(); got != c.always {
			t.Errorf("%+v: offers always %v", c.prompt, got)
		}
		_, msg := formatRemoteApprovalDialog("prod-vps", c.prompt)
		if strings.Contains(msg, "授权　每次确认") == c.always || strings.Contains(msg, "。") || !strings.Contains(msg, "远程主机　prod-vps") {
			t.Errorf("%+v: dialog %q", c.prompt, msg)
		}
		if ui := remoteApprovalUIRequest("prod-vps", c.prompt); ui.ForceAsk == c.always || ui.Target != "remote" || ui.HostName != "prod-vps" {
			t.Errorf("%+v: window request %+v", c.prompt, ui)
		}
	}
}

// A request asked about every time says so to every kind of client, and an
// "always" answer to it allows the one call.
func TestForceAskRequestIsMarkedForEveryClient(t *testing.T) {
	var asked atomic.Int32
	var offered []bool
	approvals := approvalsAnswering(desktop.Always, true, &asked, nil, &offered)
	approvals.grants = &hostGrants{path: filepath.Join(t.TempDir(), "host-grants.json")}
	approvals.neverAlways["use-cage/manage"] = true
	var remote remoteApprovalPrompt
	approvals.remoteAsk = func(_ context.Context, prompt remoteApprovalPrompt) (desktop.Scope, bool) {
		remote = prompt
		return desktop.Deny, false
	}
	var window uiApprovalRequest
	approvals.uiAsk = func(_ context.Context, request uiApprovalRequest) (desktop.Scope, bool) {
		window = request
		return desktop.Deny, false
	}
	var shown string
	approvals.ask = func(_ context.Context, _, msg string, always bool) (desktop.Scope, bool) {
		asked.Add(1)
		shown = msg
		offered = append(offered, always)
		return desktop.Always, true
	}
	for range 2 {
		if err := approvals.approveTool(context.Background(), hostbridge.ToolRequest{Plugin: "use-cage", Tool: "manage", Arguments: "{}"}); err != nil {
			t.Fatal(err)
		}
	}
	if asked.Load() != 2 || offered[0] || !remote.OnceOnly || !remote.ForceAsk || !window.ForceAsk || !strings.Contains(shown, "授权　每次确认") {
		t.Fatalf("asked %d, offered %v, remote %+v, window %+v:\n%s", asked.Load(), offered, remote, window, shown)
	}
	if approvals.grants.allowed(hostGrantPlugin+"use-cage", nil) {
		t.Fatal("an always answer to a request asked every time was remembered")
	}
}

// Host mode starts from asking each time it is turned on: turning it off
// takes back its "always allow" and the grants for projects from before it.
// Other plugins keep theirs.
func TestTurningHostModeOffTakesBackAlways(t *testing.T) {
	s := &Server{profile: t.TempDir()}
	grants := s.hostGrantStore()
	grantAll := func() {
		t.Helper()
		for _, key := range []string{hostGrantPlugin + hostCommandsPlugin, hostGrantProject + "/p/a", hostGrantPlugin + "clock"} {
			if err := grants.grant(key, hostCommandsPermissions); err != nil {
				t.Fatal(err)
			}
		}
	}
	check := func(when string) {
		t.Helper()
		if grants.allowed(hostGrantPlugin+hostCommandsPlugin, hostCommandsPermissions) || len(grants.projects()) != 0 {
			t.Fatalf("%s: host mode is still allowed without asking", when)
		}
		if !grants.allowed(hostGrantPlugin+"clock", hostCommandsPermissions) {
			t.Fatalf("%s: another plugin's grant was taken back", when)
		}
	}
	// A grant left from before this rule is gone once host mode is on.
	grantAll()
	if err := s.setHostPluginOn(hostCommandsPlugin, true); err != nil || !s.preferences.HostModeOn {
		t.Fatalf("turning host mode on: %v", err)
	}
	check("turned on")
	grantAll()
	if err := s.setHostPluginOn(hostCommandsPlugin, false); err != nil || s.preferences.HostModeOn {
		t.Fatalf("turning host mode off: %v", err)
	}
	check("turned off")

	if err := s.setHostPluginOn(hostCommandsPlugin, true); err != nil {
		t.Fatal(err)
	}
	var asked atomic.Int32
	approvals := approvalsAnswering(desktop.Once, true, &asked, nil)
	approvals.allowAnyDir = true
	approvals.grants = grants
	if err := approvals.approve(context.Background(), hostbridge.CommandRequest{Command: "ls", Dir: "/p/a"}); err != nil || asked.Load() != 1 {
		t.Fatalf("host mode turned on again did not ask (%d): %v", asked.Load(), err)
	}
}
