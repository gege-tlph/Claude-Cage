// A Claude Desktop install or update (更新 / 修复安装 runs the install
// again). The user starts it for the Desktop alone, so its progress belongs
// to the Claude Desktop page alone: the page's veil with the bar
// (claude-desktop.jsx, user 12-12), and on 设置 › 关于 when started there
// (user 12-13); the status bar says it with the percent (status-message.mjs).
// Elsewhere the workbench is not busy for it: no install card or progress
// line, the tray
// says the environment runs, and what needs no job (opening a page, claude.ai,
// the browser) stays usable. The backend still runs one job at a time.
export const DESKTOP_INSTALL_JOBS = ["claude-desktop-install", "claude-desktop-update"];

export function desktopInstallJob(job) {
  return Boolean(job?.kind) && DESKTOP_INSTALL_JOBS.includes(job.kind);
}

// Opening the default Desktop waits on the same page under the same veil,
// without a bar, and is the page's own in the same way (user 12-12). A
// numbered Desktop's pane appears only once it has started, so its opening
// stays the workbench's.
export const DESKTOP_PAGE_JOBS = [...DESKTOP_INSTALL_JOBS, "claude-desktop-start"];

export function desktopPageJob(job) {
  return Boolean(job?.kind) && DESKTOP_PAGE_JOBS.includes(job.kind);
}

// The install (下载并安装, 更新 / 修复安装) holds the backend's operation lock
// shared: 新建终端, 添加项目, 打开文件, 重命名, 编辑项目, 移除项目, 恢复编辑器 and
// closing a terminal run during it (op_shared.go, lock-design.md, cage-6d
// 12-12). Any other job, the update and the Desktop's opening included, still
// holds them: they wait. A sign-in of an account with its own browser waits
// for the install too (terminal-menu.jsx).
export const SHARED_LOCK_JOBS = ["claude-desktop-install"];

// The running job lets the short operations above run.
export function sharedLockJob(job) {
  return Boolean(job?.running) && SHARED_LOCK_JOBS.includes(job.kind);
}

// lockBusy: a running job holds what the backend refuses meanwhile.
export function lockBusy(job) {
  return Boolean(job?.running) && !SHARED_LOCK_JOBS.includes(job.kind);
}
