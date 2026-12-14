// A plugin desktop application's page (plugin-desktop-app.jsx): what it
// waits for, what it offers and what it asks. Pure, so it can be tested
// without React.

import { appPageJob } from "./desktop-install-job.mjs";
import { DESKTOP_INSTALL_NOTICE } from "./desktop-install-confirm.mjs";
import { translate } from "./message-catalog.mjs";

// Where the workbench serves the application (desktop_apps.go).
export const desktopAppPath = (plugin, app) =>
  `/desktop-apps/${encodeURIComponent(plugin)}/${encodeURIComponent(app)}`;

// The application a job names (Job.Target).
export const desktopAppKey = (plugin, app) => `${plugin}/${app}`;

const WAITS = {
  "desktop-app-install": "正在安装 {0}",
  "desktop-app-update": "正在更新 {0}",
  "desktop-app-repair": "正在修复 {0}",
  "desktop-app-remove": "正在卸载 {0}",
  "desktop-app-clear": "正在清除 {0} 的数据",
};

// appWait is the catalog key of the page's wait while a job of this
// application runs, or it opens or closes (state: its status,
// desktop_app_ops.go; closing: a close sent and not yet seen in it), or "".
// Closing covers the screen, whose connection ends before the application.
export function appWait(job, key, state = null, closing = false) {
  if (job?.running && appPageJob(job, key)) return WAITS[job.kind] || "";
  if (closing || (state?.busy && state.action === "stop")) return "正在关闭 {0}";
  return state?.busy && state.action === "start" ? "正在打开 {0}" : "";
}

// appOpFailure is the failure of the application's last opening or closing
// the page shows, unless closed (closed: the operation's id), or null.
export function appOpFailure(state, closed = "") {
  return !state?.busy && state?.error && state.op !== closed
    ? { error: state.error, failure: state.failure || null, op: state.op || "" }
    : null;
}

// appPollInterval: the status is read often while the application opens or
// closes.
export function appPollInterval(state) {
  return state?.busy ? 800 : 5000;
}

// The failure card's tools on the page, each ending with the application
// open: the actions they send in turn.
export const APP_TOOL_FLOWS = {
  "open-app": ["start"],
  "install-app": ["install", "start"],
  "update-app": ["update", "start"],
  "repair-app": ["repair", "start"],
};

// The tools name the application.
export function appToolLabels(title) {
  return {
    "open-app": translate("打开 {0}", title),
    "install-app": translate("安装 {0}", title),
    "update-app": translate("更新 {0}", title),
    "repair-app": translate("修复 {0}", title),
  };
}

// appConfirm is what the page asks before an action, or null. An install
// changes nothing of the user's: one sentence on what waits meanwhile. An
// update closes the application; removing it keeps the sign-in and settings.
export function appConfirm(action, title, running = false) {
  switch (action) {
    case "install":
      return { title: translate("安装 {0}？", title), body: DESKTOP_INSTALL_NOTICE, confirm: "下载并安装" };
    case "update":
      return running
        ? { title: translate("更新 {0}？", title), body: translate("{0} 将关闭并更新，完成后自动重新打开，请确认应用内的工作已保存。", title), confirm: "更新应用" }
        : { title: translate("更新 {0}？", title), body: DESKTOP_INSTALL_NOTICE, confirm: "更新应用" };
    case "repair":
      return running
        ? { title: translate("修复 {0}？", title), body: translate("{0} 将关闭并重新安装，完成后自动重新打开，请确认应用内的工作已保存。", title), confirm: "修复" }
        : { title: translate("修复 {0}？", title), body: translate("{0} 将重新安装，数据保留。", title), confirm: "修复" };
    case "remove":
      return { title: translate("卸载 {0}？", title), body: translate(running ? "{0} 将关闭并卸载。" : "{0} 将卸载。", title), confirm: "卸载应用" };
    case "clear":
      return { title: translate("清除 {0} 的数据？", title), body: translate("所选数据删除后不可恢复。"), confirm: "清除数据", danger: true };
    case "stop":
      return { title: translate("关闭 {0}？", title), body: translate("{0} 里未保存的工作将丢失，请确认你的工作已保存。", title), confirm: "关闭应用" };
  }
  return null;
}

// afterJob is what the page does once its own job ended well: an install,
// update or repair goes on to open the application (下载并安装, 更新应用 and
// 修复 are one action with it); any other reads the state it left.
export function afterJob(job) {
  if (job?.canceled) return "refresh";
  return ["desktop-app-install", "desktop-app-update", "desktop-app-repair"].includes(job?.kind) ? "start" : "refresh";
}

// An environment without Desktop instances (a cloud container) runs no
// desktop application.
export function appSupported(status) {
  return status?.account_desktops_supported !== false;
}

// appDataSize: bytes as the data checks show them, in 1024 steps.
export function appDataSize(bytes) {
  const value = Number(bytes) || 0;
  if (value <= 0) return "0";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let at = value, unit = 0;
  while (at >= 1024 && unit < units.length - 1) { at /= 1024; unit++; }
  return `${unit && at < 10 ? at.toFixed(1) : Math.round(at)} ${units[unit]}`;
}

// appDataChecks: the two sets of an application's data (desktop_apps.go
// dataPaths), with their sizes when read. 清除数据 starts with the data
// ticked; 卸载 with neither. requires: the check they follow, if any.
// neutral: the sets' own names, for 数据管理 (导出 as well as 清除).
export function appDataChecks(sizes, { clearing = false, requires = "", neutral = false } = {}) {
  const detail = (bytes) => sizes ? appDataSize(bytes) : "";
  return [
    { key: "data", label: neutral ? "应用数据" : "删除应用数据", detail: detail(sizes?.data_bytes), checked: clearing, ...(requires ? { requires } : {}) },
    { key: "records", label: neutral ? "会话记录与登录" : "删除会话记录与登录", detail: detail(sizes?.records_bytes), checked: false, ...(requires ? { requires } : {}) },
  ];
}

// appHasData: whether the environment still keeps anything of the
// application's.
export function appHasData(sizes) {
  return Boolean(sizes) && (sizes.data_bytes > 0 || sizes.records_bytes > 0);
}

// appFailureCause: why the application's unit failed, from systemd's Result
// and the main process's status (desktop_apps.go desktopAppSnapshot).
export function appFailureCause(state, tr = translate) {
  const status = Number(state?.failure_status) || 0;
  switch (state?.failure_reason) {
    case "exit-code": return tr("退出码 {0}", status);
    case "signal": case "core-dump": return tr("被信号 {0} 结束", status);
    case "timeout": return tr("启动超时");
    case "start-limit-hit": return tr("短时间内反复退出");
    default: return state?.failure_reason || tr("原因未知");
  }
}
