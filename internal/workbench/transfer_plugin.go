package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The migration plugin (hostbridge.MigrationPlugin) runs apart from the other
// plugins. Its page is used while the environment is stopped, starts it and
// restarts it, and the plugin holds the package the user opened in its own
// memory all the while: neither the environment nor the switch for the tools
// ends it. The first call of its page starts it. It ends when Cage lite quits
// or locks, and before it is updated or removed. Only this computer's own
// window can use it: it opens file dialogs here.

const (
	// transferTokenEnv gives the plugin the token of its start. The plugin
	// hands its environment on, so the `cage` programs it runs have the token
	// too and send it back in transferHeader.
	transferTokenEnv = "WORKBENCH_TRANSFER"
	transferHeader   = "X-Cage-Transfer"
	// transferExecutableEnv tells the plugin which `cage` to run.
	transferExecutableEnv = "WORKBENCH_EXECUTABLE"
	// transferCallWait is how long a call may take once it is let through:
	// the plugin gives its dialogs, and the writing of an account's sign-ins,
	// 50 seconds each. With the wait for an answer it stays below what a
	// window waits for the reply (remotehost.LongAnswerWait).
	transferCallWait = 100 * time.Second
	// transferPoll is how often a running export is looked at, and how often a
	// locked account looks whether running work has ended.
	transferPoll = time.Second
)

var (
	errTransferElsewhere = usererror.Fail("使用容器迁移", "原因是这里不是环境所在电脑的 Cage lite 窗口", "在环境所在的电脑上打开 Cage lite 后使用", nil)
	errTransferClosed    = usererror.Fail("使用容器迁移", "原因是插件已经关闭", "重新打开容器迁移页面", nil)
)

// transferWork names, for each tool that must not be cut short, the work.
var transferWork = map[string]string{
	"export_current": "导出账号数据",
	"export_package": "导出账号数据",
	"import_here":    "导入账号数据",
	"migrate_device": "覆盖设备信息",
}

// transferPlugin is the migration plugin as it runs, if it does.
type transferPlugin struct {
	// changing is held while the plugin starts or ends.
	changing sync.Mutex

	mu    sync.Mutex
	run   *transferRun
	token string
	// working counts the calls under way of each tool in transferWork.
	working map[string]int
	export  transferExport

	// python and poll stand in for the interpreter and transferPoll in tests.
	python string
	poll   time.Duration
}

// transferRun is one start of the plugin.
type transferRun struct {
	plugin *hostbridge.External
	// ctx ends when this start does.
	ctx context.Context
	end context.CancelCauseFunc
}

// transferExport is the last export of an account. The plugin gives its
// result once, to whoever asks first: Cage lite asks, so that the page needs no
// approval for every look, may be closed meanwhile, and a result nobody took
// is not in the way of the next export.
type transferExport struct {
	started bool
	running bool
	result  *mcp.CallToolResult
	err     error
}

// transferApart: the migration plugin is open and so runs apart.
func transferApart(plugin string) bool {
	return plugin == hostbridge.MigrationPlugin && hostbridge.MigrationOpen()
}

// transferHere: r comes from the window of the computer the environment is
// on. Not from a remote host's client, a phone or the agent channel.
func (s *Server) transferHere(r *http.Request) bool {
	return !s.clientOnly && !s.hostIsHeadless() && s.approvalFromWindow(r)
}

// transferInterpreter is the Python that comes with Cage lite, or empty where
// none does: the plugin then runs with the one on the PATH.
func (s *Server) transferInterpreter() string {
	if s.transfer.python != "" {
		return s.transfer.python
	}
	if runtime.GOOS != "windows" {
		return ""
	}
	path := filepath.Join(filepath.Dir(s.exe), "runtime", "python", "python.exe")
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		diagnostics.Log("warn", "transfer", "bundled Python is missing; using the one on the PATH")
		return ""
	}
	return path
}

// startTransfer returns the running plugin, starting it if it does not run.
func (s *Server) startTransfer() (*transferRun, error) {
	t := &s.transfer
	t.changing.Lock()
	defer t.changing.Unlock()
	if run := t.running(); run != nil {
		return run, nil
	}
	s.mu.Lock()
	closing := s.closing
	s.mu.Unlock()
	if closing {
		return nil, errTransferClosed
	}
	dir := filepath.Join(s.hostPluginDir(), hostbridge.MigrationPlugin)
	manifest, err := hostbridge.LoadManifest(dir)
	if err != nil {
		return nil, err
	}
	if reason := manifest.Unavailable(version.PluginEngine, true); reason != "" {
		return nil, errors.New(hostPluginUnavailable(reason))
	}
	ctx, end := context.WithCancelCause(s.lifetimeContext())
	run := &transferRun{ctx: ctx, end: end, plugin: &hostbridge.External{
		Manifest: manifest, Dir: dir, Contained: true,
		Interpreter: s.transferInterpreter(),
		Approve:     s.transferApprovals(ctx, manifest).approveTool,
		// Asked again each time the program starts: every start has a token of
		// its own.
		Env: func(context.Context) ([]string, error) {
			token := randomToken()[:48]
			t.mu.Lock()
			t.token = token
			t.mu.Unlock()
			return []string{transferExecutableEnv + "=" + s.exe, transferTokenEnv + "=" + token}, nil
		},
	}}
	if err := run.plugin.Start(ctx); err != nil {
		end(hostbridge.ErrToolsClosed)
		diagnostics.Log("warn", "transfer", fmt.Sprintf("start error=%v", err))
		return nil, err
	}
	t.mu.Lock()
	t.run = run
	t.mu.Unlock()
	diagnostics.Log("info", "transfer", "plugin started")
	go s.closeTransferOnLock(run)
	return run, nil
}

// transferApprovals asks about the page's calls in this computer's window.
// Exporting is asked about every time; a look at how far a device migration
// is, which the user let through before, never.
func (s *Server) transferApprovals(life context.Context, manifest hostbridge.Manifest) *hostApprovals {
	approvals := s.hostToolsApprovals(life)
	approvals.remoteAsk = nil
	approvals.permissions = map[string][]string{manifest.Name: manifest.Permissions}
	for _, tool := range []string{"export_current", "export_package"} {
		approvals.neverAlways[manifest.Name+"/"+tool] = true
	}
	approvals.unaskedTools = map[string]bool{manifest.Name + "/migration_status": true}
	approvals.note = transferNote
	return approvals
}

// transferNote is what a question about an export says besides the facts: the
// file it makes holds the account's sign-ins, unless it is of the device alone.
func transferNote(request hostbridge.ToolRequest) string {
	if request.Tool != "export_current" && request.Tool != "export_package" {
		return ""
	}
	var arguments struct {
		Source string `json:"source"`
	}
	if json.Unmarshal([]byte(request.Arguments), &arguments) == nil && arguments.Source == "device" {
		return ""
	}
	return "导出的文件里有这个账号的登录信息，拿到文件和密码的人可以直接登录。"
}

func (t *transferPlugin) pollEvery() time.Duration {
	if t.poll > 0 {
		return t.poll
	}
	return transferPoll
}

func (t *transferPlugin) running() *transferRun {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.run
}

// authenticates reports whether token is the one the plugin was started with.
func (t *transferPlugin) authenticates(token string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.run != nil && equalSecret(token, t.token)
}

// busyLocked names the work that must not be cut short, or is empty.
func (t *transferPlugin) busyLocked() string {
	if t.export.running {
		return transferWork["export_current"]
	}
	for tool, calls := range t.working {
		if calls > 0 {
			return transferWork[tool]
		}
	}
	return ""
}

func (t *transferPlugin) busy() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.busyLocked()
}

// begin marks a call of tool that was let through; the returned function ends
// it. It fails when run has ended since.
func (t *transferPlugin) begin(run *transferRun, tool string) (func(), bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.run != run {
		return nil, false
	}
	if transferWork[tool] == "" {
		return func() {}, true
	}
	if t.working == nil {
		t.working = map[string]int{}
	}
	t.working[tool]++
	return func() {
		t.mu.Lock()
		t.working[tool]--
		t.mu.Unlock()
	}, true
}

// transferBusyError keeps the plugin as it is while it does work that must
// not be cut short.
type transferBusyError struct{ work string }

func (e transferBusyError) Error() string {
	return "容器迁移正在" + e.work + "，请等它结束"
}

// failure is e as what stopped action.
func (e transferBusyError) failure(action string) *usererror.Failure {
	return usererror.Fail(action, "原因是容器迁移正在"+e.work, "等它结束后重试", nil)
}

// closeTransfer ends the plugin and every program it started. Without force
// it fails, changing nothing, while the plugin does work that must not be cut
// short.
func (s *Server) closeTransfer(force bool) error {
	t := &s.transfer
	t.changing.Lock()
	defer t.changing.Unlock()
	t.mu.Lock()
	run := t.run
	if work := t.busyLocked(); run != nil && work != "" && !force {
		t.mu.Unlock()
		return transferBusyError{work}
	}
	t.run, t.token = nil, ""
	t.mu.Unlock()
	if run == nil {
		return nil
	}
	run.end(hostbridge.ErrToolsClosed)
	run.plugin.Close()
	diagnostics.Log("info", "transfer", "plugin closed")
	return nil
}

// closeTransferOnLock ends the plugin, with the package it holds, once the
// account is locked and no work that must not be cut short is left.
func (s *Server) closeTransferOnLock(run *transferRun) {
	for {
		until, locked := s.account.lockState()
		if locked && s.closeTransfer(false) == nil {
			return
		}
		var changed <-chan struct{}
		if !locked && until != nil && until.Err() == nil {
			changed = until.Done()
		}
		timer := time.NewTimer(s.transfer.pollEvery())
		if changed != nil {
			timer.Stop()
		}
		select {
		case <-run.ctx.Done():
			timer.Stop()
			return
		case <-changed:
		case <-timer.C:
		}
	}
}

// callTransferTool answers the migration plugin's page.
func (s *Server) callTransferTool(w http.ResponseWriter, r *http.Request, method, name string, arguments json.RawMessage) {
	if !s.transferHere(r) {
		hostCallError(w, http.StatusForbidden, hostCallNotAllowed, errTransferElsewhere.Error())
		return
	}
	run, err := s.startTransfer()
	if err != nil {
		hostCallError(w, http.StatusConflict, hostCallUnavailable, transferStartFailure(err).Error())
		return
	}
	answerHostCall(w, run.plugin, method, arguments, transferCallWait, func() (any, error) {
		return s.callTransfer(r.Context(), run, name, arguments)
	})
}

func transferStartFailure(err error) error {
	if missing, ok := errors.AsType[*hostbridge.MissingProgramError](err); ok {
		return errors.New(missingProgramMessage(missing.Program))
	}
	if failure, ok := usererror.AsFailure(err); ok {
		return failure
	}
	return usererror.Unrecognized("打开容器迁移", err.Error(), "重新加载插件；仍失败时导出诊断包", err, usererror.ToolDiagnostics)
}

// callTransfer asks about and makes one call of the page. Once let through it
// is seen to its end, also when the page is gone meanwhile.
func (s *Server) callTransfer(ctx context.Context, run *transferRun, name string, arguments json.RawMessage) (*mcp.CallToolResult, error) {
	t := &s.transfer
	if name == "export_status" {
		return t.exportAnswer()
	}
	if err := run.plugin.ApproveFromView(ctx, name, arguments); err != nil {
		return nil, err
	}
	done, ok := t.begin(run, name)
	if !ok {
		return nil, errTransferClosed
	}
	defer done()
	result, err := run.plugin.CallApproved(run.ctx, name, arguments, transferCallWait)
	if name == "export_current" && err == nil && !result.IsError && toolField(result, "running") == true {
		t.mu.Lock()
		t.export = transferExport{started: true, running: true}
		t.mu.Unlock()
		go s.watchTransferExport(run)
	}
	return result, err
}

// watchTransferExport waits for the export under way and keeps its result.
func (s *Server) watchTransferExport(run *transferRun) {
	finish := func(result *mcp.CallToolResult, err error) {
		s.transfer.mu.Lock()
		s.transfer.export = transferExport{started: true, result: result, err: err}
		s.transfer.mu.Unlock()
	}
	for {
		select {
		case <-run.ctx.Done():
			finish(nil, errTransferClosed)
			return
		case <-time.After(s.transfer.pollEvery()):
		}
		// Without a limit: the plugin answers one call after another, and an
		// answer given up on would take the result with it.
		result, err := run.plugin.CallApproved(run.ctx, "export_status", json.RawMessage(`{}`), 0)
		if err == nil && !result.IsError && toolField(result, "running") == true {
			continue
		}
		if err != nil && run.ctx.Err() != nil {
			err = errTransferClosed
		}
		finish(result, err)
		return
	}
}

// exportAnswer is the plugin's answer to a look at the export.
func (t *transferPlugin) exportAnswer() (*mcp.CallToolResult, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case !t.export.started:
		return toolFailure(usererror.Fail("查看导出结果", "原因是没有正在进行的导出", "重新导出", nil)), nil
	case t.export.running:
		return toolAnswer(map[string]any{"running": true}), nil
	}
	return t.export.result, t.export.err
}

// toolAnswer is a tool's answer as the migration plugin gives it.
func toolAnswer(content map[string]any) *mcp.CallToolResult {
	return &mcp.CallToolResult{StructuredContent: content, Content: []mcp.Content{&mcp.TextContent{Text: "完成"}}}
}

// toolFailure is a tool's failure, whose text the page shows.
func toolFailure(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}
}

func toolField(result *mcp.CallToolResult, name string) any {
	content, _ := result.StructuredContent.(map[string]any)
	return content[name]
}
