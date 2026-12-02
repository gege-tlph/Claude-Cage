package workbench

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Lee-xeo/Claude-Cage/internal/desktop"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

const (
	hostApprovalWait       = 2 * time.Minute
	hostApprovalCommandMax = 4000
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
	prompt := remoteApprovalPrompt{
		Kind:    "command",
		Project: request.Project,
		Dir:     request.Dir,
		Shell:   request.Shell,
		Command: request.Command,
	}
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
	shown := request.Command + request.Dir + request.Shell + request.Stdin
	length := len(request.Command) + len(request.Stdin)
	if err := showable(shown, length); err != nil {
		return err
	}
	err := a.askUnlessAllowed(ctx, hostGrantPlugin+hostCommandsPlugin, hostCommandsPermissions,
		"允许 Claude 在这台电脑上运行命令？", hostApprovalMessage(request, a.allowAnyDir), prompt, true, false)
	if err == nil && !a.allowAnyDir && a.checkProject != nil {
		return a.checkProject(request.Project)
	}
	return err
}

func (a *hostApprovals) approveFile(ctx context.Context, request hostbridge.FileRequest) error {
	if a.alwaysAllowed(hostGrantPlugin+hostCommandsPlugin, hostCommandsPermissions) {
		return nil
	}
	prompt := remoteApprovalPrompt{
		Kind:      "tool",
		Plugin:    hostCommandsPlugin,
		Tool:      request.Tool,
		Arguments: request.Summary,
	}
	action := "允许 Claude 读取这台电脑上的文件？"
	if request.Write {
		action = "允许 Claude 修改这台电脑上的文件？"
	}
	if err := showable(request.Summary, len(request.Summary)); err != nil {
		return err
	}
	return a.askUnlessAllowed(ctx, hostGrantPlugin+hostCommandsPlugin, hostCommandsPermissions,
		action,
		"工具　"+request.Tool+"\n路径　"+request.Path+"\n\n"+request.Summary, prompt, true, false)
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

// hostApprovalMessage names where the command runs, in which shell, and the
// consequence of allowing it; names and states only. A host-mode request may
// come without a project.
//
// Each form is one whole template, so the interface can translate it.
func hostApprovalMessage(request hostbridge.CommandRequest, computerWide bool) string {
	command := request.Command
	if request.Stdin != "" {
		command = request.Command + "\n\n标准输入\n" + request.Stdin
	}
	shell := hostbridge.ShellName(request.Shell)
	if request.Project == "" {
		return "目录　" + request.Dir + "\n命令行　" + shell + "\n\n" + command + "\n\n命令以你的用户权限运行，可以访问这台电脑上的任何内容。"
	}
	return "项目「" + filepath.Base(request.Project) + "」\n目录　" + request.Dir + "\n命令行　" + shell + "\n\n" + command + "\n\n命令以你的用户权限运行，可以访问这台电脑上的任何内容。"
}
