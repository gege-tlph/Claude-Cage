// External networking paused by the user (safety-state.mjs networkState): when
// that was, in words, and the check that ends it. The pages share one resume
// (network-resume.js); what it reads from the status is decided here.

import { pageJob } from "./desktop-install-job.mjs";

const midnight = (date, days = 0) => new Date(date.getFullYear(), date.getMonth(), date.getDate() + days).getTime();

// The host's clock can run a little ahead of this page's (a remote client).
const CLOCK_AHEAD = 5 * 60 * 1000;

// clockTime is a moment's hours and minutes, in the format of the status bar's
// clock (environment-clock.jsx).
export const clockTime = (date, clock12Hour = false) =>
  new Intl.DateTimeFormat("en-GB", { hour: "2-digit", minute: "2-digit", hourCycle: clock12Hour ? "h12" : "h23" })
    .formatToParts(date).map(({ type, value }) => type === "dayPeriod" ? value.toUpperCase() : value).join("");

// pausedTime is when the user paused, on this computer's clock: 「15:20」
// today, 「昨天 15:20」, 「12月21日 15:20」 before that. "" for a time that is
// missing, unreadable or still to come.
export function pausedTime(pausedAt, { now = Date.now(), language = "zh-CN", clock12Hour = false, tr }) {
  const at = Date.parse(pausedAt || "");
  // Go writes a time never set as the year 1.
  if (!(at > 0) || at > now + CLOCK_AHEAD) return "";
  const date = new Date(at);
  const time = clockTime(date, clock12Hour);
  // Days of the calendar: one can have 23 or 25 hours.
  const days = Math.round((midnight(new Date(now)) - midnight(date)) / 86400000);
  if (days <= 0) return time;
  if (days === 1) return tr("昨天 {0}", time);
  return `${new Intl.DateTimeFormat(language, { month: "short", day: "numeric" }).format(date)} ${time}`;
}

// How long until pausedTime can read differently: this day's end.
export const untilTomorrow = (now = Date.now()) => Math.max(1000, midnight(new Date(now), 1) - now);

// checkRequest is what a check of the network sends: in place, or with
// nothing to check in place a start, which restarts a running environment
// and so is asked first (confirm).
export function checkRequest(status) {
  if (status?.ready && status.safety?.gate) return { path: "/safety/check", confirm: null };
  return { path: "/start", confirm: status?.vm_running ? {
    title: status.safety?.gate ? "重启并检查" : "重启环境并加载检测组件？",
    body: "停止环境时终端里正在运行的命令和 Claude Code 会话、浏览器、编辑器、Claude Desktop 将结束运行，请确认你的工作已保存。",
    confirm: "重启并检查",
  } : null };
}

// checkNamed is what the button that sends it is called, and how a check that
// was refused reads. network: before the check (safety-state.mjs networkState).
export function checkNamed(status, network) {
  if (network.paused) return { name: "恢复外网", failed: "恢复外网失败，原因是{0}" };
  if (network.mode === "open") return { name: "暂停外网并重检", failed: "暂停外网并重检失败，原因是{0}" };
  if (status?.ready && status.safety?.gate) return { name: "重新检测", failed: "重新检测失败，原因是{0}" };
  return status?.vm_running ? { name: "重启并检查", failed: "重启并检查失败，原因是{0}" }
    : { name: "启动并检查", failed: "启动并检查失败，原因是{0}" };
}

const checkRuns = (status) => Boolean(status?.job?.running && status.job.kind === "safety");

// followCheck is what the status now read says of the resuming check:
//   "begin"  a check runs that this page did not send (another window, an
//            agent, a failure card), and before it the network was paused
//   "seen"   the check runs
//   "passed" it ended and the network is open
//   "ended"  it ended otherwise, or was called off; a start that took its
//            place shows as the start it is
//   ""       nothing to do: no check, or the one sent is not in the status yet
// active: this page shows a check; seen: a status has had it; id: its job;
// paused: what the status before this one said.
export function followCheck({ active, seen, id, paused }, status, network) {
  if (!active) return paused && !network.paused && checkRuns(status) ? "begin" : "";
  if (checkRuns(status)) return "seen";
  if (!seen && !(id && status?.job?.id === id)) return "";
  return network.mode === "open" ? "passed" : "ended";
}

// While the check resumes the network, the state is 正在检查 from the click
// on: the pause and the closed gate before the check begins are part of it.
export const checkedNetwork = (network, checking) =>
  checking && (network.paused || network.mode === "closed") ? { mode: "checking", label: "正在检查" } : network;

// The jobs that check the network (a start does it last).
const CHECKS = new Set(["safety", "network-recovery", "start"]);

// promptState is where an address opened while the network was paused stands
// (paused-network.jsx PausedPrompt): "paused", "checking", "working" (another
// job of the environment: a repair, or one started elsewhere), "passed" (it
// opens), "failed" (the check's failure) or "closed" (for any other reason).
// A page already loading again after the grant, or a job not yet over, is
// still "checking": the browser takes the address after them. So is the time
// between two jobs of a repair (repairing), whose next one is the check.
export function promptState({ status, network, checking = false, repairing = false }) {
  const job = status?.job, running = Boolean(job?.running) && !pageJob(job);
  if (checking || network.mode === "checking" || (running && CHECKS.has(job.kind))) return "checking";
  if (network.mode === "open") return running || status.browser_reloading ? "checking" : "passed";
  if (network.paused) return "paused";
  if (running) return "working";
  if (job?.error && !pageJob(job)) return "failed";
  return repairing ? "checking" : "closed";
}

// What the main button says while a job that is no check runs.
const WORKING = { proxy: "应用中", settings: "应用中", "proxy-update": "更新中", "proxy-network": "恢复中", stop: "停止中" };
export const workingLabel = (job) => WORKING[job?.kind] || "正在处理…";

// promptTools are the tools of a failure card on the prompt: the backend's,
// the suggested one first, and always 重新检测, next to it: the address is
// still to be opened.
export function promptTools(tools = []) {
  return tools.includes("recheck") ? tools : [...tools.slice(0, 1), "recheck", ...tools.slice(1)];
}

// promptPage is the page such an address opens in: the one it was typed in
// (id), or "" once the address is dropped, because
//   - the user is elsewhere (here: the browser page is on screen, with its
//     veil or without) or went to another tab,
//   - the page was closed,
//   - the environment was stopped, or did not start again; not between the
//     two jobs of a restart (waits: a request that runs or is on its way).
// A restarted browser brings its pages back under new ids, none of those it
// had (known) among them: the address then opens in the one it shows. read:
// the list is that of the browser now running.
// tabs: the browser's pages, shown: those on screen.
export function promptPage({ id, known }, { here, tabs, shown, read, status, waits = false }) {
  const job = status?.job;
  if (!here || (!waits && (job?.running ? job.kind === "stop" : !status?.vm_running))) return "";
  if (!read) return id;
  if (tabs.includes(id)) return shown.includes(id) ? id : "";
  return tabs.some((tab) => known.includes(tab)) ? "" : shown[0] || id;
}
