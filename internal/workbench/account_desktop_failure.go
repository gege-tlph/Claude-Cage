package workbench

import (
	"context"
	"errors"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

const openAccountDesktop = "打开 Claude Desktop" // the operation a numbered Desktop's failures name

// What keeps a numbered Desktop from opening, in three parts: the interface
// draws them on the Desktop's own page (ui window-failure.mjs), as it does an
// account browser's (errAccountBrowserStart and the others).
var (
	errAccountDesktopBusy    = usererror.Fail(openAccountDesktop, "原因是另一个操作仍在进行", "等它结束后重新打开", nil)
	errAccountDesktopStopped = usererror.Fail(openAccountDesktop, "原因是环境没有运行", "启动环境后重新打开", nil, usererror.ToolStart)
	errAccountDesktopRoute   = usererror.Fail(openAccountDesktop, "原因是此账号的线路网络还没有准备好", "重新打开；仍失败时导出诊断包", nil, usererror.ToolDiagnostics, usererror.ToolLog)
	// It runs, but its window did not show or did not come before the
	// browser's on their display (raiseAccountWindow).
	errAccountDesktopNoWindow = usererror.Fail(openAccountDesktop, "原因是 Claude Desktop 在运行，但 10 秒内没有显示窗口", "关闭此 Desktop 后重新打开", nil, usererror.ToolDiagnostics, usererror.ToolLog)
	errAccountDesktopBehind   = usererror.Fail(openAccountDesktop, "原因是窗口 3 秒内没有切到前面", "重新打开；仍失败时导出诊断包", nil, usererror.ToolDiagnostics, usererror.ToolLog)
	// The account's Desktop is the default one: a browser display is none.
	errAccountDesktopElsewhere = usererror.Fail(openAccountDesktop, "原因是此账号的 Desktop 是默认 Desktop", "从默认 Desktop 打开", nil)
)

// accountDesktopStartFailure reads what linux-account-desktop.sh printed
// before the Desktop failed to start, as desktopStartFailure reads the default
// Desktop's script.
func accountDesktopStartFailure(cause error, output string) *usererror.Failure {
	switch {
	case strings.Contains(output, "请先安装 Claude Desktop"):
		return usererror.Notice("打开 Claude Desktop 前需要先安装", "", "安装 Claude Desktop", cause, usererror.ToolInstallDesktop)
	case strings.Contains(output, "display server "):
		return usererror.Fail(openAccountDesktop, "原因是环境的桌面会话没有启动", "重启环境", cause, usererror.ToolRestart, usererror.ToolDiagnostics)
	case errors.Is(cause, context.DeadlineExceeded):
		return usererror.Fail(openAccountDesktop, "原因是打开 Claude Desktop 超时（55 秒）", "重新打开；仍失败时导出诊断包", cause, usererror.ToolDiagnostics, usererror.ToolLog)
	}
	return usererror.Unrecognized(openAccountDesktop, lastErrorLine(output), "重新打开；仍失败时导出诊断包", cause, usererror.ToolDiagnostics, usererror.ToolLog)
}

// accountDesktopFailure is accountBrowserFailure for the numbered Desktop of a
// on display: the steps before it are the browser's, the check of the
// account's route included.
func (s *Server) accountDesktopFailure(err error, a claudeAccount, display string) error {
	if err == nil || errors.Is(err, context.Canceled) {
		return err
	}
	f, ok := usererror.AsFailure(err)
	if !ok || f.Lead == "" {
		f = accountStepFailure(openAccountDesktop, err)
	} else if f.Lead == errAccountBrowserStart.Lead {
		f = f.Doing(openAccountDesktop)
	}
	return s.nameDesktopFailure(accountToolFailure(f, a), display)
}

// nameDesktopFailure adds to a failure the Desktop that did not open, under
// the name of its row in the sidebar.
func (s *Server) nameDesktopFailure(err error, display string) error {
	f, ok := usererror.AsFailure(err)
	if !ok || f.Account != nil {
		return err
	}
	m := &s.claudeAccounts
	m.mu.Lock()
	list, loadErr := s.loadClaudeAccounts()
	m.mu.Unlock()
	if loadErr != nil || !list.hasDesktop(display) {
		return err
	}
	entry := list.desktopEntry(display)
	return f.Of(usererror.Account{Number: entry.Number, Label: entry.Label})
}
