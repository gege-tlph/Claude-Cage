package workbench

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/paths"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// An opt-in Claude Code terminal can start in its own Git worktree using the
// official `claude --worktree <name>` flag. The CLI creates
// <repository>/.claude/worktrees/<name> on branch worktree-<name> and starts
// the session there; its SessionStart hook then reports that directory, which
// becomes the record's GuestWorkspace for every later reopen or handoff.
//
// The name is one literal argv element. It is a plain local name only: no PR
// or MR URL, no #number, no leading '-', no path separator, no dot or
// traversal, no whitespace or shell metacharacter, and not only digits.
// ui/src/terminal-menu-state.mjs checks the same rule before sending it.
var terminalWorktreeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// Refusals of the worktree option. Each is one shared value: callers and
// tests match it with errors.Is, and nothing changes it after it is made.
var (
	errTerminalWorktreeName = usererror.Fail("新建终端",
		"原因是独立工作树名称只能用英文字母、数字、- 和 _，要以字母或数字开头，最多 64 个字符，且不能全是数字",
		"改一个符合规则的名称，或留空自动生成", nil)
	errTerminalWorktreeKind = usererror.Fail("新建终端",
		"原因是只有新建的 Claude Code 终端能用独立工作树，普通终端、登录和打开已有会话都不能用",
		"关掉「独立工作树」后重试", nil)
	errTerminalWorktreeLauncher = usererror.Fail("新建终端",
		"原因是独立工作树只能用不带参数的 claude 启动，当前的 Claude 终端启动命令不是 claude",
		"在「设置 › 通用」把 Claude 终端启动命令改回 claude，或关掉「独立工作树」", nil)
	errTerminalWorktreeGit = usererror.Fail("新建终端",
		"原因是项目文件夹下没有 .git 文件夹，不是 Git 仓库的根目录",
		"在 Git 仓库的根目录打开项目，或关掉「独立工作树」", nil)
	errTerminalWorktreeLost = usererror.Fail("打开会话",
		"原因是记录的目录不在这段会话的独立工作树里，没有改在项目文件夹打开，历史已保留",
		"刷新会话列表后再打开", nil)
	errTerminalWorktreeBusy = usererror.Fail("新建终端",
		"原因是这个项目已有打开的终端在用同名的独立工作树（名称不分大小写）",
		"换一个名称，或留空自动生成", nil)
	errTerminalWorktreeReserved = usererror.Fail("新建终端",
		"原因是项目文件夹在 Windows 上，独立工作树名称不能用 Windows 保留的设备名（CON、PRN、AUX、NUL、COM1–9、LPT1–9）",
		"换一个名称，或留空自动生成", nil)
)

// windowsDeviceName matches, in any case, the names Windows keeps for
// devices. The share of a project folder on a Windows computer refuses to
// create a file or folder of such a name (reversesshfs writableName), so
// neither .claude/worktrees/<name> nor .git/worktrees/<name> can be made.
var windowsDeviceName = regexp.MustCompile(`(?i)^(CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])$`)

// hostProjectsOnWindows: this computer's project folders are Windows
// folders.
var hostProjectsOnWindows = runtime.GOOS == "windows"

func validTerminalWorktree(name string) bool {
	return terminalWorktreeName.MatchString(name) && strings.Trim(name, "0123456789") != ""
}

// Generated names carry no product name: they become a directory and a
// branch in the user's repository.
func generatedTerminalWorktree() string { return "task-" + randomToken()[:8] }

// normalizeTerminalWorktree accepts the worktree option of a new official
// Claude Code terminal. An empty requested name receives a generated one here,
// before any login, so a terminal that first completes a login keeps it.
func normalizeTerminalWorktree(input *terminalRequest, launcher string) error {
	if input.Worktree == nil {
		return nil
	}
	if input.Kind != "claude" || input.sharedID != "" || input.BackgroundLogin {
		return errTerminalWorktreeKind
	}
	if launcher != "claude" {
		return errTerminalWorktreeLauncher
	}
	name := *input.Worktree
	if name == "" {
		name = generatedTerminalWorktree()
	} else if !validTerminalWorktree(name) {
		return errTerminalWorktreeName
	}
	input.Worktree = &name
	return nil
}

// checkTerminalWorktreeProject rejects a host project that is not the root of
// a main Git working tree: a linked worktree or a submodule has a .git file.
// Shared client folders are checked by the environment's launcher instead,
// which refuses the same way without starting Claude.
func checkTerminalWorktreeProject(workspace string) error {
	if isClientMountPath(workspace) {
		return nil
	}
	info, err := os.Lstat(filepath.Join(workspace, ".git"))
	if err != nil || !info.IsDir() {
		return errTerminalWorktreeGit
	}
	return nil
}

// checkTerminalWorktreeName refuses a Windows device name for a project
// folder on this Windows computer; elsewhere such a name is an ordinary
// folder. A shared client folder is checked by its own share, which on a
// Windows client refuses the folder the same way.
func checkTerminalWorktreeName(workspace, name string) error {
	if hostProjectsOnWindows && !isClientMountPath(workspace) && windowsDeviceName.MatchString(name) {
		return errTerminalWorktreeReserved
	}
	return nil
}

// The caller holds the environment operation lock until the new session is
// published (shared operations exclude each other too, op_shared.go). This
// also covers concurrent creates before Claude puts the directory on disk.
func (m *terminalManager) worktreeInUse(workspace, name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, terminal := range m.sessions {
		terminal.mu.Lock()
		inUse := !terminal.closed && paths.Equal(terminal.workspace, workspace) && strings.EqualFold(terminal.worktree, name)
		terminal.mu.Unlock()
		if inUse {
			return true
		}
	}
	return false
}

// terminalWorktreeRoot is the directory the official CLI creates for name in
// a repository whose root is the project directory base (environment path).
func terminalWorktreeRoot(base, name string) string {
	return strings.TrimRight(base, "/") + "/.claude/worktrees/" + name
}

// The environment checks the registered Git worktree before stopping a source
// process or opening its history. Only a fresh launch needs --worktree.
func (r *mobileRecord) bindTerminalWorktree(request map[string]any) {
	if r.Worktree != "" {
		request["worktree_root"] = terminalWorktreeRoot(guestPath(r.Workspace), r.Worktree)
	}
}

// terminalWorktreeLaunch chooses the environment directory and, only for a
// fresh launch whose worktree was never entered, the --worktree name. A
// session the CLI already reported inside its worktree reopens there without
// the flag; a resume or account handoff never carries the flag and never
// falls back to the base working tree. A recorded name that is no longer
// valid cannot locate its worktree either, so it is refused the same way.
func terminalWorktreeLaunch(record *mobileRecord, base string) (directory, worktree string, err error) {
	directory = record.GuestWorkspace
	if directory == "" {
		directory = base
	}
	if record.Worktree == "" {
		return directory, "", nil
	}
	if !validTerminalWorktree(record.Worktree) {
		return "", "", errTerminalWorktreeLost
	}
	base = cliWorkspacePath(base)
	directory = path.Clean(directory)
	if path.IsAbs(directory) && cliWorkspaceWithin(directory, terminalWorktreeRoot(base, record.Worktree)) {
		return directory, "", nil
	}
	if record.Resume || record.ResumeTranscript != "" || directory != base {
		return "", "", errTerminalWorktreeLost
	}
	return base, record.Worktree, nil
}

// discoveredTerminalWorktree names the worktree of a CLI session first seen
// in a worktree directory of the project, such as the new session that /clear
// starts in the same terminal.
func discoveredTerminalWorktree(guestWorkspace, base string) string {
	guestWorkspace, base = cliWorkspacePath(guestWorkspace), cliWorkspacePath(base)
	prefix := strings.TrimRight(base, "/") + "/.claude/worktrees/"
	if base == "" || !strings.HasPrefix(guestWorkspace, prefix) {
		return ""
	}
	name, _, _ := strings.Cut(guestWorkspace[len(prefix):], "/")
	if !validTerminalWorktree(name) {
		return ""
	}
	return name
}
