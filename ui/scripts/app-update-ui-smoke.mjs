import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { createWorkbench } from "./workbench-fixture.mjs";

const output = process.env.CAGE_UPDATE_QA_OUTPUT || "/tmp/cage-update-diagnosis/ui";
await fs.mkdir(output, { recursive: true });
const calls = [];
const references = [];
let update = { phase: "idle", currentVersion: "0.1.3-alpha.1" };
const fixture = await createWorkbench({ nativeRequest: async body => {
  if (body.action === "appReference") { references.push(body.kind); return true; }
  if (body.action !== "appUpdate") return body.action === "workbenchReady" ? true : null;
  calls.push(body.operation);
  if (body.operation === "check") update = { ...update, phase: "current", message: "已是最新版本" };
  if (body.operation === "install") update = { ...update, phase: "downloading", receivedBytes: 50, totalBytes: 100 };
  if (body.operation === "complete") update = { ...update, phase: "installing" };
  return update;
} });
const { page, browser, errors } = fixture;
const publish = async value => {
  update = value;
  await page.evaluate(detail => window.dispatchEvent(new CustomEvent("cage-app-update", { detail })), value);
};
const count = operation => calls.filter(value => value === operation).length;
// The button re-renders after the event: wait for the new title (under load
// the old one was sometimes read). The app's hint holds the title while it
// shows over the control under the pointer (icon-hints.jsx), and shows it
// again when the title changes there: the pointer leaves first.
const titleOf = async (locator, pattern) => {
  await page.mouse.move(0, 0);
  for (let attempt = 0; attempt < 50; attempt++) {
    if (pattern.test(await locator.getAttribute("title") || "")) break;
    await new Promise(resolve => setTimeout(resolve, 100));
  }
  return locator.getAttribute("title");
};
try {
  await page.clock.install();
  calls.length = 0;
  update = { phase: "idle", currentVersion: "0.1.3-alpha.1" };
  await page.reload();
  await page.locator('.welcome[data-environment="stopped"]').waitFor();
  await page.exposeFunction("updateCheckCount", () => count("check"));
  await page.waitForFunction(async () => await window.updateCheckCount() === 1);
  await page.waitForFunction(() => !document.querySelector(".app-update-button"));
  assert.deepEqual(calls, ["status", "check"], "startup must check without a user click");
  await page.clock.fastForward(6 * 60 * 60 * 1000 + 60000);
  await page.waitForFunction(async () => await window.updateCheckCount() === 2);
  await page.waitForFunction(() => !document.querySelector(".app-update-button"));
  assert.equal(count("check"), 2, "periodic checks run while the window is visible");
  await publish({ phase: "failed", currentVersion: update.currentVersion, message: "所选代理未运行" });
  await page.locator(".app-update-button").waitFor({ state: "hidden" });
  assert.equal(await page.locator(".app-update-button").count(), 0, "background check failure must not advertise an update");
  await page.clock.fastForward(5 * 60 * 1000 + 60000);
  await page.waitForFunction(async () => await window.updateCheckCount() === 3);
  assert.equal(count("check"), 3, "a failed background check retries after the proxy can recover");
  // A newer version downloads by itself (as in Codex).
  await publish({ phase: "available", currentVersion: "0.1.3-alpha.1", latestVersion: "0.1.3-alpha.2" });
  await page.getByRole("button", { name: "正在下载更新 50%", exact: true }).waitFor();
  assert.equal(count("install"), 1, "a newer version downloads without a click");
  assert.equal(await page.getByRole("progressbar", { name: "更新下载进度" }).getAttribute("aria-valuenow"), "50");
  // The ring carries no text: the percent is in its name and hint.
  assert.equal((await page.locator(".app-update-button").innerText()).trim(), "");
  assert.equal(await page.getByRole("dialog", { name: "Cage 更新" }).count(), 0);
  assert.equal(await page.getByRole("button", { name: "正在下载更新 50%", exact: true }).getAttribute("aria-disabled"), "true");
  await page.screenshot({ path: `${output}/downloading.png` });
  await publish({ ...update, receivedBytes: 110 });
  await page.getByRole("button", { name: "正在下载更新 100%", exact: true }).waitFor();
  await publish({ ...update, totalBytes: 0 });
  assert.equal(await page.getByRole("progressbar", { name: "更新下载进度" }).getAttribute("aria-valuenow"), null, "unknown totals must stay indeterminate");
  await publish({ ...update, phase: "verifying" });
  await page.getByRole("button", { name: "正在验证更新", exact: true }).waitFor();
  assert.equal(fixture.state.requests.filter(request => request.path === "/stop").length, 0, "downloading and verification must leave the environment running");
  await publish({ ...update, phase: "ready" });
  const prompt = page.getByRole("dialog", { name: "安装 " + update.latestVersion });
  const resume = page.getByRole("button", { name: "安装已下载的更新", exact: true });
  await resume.waitFor();
  assert.match(await titleOf(resume, /已下载/), /0.1.3-alpha.2 已下载，点击安装/);
  await page.waitForTimeout(300);
  assert.equal(await prompt.count(), 0, "a download nobody asked for waits for the click");
  await page.screenshot({ path: `${output}/ready.png` });
  await resume.click();
  await prompt.waitFor();
  await prompt.screenshot({ path: `${output}/stop-before-install.png`, animations: "disabled" });
  assert.equal(count("complete"), 0, "download completion must wait for the user");
  await prompt.getByRole("button", { name: "取消", exact: true }).click();
  await prompt.waitFor({ state: "hidden" });
  assert.equal(count("complete"), 0, "cancel must preserve the prepared update without installing");
  await resume.click();
  await prompt.waitFor();
  assert.equal(count("install"), 1, "resuming a verified update must not download again");
  let stopping = true;
  let stopFailure = "停止失败，请重试";
  let stopID = 0;
  let refuseStop = true;
  await page.route("**/api/stop", route => {
    if (refuseStop) return route.fulfill({ status: 409, contentType: "text/plain; charset=utf-8", body: "当前任务尚未结束，请稍后停止" });
    stopID++;
    return route.fulfill({ json: { id: `update-stop-${stopID}` } });
  });
  await page.route("**/api/status", route => route.fulfill({ json: {
    ...fixture.state.status, vm_running: stopping,
    job: { id: `update-stop-${stopID}`, kind: "stop", running: stopping, error: stopFailure },
  } }));
  await prompt.getByRole("button", { name: "停止环境并安装" }).click();
  await prompt.getByRole("alert").filter({ hasText: "当前任务尚未结束" }).waitFor();
  assert.equal(count("complete"), 0, "a rejected stop request must remain retryable without installing");
  refuseStop = false;
  await prompt.getByRole("button", { name: "重试", exact: true }).click();
  await prompt.getByRole("status").waitFor();
  assert.equal(count("complete"), 0, "installation must wait for shutdown confirmation");
  stopping = false;
  await page.clock.fastForward(1000);
  await prompt.getByRole("alert").filter({ hasText: "停止失败" }).waitFor();
  assert.equal(count("complete"), 0, "a failed stop must prevent installation");
  stopFailure = "";
  stopping = true;
  await prompt.getByRole("button", { name: "重试", exact: true }).click();
  await prompt.getByRole("status").waitFor();
  await prompt.getByRole("button", { name: "稍后安装" }).click();
  stopping = false;
  await page.clock.fastForward(1000);
  assert.equal(count("complete"), 0, "cancelling during shutdown prevents subsequent installation");
  await resume.click();
  await prompt.getByRole("button", { name: "停止环境并安装" }).click();
  await page.getByRole("button", { name: "正在安装更新，完成后自动重启", exact: true }).waitFor();
  await prompt.waitFor({ state: "hidden" });
  assert.equal(count("complete"), 1, "install only after this window's successful stop");
  await publish({ ...update, phase: "failed", message: "下载中断，请检查代理后重试", retryable: true });
  await page.getByRole("alert").filter({ hasText: "下载中断" }).waitFor();
  const retry = page.getByRole("button", { name: "重试更新", exact: true }).and(page.locator(".app-update-button"));
  await retry.waitFor();
  await retry.click();
  await page.getByRole("button", { name: "正在下载更新 50%", exact: true }).waitFor();
  assert.equal(count("install"), 2);
  await page.getByRole("button", { name: "收起侧栏", exact: true }).click();
  assert.equal(await page.locator(".app-update-button:visible").count(), 1, "collapsed sidebar keeps one progress indicator");
  await publish({ phase: "current", currentVersion: "0.1.3-alpha.2" });
  await page.locator(".app-update-button").waitFor({ state: "hidden" });
  assert.equal(await page.locator(".app-update-button").count(), 0, "a current version leaves no update affordance");
  await publish({ phase: "manual", currentVersion: "0.1.3-alpha.2" });
  await page.locator(".app-update-button").waitFor({ state: "hidden" });
  assert.equal(await page.locator(".app-update-button").count(), 0, "system package updates must not offer an automatic installation");
  await publish({ phase: "manual", currentVersion: "0.1.3-alpha.2", latestVersion: "0.1.3-alpha.3", message: "Linux 版本使用系统安装包更新。" });
  const view = page.getByRole("button", { name: "查看新版本", exact: true });
  await view.waitFor();
  assert.match(await view.getAttribute("title"), /0.1.3-alpha.3.*系统安装包.*发布页面/);
  const installs = count("install");
  await view.click();
  for (let attempt = 0; attempt < 50 && !references.length; attempt++) await new Promise(resolve => setTimeout(resolve, 100));
  assert.deepEqual(references, ["releases"], "a system package update opens the release page");
  assert.equal(count("install"), installs, "a system package update must not start an automatic installation");
  await publish({ phase: "manual", currentVersion: "0.1.8-rc", latestVersion: "0.1.8", message: "当前 Windows 程序未签名或签名无法验证，请从官方发布页下载安装包。" });
  assert.match(await titleOf(view, /0.1.8.*Windows/), /0.1.8.*Windows.*未签名.*官方发布页/);
  await view.click();
  for (let attempt = 0; attempt < 50 && references.length < 2; attempt++) await new Promise(resolve => setTimeout(resolve, 100));
  assert.deepEqual(references, ["releases", "releases"], "an unsigned Windows build opens the release page");
  assert.equal(count("install"), installs, "an unsigned Windows build must not start an automatic installation");
  await publish({ phase: "manual", currentVersion: "0.2.0-rc", latestVersion: "0.2.0", message: "当前 macOS 应用未签名或签名无法验证，请从官方发布页下载安装包，退出 Cage lite 后替换原应用；配置、凭据、项目和虚拟机磁盘会保留。" });
  assert.match(await titleOf(view, /0.2.0.*macOS/), /0.2.0.*macOS.*未签名.*官方发布页/);
  await view.click();
  for (let attempt = 0; attempt < 50 && references.length < 3; attempt++) await new Promise(resolve => setTimeout(resolve, 100));
  assert.deepEqual(references, ["releases", "releases", "releases"], "an unsigned macOS build opens the release page");
  assert.equal(count("install"), installs, "an unsigned macOS build must not start an automatic installation");
  await publish({ phase: "available", currentVersion: "0.2.0", latestVersion: "0.2.1", officialUpgrade: true });
  await page.getByRole("button", { name: "正在下载更新 50%", exact: true }).waitFor();
  assert.equal(count("install"), installs + 1, "a newer version downloads without a click");
  // After a failed download the same version waits for the user.
  await publish({ phase: "failed", currentVersion: "0.2.0", latestVersion: "0.2.1", officialUpgrade: true, message: "下载中断，请检查代理后重试", retryable: true });
  await page.getByRole("button", { name: "重试更新", exact: true }).and(page.locator(".app-update-button")).waitFor();
  await page.waitForTimeout(300);
  assert.equal(await page.getByRole("alert").filter({ hasText: "下载中断" }).count(), 0, "a download nobody asked for fails without a popup");
  await publish({ phase: "available", currentVersion: "0.2.0", latestVersion: "0.2.1", officialUpgrade: true });
  const upgradeButton = page.getByRole("button", { name: "下载更新", exact: true });
  await upgradeButton.waitFor();
  assert.match(await titleOf(upgradeButton, /0.2.1/), /0.2.1.*本地未签名构建.*官方签名发行版/);
  await page.screenshot({ path: `${output}/available.png` });
  await page.waitForTimeout(300);
  assert.equal(count("install"), installs + 1, "the same version is not fetched again by itself");
  await upgradeButton.click();
  await page.getByRole("button", { name: "正在下载更新 50%", exact: true }).waitFor();
  assert.equal(count("install"), installs + 2);
  // A download asked for by a click: the install prompt opens when it is ready.
  const before = count("install");
  await publish({ phase: "ready", currentVersion: "0.2.0", latestVersion: "0.2.1", officialUpgrade: true });
  const upgradePrompt = page.getByRole("dialog", { name: "安装 0.2.1" });
  await upgradePrompt.waitFor();
  await upgradePrompt.getByText("将切换为官方签名版，本地源码改动不保留。").waitFor();
  await upgradePrompt.getByRole("button", { name: "取消", exact: true }).click();
  await upgradePrompt.waitFor({ state: "hidden" });
  // An installer that did not check out in an earlier window (AppUpdater).
  await publish({ phase: "available", currentVersion: "0.2.0", latestVersion: "0.2.2", downloadRefused: true });
  await upgradeButton.waitFor();
  await page.waitForTimeout(300);
  assert.equal(count("install"), before, "a refused installer is not fetched again by itself");
  await upgradeButton.click();
  await page.getByRole("button", { name: "正在下载更新 50%", exact: true }).waitFor();
  assert.equal(count("install"), before + 1, "a click fetches it again");
  assert.deepEqual(errors, []);
  const result = { checks: ["automatic startup and periodic checks", "failed background check retry", "latest version hidden", "download by itself, install on click", "user-asked download opens the prompt", "quiet failure without popup, no second fetch of the same version", "a refused installer waits for a click", "ring and percentage", "indeterminate progress", "manual stop card, cancellation and resume without download", "stop failure blocks install; retry waits for shutdown", "visible failure and retry", "collapsed sidebar", "Linux manual update remains separate", "Linux newer package opens the release page", "unsigned Windows build opens the release page without installation", "unsigned macOS build opens the release page without installation", "eligible unsigned source build explains switch to official signed release"], calls };
  await fs.writeFile(`${output}/checks.json`, JSON.stringify(result, null, 2));
  console.log(JSON.stringify(result));
} finally { await browser.close(); }

const recovered = await createWorkbench({ nativeRequest: async body => {
  if (body.action !== "appUpdate") return null;
  return body.operation === "status"
    ? { phase: "failed", message: "新版本工作台未能就绪，已恢复原应用", retryable: true }
    : { phase: "current", currentVersion: "0.1.3-alpha.1" };
} });
try {
  await recovered.page.getByRole("alert").filter({ hasText: "已恢复原应用" }).waitFor();
  assert.equal(await recovered.page.locator(".app-update-button").count(), 0, "rollback failure stays visible without advertising an unavailable update");
  assert.deepEqual(recovered.errors, []);
  console.log("PASS: persisted update failure remains visible while the startup check completes");
} finally { await recovered.browser.close(); }

// The desktop update must never stop the selected cloud environment.
const remoteCalls = [];
const remote = await createWorkbench({
  clientContext: { mode: "remote", connection_id: "cloud-test", host_id: "cloud-host", connection: { state: "connected" } },
  nativeRequest: async body => {
    if (body.action !== "appUpdate") return null;
    remoteCalls.push(body.operation);
    return { phase: "ready", currentVersion: "0.1.0", latestVersion: "0.2.0" };
  },
});
try {
  const dialog = remote.page.getByRole("dialog", { name: "安装 0.2.0" });
  await remote.page.getByRole("button", { name: "安装已下载的更新", exact: true }).click();
  await dialog.getByRole("button", { name: "停止环境并安装" }).click();
  await dialog.getByRole("alert").filter({ hasText: "先切回本机工作台" }).waitFor();
  assert.equal(remote.state.requests.filter(request => request.path === "/stop").length, 0);
  assert.ok(!remoteCalls.includes("complete"), "a cloud selection cannot authorize stopping or installing the local app");
  assert.deepEqual(remote.errors, []);
  console.log("PASS: application update never stops the selected cloud environment");
} finally { await remote.browser.close(); }
