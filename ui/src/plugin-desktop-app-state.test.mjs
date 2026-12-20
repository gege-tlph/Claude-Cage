import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { appPageJob, appSessionAllowed, pageJob } from "./desktop-install-job.mjs";
import { canAppSession } from "./action-availability.mjs";
import { appFlow } from "./failure-flows.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { formatMessage, setMessages } from "./message-catalog.mjs";
import {
  APP_TOOL_FLOWS, afterJob, appConfirm, appDataChecks, appDataSize, appHasData, appOpFailure, appPollInterval, appSupported, appToolLabels, appWait, desktopAppKey, desktopAppPath,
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
  for (const kind of ["desktop-app-install", "desktop-app-update", "desktop-app-repair", "desktop-app-remove"]) {
    assert.equal(appPageJob({ kind, target: key, running: true }, key), true, kind);
    assert.equal(appPageJob({ kind, target: "antigravity-app/antigravity", running: true }, key), false, kind + " of another");
    assert.equal(pageJob({ kind, target: key, running: true }), true, kind);
  }
  for (const kind of ["claude-desktop-install", "desktop-instance-start", "start", "environment-tools", "desktop-app-start", "desktop-app-stop", ""])
    assert.equal(appPageJob({ kind, target: key, running: true }, key), false, kind);
  // The Desktop page's jobs stay page jobs; the workbench's are not.
  assert.equal(pageJob({ kind: "claude-desktop-start", running: true }), true);
  assert.equal(pageJob({ kind: "start", running: true }), false);
  assert.equal(pageJob(null), false);
});

test("the page waits under its application's job, opening or closing", () => {
  const key = "codex-app/codex";
  assert.equal(appWait({ kind: "desktop-app-install", target: key, running: true }, key), "正在安装 {0}");
  assert.equal(appWait({ kind: "desktop-app-update", target: key, running: true }, key), "正在更新 {0}");
  assert.equal(appWait({ kind: "desktop-app-remove", target: key, running: true }, key), "正在卸载 {0}");
  assert.equal(appWait({ kind: "desktop-app-repair", target: key, running: true }, key), "正在修复 {0}");
  assert.equal(appWait({ kind: "desktop-app-install", target: key, running: false }, key), "");
  assert.equal(appWait({ kind: "desktop-app-install", target: "x/y", running: true }, key), "");
  // Opening and closing come with the application's status, beside any job.
  assert.equal(appWait(null, key, { busy: true, action: "start" }), "正在打开 {0}");
  assert.equal(appWait({ kind: "desktop-app-install", target: "x/y", running: true }, key, { busy: true, action: "start" }), "正在打开 {0}");
  // Closing covers the screen, from the status or from a close just sent.
  assert.equal(appWait(null, key, { busy: true, action: "stop" }), "正在关闭 {0}");
  assert.equal(appWait(null, key, { running: true }, true), "正在关闭 {0}");
  assert.equal(appWait(null, key, { running: true }), "");
  assert.equal(appWait(null, key, { busy: false, action: "start" }), "");
  assert.equal(appPollInterval({ busy: true }), 800);
  assert.equal(appPollInterval({ busy: false, ending: true }), 800);
  assert.equal(appPollInterval({ busy: false }), 5000);
  assert.equal(appPollInterval(null), 5000);
});

test("opening and closing run beside another application's job and the jobs the backend lets them", () => {
  const key = "codex-app/codex";
  assert.equal(appSessionAllowed(null, key), true);
  assert.equal(appSessionAllowed({ kind: "stop", running: false }, key), true);
  assert.equal(appSessionAllowed({ kind: "desktop-app-install", target: "antigravity-app/antigravity", running: true }, key), true);
  assert.equal(appSessionAllowed({ kind: "desktop-app-install", target: key, running: true }, key), false);
  assert.equal(appSessionAllowed({ kind: "desktop-app-remove", running: true }, key), false);
  for (const kind of ["claude-desktop-install", "desktop-instance-start", "proxy", "environment-tools"])
    assert.equal(appSessionAllowed({ kind, running: true }, key), true, kind);
  for (const kind of ["stop", "restart", "settings", "environment-update", "future-job"])
    assert.equal(appSessionAllowed({ kind, running: true }, key), false, kind);
  const up = { running: true, job: { kind: "proxy", running: true } };
  assert.equal(canAppSession(up, key), true);
  assert.equal(canAppSession({ ...up, running: false }, key), false);
  assert.equal(canAppSession({ ...up, connectionLost: true }, key), false);
  assert.equal(canAppSession({ running: true, job: { kind: "stop", running: true } }, key), false);
});

test("an opening's failure is the page's until closed", () => {
  const failure = { level: "error", lead: "打开 Codex 失败", reason: "原因未识别", next: "重新打开", tools: ["open-app"] };
  const state = { busy: false, op: "op1", action: "start", error: "打开 Codex 失败，原因未识别。解决建议：重新打开。", failure };
  assert.deepEqual(appOpFailure(state), { error: state.error, failure, op: "op1" });
  assert.equal(appOpFailure(state, "op1"), null);
  assert.equal(appOpFailure({ ...state, busy: true }), null);
  assert.equal(appOpFailure({ busy: false }), null);
  assert.equal(appOpFailure(null), null);
});

test("the tools follow an opening through the status and throw its failure", async () => {
  const path = "/desktop-apps/codex-app/codex";
  const calls = [];
  let reads = 0;
  const failing = async (url, body) => {
    calls.push(url + (body ? " POST" : ""));
    if (url === path + "/start") return { id: "op1", kind: "desktop-app-start", local: true, running: true };
    if (url === path + "/status") return ++reads < 2 ? { busy: true, op: "op1", action: "start" }
      : { busy: false, op: "op1", action: "start", error: "打开 Codex 失败，原因未识别。", failure: { lead: "打开 Codex 失败" } };
    throw new Error("unexpected " + url);
  };
  await assert.rejects(appFlow(failing, path, "start"), (e) => e.failure?.lead === "打开 Codex 失败");
  assert.deepEqual(calls, [path + "/start POST", path + "/status", path + "/status"]);
  const opened = async (url) => url === path + "/start" ? { id: "op2", local: true, running: true } : { busy: false, running: true };
  assert.deepEqual(await appFlow(opened, path, "start"), { busy: false, running: true });
});

test("an install, update or repair goes on to open the application; other jobs read its state", () => {
  assert.equal(afterJob({ kind: "desktop-app-install" }), "start");
  assert.equal(afterJob({ kind: "desktop-app-update" }), "start");
  assert.equal(afterJob({ kind: "desktop-app-repair" }), "start");
  assert.equal(afterJob({ kind: "desktop-app-install", canceled: true }), "refresh");
  assert.equal(afterJob({ kind: "desktop-app-remove" }), "refresh");
  assert.deepEqual(APP_TOOL_FLOWS["install-app"], ["install", "start"]);
  assert.deepEqual(APP_TOOL_FLOWS["update-app"], ["update", "start"]);
  assert.deepEqual(APP_TOOL_FLOWS["repair-app"], ["repair", "start"]);
  assert.deepEqual(APP_TOOL_FLOWS["open-app"], ["start"]);
});

test("confirmations are one sentence and name the application", (t) => {
  t.after(() => setMessages({}));
  setMessages({});
  for (const [action, running] of [["install", false], ["update", false], ["update", true], ["repair", false], ["repair", true], ["remove", false], ["stop", true]]) {
    const ask = appConfirm(action, "Codex", running);
    assert.match(ask.title, /Codex/, action);
    assert.equal(ask.body.split("。").filter(Boolean).length, 1, action);
    assert.ok(ask.confirm, action);
  }
  assert.match(appConfirm("stop", "Codex").body, /请确认你的工作已保存/);
  assert.match(appConfirm("update", "Codex", true).body, /将关闭并更新/);
  assert.match(appConfirm("repair", "Codex", true).body, /将关闭并重新安装/);
  assert.match(appConfirm("repair", "Codex").body, /数据保留/);
  assert.equal(appConfirm("start", "Codex"), null);
  assert.deepEqual(appToolLabels("Codex"), { "open-app": "重新打开", "install-app": "安装 Codex", "update-app": "更新 Codex", "repair-app": "修复 Codex" });
});

test("every text of the page has English", (t) => {
  t.after(() => setMessages({}));
  setMessages(english);
  for (const action of ["install", "update", "repair", "remove", "stop", "clear"]) {
    for (const value of Object.values(appConfirm(action, "Codex", true))) assert.doesNotMatch(String(localize(value)), /\p{Script=Han}/u, value);
  }
  for (const label of Object.values(appToolLabels("Codex"))) assert.doesNotMatch(label, /\p{Script=Han}/u, label);
  for (const key of ["正在安装 {0}", "正在更新 {0}", "正在卸载 {0}", "正在打开 {0}", "{0} 未启动", "{0} 输入", "所选文件已交给 {0}",
    "桌面应用「{0}」", "来源：官方软件源", "来源：官方下载站点", "桌面应用", "打开应用", "安装应用", "卸载应用", "关闭应用", "更新应用",
    "{0} 正在打开，请稍候", "{0} 正在关闭，请稍候"])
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

test("the data checks name both sets with their sizes; 清除数据 starts with the data ticked", () => {
  const sizes = { data_bytes: 2040109466, records_bytes: 218103808 };
  assert.deepEqual(appDataChecks(sizes, { clearing: true }).map(({ key, detail, checked }) => [key, detail, checked]),
    [["data", "1.9 GB", true], ["records", "208 MB", false]]);
  assert.deepEqual(appDataChecks(null).map(({ detail, checked }) => [detail, checked]), [["", false], ["", false]]);
  assert.deepEqual(appDataChecks(sizes, { requires: "apps" }).map((item) => item.requires), ["apps", "apps"]);
  assert.equal(appDataSize(0), "0");
  assert.equal(appDataSize(1536), "1.5 KB");
  assert.equal(appDataSize(300 * 1024 * 1024), "300 MB");
  assert.equal(appHasData({ data_bytes: 0, records_bytes: 1 }), true);
  assert.equal(appHasData({ data_bytes: 0, records_bytes: 0 }), false);
  assert.equal(appHasData(null), false);
  // 卸载 says a running application closes first; 清除数据 runs only on a
  // closed one.
  assert.match(appConfirm("remove", "Codex", true).body, /关闭并卸载/);
  assert.doesNotMatch(appConfirm("clear", "Codex", true).body, /关闭/);
  assert.equal(appConfirm("clear", "Codex").danger, true);
});

test("an action the page sent waits under its name at once", () => {
  const key = "codex-app/codex";
  assert.equal(appWait(null, key, null, false, "install"), "正在安装 {0}");
  assert.equal(appWait({ kind: "desktop-app-install", target: key, running: false }, key, null, false, "start"), "正在打开 {0}");
  // What runs already names itself; closing covers the screen first.
  assert.equal(appWait({ kind: "desktop-app-repair", target: key, running: true }, key, null, false, "start"), "正在修复 {0}");
  assert.equal(appWait(null, key, { busy: false }, true, "stop"), "正在关闭 {0}");
  assert.equal(appWait(null, key, { busy: false }, false, ""), "");
});
