// The home card's progress rows (home-greeting.jsx HomeProgress): two long
// operations with a bar each, in the look of an update on 设置 › 关于
// (job-steps.jsx DesktopJobProgress): the display components going into the
// environment, and the App's own update. Pure, for the card and its tests.
import { progressShare, stepCount } from "./job-steps.mjs";

// The display components' steps (job_steps.go gpuSteps) share this prefix.
const DISPLAY_STEP = "gpu-";

// A bar with no measure: it breathes along its whole length.
const PENDING = { done: 0, current: 1, pending: true };

// installingDisplay: job puts the display components into the environment
// now: a start that found them missing names their steps. Once the script is
// through, the steps go (gpu-done) and the start carries on as before.
export function installingDisplay(job) {
  return Boolean(job?.running) && (job.steps || []).some((step) => String(step?.key || "").startsWith(DISPLAY_STEP));
}

// displayRow: the row for job while it installs them, or null: n/m (the
// clock is the card's) over the done steps' share and the running one's.
// The steps go with the script, ended well or not, so the row goes with
// them; a start that fails meanwhile is the home page's failure card, in the
// job's own words (main.jsx).
export function displayRow(job) {
  if (!installingDisplay(job)) return null;
  const count = stepCount(job);
  const share = progressShare(job);
  return {
    key: "display", state: "running", label: ["安装显示组件"],
    count: `${count.at}/${count.total}`,
    bar: { done: share.done, current: share.current },
  };
}

// The update's phases with work under way (app-updates.jsx).
export const UPDATE_RUNNING = ["downloading", "downloaded", "verifying", "installing"];

export function updateRunning(state) {
  return UPDATE_RUNNING.includes(state?.phase);
}

// updatePercent: the download's whole percent, null without a size.
export function updatePercent(state) {
  if (!(state?.totalBytes > 0)) return null;
  return Math.max(0, Math.min(100, Math.floor(((state.receivedBytes || 0) / state.totalBytes) * 100)));
}

// updateRow: the row for the App's update state, named as 设置 › 关于 names
// it, or null. A check shows nothing, nor does a state without the newer
// version. ready offers 安装并重启 (the install prompt). watched: this visit
// saw it download, verify or install: only then does its failure show, with
// the updater's own reason. coolingDown: the update source asked to wait, and
// the retry waits too.
export function updateRow(state, { watched = false, coolingDown = false } = {}) {
  const version = state?.latestVersion;
  if (!version) return null;
  switch (state.phase) {
    case "downloading": {
      const percent = updatePercent(state);
      return {
        key: "update", state: "running", label: ["正在下载 {0}", version], percent,
        bar: percent == null ? PENDING : { done: percent / 100, current: 0 },
      };
    }
    case "downloaded":
    case "verifying":
      return { key: "update", state: "running", label: ["正在验证 {0}", version], bar: PENDING };
    case "installing":
      return { key: "update", state: "running", label: ["正在安装 {0}", version], bar: PENDING };
    case "ready":
      return { key: "update", state: "ready", label: ["{0} 已下载", version], action: "安装并重启" };
    case "failed":
      if (!watched) return null;
      return {
        key: "update", state: "failed", label: ["更新失败"], reason: state.message || "更新未完成",
        action: coolingDown ? "等待重试更新" : "重试更新", waiting: coolingDown,
      };
    default:
      return null;
  }
}
