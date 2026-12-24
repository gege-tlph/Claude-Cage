// One rule per action (button audit, cage-6d 12-12, notes/button-audit-1212.md):
// what the main surface offers now. Every entry point of an action asks the
// same function here: the sidebar, the tab bar and its menu, the pane
// headers, the keys, the native menu and the tray, home, the veil and the
// status bar. Each rule follows the backend's guard for the request the
// action sends (internal/workbench): what the backend would refuse is not
// offered, and what it accepts is not held back. What stays on this computer
// (switching to a terminal, a browser tab's name or pin, a project's 置顶 or
// 外观, 退出分屏) is always offered.
//
// s, the state the workbench reads:
//   job               status.job; a start the page sent counts as a running
//                     start until the status shows it
//   running           the environment runs (status.vm_running)
//   orphaned          QEMU outlived its agent: only a stop ends it
//   ready             the browser and the guest answer (status.ready)
//   connectionLost    the status read fails: no request reaches the backend
//   storageRecovery   the environment's storage needs recovering: the backend
//                     refuses all but a few reads (storage.go storageRecoveryRoute)
//   setupProxy        no proxy is configured yet
//   guestChoiceReady  the guest system needs no choice, or a valid one is made
//   startRequest      a start was sent and the status does not show it yet

import { appSessionAllowed, lockBusy, pageJob } from "./desktop-install-job.mjs";

// The jobs that stop, restart or replace the environment's browser, or leave
// it not ready (internal/workbench, 12-12):
//   start, rebuild, restart, restore, resources, guest-install, setup,
//   device-reset, device-reset-restore, device-migration: startEnvironment
//     (runtime.go), or for a start while the environment runs
//     recoverBrowserControl, which may restart the browser (server.go start,
//     browser_control_recovery.go);
//   stop, account-delete, storage, storage-recovery: stopEnvironmentContext
//     sets ready false and stops the guest (runtime.go, account_reset.go
//     removeAccountData, storage.go);
//   settings: applyWithOptions stops the environment when what it starts with
//     changes (runtime.go);
//   environment-update: synchronizeEnvironment sets ready false and vm-start
//     restarts the browser and the editor (environment_versions.go);
//   environment-tools: upgradeEnvironmentTools updates Chromium, then
//     synchronizeEnvironment (environment_versions.go);
//   safety: runManualSafetyCheck restarts a browser controller that does not
//     answer (browser_control_recovery.go);
//   proxy, proxy-update, proxy-network: applyProxy stops and starts the
//     environment when the proxy endpoint changes (proxy.go).
// Not: project (a directory grant in the running environment, runtime.go),
// network-recovery (runSafetyCheck alone: automatic rechecks never restart
// the browser), claude-desktop-*, desktop-instance-* and tailscale-install.
// The backend's browser requests need only ready (browser_service.go
// browserAction); during these jobs a page opened or closed would be lost or
// refused.
export const BROWSER_JOBS = [
  "start", "rebuild", "restart", "restore", "resources", "guest-install", "setup", "device-reset", "device-reset-restore", "device-migration",
  "stop", "account-delete", "storage", "storage-recovery",
  "settings", "environment-update", "environment-tools", "safety",
  "proxy", "proxy-update", "proxy-network",
];

export function jobRunning(s) {
  return Boolean(s.job?.running);
}

// A running job holds the backend's operation lock (lockBusy,
// desktop-install-job.mjs): the Claude Desktop install alone lets the short
// operations of op_shared.go run.
export function lockHeld(s) {
  return lockBusy(s.job);
}

export function browserJob(job) {
  return Boolean(job?.running) && BROWSER_JOBS.includes(job.kind);
}

// A job the workbench shows as its own: any but the Claude Desktop page's
// and a plugin desktop application page's (desktop-install-job.mjs pageJob).
export function environmentJob(s) {
  return jobRunning(s) && !pageJob(s.job);
}

// The request can reach the backend, which takes it.
export function reachable(s) {
  return !s.connectionLost && !s.storageRecovery;
}

// ---- The environment

// What 启动环境 does now (home, the tray and the veil): "project" (the
// storage needs recovering: 设置 › 环境与恢复), "network" (no proxy yet:
// 设置 › 网络与代理), "start", or "" for nothing: the environment runs, a job
// runs (POST /start is refused, server.go start), the backend is out of
// reach, or the guest system is still to be chosen.
export function startRoute(s) {
  if (s.connectionLost || s.running || jobRunning(s)) return "";
  if (s.storageRecovery) return "project";
  if (s.setupProxy) return "network";
  return s.guestChoiceReady === false ? "" : "start";
}

export function canStart(s) {
  return startRoute(s) !== "";
}

// 停止环境 (the status bar and the tray): a stop supersedes any job,
// one before the environment runs too (server.go stop); refused while the
// storage needs recovering. Not while it stops already, nor before the start
// the page sent has been seen.
export function canStop(s) {
  if (s.startRequest || !reachable(s)) return false;
  if (jobRunning(s) && s.job.kind === "stop") return false;
  return Boolean(s.running || s.orphaned || jobRunning(s));
}

// 恢复浏览器 (home, the veil): a start of the running environment, refused
// during any job.
export function canRecoverBrowser(s) {
  return Boolean(s.running && !s.ready) && !jobRunning(s) && reachable(s);
}

// 立即重启 and 放弃修改 under 待重启: refused while the environment does not
// run, and during any job (restart_pending.go).
export function canRestartNow(s) {
  return Boolean(s.running) && !jobRunning(s) && reachable(s);
}

// 恢复外网 (home, the status bar's popup, an address opened in the browser,
// 网络与隔离检查): the check is a job of its own, refused during any other
// (safety.go safetyCheck).
export function canCheckNetwork(s) {
  return Boolean(s.running) && !jobRunning(s) && reachable(s);
}

// ---- The browser

// A browser request (新建网页, claude.ai, a favorite or a history entry,
// 无痕 / 普通, 扩展, 设置, Cookie, back, forward, reload, the address,
// downloads, 返回授权页, switching to or closing a page): the browser answers
// and no job is stopping or restarting it.
export function canUseBrowser(s) {
  return Boolean(s.ready) && !browserJob(s.job) && reachable(s);
}

// The sidebar's 浏览器 opens the page (under its veil when the environment is
// not up) and shows its tab (POST /browser/activate). Out of reach, and
// while the storage needs recovering (every browser request is refused, and
// the page has no veil for it), it waits like claude.ai and the Desktop entry.
export function canOpenBrowserPage(s) {
  return reachable(s);
}

// 打开文件, a folder's editor, 恢复编辑器: a browser request that also takes
// the operation lock (browser_service.go editor, editor-restart; shared
// during the Claude Desktop install).
export function canOpenEditor(s) {
  return Boolean(s.ready) && !lockHeld(s) && reachable(s);
}

// ---- Terminals and sessions

// 新建终端, from anywhere, and a split: the environment runs and the lock is
// free (terminal_service.go createTerminal: no ready check).
export function canNewTerminal(s) {
  return Boolean(s.running) && !lockHeld(s) && reachable(s);
}

// Closing a terminal: a running Claude Code terminal archives its session and
// waits for the lock (session_metadata.go setSessionArchived); a plain or
// ended one is only removed (terminal.go closeTerminal).
export function canCloseTerminal(s, tab) {
  if (!reachable(s)) return false;
  return !(tab?.cli_session_id && !tab.closed) || !lockHeld(s);
}

// The sidebar's terminals menu: 清除已结束的终端, 停止全部终端 and 本机 Claude
// 退出后关闭标签 take no lock and no ready (terminal.go dismissEndedTerminals,
// stopRunningTerminals, terminalAutoDismiss); a stop that ends a Claude Code
// terminal leaves its session as it is, unlike 归档.
export function canManageTerminals(s) {
  return reachable(s);
}

// Opening a history session starts its terminal: the environment runs, and
// no job holds the lock, the install included (mobile_cli_http.go open).
export function canOpenSession(s) {
  return Boolean(s.running) && !jobRunning(s) && reachable(s);
}

// Archiving a session: as closing its terminal.
export function canArchiveSession(s) {
  return !lockHeld(s) && reachable(s);
}

// A session's 置顶 and 重命名 (its record, updateSessionMetadata, shared
// during the install).
export function canEditSession(s) {
  return !lockHeld(s) && reachable(s);
}

// 用其他账号继续 and the session account's choices (claude_switch.go: the
// lock, during any job).
export function canSwitchSessionAccount(s) {
  return !jobRunning(s) && reachable(s);
}

// 重新读取会话: the session list is read while the environment runs and no
// job does (the list's own polling waits for jobs, cli-sessions.jsx).
export function canReadSessions(s) {
  return Boolean(s.running) && !jobRunning(s) && reachable(s);
}

// What a tab or a sidebar row offers: select (show it, or open a history
// session), close (close, or archive), pin, rename, and account (用其他账号继续).
export function tabActions(s, tab) {
  if (tab.historySession) {
    return { select: canOpenSession(s), close: canArchiveSession(s), pin: canEditSession(s),
      rename: canEditSession(s), account: canSwitchSessionAccount(s) };
  }
  if (tab.kind !== "terminal") {
    // A browser tab's name and pin stay on this computer.
    const browser = canUseBrowser(s);
    return { select: browser, close: browser, pin: true, rename: true, account: false };
  }
  // A Claude Code terminal's name and pin live in its session's record; a
  // plain terminal's stay on this computer.
  const shared = !tab.cli_session_id || canEditSession(s);
  return { select: true, close: canCloseTerminal(s, tab), pin: shared, rename: shared, account: false };
}

// ---- Projects

// 添加项目, and a project's 重命名 and 移除项目 (project_groups.go saveProject,
// project_remove.go: the lock, shared during the install; no ready).
export function canAddProject(s) {
  return !lockHeld(s) && reachable(s);
}

// 打开项目 by key or the native menu: as 添加项目, while the environment runs.
export function canOpenProject(s) {
  return Boolean(s.running) && canAddProject(s);
}

// The project menu opens always; each item by its own rule. clientShare: a
// project shared from a client, which its host does not edit.
export function projectMenuItems(s, { clientShare = false } = {}) {
  return {
    editor: canOpenEditor(s),
    pin: true,
    rename: !clientShare && canAddProject(s),
    appearance: true,
    edit: !clientShare && Boolean(s.ready) && canAddProject(s),
    remove: !clientShare && canAddProject(s),
  };
}

// 刷新项目文件: the guest answers (projects.go refreshProjectFiles); the
// workbench's own jobs hold it as before.
export function canRefreshProjectFiles(s) {
  return Boolean(s.ready) && !environmentJob(s) && reachable(s);
}

// ---- Claude Desktop

// The Claude Desktop page and the default Desktop's row: they only show the
// page, as a numbered Desktop's row does: under its veil
// while the environment is stopped, starting or stopping, with its own wait
// during an install, update or opening, and 未启动 with 打开 (which waits by
// canDesktopAction) otherwise. Opening the page starts nothing.
export function canOpenDesktopPage(s) {
  return reachable(s);
}

// A numbered Desktop's row and 向右拆分 only show its panel:
// they send nothing, so they wait only for a backend out of reach, as the
// default row does. Under a stopped environment the panel is covered by the
// environment's veil; a stopped Desktop's panel shows 未启动 and 打开, which
// waits by canDesktopAction.
export function canShowDesktop(s) {
  return reachable(s);
}

// Opening, closing, deleting or creating a Desktop, the account browser, its
// sign-in (授权 Code), 关闭应用: a job of its own (account_desktops.go,
// claude_desktop.go), or the lock (desktop_registry.go), refused while the
// environment does not run.
export function canDesktopAction(s) {
  return Boolean(s.running) && !jobRunning(s) && reachable(s);
}

// Opening or closing a plugin desktop application (target "<plugin>/<app>"):
// no job, so it runs beside the jobs the backend lets it
// (desktop_app_ops.go), with the environment running.
export function canAppSession(s, target) {
  return Boolean(s.running) && appSessionAllowed(s.job, target) && reachable(s);
}

// A Desktop's 重命名: its record only, under the lock; the environment need
// not run (desktop_registry.go updateAccountDesktopMetadata).
export function canRenameDesktop(s) {
  return !jobRunning(s) && reachable(s);
}

// ---- Names

// 保存名称 in the rename dialog, by what it renames.
export function canSaveName(s, { project = false, desktop = false, session = false, shared = false } = {}) {
  if (project) return canAddProject(s);
  if (desktop) return canRenameDesktop(s);
  if (session || shared) return canEditSession(s);
  return true;
}

// ---- Home

// The home page's main button: what it does now and whether it can.
// workspace: the project home works on.
export function homeAction(s, { workspace = "" } = {}) {
  if (!s.running) return { kind: s.setupProxy ? "network" : "start", enabled: canStart(s) };
  if (!s.ready) return { kind: "recover", enabled: canRecoverBrowser(s) };
  if (!workspace) return { kind: "project", enabled: canAddProject(s) };
  return { kind: "terminal", enabled: canNewTerminal(s) };
}

// ---- Settings (button audit batch 2, cage-ec 12-13,
// notes/button-audit-settings-1213.md)

// What 设置 sends as a job of its own or under the lock alone: 保存 / 应用,
// 恢复并重启, a failure card's tools, 资源, 换机, 修改密码, 删除账户. Jobs run
// one at a time (jobs.go), and the Claude Desktop install's worker holds the
// lock shared, which an exclusive TryLock still fails: refused during any
// job, the install included, while the storage needs recovering, and out of
// reach. The controls the backend would take during a job (界面语言, 测速,
// drafts…) wait with them for now: the user decides (audit B).
export function canChangeSettings(s) {
  return !jobRunning(s) && reachable(s);
}

// 检测出口, 现在检测 (POST /settings/probe): a stopped environment has no
// core to probe the exit through (server.go settingsProbe: 「请先启动环境」).
export function canProbeExit(s) {
  return Boolean(s.running) && canChangeSettings(s);
}

// A latency test (/proxy/delay): the core answers it (coreRunning), and the
// page waits for jobs, which may restart the core. The status bar's
// latency asks it with the environment running, which runs the core.
export function canTestLatency(s, coreRunning) {
  return Boolean(coreRunning) && canChangeSettings(s);
}
