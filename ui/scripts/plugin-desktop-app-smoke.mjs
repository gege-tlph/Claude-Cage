import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

// 有新版本 in the line under the title of 未启动: below the title, above 打开,
// centred on the title.
async function assertUnderTitle(veil, badge) {
  const [title, shown, open] = await Promise.all([veil.locator("h2"), badge, veil.locator("button.primary")]
    .map((item) => item.boundingBox()));
  assert.ok(shown.y >= title.y + title.height && shown.y + shown.height <= open.y, "有新版本 between the title and 打开");
  assert.ok(Math.abs(shown.x + shown.width / 2 - (title.x + title.width / 2)) < 1, "有新版本 centred under the title");
}

// A plugin desktop application's page (plugin-desktop-app.jsx): its entry in
// the sidebar, 下载并安装 behind one sentence, the wait under its job, the
// failure card with the application's own tools, and 未启动 with 打开 and
// 管理 (修复, 检查更新 / 更新, 数据管理, 卸载), 有新版本 under the title once the
// vendor offers a newer release; no header over the page. Opening the page starts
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
let kept = false, holdNext = false, jobs = 0;
const cancels = [];
let failNext = true;
let failStart = false;
const saves = [];
// The update check: unread at first, being checked by the first read, then
// 1.1 offered by 检查更新.
let updateReads = 0;
let offered = "1.0";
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
      if (path.endsWith("/data")) return route.fulfill({ json: kept ? { data_bytes: 2040109466, records_bytes: 218103808 } : { data_bytes: 0, records_bytes: 0 } });
      if (path.endsWith("/cancel")) {
        cancels.push(route.request().postDataJSON().id);
        const job = state.status.job;
        setTimeout(() => { state.status.job = { ...job, running: false, canceled: true, message: "已取消" }; }, 700);
        return route.fulfill({ json: job });
      }
      if (path.endsWith("/export")) {
        exports.push(route.request().postDataJSON());
        return route.fulfill({ json: { id: "8d0f5a52-6b2c-4c1e-9a43-2f4f0d6b1c11", name: "Codex-数据-20261215.tar.gz", bytes: 2040109466 } });
      }
      if (path.endsWith("/update")) {
        updateReads++;
        return route.fulfill({ json: updateReads === 1 ? { checking: true } : { version: "1.0", latest: offered, update: offered !== "1.0" } });
      }
      if (path.endsWith("/check")) {
        offered = "1.1";
        await new Promise((done) => setTimeout(done, 300));
        return route.fulfill({ json: { version: "1.0", latest: "1.1", update: true } });
      }
      if (route.request().method() === "GET") return route.fulfill({ json: app });
      actions.push(action);
      if (action === "start" || action === "stop") {
        const op = { id: "op-" + actions.length, kind: "desktop-app-" + action, target: "codex-app/codex", running: true, message: "", local: true };
        if (action === "start" && failStart) {
          failStart = false;
          Object.assign(app, { busy: false, op: op.id, action, error: "打开 Codex 失败，原因未识别（最后一条错误：exit status 1）。解决建议：重新打开。",
            failure: { level: "error", lead: "打开 Codex 失败", reason: "原因未识别", raw: "exit status 1", next: "重新打开", tools: ["open-app", "diagnostics"], unknown: true } });
        } else {
          Object.assign(app, { busy: false, op: op.id, action, error: "", failure: null, running: action === "start" });
        }
        return route.fulfill({ json: op });
      }
      const job = { id: "app-" + ++jobs, kind: "desktop-app-" + action, target: "codex-app/codex", running: false, message: "" };
      if (action === "install" && holdNext) {
        holdNext = false;
        job.running = true;
      } else if (action === "install" && failNext) {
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
  // Not installed, 管理 is beside 下载并安装 as it is beside 打开, whatever is
  // left of the application: 数据管理 alone, off while nothing is.
  const idle = page.locator(".plugin-desktop-app .desktop-not-started"), idleManage = idle.getByRole("button", { name: "管理", exact: true });
  const idleMenu = page.getByRole("menu", { name: "Codex 管理", exact: true });
  const beside = async () => {
    const [install, more] = await Promise.all([idle.getByRole("button", { name: "下载并安装", exact: true }).boundingBox(), idleManage.boundingBox()]);
    assert.ok(Math.abs(install.y - more.y) < 1 && Math.abs(install.height - more.height) < 1 && more.x > install.x + install.width, `下载并安装 and 管理 are not side by side: ${JSON.stringify([install, more])}`);
  };
  await beside();
  await idleManage.click();
  assert.deepEqual((await idleMenu.getByRole("menuitem").allInnerTexts()).map((text) => text.trim().split("\n")), [["数据管理", "暂无数据"]]);
  assert.equal(await idleMenu.getByRole("menuitem").isDisabled(), true);
  await page.keyboard.press("Escape");
  kept = true;
  await page.getByRole("button", { name: "首页", exact: true }).first().click();
  await page.getByRole("button", { name: "打开 Codex", exact: true }).click();
  await beside();
  await idleManage.click();
  await idleMenu.getByRole("menuitem", { name: "数据管理", exact: true }).click();
  await page.getByRole("dialog", { name: "Codex 数据管理", exact: true }).waitFor();
  await page.keyboard.press("Escape");
  // 停止安装 ends the install alone: back to 下载并安装, no failure, nothing
  // opened.
  holdNext = true;
  await idle.getByRole("button", { name: "下载并安装", exact: true }).click();
  await page.getByRole("dialog", { name: "安装 Codex？", exact: true }).getByRole("button", { name: "下载并安装", exact: true }).click();
  const stop = page.locator(".plugin-desktop-app").getByRole("button", { name: "停止安装", exact: true });
  await stop.click();
  await page.locator(".plugin-desktop-app").getByRole("heading", { name: "正在停止安装", exact: true }).waitFor();
  assert.equal(await stop.isDisabled(), true, "停止安装 waits while it stops");
  await idle.getByRole("button", { name: "下载并安装", exact: true }).waitFor();
  assert.deepEqual([cancels, actions], [["app-1"], ["install"]], "the cancel names the install, and nothing else was sent");
  assert.equal(await page.locator(".failure-card").count(), 0, "a stopped install is no failure");
  assert.equal(await stop.count(), 0);
  actions.length = 0;
  // One sentence, then the install.
  const dialog = page.getByRole("dialog", { name: "安装 Codex？", exact: true });
  await page.getByRole("button", { name: "下载并安装", exact: true }).click();
  assert.equal((await dialog.locator(".modal-body").innerText()).trim(), "安装过程中部分功能将暂时不可用。");
  await dialog.getByRole("button", { name: "下载并安装", exact: true }).click();
  await dialog.waitFor({ state: "detached" });
  // The failure is the page's own, with the application's tools.
  const card = page.locator(".plugin-desktop-app .environment-veil.with-card .failure-card");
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
  // Installed, not running: 未启动 with 打开 and 管理.
  app.running = false;
  state.status.job = { id: "app-idle", kind: "desktop-app-install", target: "codex-app/codex", running: false };
  await page.reload();
  await page.getByRole("button", { name: "打开 Codex", exact: true }).click();
  await page.getByText("Codex 未启动", { exact: true }).waitFor();
  await page.getByRole("button", { name: "管理", exact: true }).waitFor();
  assert.deepEqual(await page.locator(".plugin-desktop-app .desktop-not-started .environment-veil-foot > button, .plugin-desktop-app .desktop-not-started .environment-veil-control > button").allInnerTexts().then((texts) => texts.map((text) => text.trim()).filter(Boolean)), ["打开", "管理"], "打开 and 管理 alone");
  // Another application's install: 打开 stays offered, the jobs wait.
  state.status.job = { id: "other-install", kind: "desktop-app-install", target: "antigravity-app/antigravity", running: true, message: "" };
  const notStarted = page.locator(".plugin-desktop-app");
  await page.waitForFunction(() => [...document.querySelectorAll(".plugin-desktop-app button")]
    .some((button) => button.textContent.trim() === "管理" && button.disabled));
  const openButton = notStarted.getByRole("button", { name: "打开", exact: true });
  assert.equal(await openButton.isEnabled(), true, "打开 beside another application's install");
  // A failed opening: the page's card, with 重新打开; no job, nothing on the status bar's job.
  failStart = true;
  await openButton.click();
  const openCard = page.locator(".plugin-desktop-app .environment-veil.with-card .failure-card");
  await openCard.waitFor();
  assert.match(await openCard.innerText(), /打开 Codex 失败/);
  assert.match(await openCard.innerText(), /解决建议/);
  await openCard.getByRole("button", { name: "重新打开", exact: true }).waitFor();
  assert.equal(state.status.job.id, "other-install", "the opening left the job queue alone");
  await openCard.getByRole("button", { name: "关闭", exact: true }).click();
  await openCard.waitFor({ state: "detached" });
  state.status.job = { id: "other-install", kind: "desktop-app-install", target: "antigravity-app/antigravity", running: false, message: "" };
  const removeDialog = page.getByRole("dialog", { name: "卸载 Codex？", exact: true });
  const manage = page.getByRole("button", { name: "管理", exact: true });
  const manageMenu = page.getByRole("menu", { name: "Codex 管理", exact: true });
  await manage.click();
  // 管理: 修复, 检查更新 while nothing newer is known, 数据管理, 卸载.
  assert.deepEqual((await manageMenu.getByRole("menuitem").allInnerTexts()).map((text) => text.trim().split("\n")[0]), ["修复", "检查更新", "数据管理", "卸载"]);
  await manageMenu.getByRole("menuitem", { name: "卸载" }).click();
  // One sentence, and what of the data goes with it: nothing unless ticked.
  assert.equal((await removeDialog.locator(".modal-body > p").innerText()).trim(), "Codex 将卸载。");
  const dataCheck = removeDialog.getByRole("checkbox", { name: "删除应用数据" });
  const recordsCheck = removeDialog.getByRole("checkbox", { name: "删除会话记录与登录" });
  assert.equal(await dataCheck.isChecked(), false);
  assert.equal(await recordsCheck.isChecked(), false);
  assert.match(await removeDialog.locator(".modal-checks").innerText(), /1\.9 GB[\s\S]*208 MB/);
  await removeDialog.getByRole("button", { name: "取消", exact: true }).click();
  assert.equal(actions.includes("remove"), false, "取消 sends nothing");
  // 检查更新 asks at once and turns into 更新 with the version; 有新版本
  // shows under the title, centred on it, above 打开 and 管理, and asks
  // before the update.
  await manage.click();
  await manageMenu.getByRole("menuitem", { name: /检查更新/ }).click();
  await manageMenu.getByRole("menuitem", { name: /正在检查更新/ }).waitFor();
  await manageMenu.getByRole("menuitem", { name: /^更新/ }).waitFor();
  assert.match(await manageMenu.getByRole("menuitem", { name: /^更新/ }).innerText(), /1\.1/);
  const badge = page.locator(".app-update-badge");
  assert.equal((await badge.innerText()).trim(), "有新版本 1.1");
  await assertUnderTitle(page.locator(".plugin-desktop-app .desktop-not-started"), badge);
  if (process.env.CAGE_SMOKE_SHOTS) await page.screenshot({ path: process.env.CAGE_SMOKE_SHOTS + "/manage-menu.png" });
  await page.keyboard.press("Escape");
  if (process.env.CAGE_SMOKE_SHOTS) await page.screenshot({ path: process.env.CAGE_SMOKE_SHOTS + "/update-badge.png" });
  await badge.click();
  const updateDialog = page.getByRole("dialog", { name: "更新 Codex？", exact: true });
  await updateDialog.getByRole("button", { name: "取消", exact: true }).click();
  assert.equal(actions.includes("update"), false, "取消 sends nothing");
  // 修复 asks in one sentence, then reinstalls.
  await manage.click();
  await manageMenu.getByRole("menuitem", { name: "修复" }).click();
  const repairDialog = page.getByRole("dialog", { name: "修复 Codex？", exact: true });
  assert.equal((await repairDialog.locator(".modal-body").innerText()).trim(), "Codex 将重新安装，数据保留。");
  await repairDialog.getByRole("button", { name: "修复", exact: true }).click();
  for (let i = 0; i < 40 && !actions.includes("repair"); i++) await page.waitForTimeout(100);
  assert.ok(actions.includes("repair"), actions.join(","));
  state.status.job = { id: "app-idle-2", kind: "desktop-app-repair", target: "codex-app/codex", running: false };
  // 数据管理 from 管理, under the same button: the two sets with their
  // sizes, the data on and the records off; 导出 asks for what is on and
  // saves the file the reply names; 清除 asks first.
  await manage.click();
  await manageMenu.getByRole("menuitem", { name: "数据管理" }).click();
  const dataMenu = page.getByRole("dialog", { name: "Codex 数据管理", exact: true });
  await dataMenu.waitFor();
  assert.equal(await dataMenu.getByRole("switch", { name: /应用数据/ }).isChecked(), true);
  assert.equal(await dataMenu.getByRole("switch", { name: /会话记录与登录/ }).isChecked(), false);
  // The sizes come with the menu's own read (AppDataMenu), a spinner until then.
  await dataMenu.locator(".app-data-size .spin").first().waitFor({ state: "detached" });
  assert.match(await dataMenu.innerText(), /1\.9 GB[\s\S]*208 MB/);
  assert.equal(await dataMenu.evaluate((el) => el.offsetWidth), 264, "one width wherever it opens");
  await dataMenu.getByRole("button", { name: "导出", exact: true }).click();
  await page.getByText("已导出到 D:\\Backup\\Codex-数据-20261215.tar.gz").waitFor();
  assert.deepEqual(exports, [{ data: true, records: false }]);
  assert.deepEqual(saves.map(({ id, name }) => [id, name]), [["8d0f5a52-6b2c-4c1e-9a43-2f4f0d6b1c11", "Codex-数据-20261215.tar.gz"]]);
  await dataMenu.waitFor({ state: "detached" });
  await manage.click();
  await manageMenu.getByRole("menuitem", { name: "数据管理" }).click();
  await dataMenu.getByRole("button", { name: "清除", exact: true }).click();
  const clearDialog = page.getByRole("dialog", { name: "清除 Codex 的数据？", exact: true });
  await clearDialog.getByRole("button", { name: "取消", exact: true }).click();
  assert.equal(actions.includes("clear"), false, "取消 sends nothing");
  // Not running, the page has a header as the other pages have; with the
  // sidebar collapsed 展开侧栏 is in it, and not in the page's corner too.
  const header = page.locator(".app-page-header:not([data-away])");
  assert.equal(await header.getByRole("heading", { level: 1 }).innerText(), "Codex");
  assert.equal((await header.boundingBox()).height, 40);
  assert.equal(await header.getByRole("button", { name: "下载", exact: true }).count(), 1);
  assert.equal(await page.getByRole("main", { name: "Codex", exact: true }).count(), 1);
  await page.getByRole("button", { name: "收起侧栏" }).first().click();
  const reveal = header.getByRole("button", { name: "展开侧栏", exact: true });
  await reveal.waitFor();
  assert.equal(await page.locator(".sidebar-corner").count(), 0);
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
  // Also after its last page was closed, which leaves the browser put away.
  const web = { id: "tab-web", title: "Web", url: "https://web.example.test/", kind: "web" };
  await browserEvent({ tabs: [web], active: web.id, downloads: [], uploads: [], focus: true });
  await page.getByRole("main", { name: "Codex", exact: true }).waitFor({ state: "detached" });
  await browserEvent({ tabs: [], active: "", downloads: [], uploads: [] });
  await page.waitForTimeout(500);
  if (!await page.getByRole("main", { name: "Codex", exact: true }).count()) await page.getByRole("button", { name: /Codex/ }).first().click();
  await page.getByRole("main", { name: "Codex", exact: true }).waitFor();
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
  if (process.env.CAGE_SMOKE_SHOTS) await page.screenshot({ path: process.env.CAGE_SMOKE_SHOTS + "/app-stopped.png" });
  assert.deepEqual(errors, []);
  console.log("plugin desktop app smoke passed");
} finally {
  await browser.close();
}
