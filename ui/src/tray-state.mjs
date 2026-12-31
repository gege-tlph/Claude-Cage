// What the Windows tray and the Mac's menu bar icon show (TrayState.cs in
// desktop/windows, desktop/TrayState.swift): the icon, the state under the
// name, and 启动/停止环境. Both are the tray below.
//
// The page that is up says it. The workbench, the lock screen, first run, the
// SSH hosts and the error pages each hold the tray while they are shown
// (tray-page.js) and let go of it when they go, so a page that is gone leaves
// nothing behind: with no page holding the tray, nothing is known. The window
// does the other half: what a page says counts only while the window shows it.

import { pageJob } from "./desktop-install-job.mjs";

// environment: "running", "stopped", "starting", "stopping", "busy", "error"
// (a real error: the backend cannot be reached, or the page broke), or
// "unknown". status names it, "" for nothing to say; network goes after it.
// outage: the environment runs, but its network closed by itself: the icon's
// red mark, with 停止环境 still in the menu.
// workbench: the page takes 启动/停止环境, 关于 and 检查更新.
const NOTHING = { environment: "unknown", status: "", network: "", outage: false, workbench: false };

// createTray reports the state of the page that took the tray last. Changes
// made together (one page going, the next one coming) are one report.
export function createTray(send, schedule = queueMicrotask) {
  let pages = [], sent = "", scheduled = false;
  const report = () => {
    scheduled = false;
    const state = { ...NOTHING, ...pages.at(-1)?.state };
    const text = JSON.stringify(state);
    if (text === sent) return;
    sent = text;
    send(state);
  };
  const changed = () => {
    if (scheduled) return;
    scheduled = true;
    schedule(report);
  };
  return {
    // Returns what lets go of the tray again.
    hold(state) {
      const page = { state };
      pages = [...pages, page];
      changed();
      return () => {
        pages = pages.filter((other) => other !== page);
        changed();
      };
    },
    // Says it again, changed or not: the window asks when it shows the page.
    repeat() {
      sent = "";
      changed();
    },
  };
}

// The jobs that end with the environment started, unless they fail: also
// 恢复配置 (restore) and 应用资源配置 (resources), which start it when it was
// stopped. Any other job, such as a subscription update, can run while it is
// stopped and leaves it stopped.
const STARTING_JOBS = new Set(["start", "restart", "rebuild", "setup", "guest-install", "restore", "resources"]);

// environmentState is the environment as the sidebar, the start card and the
// tray name it (status, a catalog key). value is the last status read, null
// before the first one: until then nothing is known, and a stopped environment
// is not assumed. disconnected: it can no longer be read. A Claude Desktop
// install, update or opening leaves the environment as it is: its progress is
// the Desktop page's (desktop-install-job.mjs). outage: the network closed by
// itself (safety-state.mjs networkState); a recheck does not change that.
// pause: what the network's pause is called.
export function environmentState(value, { disconnected = false, networkMode, outage = false, pause = "外网已暂停" } = {}) {
  if (disconnected) return { environment: "error", status: "连接中断" };
  if (!value) return { environment: "unknown", status: "" };
  const running = Boolean(value.vm_running);
  if (outage && value.ready) return { environment: "running", status: "外网已关闭", outage: true };
  const job = value.job?.running && !pageJob(value.job) ? value.job : null;
  if (job?.kind === "stop") return { environment: "stopping", status: "停止中" };
  if (job) {
    const starting = !running && STARTING_JOBS.has(job.kind);
    return {
      environment: starting ? "starting" : "busy",
      status: networkMode === "checking" || job.kind === "safety" ? "检查中" : starting ? "启动中" : "应用中",
    };
  }
  if (value.ready) {
    // Resumed, before the status shows the check's job (network-pause.mjs).
    if (networkMode === "checking") return { environment: "busy", status: "检查中" };
    return { environment: "running", status: networkMode === "open" ? "运行中" : networkMode === "paused" ? pause : "离线可用" };
  }
  if (running) return { environment: "running", status: value.environment_update_required ? "环境待更新" : "浏览器待恢复" };
  // Not running, but only a stop ends it (#508).
  if (value.vm_orphaned) return { environment: "running", status: "未完全停止" };
  return { environment: "stopped", status: "已停止" };
}

// trayNetwork is the network's name after the environment's, "" while the
// environment is not up or the two are one name (外网已暂停, 外网已关闭).
export function trayNetwork(runtime, network, ready) {
  return runtime.environment === "running" && ready && network.label !== runtime.status ? network.label : "";
}

// barNetwork is the state the status bar's network item names. Without a
// running environment there is no network to name: that is the state then,
// except on the way to one, when the item keeps its name.
export function barNetwork(status, network, runtime) {
  if (status.vm_running || network.mode === "unknown") return { label: network.label, stopped: false };
  if (runtime.environment === "starting") return { label: "网络检查", stopped: false };
  return { label: status.vm_orphaned ? "未完全停止" : "环境已停止", stopped: true };
}

// setupState is what first run says once there is an account.
export function setupState({ disconnected = false, busy = false } = {}) {
  if (disconnected) return { environment: "error", status: "连接中断" };
  return { environment: busy ? "busy" : "unknown", status: "首次设置" };
}

// gateState is what the lock screen and the first run before the account
// (AccountGate) say, null while the workbench or the first run behind them is
// up. account is null until it is read.
export function gateState({ account, disconnected = false, ferrySetup = false, recoveryKey = false }) {
  if (account?.unlocked && !ferrySetup && !recoveryKey) return null;
  if (disconnected) return { environment: "error", status: account ? "连接中断" : "连接失败" };
  if (ferrySetup || (account && !account.exists)) return { status: "首次设置" };
  // The new recovery key shows before and after unlocking.
  return { status: account && !recoveryKey ? "已锁定" : "" };
}
