package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/desktop"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/remotehost"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The test binary stands in for the migration plugin (transferTestPlugin):
// it answers each tool as the files in a folder say and notes what it was
// asked. The tools are those of the pinned release.
var transferTestTools = []string{"export_choices", "export_current", "export_status", "restore_disk", "profile_status", "export_package", "backup_status",
	"migrate_device", "migration_status", "preview_package", "cancel_preview", "use_local_network", "prepare_network", "import_here", "create_profile", "list_profiles", "open_profile"}

// transferTestAnswer is what <tool>.json holds.
type transferTestAnswer struct {
	Content map[string]any `json:"content"`
	Error   string         `json:"error"`
	// Record is written as `cage run` writes it after moving sign-ins.
	Record map[string]any `json:"record"`
}

func serveTransferPlugin(dir string) {
	note := func(file, line string) {
		out, err := os.OpenFile(filepath.Join(dir, file), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = out.WriteString(line + "\n")
			_ = out.Close()
		}
	}
	held := func(tool string) bool {
		_, err := os.Stat(filepath.Join(dir, tool+".hold"))
		return err == nil
	}
	note("starts", strings.Join([]string{os.Getenv(transferExecutableEnv), os.Getenv(LoginTransferEnv), strings.Join(os.Args[1:], " ")}, "|"))
	server := mcp.NewServer(&mcp.Implementation{Name: "p", Version: "1"}, nil)
	for _, name := range transferTestTools {
		tool := &mcp.Tool{Name: name, Description: "Do one thing.", InputSchema: map[string]any{"type": "object"}, Meta: mcp.Meta{"ui": map[string]any{"visibility": []any{"app"}}}}
		server.AddTool(tool, func(_ context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			note("calls", name+" "+string(r.Params.Arguments))
			switch {
			case name == "export_status" && held(name):
				return toolAnswer(map[string]any{"running": true}), nil
			case name != "export_status":
				for held(name) {
					time.Sleep(10 * time.Millisecond)
				}
			}
			answer := transferTestAnswer{Content: map[string]any{}}
			if data, err := os.ReadFile(filepath.Join(dir, name+".json")); err == nil {
				if err := json.Unmarshal(data, &answer); err != nil {
					return nil, err
				}
			}
			if answer.Record != nil {
				data, _ := json.Marshal(answer.Record)
				if err := os.WriteFile(os.Getenv("TEST_TRANSFER_RECORD"), data, 0o600); err != nil {
					return nil, err
				}
			}
			if answer.Error != "" {
				return toolFailure(fmt.Errorf("%s", answer.Error)), nil
			}
			return toolAnswer(answer.Content), nil
		})
	}
	_ = server.Run(context.Background(), &mcp.StdioTransport{})
}

// transferTest is a workbench with the migration plugin installed, open to
// use, and a window that answers its questions.
type transferTest struct {
	*Server
	t   *testing.T
	dir string

	mu    sync.Mutex
	scope desktop.Scope
	asked []uiApprovalRequest
}

func newTransferTest(t *testing.T) *transferTest {
	t.Helper()
	s := testServer(t)
	s.exe = filepath.Join(s.profile, "resources", "cage.exe")
	h := &transferTest{Server: s, t: t, dir: t.TempDir(), scope: desktop.Once}
	t.Setenv("TEST_TRANSFER_PLUGIN", h.dir)
	t.Setenv("TEST_TRANSFER_RECORD", filepath.Join(s.profile, "login-transfer.json"))
	t.Setenv("DISPLAY", ":0")
	writeTransferPlugin(t, s.hostPluginDir(), "0.9.1")
	restore, err := hostbridge.PinMigrationForTest(filepath.Join(s.hostPluginDir(), hostbridge.MigrationPlugin))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restore)
	s.transfer.python, s.transfer.poll = os.Args[0], 20*time.Millisecond
	t.Cleanup(func() { _ = s.closeTransfer(true) })
	events, closeWindow := s.uiApprovals.subscribe()
	t.Cleanup(closeWindow)
	go func() {
		for event := range events {
			if event.kind != "request" {
				continue
			}
			h.mu.Lock()
			h.asked = append(h.asked, *event.request)
			scope := h.scope
			h.mu.Unlock()
			if scope == desktop.Always && event.request.ForceAsk {
				scope = desktop.Once
			}
			_ = s.uiApprovals.respond(event.request.ID, scope)
		}
	}()
	return h
}

func writeTransferPlugin(t *testing.T, plugins, version string) {
	t.Helper()
	dir := filepath.Join(plugins, hostbridge.MigrationPlugin)
	if err := os.MkdirAll(filepath.Join(dir, "view"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"environment-import","version":"` + version + `","description":"d","permissions":["files","commands"],"kind":"host","engines":{"cage":">=0.2.9"},
		"contributes":{"mcpServers":[{"id":"importer","command":["python3","-I","-B","server.py"]}],
		"views":[{"id":"importer","title":"Move","entry":"view/index.html","server":"importer"}]}}`
	for name, text := range map[string]string{hostbridge.ManifestFile: manifest, "server.py": "", "view/index.html": "<p>page</p>"} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func (h *transferTest) answer(tool string, answer transferTestAnswer) {
	h.t.Helper()
	data, _ := json.Marshal(answer)
	if err := os.WriteFile(filepath.Join(h.dir, tool+".json"), data, 0o600); err != nil {
		h.t.Fatal(err)
	}
}

// hold keeps tool, or the export for export_status, from ending until the
// returned function is called.
func (h *transferTest) hold(tool string) (release func()) {
	h.t.Helper()
	path := filepath.Join(h.dir, tool+".hold")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		h.t.Fatal(err)
	}
	release = sync.OnceFunc(func() { _ = os.Remove(path) })
	h.t.Cleanup(release)
	return release
}

func (h *transferTest) lines(file string) []string {
	data, _ := os.ReadFile(filepath.Join(h.dir, file))
	if len(data) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

// called are the tools the plugin itself was asked for.
func (h *transferTest) called() []string {
	var tools []string
	for _, line := range h.lines("calls") {
		tool, _, _ := strings.Cut(line, " ")
		tools = append(tools, tool)
	}
	return tools
}

func (h *transferTest) questions() []uiApprovalRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.asked)
}

type pageReply struct {
	status  int
	Content map[string]any `json:"structuredContent"`
	IsError bool           `json:"isError"`
	Texts   []struct {
		Text string `json:"text"`
	} `json:"content"`
	Code    int    `json:"code"`
	Message string `json:"message"`
	body    string
}

func (r pageReply) text() string {
	if len(r.Texts) == 0 {
		return ""
	}
	return r.Texts[0].Text
}

func (h *transferTest) callAs(by func(*http.Request), tool, arguments string) pageReply {
	h.t.Helper()
	body, _ := json.Marshal(map[string]any{"plugin": hostbridge.MigrationPlugin, "view": "importer", "method": "tools/call", "name": tool, "arguments": json.RawMessage(arguments)})
	r := httptest.NewRequest(http.MethodPost, "/api/host-tools/call", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	by(r)
	w := httptest.NewRecorder()
	h.callHostTool(w, r)
	reply := pageReply{status: w.Code, body: w.Body.String()}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		h.t.Fatalf("%s: %v: %s", tool, err, w.Body)
	}
	return reply
}

func (h *transferTest) call(tool, arguments string) pageReply {
	h.t.Helper()
	window, _, _ := pluginCallers(h.Server)
	return h.callAs(window, tool, arguments)
}

// set posts a change of the plugins from the window.
func (h *transferTest) set(body string) *httptest.ResponseRecorder {
	window, _, _ := pluginCallers(h.Server)
	r := httptest.NewRequest(http.MethodPost, "/api/host-tools", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	window(r)
	w := httptest.NewRecorder()
	h.setHostTools(w, r)
	return w
}

func (h *transferTest) shown() hostPluginView {
	h.t.Helper()
	for _, plugin := range h.hostToolsView().Plugins {
		if plugin.Name == hostbridge.MigrationPlugin {
			return plugin
		}
	}
	h.t.Fatal("the plugin is not listed")
	return hostPluginView{}
}

func awaitTransfer(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
	}
}

// Until it is opened to users the plugin is as any other of its range: not
// available, and not a plugin that runs apart.
func TestMigrationPluginIsClosedUntilReleased(t *testing.T) {
	if hostbridge.MigrationOpen() {
		t.Skip("the plugin is open to users")
	}
	s := testServer(t)
	s.preferences.HostTools = true
	writeTransferPlugin(t, s.hostPluginDir(), "0.9.1")
	h := &transferTest{Server: s, t: t}
	if plugin := h.shown(); plugin.Supported || !plugin.NeedsFeature || plugin.Standalone || plugin.Contributes.Views[0].URL != "" {
		t.Errorf("%+v", plugin)
	}
	if reply := h.call("export_choices", "{}"); reply.status != http.StatusForbidden || reply.Code != hostCallNotAllowed {
		t.Errorf("%+v", reply)
	}
	if s.transfer.running() != nil {
		t.Error("the plugin was started")
	}
}

// The first call of its page starts the plugin, with the tools turned off and
// the environment stopped, and nothing done to either ends it. It gets the
// program to run and a token of its own at each start.
func TestMigrationPluginRunsApart(t *testing.T) {
	h := newTransferTest(t)
	writeTestPlugin(t, h.hostPluginDir(), "neighbour", "0s")
	plugin := h.shown()
	if !plugin.Supported || !plugin.Standalone || plugin.Loaded || plugin.Problem != "" || plugin.Contributes.Views[0].URL == "" {
		t.Fatalf("with the tools off: %+v", plugin)
	}
	h.answer("export_choices", transferTestAnswer{Content: map[string]any{"accounts": []any{}}})
	if reply := h.call("export_choices", "{}"); reply.status != http.StatusOK || reply.IsError || reply.Content["accounts"] == nil {
		t.Fatalf("%+v", reply)
	}
	if !h.shown().Loaded {
		t.Error("the plugin is not shown running")
	}
	for _, other := range h.hostToolsView().Plugins {
		if other.Name == "neighbour" && (other.Loaded || other.Standalone) {
			t.Errorf("another plugin on this computer started: %+v", other)
		}
	}
	run := h.transfer.running()
	if err := h.startHostTools(false); err != nil {
		t.Fatal(err)
	}
	for _, other := range h.hostTools.plugins {
		if other.Manifest.Name == hostbridge.MigrationPlugin {
			t.Error("the plugin runs with the others too")
		}
	}
	if err := h.stopEnvironment(); err != nil {
		t.Fatal(err)
	}
	if h.hostTools != nil {
		t.Error("stopping the environment left the other plugins")
	}
	if h.transfer.running() != run || !run.plugin.Running() {
		t.Fatal("stopping the environment ended the plugin")
	}
	if reply := h.call("list_profiles", "{}"); reply.IsError || len(h.lines("starts")) != 1 {
		t.Errorf("%+v, starts %q", reply, h.lines("starts"))
	}
	if err := h.closeTransfer(false); err != nil {
		t.Fatal(err)
	}
	if reply := h.call("list_profiles", "{}"); reply.IsError {
		t.Fatalf("%+v", reply)
	}
	starts := h.lines("starts")
	if len(starts) != 2 || starts[0] == starts[1] {
		t.Fatalf("starts %q", starts)
	}
	for i, start := range starts {
		parts := strings.Split(start, "|")
		if parts[0] != h.exe || len(parts[1]) != 48 || parts[2] != "-I -B server.py" {
			t.Errorf("start %d: %q", i, start)
		}
		if h.transfer.authenticates(parts[1]) != (i == 1) {
			t.Errorf("start %d: its token is accepted %v", i, i != 1)
		}
	}
	if h.transfer.authenticates("") {
		t.Error("no token is accepted")
	}
}

// Only the window of the computer the environment is on uses the plugin.
func TestMigrationPluginNeedsThisComputersWindow(t *testing.T) {
	h := newTransferTest(t)
	window, remoteClient, agent := pluginCallers(h.Server)
	for name, by := range map[string]func(*http.Request){
		"a remote host's client": remoteClient,
		"the agent channel":      agent(window),
		"a browser or a phone":   func(*http.Request) {},
	} {
		if reply := h.callAs(by, "export_choices", "{}"); reply.status != http.StatusForbidden || reply.Message != errTransferElsewhere.Error() {
			t.Errorf("%s: %+v", name, reply)
		}
	}
	h.clientOnly = true
	if reply := h.call("export_choices", "{}"); reply.Message != errTransferElsewhere.Error() {
		t.Errorf("a client without an environment: %+v", reply)
	}
	if h.transfer.running() != nil || len(h.questions()) != 0 {
		t.Error("the plugin was started, or someone was asked")
	}
}

// Exporting is asked about each time, also when the plugin is always
// allowed, and says what the file holds. A look at a device migration is not
// asked about; the rest is as for any plugin.
func TestMigrationPluginApprovals(t *testing.T) {
	h := newTransferTest(t)
	if err := h.hostGrantStore().grant(hostGrantPlugin+hostbridge.MigrationPlugin, []string{"files", "commands"}); err != nil {
		t.Fatal(err)
	}
	const holds = "导出的文件里有这个账号的登录信息，拿到文件和密码的人可以直接登录。"
	for _, c := range []struct{ tool, arguments, note string }{
		{"export_current", `{"source":"local","selection":"a"}`, holds},
		{"export_current", `{"source":"local_device","selection":"a"}`, holds},
		{"export_package", `{"source":"original"}`, holds},
		{"export_package", `{"source":"combined"}`, holds},
		{"export_package", `{"source":"device"}`, ""},
	} {
		before := len(h.questions())
		h.call(c.tool, c.arguments)
		asked := h.questions()[before:]
		if len(asked) != 1 || !asked[0].ForceAsk || asked[0].Note != c.note || !asked[0].FromView || asked[0].Tool != c.tool {
			t.Errorf("%s %s: %+v", c.tool, c.arguments, asked)
		}
	}
	before := len(h.questions())
	for _, tool := range []string{"export_choices", "migration_status", "import_here", "export_status"} {
		h.call(tool, "{}")
	}
	if asked := h.questions()[before:]; len(asked) != 0 {
		t.Errorf("asked although always allowed: %+v", asked)
	}
	if err := h.hostGrantStore().revokePlugin(hostbridge.MigrationPlugin); err != nil {
		t.Fatal(err)
	}
	h.call("migration_status", "{}")
	h.call("export_status", "{}")
	if asked := h.questions()[before:]; len(asked) != 0 {
		t.Errorf("a look at work under way was asked about: %+v", asked)
	}
	for _, tool := range []string{"export_choices", "cancel_preview", "list_profiles"} {
		before := len(h.questions())
		h.call(tool, "{}")
		if asked := h.questions()[before:]; len(asked) != 1 || asked[0].ForceAsk || asked[0].Note != "" {
			t.Errorf("%s: %+v", tool, asked)
		}
	}
	h.mu.Lock()
	h.scope = desktop.Deny
	h.mu.Unlock()
	calls := len(h.called())
	if reply := h.call("import_here", "{}"); reply.status != http.StatusForbidden || reply.Code != hostCallRefused || len(h.called()) != calls {
		t.Errorf("refused: %+v", reply)
	}
	if work := h.transfer.busy(); work != "" {
		t.Errorf("a refused call counts as work: %s", work)
	}
}

// The system dialog, where no window is open, says the same.
func TestExportNoteInTheSystemDialog(t *testing.T) {
	s := testServer(t)
	approvals := s.transferApprovals(t.Context(), hostbridge.Manifest{Name: hostbridge.MigrationPlugin})
	var message string
	approvals.ask = func(_ context.Context, _, text string, always bool) (desktop.Scope, bool) {
		message = text
		if always {
			t.Error("always allow is offered")
		}
		return desktop.Once, true
	}
	s.uiApprovals.grace = time.Millisecond
	if err := approvals.approveTool(t.Context(), hostbridge.ToolRequest{Plugin: hostbridge.MigrationPlugin, Tool: "export_current", Arguments: `{"source":"local"}`, FromView: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(message, "导出的文件里有这个账号的登录信息，拿到文件和密码的人可以直接登录。\n\n") || !strings.Contains(message, "每次确认") {
		t.Errorf("%q", message)
	}
}

// Cage lite follows an export itself: the page may go and come back, the
// result stays, and one nobody took does not block the next. Meanwhile the
// plugin is not updated, removed or turned off, Cage lite is not replaced, and
// reloading leaves it be.
func TestExportIsFollowedAndNotCutShort(t *testing.T) {
	h := newTransferTest(t)
	h.answer("export_current", transferTestAnswer{Content: map[string]any{"running": true}})
	h.answer("export_status", transferTestAnswer{Content: map[string]any{"running": false, "cancelled": true}})
	if reply := h.call("export_status", "{}"); !reply.IsError || !strings.Contains(reply.text(), "原因是没有正在进行的导出") {
		t.Errorf("before any export: %+v", reply)
	}
	release := h.hold("export_status")
	if reply := h.call("export_current", `{"source":"local","selection":"a"}`); reply.IsError || reply.Content["running"] != true {
		t.Fatalf("%+v", reply)
	}
	if reply := h.call("export_status", "{}"); reply.IsError || reply.Content["running"] != true {
		t.Errorf("under way: %+v", reply)
	}
	asked, calls := len(h.questions()), len(h.called())
	for tool, action := range map[string]string{"export_current": "导出账号数据失败", "import_here": "导入账号数据失败"} {
		if reply := h.call(tool, `{"source":"local","selection":"a"}`); !reply.IsError || !strings.HasPrefix(reply.text(), action+"，原因是容器迁移正在导出账号数据。") {
			t.Errorf("%s beside it: %+v", tool, reply)
		}
	}
	if slices.Contains(h.called()[calls:], "import_here") || len(h.questions()) != asked {
		t.Error("the user was asked about work that cannot begin")
	}
	run := h.transfer.running()
	for body, action := range map[string]string{
		`{"remove":"environment-import"}`:                 "删除插件失败",
		`{"install":"environment-import","replace":true}`: "更新插件失败",
		`{"plugin":"environment-import","on":false}`:      "关闭插件失败",
	} {
		if w := h.set(body); w.Code != http.StatusConflict || !strings.HasPrefix(w.Body.String(), action+"，原因是容器迁移正在导出账号数据。") || w.Header().Get("X-Cage-Failure") == "" {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	if _, err := h.setAsideHostPlugin(hostbridge.MigrationPlugin); err == nil {
		t.Error("the plugin's folder was moved")
	}
	if err := h.setHostPluginOn(hostbridge.MigrationPlugin, false); err == nil {
		t.Error("the plugin was turned off")
	}
	h.shutdown = func() {}
	for name, handoff := range map[string]func(http.ResponseWriter){"an update": h.handoffLocked, "a new controller": h.handoffPreservingVMLocked} {
		h.op.Lock()
		w := httptest.NewRecorder()
		handoff(w)
		if w.Code != http.StatusConflict || strings.TrimSpace(w.Body.String()) != handoffBusyTransfer {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := h.set(`{"reload":true}`); w.Code != http.StatusOK || h.transfer.running() != run {
		t.Errorf("reload: %d %s", w.Code, w.Body)
	}
	release()
	awaitTransfer(t, "the export ended", func() bool { return h.transfer.busy() == "" })
	for range 2 {
		if reply := h.call("export_status", "{}"); reply.IsError || reply.Content["running"] != false || reply.Content["cancelled"] != true {
			t.Errorf("its result: %+v", reply)
		}
	}
	release = h.hold("export_status")
	if reply := h.call("export_current", `{"source":"local","selection":"b"}`); reply.IsError || h.transfer.busy() == "" {
		t.Errorf("another export: %+v", reply)
	}
	release()
	awaitTransfer(t, "the export ended", func() bool { return h.transfer.busy() == "" })
	if w := h.set(`{"remove":"environment-import"}`); w.Code != http.StatusOK || h.transfer.running() != nil || run.plugin.Running() {
		t.Errorf("remove: %d %s", w.Code, w.Body)
	}
}

// An import is seen to its end after the page is gone, and holds off the
// same changes.
func TestImportOutlastsThePage(t *testing.T) {
	h := newTransferTest(t)
	h.answer("import_here", transferTestAnswer{Content: map[string]any{"label": "a", "cookies": "empty"}})
	release := h.hold("import_here")
	run, err := h.startTransfer()
	if err != nil {
		t.Fatal(err)
	}
	ctx, leave := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := h.callTransfer(ctx, run, "import_here", json.RawMessage(`{}`))
		done <- err
	}()
	awaitTransfer(t, "the import runs", func() bool { return slices.Contains(h.called(), "import_here") })
	leave()
	if w := h.set(`{"remove":"environment-import"}`); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "原因是容器迁移正在导入账号数据") {
		t.Errorf("remove: %d %s", w.Code, w.Body)
	}
	release()
	if err := <-done; err != nil {
		t.Errorf("the import was given up: %v", err)
	}
	if h.transfer.busy() != "" {
		t.Error("still busy")
	}
}

// Locking ends the plugin, with the package it holds, at once or once its
// work is done.
func TestLockingEndsTheMigrationPlugin(t *testing.T) {
	h := newTransferTest(t)
	h.call("export_choices", "{}")
	if err := h.account.lockAccess(false); err != nil {
		t.Fatal(err)
	}
	awaitTransfer(t, "the plugin ended", func() bool { return h.transfer.running() == nil })

	unlockTestAccount(h.Server)
	h.answer("export_current", transferTestAnswer{Content: map[string]any{"running": true}})
	h.answer("export_status", transferTestAnswer{Content: map[string]any{"running": false, "cancelled": true}})
	release := h.hold("export_status")
	h.call("export_current", `{"source":"local","selection":"a"}`)
	if err := h.account.lockAccess(false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * h.transfer.poll)
	if h.transfer.running() == nil {
		t.Fatal("the export was cut short")
	}
	release()
	awaitTransfer(t, "the plugin ended after its export", func() bool { return h.transfer.running() == nil })
}

// Cage lite takes the plugin with it when it ends, also in the middle of an
// export, and starts none after that. Clearing the sign-ins ends it too.
func TestMigrationPluginEndsWithTheService(t *testing.T) {
	h := newTransferTest(t)
	h.answer("export_current", transferTestAnswer{Content: map[string]any{"running": true}})
	h.hold("export_status")
	h.call("export_current", `{"source":"local","selection":"a"}`)
	run := h.transfer.running()
	if err := h.finishAccountWipe(t.Context(), &accountWipe{HostDone: true}); err != nil {
		t.Logf("wipe: %v", err)
	}
	if h.transfer.running() != nil || run.plugin.Running() {
		t.Error("clearing the sign-ins left the plugin")
	}
	awaitTransfer(t, "the export is over", func() bool { return h.transfer.busy() == "" })
	if reply := h.call("export_status", "{}"); reply.status == http.StatusOK || !strings.Contains(reply.Message, "原因是插件已经关闭") {
		t.Errorf("an export cut short: %+v", reply)
	}
	h.call("export_choices", "{}")
	run = h.transfer.running()
	if err := h.closeService(); err != nil {
		t.Logf("close: %v", err)
	}
	if h.transfer.running() != nil || run.plugin.Running() {
		t.Error("the plugin outlived the service")
	}
	if _, err := h.startTransfer(); err == nil {
		t.Error("the plugin started after the service closed")
	}
}

// Another version, and changed files, are shown as not for this Cage lite,
// and the market offers the release in their place.
func TestAnotherMigrationReleaseIsReplaced(t *testing.T) {
	h := newTransferTest(t)
	h.hostMarket.fetched = time.Now()
	entries, err := hostbridge.CommunityMarket.Parse([]byte(`{"version":1,"plugins":[{"name":"environment-import","version":"0.9.5"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	h.hostMarket.entries = entries
	offered := func() hostMarketEntryView {
		t.Helper()
		w := httptest.NewRecorder()
		h.getHostMarket(w, httptest.NewRequest(http.MethodGet, "/api/host-tools/market", nil))
		var market struct{ Entries []hostMarketEntryView }
		if err := json.Unmarshal(w.Body.Bytes(), &market); err != nil || len(market.Entries) != 1 {
			t.Fatalf("%v %s", err, w.Body)
		}
		return market.Entries[0]
	}
	if entry := offered(); !entry.Supported || entry.Version != "0.9.1" || entry.Update || entry.InstalledVersion != "0.9.1" {
		t.Errorf("with the release installed: %+v", entry)
	}
	dir := filepath.Join(h.hostPluginDir(), hostbridge.MigrationPlugin)
	if err := os.WriteFile(filepath.Join(dir, "server.py"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(){
		"changed files":   func() {},
		"another version": func() { writeTransferPlugin(t, h.hostPluginDir(), "0.9.2") },
	} {
		change()
		if plugin := h.shown(); plugin.Supported || plugin.Problem == "" || plugin.Contributes.Views[0].URL != "" {
			t.Errorf("%s: %+v", name, plugin)
		}
		if entry := offered(); !entry.Supported || !entry.Update {
			t.Errorf("%s: the release is not offered: %+v", name, entry)
		}
		if reply := h.call("export_choices", "{}"); reply.status != http.StatusForbidden || h.transfer.running() != nil {
			t.Errorf("%s: %+v", name, reply)
		}
	}
}

// A remote host never gets the plugin of this computer: it is not offered for
// sharing, cannot be shared, and is not started for it.
func TestMigrationPluginIsNotSharedWithRemoteHosts(t *testing.T) {
	h := newTransferTest(t)
	session := &remotehost.Session{Context: t.Context(), Manifest: remotehost.PublicManifest{Capabilities: map[string]bool{"client_plugin_bridge": true}}}
	m := newClientPluginBridgeManager(session, "dev", h.profile, func(context.Context, string, string, bool) (desktop.Scope, bool) { return desktop.Once, true })
	t.Cleanup(m.close)
	if item := sharedItem(m.snapshot(), hostbridge.MigrationPlugin); item.Name != "" {
		t.Errorf("offered: %+v", item)
	}
	status, err := m.setShared(t.Context(), hostbridge.MigrationPlugin, true)
	if err == nil || !strings.Contains(err.Error(), "不能共享给远程主机") || sharedItem(status, hostbridge.MigrationPlugin).Name != "" {
		t.Errorf("shared: %v %+v", err, status)
	}
	if len(h.lines("starts")) != 0 {
		t.Error("the plugin was started")
	}
}
