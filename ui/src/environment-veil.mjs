// What the browser and Claude Desktop pages show over themselves while the
// environment is not there for them (item 10a): a veil naming
// the environment's state, in place of a jump to the home page. One veil,
// one look, for every wait on those pages (environment-veil.jsx).

import { desktopInstallJob } from "./desktop-install-job.mjs";

// Jobs that end with the environment started (tray-state.mjs STARTING_JOBS),
// and those that restart a running one.
export const STARTING_JOBS = new Set(["start", "restart", "rebuild", "setup", "guest-install", "restore", "resources"]);
// Jobs that close the network while they check it again.
const CHECKING_JOBS = new Set(["safety", "network-recovery"]);

// environmentVeil names the environment's state for a page that needs it,
// or "" when the page can show itself. status is the last status read,
// network networkState(status). browser: the browser page, which also waits
// for the tabs to reload after the network opens (status.browser_reloading)
// and for a browser connection that broke while the environment ran. failed:
// the last start left the environment without its browser, which the Desktop
// page then says too.
//
//   stopping  正在停止环境
//   stopped   环境已停止 (+ 启动环境)
//   starting  正在启动环境
//   checking  正在检查网络
//   lost      浏览器连接中断 (+ 恢复浏览器), browser only unless failed
export function environmentVeil(status, network, { browser = false, disconnected = false, failed = false } = {}) {
  if (!status || disconnected || status.storage_recovery?.required) return "";
  const job = status.job?.running ? status.job : null;
  if (job?.kind === "stop") return "stopping";
  if (!status.vm_running) return job && STARTING_JOBS.has(job.kind) ? "starting" : "stopped";
  if (job && STARTING_JOBS.has(job.kind) && (job.kind !== "start" || !status.ready)) return "starting";
  if (!status.ready) {
    if (!browser && !(failed && !job)) return "";
    return job ? "starting" : "lost";
  }
  if (job && (CHECKING_JOBS.has(job.kind) || job.kind === "start")) return "checking";
  if (network?.mode === "checking") return "checking";
  if (browser && status.browser_reloading) return "checking";
  return "";
}

export const VEIL_TITLES = {
  stopping: "正在停止环境",
  stopped: "环境已停止",
  starting: "正在启动环境",
  checking: "正在检查网络",
  lost: "浏览器连接中断",
};

// How a stopped environment ended by itself (status.vm_end, internal/workbench
// guest_reboot.go), "" when it was stopped on request, or with the session of
// Windows it ran in. tr translates.
export function vmEndReason(end, tr) {
  if (!end) return "";
  switch (end.kind) {
    case "host": return "";
    case "reboot": return end.reboots ? tr("环境内部重启（10 分钟内 {0} 次）", end.reboots) : tr("环境内部重启");
    case "poweroff": return tr("环境内部关机");
    case "panic": return tr("环境内核崩溃");
    case "crash": return tr("虚拟机进程崩溃（{0}）", "0x" + Number(end.code).toString(16).toUpperCase().padStart(8, "0"));
    // Windows reports -1 as 4294967295.
    default: return tr("虚拟机进程退出（退出码 {0}）", String(Number(end.code) > 0x7fffffff ? Number(end.code) - 0x100000000 : end.code));
  }
}

// A wait, as opposed to a state that waits for the user (stopped, lost):
// the waits play the startup animation.
export function veilWaits(state) {
  return state !== "stopped" && state !== "lost";
}

// The Claude Desktop install as a bar: the job's setup_progress, counted in
// thousandths (internal/workbench desktop_install_progress.go). null while
// the job reports none (an older backend): the veil then shows no bar.
export function desktopInstallProgress(job) {
  return installBar(job?.running && desktopInstallJob(job) ? job.setup_progress : null, "desktop");
}

// A plugin desktop application's install, update or repair as a bar, on its own
// page (target "<plugin>/<app>"), the same way.
export function appInstallProgress(job, target) {
  const own = job?.running && APP_INSTALL_JOBS.includes(job.kind) && job.target === target;
  return installBar(own ? job.setup_progress : null, "desktop-app");
}

const APP_INSTALL_JOBS = ["desktop-app-install", "desktop-app-update", "desktop-app-repair"];

function installBar(progress, phase) {
  if (!progress || progress.phase !== phase || !(progress.total > 0) || typeof progress.received !== "number") return null;
  return { fraction: Math.min(Math.max(progress.received / progress.total, 0), 1), label: progress.label || "" };
}

// The step under a title, unless it only repeats the title
// (「正在停止环境…」 under 正在停止环境).
export function veilDetail(title, step) {
  const plain = text => String(text || "").replace(/[…。.]+$/, "").trim();
  return !step || plain(step) === plain(title) ? "" : step;
}
