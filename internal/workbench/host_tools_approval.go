package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/Lee-xeo/Claude-Cage/internal/desktop"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"golang.org/x/text/width"
)

const (
	hostApprovalWait       = 2 * time.Minute
	hostApprovalCommandMax = 4000
	// A system dialog does not scroll: text below the screen's edge is cut
	// off unseen. On a 1280x720 screen a Windows message box shows about 36
	// lines, the macOS and zenity dialogs a few less; with the dialog's own
	// lines around it, 30 lines of request fit. A line wraps at about 100
	// columns, a wide character taking two. The window shows the same
	// requests: one rule for every place a question is asked.
	hostApprovalLineMax   = 30
	hostApprovalLineWidth = 100
)

var hostCommandsPermissions = []string{"commands", "files"}

// approvalAsk shows a question in a system dialog and returns the answer.
// always says whether "always allow" is offered; without it the answer is
// Deny or Once.
type approvalAsk func(ctx context.Context, title, msg string, always bool) (desktop.Scope, bool)

// uiApprovalAsk asks in the Cage lite window; answered is false when no
// window is there to ask.
type uiApprovalAsk func(ctx context.Context, req uiApprovalRequest) (desktop.Scope, bool)

// hostApprovals asks the user before each command Claude runs on this
// computer and each call to a plugin's tool: in a remote desktop client
// attached to this server, else in the Cage lite window, else in a system
// dialog. "Always" is remembered in grants until the user takes it back on
// the plugin settings page or the plugin page; one that cannot be written down
// allows that one call. "Deny" refuses that one call and is never
// remembered.
type hostApprovals struct {
	checkProject func(string) error
	ask          approvalAsk
	uiAsk        uiApprovalAsk
	// uiWait marks a request as waiting for its turn in the window, until
	// the call it returns, so the window can show how many wait.
	uiWait func() func()
	// uiNotice tells the window about an answer already given; it reports
	// whether a window was there.
	uiNotice  func(text string) bool
	remoteAsk func(ctx context.Context, prompt remoteApprovalPrompt) (desktop.Scope, bool)
	// allowAnyDir lets commands run outside the open projects; checkProject
	// is then not asked.
	allowAnyDir bool
	// grants is nil where nothing is remembered: "always" then allows one
	// call.
	grants *hostGrants
	// permissions are those each loaded plugin declares.
	permissions map[string][]string
	// unasked are the plugins whose tools need no approval.
	unasked map[string]bool
	// neverAlways lists "plugin/tool" keys that must always be confirmed per
	// call even when the plugin itself has an "always allow" grant.
	neverAlways map[string]bool
	// unaskedTools lists "plugin/tool" keys that need no approval in a plugin
	// that otherwise does.
	unaskedTools map[string]bool
	// note, when set, is a sentence a question about a call says besides the
	// facts, or empty.
	note func(hostbridge.ToolRequest) string
	// life, when set, ends when the tools asked about are closed: a question
	// still open then goes away, and an answer to it allows nothing.
	life context.Context
	// lock, when set, reports whether the account is locked and a context
	// that ends the next time it may have been. While it is locked nobody
	// is asked: whoever sits there may not be the user. What is always
	// allowed was allowed by the user before, and still runs.
	lock func() (until context.Context, locked bool)
	// dialog holds one value while a question is on screen, to keep it to
	// one at a time.
	dialog chan struct{}
}

func newHostApprovals() *hostApprovals {
	return &hostApprovals{ask: desktop.AskScope, dialog: make(chan struct{}, 1), unasked: map[string]bool{}, neverAlways: map[string]bool{}}
}

// askInWindow has a asks in the Cage lite window first.
func (s *Server) askInWindow(a *hostApprovals) {
	a.uiAsk, a.uiWait, a.uiNotice = s.uiApprovals.ask, s.uiApprovals.wait, s.uiApprovals.notice
	s.uiApprovals.mu.Lock()
	s.uiApprovals.tab = s.toolCallTab
	s.uiApprovals.mu.Unlock()
}

func (a *hostApprovals) approve(ctx context.Context, request hostbridge.CommandRequest) error {
	if !a.allowAnyDir && a.checkProject != nil {
		if err := a.checkProject(request.Project); err != nil {
			return err
		}
	}
	// Allowed for good: long scripts and agent prompts run without a
	// question to fit in. A grant for one project, from before host mode,
	// allows nothing: it was given for commands that could reach only the
	// project, and a host-mode command reaches the whole computer.
	if a.alwaysAllowed(hostGrantPlugin+hostCommandsPlugin, hostCommandsPermissions) {
		if strings.ContainsRune(request.Command, '\x00') || strings.ContainsRune(request.Stdin, '\x00') {
			return unshowableRequest("the request contains NUL bytes and was not run")
		}
		if !a.allowAnyDir && a.checkProject != nil {
			return a.checkProject(request.Project)
		}
		return nil
	}
	text, err := hostCommandApprovalText(request)
	if err != nil {
		return err
	}
	// The remote protocol's command field is the whole text the dialog
	// shows, so a client of an older version shows the standard input and
	// run options too.
	prompt := remoteApprovalPrompt{
		Kind:    "command",
		Project: request.Project,
		Dir:     request.Dir,
		Shell:   request.Shell,
		Command: text.body,
	}
	ui := uiApprovalRequest{
		Kind:        "command",
		Target:      "local",
		Project:     request.Project,
		ProjectName: approvalProjectName(request.Project),
		Dir:         request.Dir,
		Shell:       hostbridge.ShellName(request.Shell),
		Command:     request.Command,
		Stdin:       request.Stdin,
		Options:     text.options,
		Background:  request.Background,
		TimeLimit:   int(request.Timeout / time.Second),
		Permissions: hostCommandsPermissions,
	}
	err = a.askUnlessAllowed(ctx, hostGrantPlugin+hostCommandsPlugin, hostCommandsPermissions,
		"允许 Claude 在这台电脑上运行命令？", hostApprovalMessage(request, text.body), prompt, ui, true, true)
	if err == nil && !a.allowAnyDir && a.checkProject != nil {
		return a.checkProject(request.Project)
	}
	return err
}

// hostFileActions name each local file tool's operation in a refusal.
var hostFileActions = map[string]string{
	"read_local_file":    "读取文件",
	"write_local_file":   "写入文件",
	"edit_local_file":    "编辑文件",
	"list_local_dir":     "列出目录",
	"search_local_files": "搜索文件",
}

func (a *hostApprovals) approveFile(ctx context.Context, request hostbridge.FileRequest) error {
	if a.alwaysAllowed(hostGrantPlugin+hostCommandsPlugin, hostCommandsPermissions) {
		return nil
	}
	body, err := hostFileApprovalText(request)
	if err != nil {
		return err
	}
	// As for commands, the remote arguments are the whole text the dialog
	// shows.
	prompt := remoteApprovalPrompt{
		Kind:      "tool",
		Plugin:    hostCommandsPlugin,
		Tool:      request.Tool,
		Arguments: body,
	}
	newline := strings.NewReplacer("\r\n", "\n")
	ui := uiApprovalRequest{
		Kind:        "tool",
		Target:      "local",
		Plugin:      hostCommandsPlugin,
		Tool:        request.Tool,
		Path:        request.Path,
		Summary:     request.Summary,
		Permissions: hostCommandsPermissions,
	}
	switch request.Tool {
	case "write_local_file":
		ui.Content = newline.Replace(request.Content)
	case "edit_local_file":
		ui.OldText, ui.NewText = newline.Replace(request.OldText), newline.Replace(request.NewText)
	}
	action := "允许 Claude 读取这台电脑上的文件？"
	if request.Write {
		action = "允许 Claude 修改这台电脑上的文件？"
	}
	message := strings.Join([]string{
		"工具　" + request.Tool,
		"路径　" + request.Path,
		approvalRunsHere,
	}, "\n") + "\n\n" + body
	return a.askUnlessAllowed(ctx, hostGrantPlugin+hostCommandsPlugin, hostCommandsPermissions,
		action, message, prompt, ui, true, true)
}

// approvalRunsHere names where a request runs, in a system dialog.
const approvalRunsHere = "运行于　这台电脑 · 当前用户"

// approveTool asks about one call to a plugin's tool. "Always" covers that
// plugin for as long as it declares no further permission.
func (a *hostApprovals) approveTool(ctx context.Context, request hostbridge.ToolRequest) error {
	if a.unasked[request.Plugin] || a.unaskedTools[request.Plugin+"/"+request.Tool] {
		return nil
	}
	forceAsk := a.neverAlways[request.Plugin+"/"+request.Tool]
	if !forceAsk {
		if allowed, err := a.grantedWithoutDialog(hostGrantPlugin+request.Plugin, a.permissions[request.Plugin], request.Arguments); allowed {
			return err
		}
	}
	if err := showable(request.Arguments, len(request.Arguments)); err != nil {
		return err
	}
	title := "允许 Claude 使用这台电脑上的插件？"
	if request.FromView {
		title = "允许插件页面使用它的工具？"
	}
	prompt := remoteApprovalPrompt{
		Kind:      "tool",
		Plugin:    request.Plugin,
		Tool:      request.Tool,
		Arguments: request.Arguments,
		FromView:  request.FromView,
	}
	ui := uiApprovalRequest{
		Kind:        "tool",
		Target:      "local",
		Plugin:      request.Plugin,
		Tool:        request.Tool,
		Arguments:   request.Arguments,
		Permissions: a.permissions[request.Plugin],
		FromView:    request.FromView,
	}
	message := hostToolApprovalMessage("", request.Plugin, request.Tool, request.Arguments, request.FromView, forceAsk, approvalRunsHere, a.permissions[request.Plugin])
	if a.note != nil {
		if ui.Note = a.note(request); ui.Note != "" {
			message = ui.Note + "\n\n" + message
		}
	}
	return a.askUnlessAllowed(ctx, hostGrantPlugin+request.Plugin, a.permissions[request.Plugin], title, message,
		prompt, ui, !forceAsk, !forceAsk)
}

// hostToolApprovalMessage is a system dialog's text for a call to a plugin's
// tool: names and values, a line each, then the arguments as sent.
func hostToolApprovalMessage(host, plugin, tool, arguments string, fromView, forceAsk bool, runsAt string, permissions []string) string {
	lines := []string{}
	if host != "" {
		lines = append(lines, "远程主机　"+host)
	}
	lines = append(lines, "插件　"+plugin, "工具　"+tool)
	if fromView {
		lines = append(lines, "来源　插件页面")
	}
	lines = append(lines, runsAt)
	if names := approvalPermissionNames(permissions); names != "" {
		lines = append(lines, "权限　"+names)
	}
	if forceAsk {
		lines = append(lines, "授权　每次确认")
	}
	return strings.Join(lines, "\n") + "\n\n参数\n" + arguments
}

// approvalPermissionNames names the permissions as the plugin page does.
func approvalPermissionNames(permissions []string) string {
	known := map[string]string{"files": "读写文件", "commands": "运行命令", "screen": "查看屏幕", "input": "控制键盘和鼠标", "network": "访问网络"}
	names := make([]string, 0, len(permissions))
	for _, permission := range permissions {
		if name := known[permission]; name != "" {
			names = append(names, name)
		} else {
			names = append(names, permission)
		}
	}
	return strings.Join(names, "、")
}

func approvalProjectName(project string) string {
	name := filepath.Base(project)
	if project == "" || name == "." || name == string(filepath.Separator) {
		return project
	}
	return name
}

// unshowableRequest is a request refused before anyone is asked, because the
// dialog could not show it in full.
type unshowableRequest string

func (e unshowableRequest) Error() string { return string(e) }

// decide asks unless key was already allowed. shown is the text the user
// must be able to read in full to judge the request.
func (a *hostApprovals) decide(ctx context.Context, key string, permissions []string, shown string, length int, title, message string, prompt remoteApprovalPrompt, ui uiApprovalRequest) error {
	if allowed, err := a.grantedWithoutDialog(key, permissions, shown); allowed {
		return err
	}
	if err := showable(shown, length); err != nil {
		return err
	}
	return a.askUnlessAllowed(ctx, key, permissions, title, message, prompt, ui, true, true)
}

// grantedWithoutDialog reports whether key is allowed for good, so no dialog
// opens and nothing has to fit one: a long call to a plugin the user always
// allows runs, as for the built-in commands plugin (upstream issue #1602).
// A NUL still refuses it. Tools asked about every time (neverAlways) do not
// come here.
func (a *hostApprovals) grantedWithoutDialog(key string, permissions []string, shown string) (bool, error) {
	if !a.alwaysAllowed(key, permissions) {
		return false, nil
	}
	if strings.ContainsRune(shown, 0) {
		return true, unshowableRequest("the request contains a NUL character and was not run")
	}
	return true, nil
}

// hiddenText reports whether s has characters a dialog cannot show as they
// are: control characters other than line breaks and tabs, and invisible
// format characters. Either can hide part of a request.
func hiddenText(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return (unicode.IsControl(r) && r != '\n' && r != '\t') || unicode.Is(unicode.Cf, r)
	})
}

// showable refuses a request the dialog cannot show faithfully: the user
// cannot judge it.
func showable(shown string, length int) error {
	if hiddenText(shown) {
		return unshowableRequest("the request contains control or invisible characters and was not run")
	}
	if length > hostApprovalCommandMax {
		return unshowableRequest("the request is too long to show for approval and was not run; put long content in a file")
	}
	return nil
}

// askUnlessAllowed asks unless useGrant and key was already allowed. With
// offerAlways the question offers "always allow", and that answer is
// remembered; without it, an "always" answer, as from a remote client of an
// older version, allows this one call. A refusal, and the wait running out,
// refuse this one call.
func (a *hostApprovals) askUnlessAllowed(ctx context.Context, key string, permissions []string, title, message string, prompt remoteApprovalPrompt, ui uiApprovalRequest, useGrant, offerAlways bool) error {
	if useGrant && a.alwaysAllowed(key, permissions) {
		return nil
	}
	ctx, end := context.WithCancelCause(ctx)
	defer end(nil)
	if err := a.ended(ctx); err != nil {
		return err
	}
	if a.life != nil {
		defer context.AfterFunc(a.life, func() { end(hostbridge.ErrToolsClosed) })()
	}
	if a.lock != nil {
		go a.endOnLock(ctx, end)
	}
	if a.uiWait != nil {
		defer a.uiWait()()
	}
	select {
	case a.dialog <- struct{}{}:
		defer func() { <-a.dialog }()
	case <-ctx.Done():
	}
	if err := a.ended(ctx); err != nil {
		return err
	}
	// Another call may have been answered for good while this one waited.
	if useGrant && a.alwaysAllowed(key, permissions) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, hostApprovalWait)
	defer cancel()
	// once_only is ours, force_ask upstream's: a client of either kind then
	// offers no "always allow".
	prompt.OnceOnly, prompt.ForceAsk, ui.ForceAsk = !offerAlways, !offerAlways, !offerAlways
	var scope desktop.Scope
	var answered bool
	if a.remoteAsk != nil {
		scope, answered = a.remoteAsk(ctx, prompt)
	}
	if !answered && a.uiAsk != nil && ui.Kind != "" {
		ui.toolUse = hostbridge.ToolUseID(ctx)
		scope, answered = a.uiAsk(ctx, ui)
	}
	// Once the question is over no other way of asking is tried. A window
	// that went away because the account was locked ends it too.
	if !answered && a.ask != nil && a.ended(ctx) == nil {
		scope, answered = a.ask(ctx, title, message, offerAlways)
	}
	// An answer that came after the wait ran out, or after the call was
	// given up, allows nothing (upstream dda5db38).
	if err := a.ended(ctx); err != nil {
		return err
	}
	if scope == desktop.Always && !offerAlways {
		scope = desktop.Once
	}
	switch {
	case !answered:
		return errors.New("no approval dialog could be shown on the user's computer, so nothing was run")
	case scope == desktop.Always:
		// Only a grant written down allows for good: it is the one the
		// plugin settings page lists and takes back. One that cannot be
		// written is not given; this call is allowed once, and the window
		// says so.
		if err := a.remember(key, permissions); err != nil {
			a.alwaysNotSaved(err)
		}
	case scope != desktop.Once:
		return errors.New("the user did not approve this request, so nothing was run")
	}
	return nil
}

// errAccountLocked is the refusal of a request that needs an answer while the
// account is locked.
var errAccountLocked = errors.New("the app on the user's computer is locked, so nobody can approve this request and nothing was run; try again after the user unlocks it")

// ended is the refusal of a request nobody can answer any more, or nil while
// someone still can.
func (a *hostApprovals) ended(ctx context.Context) error {
	if a.lock != nil {
		if _, locked := a.lock(); locked {
			return errAccountLocked
		}
	}
	cause := context.Cause(ctx)
	switch {
	case errors.Is(cause, errAccountLocked):
		return errAccountLocked
	case errors.Is(cause, hostbridge.ErrToolsClosed) || a.life != nil && a.life.Err() != nil:
		return fmt.Errorf("the approval request ended without an answer, so nothing was run: %w", hostbridge.ErrToolsClosed)
	case cause != nil:
		return errors.New("the approval request ended without an answer, so nothing was run")
	}
	return nil
}

// endOnLock ends a question, until ctx does, once the account is locked.
// Signing in again while unlocked also ends the context lock gives, and the
// question stays.
func (a *hostApprovals) endOnLock(ctx context.Context, end context.CancelCauseFunc) {
	for {
		until, locked := a.lock()
		if locked {
			end(errAccountLocked)
			return
		}
		if until == nil || until.Err() != nil {
			// No account to lock.
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-until.Done():
		}
	}
}

// lockState reports whether there is an account and it is locked, and a
// context that ends the next time it is locked or signed in to. With no
// account there is no password that whoever answers could be missing. Nor is
// there when the window went away and left the environment running, and opens
// again without a password.
func (a *localAccount) lockState() (until context.Context, locked bool) {
	if a == nil {
		return nil, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.epoch, a.record != nil && len(a.key) != 32 && !a.record.opensWithoutPassword()
}

// opensWithoutPassword reports whether this computer's window signs in by
// itself the next time it opens.
func (r *accountRecord) opensWithoutPassword() bool {
	_, automatic := r.Devices["automatic"]
	return !r.RequireAuthentication && (automatic || r.TrustedDevice != "" || r.TrustedUnlock != nil)
}

func (a *hostApprovals) alwaysAllowed(key string, permissions []string) bool {
	return a.grants != nil && a.grants.allowed(key, permissions)
}

// remember writes down an "always allow".
func (a *hostApprovals) remember(key string, permissions []string) error {
	if a.grants == nil {
		return errors.New("no grant store")
	}
	return a.grants.grant(key, permissions)
}

// alwaysNotSaved tells the user that an "always allow" was not kept and the
// call ran once: in the window, and in the log either way.
func (a *hostApprovals) alwaysNotSaved(err error) {
	diagnostics.Log("warn", "host-tools", "always allow not saved error="+err.Error())
	if a.uiNotice != nil {
		a.uiNotice(noticeText(alwaysNotSavedFailure(err)))
	}
}

// alwaysNotSavedFailure is the failure an "always allow" that could not be
// written shows: what failed, that this call ran once, the error, and the
// next step.
func alwaysNotSavedFailure(err error) *usererror.Failure {
	failure := usererror.Fail("保存始终允许", "原因是授权记录写入出错，这次按允许一次运行", "下次询问时再选始终允许；仍失败时导出诊断包", err, usererror.ToolDiagnostics)
	raw := err.Error()
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		// The path is the profile's; the error is what the user can act on.
		raw = pathErr.Err.Error()
	}
	if runes := []rune(raw); len(runes) > 120 {
		raw = string(runes[:120]) + "…"
	}
	failure.Raw = raw
	return failure
}

// noticeText is a failure as a notice shows it: the first line, then the
// next step under it.
func noticeText(f *usererror.Failure) string {
	head := *f
	head.Next = ""
	if f.Next == "" {
		return head.Error()
	}
	return head.Error() + "\n" + f.NextLabel() + "：" + strings.TrimRight(f.Next, "。") + "。"
}

// hostCommandText is what the user approves for a command.
type hostCommandText struct {
	// body is the whole text a system dialog and a remote client show: the
	// command, its standard input and its run options.
	body string
	// options are the environment variables, background and time limit
	// the caller set, as JSON (upstream 70de0628).
	options string
}

// hostCommandApprovalText is what the user approves for a command: the
// command, its standard input and the run options the caller set. A request
// the dialog cannot show in full is refused before anyone is asked, saying
// what to change.
func hostCommandApprovalText(request hostbridge.CommandRequest) (hostCommandText, error) {
	for name, value := range request.Env {
		// One variable a line in the options: a line break would let a
		// value pass for another variable.
		if strings.ContainsFunc(name+value, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) {
			return hostCommandText{}, usererror.Fail("运行命令", "原因是环境变量含控制字符、换行或不可见字符，确认框无法逐行显示", "去掉这些环境变量，需要时直接写进命令", nil)
		}
	}
	options, err := hostCommandOptions(request)
	if err != nil {
		return hostCommandText{}, err
	}
	body := request.Command
	if request.Stdin != "" {
		body = body + "\n\n标准输入\n" + request.Stdin
	}
	if options != "" {
		body = body + "\n\n运行选项\n" + options
	}
	if hiddenText(body + request.Dir + request.Shell + request.Project) {
		return hostCommandText{}, usererror.Fail("运行命令", "原因是确认内容含控制字符或不可见字符，确认框无法完整显示", "去掉这些字符后再运行", nil)
	}
	next := "拆成几条较短的命令，长输入先分几次写进文件，或去掉不需要的环境变量"
	if len(body) > hostApprovalCommandMax {
		return hostCommandText{}, usererror.Fail("运行命令", hostApprovalTooLong(len(body)), next, nil)
	}
	if lines := hostApprovalLines(body) + hostApprovalLines(request.Dir); lines > hostApprovalLineMax {
		return hostCommandText{}, usererror.Fail("运行命令", hostApprovalTooManyLines(lines), next, nil)
	}
	return hostCommandText{body: body, options: options}, nil
}

// hostCommandOptions are the run options as the caller gives them, JSON with
// the names of the tool's input: the environment variables by name, whether
// the command runs in the background and its time limit. The limit shown is
// the one that applies, for a background command even when the caller set
// none. Nothing is escaped that JSON does not require.
func hostCommandOptions(request hostbridge.CommandRequest) (string, error) {
	limit := 0
	if request.Background || request.TimeoutSeconds > 0 {
		limit = int(request.Timeout / time.Second)
	}
	if len(request.Env) == 0 && !request.Background && limit == 0 {
		return "", nil
	}
	fields := struct {
		Env            map[string]string `json:"env,omitempty"`
		Background     bool              `json:"background,omitempty"`
		TimeoutSeconds int               `json:"timeout_seconds,omitempty"`
	}{request.Env, request.Background, limit}
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(fields); err != nil {
		return "", err
	}
	return strings.TrimSuffix(out.String(), "\n"), nil
}

// hostFileApprovalText is what the user approves for a local file
// operation: its summary and, for a write, the content; for an edit, the text
// replaced and its replacement. A request the dialog cannot show in full is
// refused before anyone is asked, saying what to change. Windows line ends
// show as line breaks.
func hostFileApprovalText(request hostbridge.FileRequest) (string, error) {
	action := hostFileActions[request.Tool]
	if action == "" {
		action = request.Tool
	}
	lines := strings.NewReplacer("\r\n", "\n")
	body, next := request.Summary, "缩短路径后再试"
	switch request.Tool {
	case "write_local_file":
		body = body + "\n\n内容\n" + lines.Replace(request.Content)
		next = "分成几次较小的写入，后几次用追加（append）写入"
	case "edit_local_file":
		body = body + "\n\n原文\n" + lines.Replace(request.OldText) + "\n\n新文\n" + lines.Replace(request.NewText)
		next = "分成几次较小的编辑"
	}
	if hiddenText(body + request.Path) {
		return "", usererror.Fail(action, "原因是确认内容含控制字符或不可见字符，确认框无法完整显示", "去掉这些字符后再试", nil)
	}
	if len(body) > hostApprovalCommandMax {
		return "", usererror.Fail(action, hostApprovalTooLong(len(body)), next, nil)
	}
	if lines := hostApprovalLines(body) + hostApprovalLines(request.Path); lines > hostApprovalLineMax {
		return "", usererror.Fail(action, hostApprovalTooManyLines(lines), next, nil)
	}
	return body, nil
}

func hostApprovalTooLong(size int) string {
	return fmt.Sprintf("原因是确认内容共 %d 字节，超过确认框能完整显示的 %d 字节", size, hostApprovalCommandMax)
}

func hostApprovalTooManyLines(lines int) string {
	return fmt.Sprintf("原因是确认内容约 %d 行，超过确认框能完整显示的 %d 行", lines, hostApprovalLineMax)
}

// hostApprovalLines is about how many lines text takes in a dialog, a line
// longer than hostApprovalLineWidth columns wrapping onto more.
func hostApprovalLines(text string) int {
	lines := 0
	for _, line := range strings.Split(text, "\n") {
		columns := 0
		for _, r := range line {
			switch kind := width.LookupRune(r).Kind(); {
			case r == '\t':
				columns += 4
			case kind == width.EastAsianWide || kind == width.EastAsianFullwidth:
				columns += 2
			default:
				columns++
			}
		}
		lines += max(1, (columns+hostApprovalLineWidth-1)/hostApprovalLineWidth)
	}
	return lines
}

// hostApprovalMessage is a system dialog's text for a command: the facts, a
// line each, as names and values, then the command with its standard input
// and run options. A host-mode request may come without a project.
func hostApprovalMessage(request hostbridge.CommandRequest, body string) string {
	lines := []string{}
	if request.Project != "" {
		lines = append(lines, "项目　"+approvalProjectName(request.Project))
	}
	lines = append(lines, "目录　"+request.Dir, "命令行　"+hostbridge.ShellName(request.Shell), approvalRunsHere)
	if request.Background {
		lines = append(lines, "运行方式　"+hostBackgroundState(request.Timeout))
	}
	return strings.Join(lines, "\n") + "\n\n命令\n" + body
}

// hostBackgroundState is the state of a command that goes on after the call
// returns, with how long it may run.
func hostBackgroundState(limit time.Duration) string {
	if text := usererror.Duration(limit); text != "" {
		return "后台运行 · 最长 " + text
	}
	return "后台运行"
}
