import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

// A plugin desktop application's page (plugin-desktop-app.jsx): its entry in
// the sidebar, 下载并安装 behind one sentence, the wait under its job, the
// failure card with the application's own tools, and 未启动 with 打开,
// 更新应用 and 卸载; no header over the page. Opening the page starts
// nothing. Opening and closing are no jobs: they run beside another
// application's job, and their failure is the page's, from the
// application's status.
const plugin = {
  name: "codex-app", display_name: "Codex", kind: "guest", supported: true, enabled: true, permissions: [],
  contributes: { views: [], uri_handlers: [], mcp_servers: [], desktop_apps: [{ id: "codex", title: "Codex", icon: false, source: "apt", schemes: ["codex"] }] },
};
const app = { id: "0123456789abcdef01234567", installed: false, running: false, failed: false };
const actions = [];
// What 导出 asked for.
const exports = [];
let failNext = true;
let failStart = false;
const saves = [];
const { page, browser, state, errors } = await createWorkbench({
  // 导出 saves through the shell's 另存为, as a browser download does.
  nativeRequest: (body) => {
    if (body?.action !== "saveBrowserDownload") return null;
    saves.push(body);
    return { path: "D:\\Backup\\" + body.name };
  },
  beforeNavigate(page, state) {
    // The browser's events come from the test: every stream is kept, by URL.
    page.addInitScript(() => {
      window.testStreams = [];
      window.EventSource = class extends EventTarget {
        constructor(url) { super(); this.url = String(url); window.testStreams.push(this); queueMicrotask(() => this.onopen?.()); }
        close() { window.testStreams = window.testStreams.filter(stream => stream !== this); }
      };
    });
    Object.assign(state.status, { local_vm_storage: true, vm_running: true, ready: true, account_desktops_supported: true });
    page.route("**/api/host-tools**", route => route.fulfill({ json: { directory: "/tmp/plugins", enabled: true, available: true,
      plugins: [plugin], catalog: [], entries: [], drafts: [], grants: [] } }));
    return page.route("**/api/desktop-apps/**", async (route) => {
      const path = new URL(route.request().url()).pathname;
      // The sidebar's entry reads whether the application runs.
      if (path === "/api/desktop-apps/running") return route.fulfill({ json: { "codex-app/codex": app.running } });
      assert.ok(path.startsWith("/api/desktop-apps/codex-app/codex/"), path);
      const action = path.split("/").at(-1);
      // What the environment keeps of the application, for 卸载 and 清除数据.
      if (path.endsWith("/data")) return route.fulfill({ json: { data_bytes: 2040109466, records_bytes: 218103808 } });
      if (path.endsWith("/export")) {
        exports.push(route.request().postDataJSON());
        return route.fulfill({ json: { id: "8d0f5a52-6b2c-4c1e-9a43-2f4f0d6b1c11", name: "Codex-数据-20261215.tar.gz", bytes: 2040109466 } });
      }
      if (route.request().method() === "GET") return route.fulfill({ json: app });
      actions.push(action);
      if (action === "start" || action === "stop") {
        const op = { id: "op-" + actions.length, kind: "desktop-app-" + action, target: "codex-app/codex", running: true, message: "", local: true };
        if (action === "start" && failStart) {
          failStart = false;
          Object.assign(app, { busy: false, op: op.id, action, error: "打开 Codex 失败，原因未识别（最后一条错误：exit status 1）。解决建议：重试打开。",
            failure: { level: "error", lead: "打开 Codex 失败", reason: "原因未识别", raw: "exit status 1", next: "重试打开", tools: ["open-app", "diagnostics"], unknown: true } });
        } else {
          Object.assign(app, { busy: false, op: op.id, action, error: "", failure: null, running: action === "start" });
        }
        return route.fulfill({ json: op });
      }
      const job = { id: "app-" + actions.length, kind: "desktop-app-" + action, target: "codex-app/codex", running: false, message: "" };
      if (action === "install" && failNext) {
        failNext = false;
        job.error = "安装 Codex 失败，原因是厂商签名密钥与插件声明的指纹不一致。解决建议：在插件市场更新这个插件后重试。";
        job.failure = { level: "error", lead: "安装 Codex 失败", reason: "原因是厂商签名密钥与插件声明的指纹不一致", next: "在插件市场更新这个插件后重试", tools: ["install-app", "log"] };
      } else if (action === "install") app.installed = true;
      state.status.job = job;
      return route.fulfill({ json: job });
    });
  },
});
try {
  await page.getByRole("button", { name: "打开 Codex", exact: true }).click();
  await page.getByRole("button", { name: "下载并安装", exact: true }).waitFor();
  assert.deepEqual(actions, [], "opening the page sends nothing");
  // One sentence, then the install.
  const dialog = page.getByRole("dialog", { name: "安装 Codex？", exact: true });
  await page.getByRole("button", { name: "下载并安装", exact: true }).click();
  assert.equal((await dialog.locator(".modal-body").innerText()).trim(), "安装过程中部分功能将暂时不可用。");
  await dialog.getByRole("button", { name: "下载并安装", exact: true }).click();
  await dialog.waitFor({ state: "detached" });
  // The failure is the page's own, with the application's tools.
  const card = page.locator(".desktop-failure");
  await card.waitFor();
  assert.match(await card.innerText(), /安装 Codex 失败/);
  assert.match(await card.innerText(), /解决建议/);
  await card.getByRole("button", { name: "安装 Codex", exact: true }).waitFor();
  assert.deepEqual(actions, ["install"]);
  // The tool installs and opens: install, then start.
  await card.getByRole("button", { name: "安装 Codex", exact: true }).click();
  const again = page.getByRole("dialog", { name: "安装 Codex？", exact: true });
  await again.getByRole("button", { name: "下载并安装", exact: true }).click();
  await page.waitForFunction(() => true);
  for (let i = 0; i < 40 && actions.length < 3; i++) await page.waitForTimeout(100);
  assert.deepEqual(actions, ["install", "install", "start"]);
  assert.equal(state.status.job.kind, "desktop-app-install", "opening is no job");
  // Installed, not running: 未启动 with 打开, 更新应用 and 卸载.
  app.running = false;
  state.status.job = { id: "app-idle", kind: "desktop-app-install", target: "codex-app/codex", running: false };
  await page.reload();
  await page.getByRole("button", { name: "打开 Codex", exact: true }).click();
  await page.getByText("Codex 未启动", { exact: true }).waitFor();
  for (const name of ["更新应用", "卸载"]) await page.getByRole("button", { name, exact: true }).waitFor();
  // Another application's install: 打开 stays offered, the jobs wait.
  state.status.job = { id: "other-install", kind: "desktop-app-install", target: "antigravity-app/antigravity", running: true, message: "" };
  const notStarted = page.locator(".plugin-desktop-app");
  await page.waitForFunction(() => [...document.querySelectorAll(".plugin-desktop-app button")]
    .some((button) => button.textContent.trim() === "更新应用" && button.disabled));
  const openButton = notStarted.getByRole("button", { name: "打开", exact: true });
  assert.equal(await openButton.isEnabled(), true, "打开 beside another application's install");
  // A failed opening: the page's card, with 打开 Codex; no job, nothing on the status bar's job.
  failStart = true;
  await openButton.click();
  const openCard = page.locator(".desktop-failure");
  await openCard.waitFor();
  assert.match(await openCard.innerText(), /打开 Codex 失败/);
  assert.match(await openCard.innerText(), /解决建议/);
  await openCard.getByRole("button", { name: "打开 Codex", exact: true }).waitFor();
  assert.equal(state.status.job.id, "other-install", "the opening left the job queue alone");
  await openCard.getByRole("button", { name: "关闭", exact: true }).click();
  await openCard.waitFor({ state: "detached" });
  state.status.job = { id: "other-install", kind: "desktop-app-install", target: "antigravity-app/antigravity", running: false, message: "" };
  const removeDialog = page.getByRole("dialog", { name: "卸载 Codex？", exact: true });
  await page.getByRole("button", { name: "卸载", exact: true }).click();
  // One sentence, and what of the data goes with it: nothing unless ticked.
  assert.equal((await removeDialog.locator(".modal-body > p").innerText()).trim(), "Codex 将卸载。");
  const dataCheck = removeDialog.getByRole("checkbox", { name: "删除应用数据" });
  const recordsCheck = removeDialog.getByRole("checkbox", { name: "删除会话记录与登录" });
  assert.equal(await dataCheck.isChecked(), false);
  assert.equal(await recordsCheck.isChecked(), false);
  assert.match(await removeDialog.locator(".modal-checks").innerText(), /1\.9 GB[\s\S]*208 MB/);
  await removeDialog.getByRole("button", { name: "取消", exact: true }).click();
  assert.equal(actions.includes("remove"), false, "取消 sends nothing");
  // 数据管理, before 卸载: the two sets with their sizes, the data on and
  // the records off; 导出 asks for what is on and saves the file the reply
  // names; 清除 asks first.
  const tools = await page.locator(".plugin-desktop-app .quiet-button").allInnerTexts();
  assert.ok(tools.indexOf("数据管理") >= 0 && tools.indexOf("数据管理") < tools.indexOf("卸载"), tools.join(","));
  await page.getByRole("button", { name: "数据管理", exact: true }).click();
  const dataMenu = page.getByRole("dialog", { name: "Codex 数据管理", exact: true });
  await dataMenu.waitFor();
  assert.equal(await dataMenu.getByRole("switch", { name: /应用数据/ }).isChecked(), true);
  assert.equal(await dataMenu.getByRole("switch", { name: /会话记录与登录/ }).isChecked(), false);
  assert.match(await dataMenu.innerText(), /1\.9 GB[\s\S]*208 MB/);
  assert.equal(await dataMenu.evaluate((el) => el.offsetWidth), 264, "one width wherever it opens");
  await dataMenu.getByRole("button", { name: "导出", exact: true }).click();
  await page.getByText("已导出到 D:\\Backup\\Codex-数据-20261215.tar.gz").waitFor();
  assert.deepEqual(exports, [{ data: true, records: false }]);
  assert.deepEqual(saves.map(({ id, name }) => [id, name]), [["8d0f5a52-6b2c-4c1e-9a43-2f4f0d6b1c11", "Codex-数据-20261215.tar.gz"]]);
  await dataMenu.waitFor({ state: "detached" });
  await page.getByRole("button", { name: "数据管理", exact: true }).click();
  await dataMenu.getByRole("button", { name: "清除", exact: true }).click();
  const clearDialog = page.getByRole("dialog", { name: "清除 Codex 的数据？", exact: true });
  await clearDialog.getByRole("button", { name: "取消", exact: true }).click();
  assert.equal(actions.includes("clear"), false, "取消 sends nothing");
  // No header over the page, as over Claude Desktop; with the sidebar
  // collapsed, 展开侧栏 is on the status bar.
  assert.equal(await page.locator(".management-header").count(), 0, "the application's page has no header");
  assert.equal(await page.getByRole("main", { name: "Codex", exact: true }).count(), 1);
  await page.getByRole("button", { name: "收起侧栏" }).first().click();
  const reveal = page.locator(".status-bar").getByRole("button", { name: "展开侧栏", exact: true });
  await reveal.waitFor();
  await reveal.click();
  await page.getByRole("button", { name: "收起侧栏" }).first().waitFor();
  // A page the application opens (its sign-in) shows the browser; the
  // application taking the sign-in link back shows its page again.
  await page.waitForFunction(() => window.testStreams.some(stream => stream.url.includes("/browser/events") && stream.onmessage));
  const browserEvent = (data) => page.evaluate((data) => {
    for (const stream of window.testStreams) if (stream.url.includes("/browser/events")) stream.onmessage?.({ data: JSON.stringify(data) });
  }, data);
  const signIn = { id: "tab-sign-in", title: "Sign in", url: "https://auth.example.test/", kind: "web" };
  await browserEvent({ tabs: [signIn], active: signIn.id, downloads: [], uploads: [], focus: true });
  await page.getByRole("main", { name: "Codex", exact: true }).waitFor({ state: "detached" });
  await browserEvent({ tabs: [signIn], active: signIn.id, downloads: [], uploads: [], appFocus: true });
  await page.getByRole("main", { name: "Codex", exact: true }).waitFor();
  // While the application runs, 导出 and 清除 both wait for it to be closed.
  app.running = true;
  await page.reload();
  const appRow = page.locator(".plugin-app-row").filter({ has: page.getByRole("button", { name: /^打开 Codex/ }) });
  await appRow.hover();
  await appRow.getByRole("button", { name: "数据管理", exact: true }).click();
  const runningMenu = page.getByRole("dialog", { name: "Codex 数据管理", exact: true });
  await runningMenu.getByText("1.9 GB").waitFor();
  for (const [name, hint] of [["导出", "关闭 Codex 后可导出"], ["清除", "关闭 Codex 后可清除"]]) {
    const button = runningMenu.getByRole("button", { name, exact: true });
    assert.equal(await button.isDisabled(), true, name + " while Codex runs");
    assert.equal(await button.getAttribute("title"), hint);
  }
  assert.equal(actions.includes("stop"), false, "nothing closes the application");
  await page.keyboard.press("Escape");
  // The environment stopped: the page is the Desktop page's veil, with 启动环境.
  Object.assign(state.status, { vm_running: false, ready: false, job: { id: "stopped", kind: "stop", running: false } });
  await page.reload();
  await page.getByRole("button", { name: /^打开 Codex/ }).click();
  await page.getByRole("heading", { name: "环境已停止", exact: true }).waitFor();
  await page.getByRole("button", { name: "启动环境", exact: true }).first().waitFor();
  assert.equal(await page.getByRole("button", { name: "重新读取状态" }).count(), 0);
  await page.screenshot({ path: process.env.CAGE_SMOKE_SHOT || "app-stopped.png" });
  assert.deepEqual(errors, []);
  console.log("plugin desktop app smoke passed");
} finally {
  await browser.close();
}
