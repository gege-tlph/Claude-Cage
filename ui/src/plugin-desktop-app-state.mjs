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
  "desktop-app-remove": "正在卸载 {0}",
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
};

// The tools name the application.
export function appToolLabels(title) {
  return {
    "open-app": translate("打开 {0}", title),
    "install-app": translate("安装 {0}", title),
    "update-app": translate("更新 {0}", title),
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
    case "remove":
      return { title: translate("卸载 {0}？", title), body: translate("{0} 将卸载，登录与设置保留在环境中。", title), confirm: "卸载应用" };
    case "stop":
      return { title: translate("关闭 {0}？", title), body: translate("{0} 里未保存的工作将丢失，请确认你的工作已保存。", title), confirm: "关闭应用" };
  }
  return null;
}

// afterJob is what the page does once its own job ended well: an install or
// update goes on to open the application (下载并安装 and 更新应用 are one
// action with it); any other reads the state it left.
export function afterJob(job) {
  if (job?.canceled) return "refresh";
  return job?.kind === "desktop-app-install" || job?.kind === "desktop-app-update" ? "start" : "refresh";
}

// An environment without Desktop instances (a cloud container) runs no
// desktop application.
export function appSupported(status) {
  return status?.account_desktops_supported !== false;
}
