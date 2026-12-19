// A Claude Desktop install, update or repair (管理's 修复). The user starts it for the Desktop alone, so its progress belongs
// to the Claude Desktop page alone: the page's veil with the bar
// (claude-desktop.jsx), and on 设置 › 关于 when started there;
// the status bar says it with the percent (status-message.mjs).
// Elsewhere the workbench is not busy for it: no install card or progress
// line, the tray
// says the environment runs, and what needs no job (opening a page, claude.ai,
// the browser) stays usable. The backend still runs one job at a time.
export const DESKTOP_INSTALL_JOBS = ["claude-desktop-install", "claude-desktop-update", "claude-desktop-repair"];

export function desktopInstallJob(job) {
  return Boolean(job?.kind) && DESKTOP_INSTALL_JOBS.includes(job.kind);
}

// Opening the default Desktop waits on the same page under the same veil,
// without a bar, and is the page's own in the same way. A
// numbered Desktop's pane appears only once it has started, so its opening
// stays the workbench's.
export const DESKTOP_PAGE_JOBS = [...DESKTOP_INSTALL_JOBS, "claude-desktop-start"];

export function desktopPageJob(job) {
  return Boolean(job?.kind) && DESKTOP_PAGE_JOBS.includes(job.kind);
}

// A plugin desktop application's jobs (desktop_apps.go): install, update,
// repair, remove and clear. Each names its application in target ("<plugin>/<app>") and belongs
// to that application's page as the Desktop's belong to the Desktop page:
// home stays quiet, the status bar says the step. They hold the operation
// lock as any job does.
export const APP_PAGE_JOBS = ["desktop-app-install", "desktop-app-update", "desktop-app-repair", "desktop-app-remove", "desktop-app-clear"];

export function appPageJob(job, target = "") {
  return Boolean(job?.kind) && APP_PAGE_JOBS.includes(job.kind) && (!target || job.target === target);
}

// Opening and closing an application are no jobs: they run beside these
// (desktop_app_ops.go desktopAppSessionAllowedDuringJob), and beside another
// application's job, never beside its own.
export const APP_SESSION_JOBS = [
  "claude-desktop-install", "claude-desktop-update", "claude-desktop-repair", "claude-desktop-start", "claude-desktop-stop",
  "desktop-instance-start", "desktop-instance-stop",
  "environment-tools", "tailscale-install",
  "safety", "network-recovery", "proxy", "proxy-update", "proxy-network", "project",
];

export function appSessionAllowed(job, target) {
  if (!job?.running) return true;
  if (APP_PAGE_JOBS.includes(job.kind)) return Boolean(job.target) && job.target !== target;
  return APP_SESSION_JOBS.includes(job.kind);
}

// Opening an account browser: the workbench waits for it as for a numbered
// Desktop, but its failure is the browser page's (browser-failure.mjs) and
// home does not repeat it.
export function browserPageJob(job) {
  return Boolean(job?.kind?.startsWith("desktop-instance-browser"));
}

// pageJob: a job whose progress and failure one page owns.
export function pageJob(job) {
  return desktopPageJob(job) || appPageJob(job);
}

// The install (下载并安装, 修复) holds the backend's operation lock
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
