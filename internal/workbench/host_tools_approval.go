package workbench

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Lee-xeo/Claude-Cage/internal/desktop"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"golang.org/x/text/width"
)

const (
	hostApprovalWait       = 2 * time.Minute
	hostApprovalCommandMax = 4000
	// A dialog does not scroll: text below the screen's edge is cut off
	// unseen. On a 1280x720 screen a Windows message box shows about 36
	// lines, the macOS and zenity dialogs a few less; with the dialog's own
	// lines around it, 30 lines of request fit. A line wraps at about 100
	// columns, a wide character taking two.
	hostApprovalLineMax   = 30
	hostApprovalLineWidth = 100
)

var hostCommandsPermissions = []string{"commands", "files"}

// approvalAsk shows a question and returns the answer. always says whether
// "always allow" is offered; without it the answer is Deny or Once.
type approvalAsk func(ctx context.Context, title, msg string, always bool) (desktop.Scope, bool)

// hostApprovals asks the user before each command Claude runs on this
// computer and each call to a plugin's tool. "Always" is remembered in
// grants for one external plugin, until the user takes it back. Host mode
// (commands and local files) is allowed for good only on the plugin page,
// which confirms it: its dialogs offer only once and deny.
type hostApprovals struct {
	checkProject func(string) error
	ask          approvalAsk
	remoteAsk    func(ctx context.Context, prompt remoteApprovalPrompt) (desktop.Scope, bool)
	// allowAnyDir lets commands run outside the open projects; checkProject
	// is then not asked.
	allowAnyDir bool
	// grants is nil where nothing is remembered beyond this start.
	grants *hostGrants
	// permissions are those each loaded plugin declares.
	permissions map[string][]string
	// unasked are the plugins whose tools need no approval.
	unasked map[string]bool
	// neverAlways lists "plugin/tool" keys that must always be confirmed per
	// call even when the plugin itself has an "always allow" grant.
	neverAlways map[string]bool
	// dialog keeps one question on screen at a time.
	dialog  sync.Mutex
	mu      sync.Mutex
	allowed map[string]bool
}

func newHostApprovals() *hostApprovals {
	return &hostApprovals{ask: desktop.AskScope, allowed: map[string]bool{}, unasked: map[string]bool{}, neverAlways: map[string]bool{}}
}

func (a *hostApprovals) approve(ctx context.Context, request hostbridge.CommandRequest) error {
	if !a.allowAnyDir && a.checkProject != nil {
		if err := a.checkProject(request.Project); err != nil {
			return err
		}
	}
	// Allowed for good on the plugin page: long scripts and agent prompts run
	// without a dialog to fit in. A grant for one project, from before host
	// mode, allows nothing: it was given for commands that could reach only
	// the project, and a host-mode command reaches the whole computer.
	if a.alwaysAllowed(hostGrantPlugin+hostCommandsPlugin, hostCommandsPermissions) {
		if strings.ContainsRune(request.Command, '\x00') || strings.ContainsRune(request.Stdin, '\x00') {
			return unshowableRequest("the request contains NUL bytes and was not run")
		}
		if !a.allowAnyDir && a.checkProject != nil {
			return a.checkProject(request.Project)
		}
		return nil
	}
	body, err := hostCommandApprovalText(request)
	if err != nil {
		return err
	}
	// The remote protocol's command field is the whole text the dialog
	// shows, so a client of an older version shows the environment variables
	// and standard input too.
	prompt := remoteApprovalPrompt{
		Kind:    "command",
		Project: request.Project,
		Dir:     request.Dir,
		Shell:   request.Shell,
		Command: body,
	}
	err = a.askUnlessAllowed(ctx, hostGrantPlugin+hostCommandsPlugin, hostCommandsPermissions,
		"允许 Claude 在这台电脑上运行命令？", hostApprovalMessage(request, body), prompt, true, false)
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
	action := "允许 Claude 读取这台电脑上的文件？"
	if request.Write {
		action = "允许 Claude 修改这台电脑上的文件？"
	}
	return a.askUnlessAllowed(ctx, hostGrantPlugin+hostCommandsPlugin, hostCommandsPermissions,
		action,
		"工具　"+request.Tool+"\n路径　"+request.Path+"\n\n"+body, prompt, true, false)
}

// approveTool asks about one call to a plugin's tool. "Always" covers that
// plugin for as long as it declares no further permission.
func (a *hostApprovals) approveTool(ctx context.Context, request hostbridge.ToolRequest) error {
	if a.unasked[request.Plugin] {
		return nil
	}
	forceAsk := a.neverAlways[request.Plugin+"/"+request.Tool]
	title, source := "允许 Claude 使用这台电脑上的插件？", ""
	if request.FromView {
		title, source = "允许插件页面使用它的工具？", "\n来源　插件自己的页面"
	}
	prompt := remoteApprovalPrompt{
		Kind:      "tool",
		Plugin:    request.Plugin,
		Tool:      request.Tool,
		Arguments: request.Arguments,
		FromView:  request.FromView,
	}
	footer := "\n\n插件以你的用户权限运行。「始终允许」会记住对该插件的授权，以后不再询问；可以在插件页随时撤销。"
	if forceAsk {
		footer = "\n\n此敏感控制操作不支持始终允许，每次执行均需由你确认。"
	}
	return a.decideWithOptions(ctx, hostGrantPlugin+request.Plugin, a.permissions[request.Plugin], request.Arguments, len(request.Arguments),
		title,
		"插件「"+request.Plugin+"」\n工具　"+request.Tool+source+"\n\n"+request.Arguments+footer, prompt, forceAsk)
}

// unshowableRequest is a request refused before anyone is asked, because the
// dialog could not show it in full.
type unshowableRequest string

func (e unshowableRequest) Error() string { return string(e) }

// decide asks unless key was already allowed. shown is the text the user
// must be able to read in full to judge the request.
func (a *hostApprovals) decide(ctx context.Context, key string, permissions []string, shown string, length int, title, message string, prompt remoteApprovalPrompt) error {
	return a.decideWithOptions(ctx, key, permissions, shown, length, title, message, prompt, false)
}

func (a *hostApprovals) decideWithOptions(ctx context.Context, key string, permissions []string, shown string, length int, title, message string, prompt remoteApprovalPrompt, forceAsk bool) error {
	if err := showable(shown, length); err != nil {
		return err
	}
	return a.askUnlessAllowed(ctx, key, permissions, title, message, prompt, !forceAsk, !forceAsk)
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
// offerAlways the dialog offers "always allow", and that answer is
// remembered; without it, an "always" answer, as from a remote client of an
// older version, allows this one call.
func (a *hostApprovals) askUnlessAllowed(ctx context.Context, key string, permissions []string, title, message string, prompt remoteApprovalPrompt, useGrant, offerAlways bool) error {
	if useGrant && a.alwaysAllowed(key, permissions) {
		return nil
	}
	a.dialog.Lock()
	defer a.dialog.Unlock()
	// Another call may have been answered for good while this one waited.
	if useGrant && a.alwaysAllowed(key, permissions) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, hostApprovalWait)
	defer cancel()
	prompt.OnceOnly = !offerAlways
	var scope desktop.Scope
	var answered bool
	if a.remoteAsk != nil {
		scope, answered = a.remoteAsk(ctx, prompt)
	}
	if !answered && a.ask != nil {
		scope, answered = a.ask(ctx, title, message, offerAlways)
	}
	if scope == desktop.Always && !offerAlways {
		scope = desktop.Once
	}
	switch {
	case !answered:
		return errors.New("no approval dialog could be shown on the user's computer, so nothing was run")
	case scope == desktop.Always:
		// Kept for this start even if it cannot be written down.
		a.mu.Lock()
		a.allowed[key] = true
		a.mu.Unlock()
		if a.grants != nil {
			_ = a.grants.grant(key, permissions)
		}
	case scope != desktop.Once:
		return errors.New("the user did not approve this request, so nothing was run")
	}
	return nil
}

func (a *hostApprovals) alwaysAllowed(key string, permissions []string) bool {
	a.mu.Lock()
	allowed := a.allowed[key]
	a.mu.Unlock()
	return allowed || a.grants != nil && a.grants.allowed(key, permissions)
}

// hostCommandApprovalText is what the user approves for a command: whether
// it runs in the background and for how long, the command, the environment
// variables the caller sets, one KEY=VALUE a line, and its standard input. A request the dialog cannot show in full is
// refused before anyone is asked, saying what to change.
func hostCommandApprovalText(request hostbridge.CommandRequest) (string, error) {
	for name, value := range request.Env {
		// One variable a line: a line break would let a value pass for
		// another variable.
		if strings.ContainsFunc(name+value, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) {
			return "", usererror.Fail("运行命令", "原因是环境变量含控制字符、换行或不可见字符，确认框无法逐行显示", "去掉这些环境变量，需要时直接写进命令", nil)
		}
	}
	body := request.Command
	if len(request.Env) > 0 {
		body = body + "\n\n环境变量\n" + hostApprovalEnvText(request.Env)
	}
	if request.Stdin != "" {
		body = body + "\n\n标准输入\n" + request.Stdin
	}
	// A background command goes on after the call returns, for up to its
	// time limit: said first, as a state.
	if request.Background {
		status := "后台运行"
		if limit := usererror.Duration(request.Timeout); limit != "" {
			status = "后台运行 · 最长 " + limit
		}
		body = status + "\n\n" + body
	}
	if hiddenText(body + request.Dir + request.Shell + request.Project) {
		return "", usererror.Fail("运行命令", "原因是确认内容含控制字符或不可见字符，确认框无法完整显示", "去掉这些字符后再运行", nil)
	}
	next := "拆成几条较短的命令，长输入先分几次写进文件，或去掉不需要的环境变量"
	if len(body) > hostApprovalCommandMax {
		return "", usererror.Fail("运行命令", hostApprovalTooLong(len(body)), next, nil)
	}
	if lines := hostApprovalLines(body) + hostApprovalLines(request.Dir); lines > hostApprovalLineMax {
		return "", usererror.Fail("运行命令", hostApprovalTooManyLines(lines), next, nil)
	}
	return body, nil
}

// hostApprovalEnvText is one KEY=VALUE a line, by name.
func hostApprovalEnvText(env map[string]string) string {
	names := make([]string, 0, len(env))
	for name := range env {
		names = append(names, name)
	}
	sort.Strings(names)
	lines := make([]string, len(names))
	for i, name := range names {
		lines[i] = name + "=" + env[name]
	}
	return strings.Join(lines, "\n")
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

// hostApprovalMessage names where the command runs, in which shell, and the
// consequence of allowing it; names and states only. body is the command
// with its environment variables and standard input. A host-mode request may
// come without a project.
//
// Each form is one whole template, so the interface can translate it.
func hostApprovalMessage(request hostbridge.CommandRequest, body string) string {
	shell := hostbridge.ShellName(request.Shell)
	if request.Project == "" {
		return "目录　" + request.Dir + "\n命令行　" + shell + "\n\n" + body + "\n\n命令以你的用户权限运行，可以访问这台电脑上的任何内容。"
	}
	return "项目「" + filepath.Base(request.Project) + "」\n目录　" + request.Dir + "\n命令行　" + shell + "\n\n" + body + "\n\n命令以你的用户权限运行，可以访问这台电脑上的任何内容。"
}
