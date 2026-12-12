import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { createWorkbench } from "./workbench-fixture.mjs";
const output = new URL(
  "../../docs/test-reports/2026-11-02-claude-desktop/",
  import.meta.url,
);
await fs.mkdir(output, { recursive: true });
const { browser, page, state, errors } = await createWorkbench();
await page.addInitScript(() => {
  window.EventSource = class extends EventTarget {
    constructor() { super(); window.desktopBrowserEvents = this; }
    close() {}
  };
});
const desktop = {
  installed: false,
  running: false,
  version: "",
  failed: false,
};
let failInstall = true;
const actions = [];
await page.route("**/api/claude-desktop**", async (route) => {
  const path = new URL(route.request().url()).pathname;
  if (path.endsWith("/vnc-credentials"))
    return route.fulfill({ json: { password: "fixture-only" } });
  if (route.request().method() === "GET")
    return route.fulfill({ json: desktop });
  if (path.endsWith("/resize")) return route.fulfill({ json: { ok: true } });
  const action = path.split("/").at(-1);
  actions.push(action);
  const job = {
    id: "desktop-" + actions.length,
    kind: "claude-desktop-" + action,
    running: false,
    message: "已完成",
  };
  if (action === "install" && failInstall)
    job.error = "测试：安装源暂时不可用，请重试";
  else if (action === "install")
    Object.assign(desktop, { installed: true, version: "4.4212.0" });
  else if (action === "start") desktop.running = true;
  else if (action === "stop") desktop.running = false;
  state.status.job = job;
  await route.fulfill({ json: job });
});
try {
  state.status.vm_running = true;
  state.status.ready = true;
  await page.reload();
  await page.getByRole("button", { name: "claude.ai", exact: true }).click();
  assert.equal(
    state.requests.find((x) => x.path === "/browser/new").body.url,
    "https://claude.ai/",
  );
  await page
    .getByRole("button", { name: "Claude Desktop", exact: true })
    .click();
  await page.getByRole("button", { name: "下载并安装", exact: true }).waitFor();
  assert.deepEqual(
    actions,
    [],
    "opening the entry must not download without clicking install",
  );
  await page.screenshot({
    path: fileURLToPath(new URL("desktop-install.png", output)),
  });
  // An install starts behind one sentence (user 12-12): 取消 sends nothing,
  // 下载并安装 there sends the install.
  const installDialog = page.getByRole("dialog", { name: "安装 Claude Desktop？", exact: true });
  const confirmInstall = async (cancel) => {
    await page.getByRole("button", { name: "下载并安装", exact: true }).click();
    assert.equal((await installDialog.locator(".modal-body").innerText()).trim(), "安装过程中部分功能将暂时不可用。");
    await installDialog.getByRole("button", { name: cancel ? "取消" : "下载并安装", exact: true }).click();
    await installDialog.waitFor({ state: "detached" });
  };
  await confirmInstall(true);
  await page.waitForTimeout(500);
  assert.deepEqual(actions, [], "取消 starts no install");
  await confirmInstall(false);
  await page
    .getByRole("alert")
    .filter({ hasText: "安装源暂时不可用" })
    .waitFor();
  // The application can also be recovered from an external Agent. Let the
  // user clear the earlier job error without submitting another operation.
  const installAlert = page.getByRole("alert").filter({ hasText: "安装源暂时不可用" });
  await installAlert.getByRole("button", { name: "关闭", exact: true }).click();
  await installAlert.waitFor({ state: "hidden" });
  assert.deepEqual(actions, ["install"]);
  assert.equal(desktop.installed, false);
  failInstall = false;
  await confirmInstall(false);
  const desktopButton = page.getByRole("button", { name: "Claude Desktop", exact: true });
  const desktopView = page.locator(".claude-desktop-view");
  const desktopCanvas = page.locator(".claude-desktop-view .remote-canvas");
  await desktopCanvas.waitFor();
  assert.equal(await page.locator(".claude-desktop-toolbar").count(), 0, "Desktop workspace must not render a top toolbar");
  assert.deepEqual(actions, ["install", "install", "start"]);
  const sendBrowserState = (focus) => page.evaluate((snapshot) => {
    window.desktopBrowserEvents.onmessage({ data: JSON.stringify(snapshot) });
  }, { tabs: state.tabs, active: state.active, focus });
  await sendBrowserState(false);
  await desktopView.waitFor();
  const loginTab = { id: "desktop-login", kind: "web", title: "Desktop sign in", url: "https://claude.com/cai/login/app-google-auth" };
  state.tabs.push(loginTab);
  state.active = loginTab.id;
  await sendBrowserState(true);
  await desktopView.waitFor({ state: "hidden" });
  assert.equal(desktop.running, true, "opening an external login page must preserve Desktop");
  await desktopButton.click();
  await sendBrowserState(false);
  await desktopView.waitFor();
  state.tabs.push({ ...loginTab, id: "desktop-login-poll" });
  state.active = "desktop-login-poll";
  await desktopView.waitFor({ state: "hidden" });
  assert.equal(await page.getByRole("textbox", { name: "网页地址或搜索" }).inputValue(), loginTab.url);
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  assert.equal(
    desktop.running,
    true,
    "changing views must not stop the desktop",
  );
  await desktopButton.click();
  await desktopButton.hover();
  await page.getByRole("group", { name: "Claude Desktop 的操作" }).getByRole("button", { name: "关闭应用", exact: true }).click();
  await page
    .getByRole("dialog")
    .getByRole("button", { name: "关闭应用", exact: true })
    .click();
  // A closed app: 未启动 and 打开 over the page (user 12-12).
  const notStarted = desktopView.locator(".desktop-not-started");
  await notStarted.getByRole("heading", { name: "Claude Desktop 未启动", exact: true }).waitFor();
  await notStarted.getByRole("button", { name: "打开", exact: true }).waitFor();
  assert.equal(desktop.running, false);
  const stoppedActions = actions.length;
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  await desktopButton.click();
  await notStarted.getByRole("button", { name: "打开", exact: true }).waitFor();
  await page.waitForTimeout(1500);
  assert.equal(
    actions.length,
    stoppedActions,
    "revisiting a stopped app must not reopen it",
  );
  await page.getByRole("button", { name: /^设置/ }).click();
  await page
    .getByLabel("Claude 终端启动命令", { exact: true })
    .fill("claude --continue --model sonnet");
  await page.locator(".settings-submit-bar").getByRole("button", { name: /^(保存|应用)$/ }).click();
  await page.locator(".settings-submit.open").waitFor({ state: "detached" });
  await page.getByRole("button", { name: "返回", exact: true }).click();
  await page
    .getByLabel("Claude 终端启动命令", { exact: true })
    .waitFor({ state: "hidden" });
  assert.equal(
    state.settings.claude_terminal_command,
    "claude --continue --model sonnet",
  );
  await page.getByRole("button", { name: /^在 .* 新建终端$/ }).click();
  await page
    .getByRole("menu")
    .getByRole("menuitem", { name: /Claude 终端/ })
    .waitFor();
  await page.screenshot({
    path: fileURLToPath(new URL("terminal-choice.png", output)),
  });
  await page
    .getByRole("menuitem", { name: /Claude 终端/ })
    .click();
  const terminalRequests = () =>
    state.requests.filter(
      (x) => x.path === "/terminals" && x.method === "POST",
    );
  assert.equal(terminalRequests().at(-1).body.kind, "claude");
  assert.equal(
    terminalRequests().at(-1).body.workspace,
    state.settings.workspace,
  );
  const before = terminalRequests().length;
  await page.reload();
  await page.getByRole("button", { name: /^在 .* 新建终端$/ }).waitFor();
  assert.equal(
    terminalRequests().length,
    before,
    "reconnect must not relaunch Claude",
  );
  await page.getByRole("button", { name: /^在 .* 新建终端$/ }).click();
  await page.getByRole("menuitem", { name: "普通终端", exact: true }).click();
  assert.equal(terminalRequests().at(-1).body.kind, "shell");
  await page.setViewportSize({ width: 820, height: 558 });
  await page
    .getByRole("button", { name: "Claude Desktop", exact: true })
    .click();
  await page.screenshot({
    path: fileURLToPath(new URL("desktop-small.png", output)),
  });
  assert.deepEqual(errors, []);
  console.log(
    "PASS: sidebar, optional installation, failure/retry, Desktop login handoff via events and polling, background updates, lifecycle, terminal choice, settings and reconnect",
  );
} catch (error) {
  console.error(JSON.stringify({ actions, desktop, status: state.status, errors, body: await page.locator("body").innerText() }));
  throw error;
} finally {
  await browser.close();
}
