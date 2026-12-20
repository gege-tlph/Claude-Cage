import { failureFromText } from "./failure-text.mjs";
import { appDataSize } from "./plugin-desktop-app-state.mjs";

// What went wrong on the page of an application: the default Claude Desktop
// (claude-desktop.jsx) and a plugin's desktop application
// (plugin-desktop-app.jsx), each in the one card of every window that opens
// (failure-card.jsx), on the veil or above the screen (failurePlace). Pure,
// so it can be tested without React. The texts are the catalog's Chinese; the
// card translates them.

// The tools each page runs itself, by what they do.
export const DESKTOP_PAGE_TOOLS = { start: "open-desktop", install: "install-desktop", update: "update-desktop", repair: "repair-desktop" };
export const APP_PAGE_TOOLS = { start: "open-app", install: "install-app", update: "update-app", repair: "repair-app" };

const LEADS = {
  start: "打开 {0} 失败", stop: "关闭 {0} 失败", install: "安装 {0} 失败", update: "更新 {0} 失败",
  repair: "修复 {0} 失败", remove: "卸载 {0} 失败", clear: "清除 {0} 的数据失败", cancel: "停止安装 {0} 失败",
};

// jobAction: what a page's job does, "start" for claude-desktop-start.
export const jobAction = (job) => String(job?.kind || "").split("-").at(-1);

// runFailed: the application's last run failed and nothing started it since
// (the backend's status). closed: the run whose card the user closed.
export const runFailed = (state, closed = "") =>
  Boolean(state?.installed && state.failed && !state.running) && runID(state) !== closed;
export const runID = (state) => state?.failure_id || "run";

// withReopen offers 重新打开 for an application that did not open, after the
// suggested step, unless a tool of the failure opens it on its way.
function withReopen(failure, tools) {
  const own = failure.tools || [];
  const opens = [...Object.values(tools), "reopen-desktop"];
  return own.some((name) => opens.includes(name)) ? failure : { ...failure, tools: [...own.slice(0, 1), tools.start, ...own.slice(1)] };
}

// requestFailure: an action of the page that failed. failure: its three parts
// from the backend; without them the error's text is read for them, or quoted.
export function requestFailure({ error, failure = null, action = "start" }, title, tools) {
  const lead = (LEADS[action] || LEADS.start).replace("{0}", title);
  const helps = [...(tools[action] ? [tools[action]] : []), "diagnostics", "log"];
  const known = failure ? { ...failure, lead: failure.lead || lead } : failureFromText(error, helps);
  if (known) return action === "start" ? withReopen(known, tools) : known;
  return {
    level: "error", lead, reason: "原因未识别", raw: String(error || ""),
    next: action === "start" ? "重新打开；仍失败时导出诊断包" : "重试；仍失败时导出诊断包", tools: helps,
  };
}

// runFailure: the application ended by itself, from systemd's Result and the
// main process's status (desktop_apps.go desktopAppSnapshot, claude_desktop.go
// claudeDesktopSnapshot). The session's shell reports an application a signal
// ended as 128 and the signal (desktop-start.sh desktop_follow).
export function runFailure(state, title, tools) {
  const code = Number(state?.failure_status) || 0;
  const signaled = state?.failure_reason === "exit-code" && code > 128 && code <= 192;
  const status = signaled ? code - 128 : code;
  if (state?.failure_reason === "oom-kill") {
    const memory = (Number(state.memory_mib) || 0) * 1024 * 1024;
    return { level: "error", lead: `${title} 已被系统关闭`, reason: memory ? `原因是环境内存不足（共 ${appDataSize(memory)}）` : "原因是环境内存不足",
      next: "在计算资源中调大内存后重新打开", tools: ["settings:resources", tools.start] };
  }
  const [lead, reason, raw = ""] = {
    "exit-code": ["意外退出", `原因是程序以退出码 ${status} 结束`],
    signal: ["意外退出", `原因是程序被信号 ${status} 结束`],
    "core-dump": ["意外退出", `原因是程序被信号 ${status} 结束`],
    timeout: ["未能启动", "原因是启动超时"],
    "start-limit-hit": ["未能启动", "原因是短时间内反复退出"],
  }[signaled ? "signal" : state?.failure_reason] || ["未能启动", "原因未识别", state?.failure_reason || ""];
  return { level: "error", lead: `${title} ${lead}`, reason, raw, next: "重新打开；仍失败时修复安装", tools: [tools.start, tools.repair, "diagnostics"] };
}

// desktopOpening and appOpening: what the application's row in the sidebar
// marks, "opening", "failed" until the card is closed, or "". The default
// Desktop opens in the workbench's job, a plugin's application beside it (op):
// windowOpening reads that one from the application's state, as the backend's
// running reply has it (desktop_apps.go desktopAppOpening).
export function desktopOpening(job, closed = "") {
  if (job?.kind !== "claude-desktop-start" || job.canceled) return "";
  if (job.running) return "opening";
  return job.error && job.id !== closed ? "failed" : "";
}
export function windowOpening(state) {
  if (state?.action !== "start" || !(state.busy || state.error)) return null;
  return { op: state.op || "", state: state.busy ? "opening" : "failed" };
}
export const appOpening = (opening, closed = "") =>
  !opening || opening.state === "failed" && opening.op === closed ? "" : opening.state;

// failurePlace: where the card goes. "veil": in place of the title and the
// buttons, on a page without a screen. "top": above what goes on, a screen
// that still runs or a step under way. "": nothing yet, until the
// application's state is read, so the card does not move afterwards.
export function failurePlace(failure, { running = false, working = false, reading = false }) {
  if (!failure) return "";
  if (running || working) return "top";
  return reading ? "" : "veil";
}
