import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { appPageJob, pageJob } from "./desktop-install-job.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { formatMessage, setMessages } from "./message-catalog.mjs";
import {
  APP_TOOL_FLOWS, afterJob, appConfirm, appSupported, appToolLabels, appWait, desktopAppKey, desktopAppPath,
} from "./plugin-desktop-app-state.mjs";

const english = JSON.parse(readFileSync(new URL("./locales/en.json", import.meta.url), "utf8"));
const localize = (source, ...values) => formatMessage(Object.hasOwn(english, source) ? english[source] : source, ...values);

test("an application is served under its plugin and id, and a job names it", () => {
  assert.equal(desktopAppPath("codex-app", "codex"), "/desktop-apps/codex-app/codex");
  assert.equal(desktopAppPath("a b", "c/d"), "/desktop-apps/a%20b/c%2Fd");
  assert.equal(desktopAppKey("codex-app", "codex"), "codex-app/codex");
});

test("an application's jobs are its page's own, and only that application's", () => {
  const key = "codex-app/codex";
  for (const kind of ["desktop-app-install", "desktop-app-update", "desktop-app-remove", "desktop-app-start", "desktop-app-stop"]) {
    assert.equal(appPageJob({ kind, target: key, running: true }, key), true, kind);
    assert.equal(appPageJob({ kind, target: "antigravity-app/antigravity", running: true }, key), false, kind + " of another");
    assert.equal(pageJob({ kind, target: key, running: true }), true, kind);
  }
  for (const kind of ["claude-desktop-install", "desktop-instance-start", "start", "environment-tools", ""])
    assert.equal(appPageJob({ kind, target: key, running: true }, key), false, kind);
  // The Desktop page's jobs stay page jobs; the workbench's are not.
  assert.equal(pageJob({ kind: "claude-desktop-start", running: true }), true);
  assert.equal(pageJob({ kind: "start", running: true }), false);
  assert.equal(pageJob(null), false);
});

test("the page waits under the running job of its application, and closing has no wait", () => {
  const key = "codex-app/codex";
  assert.equal(appWait({ kind: "desktop-app-install", target: key, running: true }, key), "正在安装 {0}");
  assert.equal(appWait({ kind: "desktop-app-update", target: key, running: true }, key), "正在更新 {0}");
  assert.equal(appWait({ kind: "desktop-app-remove", target: key, running: true }, key), "正在卸载 {0}");
  assert.equal(appWait({ kind: "desktop-app-start", target: key, running: true }, key), "正在打开 {0}");
  assert.equal(appWait({ kind: "desktop-app-stop", target: key, running: true }, key), "");
  assert.equal(appWait({ kind: "desktop-app-install", target: key, running: false }, key), "");
  assert.equal(appWait({ kind: "desktop-app-install", target: "x/y", running: true }, key), "");
});

test("an install or update goes on to open the application; other jobs read its state", () => {
  assert.equal(afterJob({ kind: "desktop-app-install" }), "start");
  assert.equal(afterJob({ kind: "desktop-app-update" }), "start");
  assert.equal(afterJob({ kind: "desktop-app-install", canceled: true }), "refresh");
  for (const kind of ["desktop-app-start", "desktop-app-stop", "desktop-app-remove"]) assert.equal(afterJob({ kind }), "refresh", kind);
  assert.deepEqual(APP_TOOL_FLOWS["install-app"], ["install", "start"]);
  assert.deepEqual(APP_TOOL_FLOWS["update-app"], ["update", "start"]);
  assert.deepEqual(APP_TOOL_FLOWS["open-app"], ["start"]);
});

test("confirmations are one sentence and name the application", (t) => {
  t.after(() => setMessages({}));
  setMessages({});
  for (const [action, running] of [["install", false], ["update", false], ["update", true], ["remove", false], ["stop", true]]) {
    const ask = appConfirm(action, "Codex", running);
    assert.match(ask.title, /Codex/, action);
    assert.equal(ask.body.split("。").filter(Boolean).length, 1, action);
    assert.ok(ask.confirm, action);
  }
  assert.match(appConfirm("stop", "Codex").body, /请确认你的工作已保存/);
  assert.match(appConfirm("update", "Codex", true).body, /将关闭并更新/);
  assert.equal(appConfirm("start", "Codex"), null);
  assert.deepEqual(appToolLabels("Codex"), { "open-app": "打开 Codex", "install-app": "安装 Codex", "update-app": "更新 Codex" });
});

test("every text of the page has English", (t) => {
  t.after(() => setMessages({}));
  setMessages(english);
  for (const action of ["install", "update", "remove", "stop"]) {
    for (const value of Object.values(appConfirm(action, "Codex", true))) assert.doesNotMatch(String(localize(value)), /\p{Script=Han}/u, value);
  }
  for (const label of Object.values(appToolLabels("Codex"))) assert.doesNotMatch(label, /\p{Script=Han}/u, label);
  for (const key of ["正在安装 {0}", "正在更新 {0}", "正在卸载 {0}", "正在打开 {0}", "{0} 未启动", "{0} 输入", "所选文件已交给 {0}",
    "环境内存不足，{0} 已被系统关闭。请在设置中检查计算资源后重新打开。", "{0} 未能启动，可重试打开或更新应用。",
    "桌面应用「{0}」", "来源：官方软件源", "来源：官方下载站点", "桌面应用", "打开应用", "安装应用", "卸载应用", "关闭应用", "更新应用"])
    assert.ok(Object.hasOwn(english, key), key);
});

test("the backend's failures and steps for an application read in English", (t) => {
  t.after(() => setMessages({}));
  setMessages(english);
  for (const text of [
    "安装应用失败",
    "正在下载并安装 Codex…",
    "正在卸载 Codex…",
    "原因是插件 codex-app 的文件与已审核的版本不一致，安装代理没有放行 persistent.oaistatic.com:443",
    "原因是安装代理没有放行 storage.googleapis.com:443",
    "原因是 Codex 正在运行",
    "关闭 Codex 后重试",
  ]) assert.doesNotMatch(localizeBackendMessage(text, localize), /\p{Script=Han}/u, text);
});

test("an environment without Desktop instances runs no application", () => {
  assert.equal(appSupported({ account_desktops_supported: false }), false);
  assert.equal(appSupported({ account_desktops_supported: true }), true);
  assert.equal(appSupported(null), true);
});
