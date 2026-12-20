// A Claude Desktop install (and its opening) shows its progress on the Claude Desktop page alone:
// the page's veil with the bar. The home page shows no install
// card and no progress line, the browser no progress line; the status bar
// says the install with its percent, its opening not; claude.ai, the browser, the Desktop entry and the project menu stay
// usable. The install holds the backend's lock shared (方案 2, cage-6d
// 12-12): 新建终端 and closing a terminal, 添加项目, 打开文件, 恢复编辑器,
// 重命名, 编辑项目 and 移除项目 run during it, and their requests go out;
// during the update, the Desktop's opening and any other job they wait. Any
// other job still shows as before. A stand-in for the
// backend; nothing here reaches a running Cage. 停止安装 under the bar stops
// the install alone (POST /claude-desktop/cancel with its id): the page is
// back at 下载并安装, or at the installed Desktop after 修复安装, with no
// failure on the page, at home or in the status bar, and nothing opened.
// With CAGE_SHOTS set to a
// folder, the Desktop, home and browser pages during the install are saved
// there (CAGE_SHOTS_THEME light or dark).
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const shots = process.env.CAGE_SHOTS || "";
const theme = process.env.CAGE_SHOTS_THEME || "light";
const open = { gate: { mode: "open", until: new Date(Date.now() + 3600000).toISOString() } };
const desktop = { installed: false, running: false, version: "", failed: false };
const instances = [{ id: "default", number: 0, label: "默认 Desktop", running: false, dedicated: false }];
const posts = [];
const cancels = [];
let installs = 0;
// How long the stand-in takes to stop the guest's unit after a cancel.
let stopDelay = 0;
const installing = {
  id: "install-1", kind: "claude-desktop-install", running: true, stage: "安装 Claude Desktop", message: "正在下载并安装 Claude Desktop…",
  setup_progress: { phase: "desktop", label: "正在下载并安装 Claude Desktop", received: 420, total: 1000 },
};
const cliSession = "5f0c8a52-1d4e-4c43-9a51-0d2f8a6b7c31";
let fixtureState;
const { browser, page, state, errors } = await createWorkbench({
  // Archiving a Claude Code session closes its terminal.
  cliRequest: (route, path) => {
    if (path.endsWith("/archive")) {
      const id = path.split("/").at(-2);
      fixtureState.terminals = fixtureState.terminals.filter(terminal => terminal.cli_session_id !== id);
      return route.fulfill({ json: { ok: true } });
    }
    // A Claude Code terminal's header reads its session's account.
    const account = path.match(/^\/cli\/sessions\/([^/]+)\/account$/);
    if (account) return route.fulfill({ json: { session: { id: account[1] }, supported: false, candidates: [] } });
    return route.fulfill({ json: { sessions: [], notice: "" } });
  },
  beforeNavigate: async (page, fixture) => {
    fixtureState = fixture;
    Object.assign(fixture.status, { ready: true, vm_running: true, safety: open, account_desktops_supported: true, desktop_catalog_revision: 1 });
    fixture.tabs = [{ id: "web-1", kind: "web", title: "Example", url: "https://example.com/" }];
    fixture.active = "web-1";
    await page.emulateMedia({ colorScheme: theme });
    await page.route("**/api/claude-desktop**", route => {
      const path = new URL(route.request().url()).pathname.replace("/api", "");
      if (path.endsWith("/vnc-credentials")) return route.fulfill({ json: { password: "fixture1" } });
      if (route.request().method() === "GET") return route.fulfill({ json: desktop });
      posts.push(path);
      if (path === "/claude-desktop/install") fixture.status.job = { ...installing, id: `install-${++installs}` };
      if (path === "/claude-desktop/repair") fixture.status.job = { ...installing, id: `repair-${++installs}`, kind: "claude-desktop-repair", stage: "修复 Claude Desktop", message: "正在修复 Claude Desktop…" };
      if (path === "/claude-desktop/cancel") {
        // The backend's rule: only the running install, and only the one named.
        const body = route.request().postDataJSON() || {};
        cancels.push(body);
        const job = fixture.status.job;
        if (!job.running || job.kind !== "claude-desktop-install" || (body.id && body.id !== job.id)) {
          return route.fulfill({ status: 409, contentType: "text/plain; charset=utf-8", body: "没有正在进行的 Claude Desktop 安装" });
        }
        const { setup_progress, ...rest } = job;
        const end = () => { if (fixture.status.job.id === job.id) fixture.status.job = { ...rest, running: false, canceled: true, canceled_by: "desktop", message: "已取消", stage: "已取消" }; };
        if (stopDelay) setTimeout(end, stopDelay); else end();
        return route.fulfill({ json: job });
      }
      return route.fulfill({ json: fixture.status.job });
    });
    await page.route("**/api/desktop-instances**", route => {
      const path = new URL(route.request().url()).pathname.replace("/api", "");
      if (route.request().method() !== "GET") posts.push(path);
      return route.fulfill({ json: { supported: true, accounts: [], instances, redirects: {} } });
    });
  },
});
let step = 0;
const shot = async (name) => {
  if (!shots) return;
  await page.waitForTimeout(400);
  await page.screenshot({ path: `${shots}/${theme}-${String(++step).padStart(2, "0")}-${name}.png`, animations: "disabled" });
};
const sidebar = page.locator(".workspace-sidebar");
const desktopEntry = sidebar.getByRole("button", { name: /^Claude Desktop/ }).first();
const claudeWeb = sidebar.getByRole("button", { name: "claude.ai", exact: true });
const addProject = sidebar.getByRole("button", { name: "添加项目", exact: true });
const newTerminal = sidebar.getByRole("button", { name: /^在 .+ 新建终端$/ }).first();
const statusText = page.locator(".status-bar .status-message");
// The page's waits; an installed app that does not run shows 未启动 and 打开
// in a veil of its own (.desktop-not-started).
const installVeil = page.locator(".claude-desktop-view .environment-veil:not(.desktop-not-started)");
// Every install and repair starts behind one sentence: the
// dialog's title, the sentence alone, and 取消 beside the action's button.
// cancel: 取消 first, which sends nothing; the action's button sends one
// install. The update has none of it (claude-desktop-update-smoke.mjs).
const NOTICE = "安装过程中部分功能将暂时不可用。";
const installDialog = page.getByRole("dialog");
// 修复 (管理) asks its own sentence and sends /repair.
const confirmInstall = async (button, { title, confirm, cancel = false, shotName = "", body = NOTICE, sends = "/claude-desktop/install" }) => {
  const check = async () => {
    await installDialog.waitFor();
    assert.equal(await installDialog.getAttribute("aria-label"), title, `${confirm}: the dialog's title`);
    assert.equal((await installDialog.locator(".modal-body").innerText()).trim(), body, `${confirm}: the one sentence and nothing more`);
    assert.deepEqual(await installDialog.locator(".modal-footer button").allInnerTexts(), ["取消", confirm], `${confirm}: 取消 and the action's button`);
  };
  const before = posts.length;
  if (cancel) {
    await button.click();
    await check();
    await installDialog.getByRole("button", { name: "取消", exact: true }).click();
    await installDialog.waitFor({ state: "detached" });
    await page.waitForTimeout(500);
    assert.deepEqual(posts.slice(before), [], `${confirm}: 取消 sends nothing`);
  }
  await button.click();
  await check();
  if (shotName) await shot(shotName);
  await installDialog.getByRole("button", { name: confirm, exact: true }).click();
  await installDialog.waitFor({ state: "detached" });
  for (let i = 0; i < 80 && posts.length === before; i++) await page.waitForTimeout(50);
  await page.waitForTimeout(300);
  assert.deepEqual(posts.slice(before), [sends], `${confirm}: one install goes out`);
};
const assertQuietElsewhere = async (where, { install = true } = {}) => {
  assert.equal(await page.locator(".progress-line").count(), 0, `${where}: no progress line`);
  assert.equal(await page.locator(".setup-progress").count(), 0, `${where}: no install card`);
  assert.equal(await page.getByText("正在安装环境").count(), 0, `${where}: no 正在安装环境`);
  // The install says itself in the status bar with its percent;
  // the opening does not.
  if (install) assert.match(await statusText.innerText(), /^安装 Claude Desktop \d+%$/, `${where}: the status bar says the install`);
  else assert.equal(await statusText.filter({ hasText: "Claude Desktop" }).count(), 0, `${where}: the status bar says nothing of the opening`);
};
const environmentMore = sidebar.getByRole("button", { name: ".claude-cage-workspace 的操作", exact: true });
const projectMenu = page.locator("#project-action-menu");
const LOCK_MENU = ["打开文件", "重命名", "编辑项目", "移除项目"];
// What runs beside the install (op_shared.go) is usable during it.
const assertLockRuns = async (where) => {
  assert.ok(await addProject.isEnabled(), `${where}: 添加项目 runs during the install`);
  assert.ok(await newTerminal.isEnabled(), `${where}: 新建终端 runs during the install`);
  await environmentMore.click();
  for (const name of ["置顶", "外观", ...LOCK_MENU]) assert.ok(await projectMenu.getByRole("menuitem", { name, exact: true }).isEnabled(), `${where}: ${name} runs during the install`);
  await page.keyboard.press("Escape");
  await projectMenu.waitFor({ state: "detached" });
};
// ...and waits during any other job. The project menu itself opens always
// (button audit B2, cage-6d 12-12): 置顶 and 外观 stay on this computer.
const assertLockWaits = async (where) => {
  assert.ok(await addProject.isDisabled(), `${where}: 添加项目 waits`);
  assert.ok(await newTerminal.isDisabled(), `${where}: 新建终端 waits`);
  assert.ok(await environmentMore.isEnabled(), `${where}: the project menu opens`);
  await environmentMore.click();
  for (const name of ["置顶", "外观"]) assert.ok(await projectMenu.getByRole("menuitem", { name, exact: true }).isEnabled(), `${where}: ${name} is kept on this computer`);
  for (const name of LOCK_MENU) assert.ok(await projectMenu.getByRole("menuitem", { name, exact: true }).isDisabled(), `${where}: ${name} waits`);
  await page.keyboard.press("Escape");
  await projectMenu.waitFor({ state: "detached" });
};
try {
  // Install from the Desktop page.
  await desktopEntry.click();
  await confirmInstall(page.getByRole("button", { name: "下载并安装", exact: true }), { title: "安装 Claude Desktop？", confirm: "下载并安装", cancel: true, shotName: "install-confirm" });
  await installVeil.getByRole("heading", { name: "正在安装 Claude Desktop", exact: true }).waitFor();
  await page.waitForFunction(() => document.querySelector(".claude-desktop-view .environment-veil [role=progressbar]")?.getAttribute("aria-valuenow") === "42");
  assert.equal(await installVeil.locator(".environment-veil-detail").innerText(), "正在下载并安装 Claude Desktop");
  await assertQuietElsewhere("Desktop page");
  await shot("desktop-page");

  // Home: the greeting, no install card, no line, no step.
  await sidebar.getByRole("button", { name: "首页", exact: true }).click();
  await page.locator('.welcome[data-environment="ready"]').waitFor();
  await assertQuietElsewhere("home");
  assert.equal(await page.locator(".welcome .home-greeting").count(), 1, "the greeting stays");
  assert.equal(await page.locator(".home-greeting-state").count(), 0, "no state line under the greeting");
  await shot("home");
  // What needs no job stays usable, and so does what runs beside the install.
  assert.ok(await claudeWeb.isEnabled(), "claude.ai stays usable");
  assert.ok(await desktopEntry.isEnabled(), "the Desktop entry stays usable");
  await assertLockRuns("home");
  const start = page.locator(".start-project-box button.primary");
  assert.ok(await start.isEnabled(), "the home button opens a terminal during the install");
  assert.equal((await start.innerText()).includes("正在处理"), false, "the home button names its action, not a wait");

  // The browser: no line, its own buttons usable.
  await sidebar.getByRole("button", { name: "打开浏览器", exact: true }).click();
  await page.locator(".browser-lane:not(.browser-held)").waitFor();
  await assertQuietElsewhere("browser");
  assert.ok(await page.locator(".browser-chrome .browser-new-tab").first().isEnabled(), "新建网页 stays usable");
  await shot("browser");
  await claudeWeb.click();
  for (let i = 0; i < 40 && !state.requests.some(r => r.path === "/browser/new" && r.body?.url === "https://claude.ai/"); i++) await page.waitForTimeout(50);
  assert.ok(state.requests.some(r => r.path === "/browser/new" && r.body?.url === "https://claude.ai/"), "claude.ai opens during the install");

  // Back to the Desktop page from the sidebar: the bar again, nothing started.
  await desktopEntry.click();
  await installVeil.getByRole("heading", { name: "正在安装 Claude Desktop", exact: true }).waitFor();
  assert.deepEqual(posts, ["/claude-desktop/install"], "opening the page starts no job");

  // Opening the default Desktop is the page's own too: its
  // wait there, nothing elsewhere.
  state.status.job = { id: "open-1", kind: "claude-desktop-start", running: true, stage: "打开 Claude Desktop", message: "正在打开 Claude Desktop…" };
  await installVeil.getByRole("heading", { name: "正在打开 Claude Desktop", exact: true }).waitFor();
  await assertQuietElsewhere("Desktop page while it opens", { install: false });
  await sidebar.getByRole("button", { name: "首页", exact: true }).click();
  await page.locator('.welcome[data-environment="ready"]').waitFor();
  await assertQuietElsewhere("home while the Desktop opens", { install: false });
  assert.ok(await claudeWeb.isEnabled(), "claude.ai stays usable while the Desktop opens");
  await assertLockWaits("the Desktop's opening");

  // Any other job shows as before: the install card, the line, the step.
  state.status.job = { id: "setup-1", kind: "setup", running: true, stage: "准备环境", message: "正在安装系统软件…",
    setup_progress: { phase: "packages", label: "正在安装系统软件", received: 10, total: 100 } };
  await sidebar.getByRole("button", { name: "首页", exact: true }).click();
  await page.locator(".setup-progress").waitFor();
  assert.ok(await page.locator(".progress-line").count() > 0, "an environment job keeps the line");
  await statusText.filter({ hasText: "准备环境" }).waitFor();
  assert.ok(await claudeWeb.isDisabled(), "an environment job still holds claude.ai");
  // The Desktop entry only shows the page, as a numbered Desktop's row does:
  // it stays, and opening the page starts nothing.
  assert.ok(await desktopEntry.isEnabled(), "the Desktop entry stays during an environment job");
  const postsDuringJob = posts.length;
  await desktopEntry.click();
  await page.waitForTimeout(300);
  assert.equal(posts.length, postsDuringJob, "opening the Desktop page during an environment job starts nothing");
  await sidebar.getByRole("button", { name: "首页", exact: true }).click();
  await page.locator(".setup-progress").waitFor();
  await assertLockWaits("an environment job");

  // 停止安装: the install alone stops, nothing of the user's is
  // lost, so no confirmation; the page is back where it was, and nothing
  // anywhere reads as a failure.
  state.status.job = { id: "setup-1", kind: "setup", running: false, message: "已完成", stage: "已完成" };
  for (let i = 0; i < 60 && await desktopEntry.isDisabled(); i++) await page.waitForTimeout(50);
  await desktopEntry.click();
  const stopInstall = installVeil.getByRole("button", { name: "停止安装", exact: true });
  const assertNoFailure = async (where) => {
    assert.equal(await page.locator(".failure-card").count(), 0, `${where}: no failure card`);
    assert.equal(await page.locator(".claude-desktop-view .connection-banner").count(), 0, `${where}: no banner on the Desktop page`);
    assert.equal(await page.locator(".status-log-dot").count(), 0, `${where}: no red dot in the status bar`);
    assert.equal(await page.locator(".notice").count(), 0, `${where}: no notice`);
    assert.equal(await statusText.filter({ hasText: /失败|已取消/ }).count(), 0, `${where}: the status bar says nothing of it`);
  };
  const stopAndCheck = async (where, { slow = false, heading = "正在安装 Claude Desktop" } = {}) => {
    await installVeil.getByRole("heading", { name: heading, exact: true }).waitFor();
    await stopInstall.waitFor();
    // As tall as a veil's primary button (34 px and more), not a small one.
    assert.ok((await stopInstall.boundingBox()).height >= 34, `${where}: 停止安装 is a full-size button`);
    const job = state.status.job.id;
    const postsBefore = posts.length;
    await shot(`${where}-stop-button`);
    stopDelay = slow ? 2500 : 0;
    await stopInstall.click();
    for (let i = 0; i < 40 && !cancels.some(c => c.id === job); i++) await page.waitForTimeout(50);
    assert.ok(cancels.some(c => c.id === job), `${where}: the cancel names the install it stops`);
    if (slow) {
      // Until the guest's unit has stopped, the veil says so; one press is enough.
      await installVeil.getByRole("heading", { name: "正在停止安装", exact: true }).waitFor();
      assert.ok(await stopInstall.isDisabled(), `${where}: 停止安装 waits while it stops`);
      assert.equal(await installVeil.locator(".environment-veil-detail").innerText(), "", `${where}: no step while it stops`);
      await shot(`${where}-stopping`);
    }
    await installVeil.waitFor({ state: "detached" });
    // The page reads the state the install left; opening the app is not started.
    await page.waitForTimeout(1200);
    assert.deepEqual(posts.slice(postsBefore), ["/claude-desktop/cancel"], `${where}: nothing but the cancel was posted`);
    await assertNoFailure(`${where}, Desktop page`);
  };

  // A first install, stopped: 下载并安装 again.
  await confirmInstall(page.getByRole("button", { name: "下载并安装", exact: true }), { title: "安装 Claude Desktop？", confirm: "下载并安装" });
  await stopAndCheck("install", { slow: true });
  await page.getByRole("button", { name: "下载并安装", exact: true }).waitFor();
  assert.ok(await page.getByRole("button", { name: "下载并安装", exact: true }).isEnabled(), "下载并安装 is usable again");
  await sidebar.getByRole("button", { name: "首页", exact: true }).click();
  await page.locator('.welcome[data-environment="ready"]').waitFor();
  await assertNoFailure("home after the stop");
  assert.ok(await addProject.isEnabled(), "添加项目 is usable again");

  // 修复 of the installed Desktop (管理): an update's steps around the
  // reinstall, so, as an update, it cannot be stopped there: the windows it
  // closed would stay closed.
  Object.assign(desktop, { installed: true, version: "1.0.0" });
  await desktopEntry.click();
  const manage = page.locator(".claude-desktop-view .desktop-not-started").getByRole("button", { name: "管理", exact: true });
  await manage.waitFor({ timeout: 8000 });
  const repair = { click: async () => { await manage.click(); await page.getByRole("menuitem", { name: "修复", exact: true }).click(); } };
  const repairQuestion = { title: "修复 Claude Desktop？", confirm: "修复", body: "Claude Desktop 将重新安装，数据保留。", sends: "/claude-desktop/repair" };
  await confirmInstall(repair, { ...repairQuestion, cancel: true, shotName: "repair-confirm" });
  await installVeil.getByRole("heading", { name: "正在修复 Claude Desktop", exact: true }).waitFor();
  assert.equal(await stopInstall.count(), 0, "no 停止安装 during a repair");
  await shot("repair-running");
  // A failed repair offers 修复 Claude Desktop again, which goes on to the
  // opened Desktop.
  state.status.job = { ...state.status.job, running: false, error: "测试：下载超时", message: "测试：下载超时",
    failure: { level: "error", stage: "重新安装 Claude Desktop", reason: "测试：下载超时", tools: ["repair-desktop"] } };
  const repairTool = page.locator(".claude-desktop-view .failure-card").getByRole("button", { name: "修复 Claude Desktop", exact: true });
  await repairTool.waitFor();
  const repairPosts = posts.length;
  await repairTool.click();
  for (let i = 0; i < 80 && !posts.slice(repairPosts).includes("/claude-desktop/repair"); i++) await page.waitForTimeout(50);
  state.status.job = { ...state.status.job, running: false, message: "已完成", stage: "已完成" };
  for (let i = 0; i < 80 && !posts.slice(repairPosts).includes("/claude-desktop/start"); i++) await page.waitForTimeout(50);
  assert.deepEqual(posts.slice(repairPosts), ["/claude-desktop/repair", "/claude-desktop/start"], "the repair tool repairs, then opens the Desktop");
  // An install's failure card on the installed Desktop asks 修复安装: 取消
  // sends nothing, then it goes on to the opened Desktop.
  state.status.job = { id: `install-${++installs}`, kind: "claude-desktop-install", running: false, error: "测试：下载超时", message: "测试：下载超时",
    failure: { level: "error", stage: "下载并安装 Claude Desktop", reason: "测试：下载超时", tools: ["install-desktop"] } };
  const installTool = page.locator(".claude-desktop-view .failure-card").getByRole("button", { name: "安装 Claude Desktop", exact: true });
  await installTool.waitFor();
  await confirmInstall(installTool, { title: "修复安装 Claude Desktop？", confirm: "修复安装", cancel: true });
  const toolPosts = posts.length;
  state.status.job = { ...state.status.job, running: false, message: "已完成", stage: "已完成" };
  for (let i = 0; i < 80 && posts.length === toolPosts; i++) await page.waitForTimeout(50);
  assert.deepEqual(posts.slice(toolPosts), ["/claude-desktop/start"], "the tool's flow opens the Desktop after the install");

  // An update cannot be stopped there: its closed windows would stay closed.
  const updating = { id: "update-1", kind: "claude-desktop-update", running: true, stage: "更新 Claude Desktop", message: "正在下载并更新 Claude Desktop…",
    setup_progress: { phase: "desktop", label: "正在下载并更新 Claude Desktop", received: 100, total: 1000 } };
  state.status.job = updating;
  await installVeil.getByRole("heading", { name: "正在更新 Claude Desktop", exact: true }).waitFor();
  assert.equal(await stopInstall.count(), 0, "no 停止安装 during an update");

  // During the install the short operations run, and their requests go out
  // (方案 2, cage-6d 12-12); the install runs on.
  const install = { ...installing, id: `install-${++installs}` };
  state.status.job = install;
  await installVeil.getByRole("heading", { name: "正在安装 Claude Desktop", exact: true }).waitFor();
  await sidebar.getByRole("button", { name: "首页", exact: true }).click();
  await page.locator('.welcome[data-environment="ready"]').waitFor();
  const mark = state.requests.length;
  // The Desktop's own requests are answered above and not logged by the fixture.
  const postsMark = posts.length;
  const sent = (path, method = "POST") => state.requests.slice(mark).some(r => r.path === path && r.method === method);
  const awaitSent = async (path, method = "POST") => {
    for (let i = 0; i < 80 && !sent(path, method); i++) await page.waitForTimeout(50);
    assert.ok(sent(path, method), `${method} ${path} goes out during the install`);
  };
  const confirmDialog = (name, button) => page.getByRole("dialog", { name, exact: true }).getByRole("button", { name: button, exact: true }).click();
  // 新建终端, then closing it from its header.
  await newTerminal.click();
  await page.getByRole("menuitem", { name: "普通终端", exact: true }).click();
  await awaitSent("/terminals");
  const shell = state.terminals.at(-1);
  await page.getByRole("tab", { name: shell.title, exact: true }).waitFor();
  await shot("install-terminal");
  await page.getByRole("button", { name: "关闭当前标签", exact: true }).click();
  await confirmDialog("关闭这个终端会话？", "关闭终端");
  await awaitSent("/terminals/" + shell.id, "DELETE");
  // A Claude Code terminal is closed by archiving its session (the sidebar row).
  state.terminals.push({ id: "cli-live", kind: "claude", workspace: state.settings.workspace, title: "设计讨论", cli_session_id: cliSession });
  const cliActions = page.getByRole("group", { name: "设计讨论 的操作", exact: true, includeHidden: true });
  await page.getByRole("tab", { name: "设计讨论", exact: true }).waitFor();
  await page.locator(".sidebar-tab").filter({ has: cliActions }).hover();
  await cliActions.getByRole("button", { name: "归档", exact: true }).click();
  await confirmDialog("归档这段会话？", "归档会话");
  await awaitSent(`/cli/sessions/${cliSession}/archive`);
  // 打开文件 and 恢复编辑器.
  await environmentMore.click();
  await projectMenu.getByRole("menuitem", { name: "打开文件", exact: true }).click();
  await awaitSent("/browser/editor");
  await page.getByRole("button", { name: "浏览器菜单", exact: true }).click();
  await page.getByRole("menuitem", { name: "恢复编辑器", exact: true }).click();
  await confirmDialog("重启编辑器？", "重启编辑器");
  await awaitSent("/browser/editor-restart");
  // 编辑项目 and 重命名 save the project.
  await environmentMore.click();
  await projectMenu.getByRole("menuitem", { name: "编辑项目", exact: true }).click();
  const editDialog = page.getByRole("dialog", { name: "编辑项目", exact: true });
  await editDialog.getByRole("button", { name: "保存项目", exact: true }).click();
  await editDialog.waitFor({ state: "detached" });
  await awaitSent("/projects/save");
  const saves = () => state.requests.slice(mark).filter(r => r.path === "/projects/save").length;
  const savedBefore = saves();
  await environmentMore.click();
  await projectMenu.getByRole("menuitem", { name: "重命名", exact: true }).click();
  const renameDialog = page.getByRole("dialog", { name: "重命名项目", exact: true });
  await renameDialog.getByLabel("项目名称", { exact: true }).fill(".claude-cage-workspace");
  await renameDialog.getByRole("button", { name: "保存名称", exact: true }).click();
  await renameDialog.waitFor({ state: "detached" });
  for (let i = 0; i < 80 && saves() === savedBefore; i++) await page.waitForTimeout(50);
  assert.ok(saves() > savedBefore, "重命名 saves during the install");
  // 添加项目 (the folder chooser), then 移除项目 of that project.
  const added = "/Users/shihao/Projects/design-lab";
  state.chosenFolder = added;
  await addProject.click();
  await page.getByRole("button", { name: "添加本机项目…", exact: true }).click();
  const createDialog = page.getByRole("dialog", { name: "创建项目", exact: true });
  await createDialog.getByText(added, { exact: true }).waitFor();
  await createDialog.getByRole("button", { name: "创建项目", exact: true }).click();
  await createDialog.waitFor({ state: "detached" });
  assert.ok(state.requests.slice(mark).some(r => r.path === "/projects/save" && r.body?.folders?.includes(added)), "添加项目 saves during the install");
  await awaitSent("/projects/open");
  await sidebar.getByRole("button", { name: "design-lab 的操作", exact: true }).click();
  await projectMenu.getByRole("menuitem", { name: "移除项目", exact: true }).click();
  const removeDialog = page.getByRole("dialog", { name: "移除项目", exact: true });
  await removeDialog.getByRole("button", { name: "移除项目", exact: true }).click();
  await removeDialog.waitFor({ state: "detached" });
  await awaitSent("/projects/remove");
  assert.ok(state.status.job.id === install.id && state.status.job.running, "the install runs on");
  assert.deepEqual(posts.slice(postsMark), [], "nothing reached the install or the Desktop");

  // A Claude Code session's 置顶 runs beside the install too (button audit
  // B5): its record only, under the shared lock.
  const cliSession2 = "7a1d3e64-2b5f-4d6c-8e7a-1f3b5c7d9e02";
  state.terminals.push({ id: "cli-kept", kind: "claude", workspace: state.settings.workspace, title: "评审记录", cli_session_id: cliSession2 });
  await page.getByRole("tab", { name: "评审记录", exact: true }).waitFor();
  const claudeActions = page.getByRole("group", { name: "评审记录 的操作", exact: true, includeHidden: true });
  await page.locator(".sidebar-tab").filter({ has: claudeActions }).hover();
  await claudeActions.getByRole("button", { name: "置顶", exact: true }).click();
  await awaitSent("/terminals/cli-kept/metadata");

  // During the update, the Desktop's opening and another job they all wait:
  // the sidebar, a Claude Code terminal's close (its header and row) and
  // 恢复编辑器. A plain terminal's close is only its removal and stays
  // (button audit B3).
  const terminalsBefore = state.terminals.length;
  await newTerminal.click();
  await page.getByRole("menuitem", { name: "普通终端", exact: true }).click();
  for (let i = 0; i < 80 && state.terminals.length === terminalsBefore; i++) await page.waitForTimeout(50);
  const kept = state.terminals.at(-1);
  await page.getByRole("tab", { name: kept.title, exact: true }).waitFor();
  const keptActions = page.getByRole("group", { name: `${kept.title} 的操作`, exact: true, includeHidden: true });
  const editorTab = page.getByRole("tab", { name: /^文件 · / }).first();
  // The page has read a new job once two more status reads went out.
  const reads = () => state.requests.filter(r => r.path === "/status").length;
  const setJob = async (job) => {
    const before = reads();
    state.status.job = job;
    for (let i = 0; i < 200 && reads() < before + 2; i++) await page.waitForTimeout(50);
    await page.waitForTimeout(200);
  };
  for (const [where, job] of [
    ["the update", updating],
    ["the Desktop's opening", { id: "open-2", kind: "claude-desktop-start", running: true, stage: "打开 Claude Desktop", message: "正在打开 Claude Desktop…" }],
    ["another job", { id: "settings-2", kind: "settings", running: true, stage: "应用设置", message: "正在应用设置…" }],
  ]) {
    // The editor is shown before the job: a job that restarts the browser
    // holds switching to a page (B1).
    await setJob(install);
    await sidebar.getByRole("button", { name: "打开浏览器", exact: true }).click();
    await editorTab.click();
    await setJob(job);
    await assertLockWaits(where);
    assert.ok(await claudeActions.getByRole("button", { name: "归档", exact: true, includeHidden: true }).isDisabled(), `${where}: a Claude Code row's 归档 waits`);
    assert.ok(await claudeActions.getByRole("button", { name: "置顶", exact: true, includeHidden: true }).isDisabled(), `${where}: a Claude Code row's 置顶 waits`);
    assert.ok(await keptActions.getByRole("button", { name: "关闭终端", exact: true, includeHidden: true }).isEnabled(), `${where}: a plain terminal row's close stays`);
    await page.getByRole("button", { name: "浏览器菜单", exact: true }).click();
    assert.ok(await page.getByRole("menuitem", { name: "恢复编辑器", exact: true }).isDisabled(), `${where}: 恢复编辑器 waits`);
    await page.keyboard.press("Escape");
    // The browser's own buttons wait only for a job that restarts it (B1).
    const restarts = job.kind === "settings";
    assert.equal(await page.locator(".browser-chrome .browser-new-tab").first().isDisabled(), restarts, `${where}: 新建网页 ${restarts ? "waits" : "stays"}`);
    assert.equal(await claudeWeb.isDisabled(), restarts, `${where}: claude.ai ${restarts ? "waits" : "stays"}`);
    await page.getByRole("tab", { name: "评审记录", exact: true }).click();
    assert.ok(await page.getByRole("button", { name: "归档当前会话", exact: true }).isDisabled(), `${where}: a Claude Code terminal's close waits`);
    await page.getByRole("tab", { name: kept.title, exact: true }).click();
    assert.ok(await page.getByRole("button", { name: "关闭当前标签", exact: true }).isEnabled(), `${where}: a plain terminal's close stays`);
  }
  state.status.job = { ...install, running: false, message: "已完成", stage: "已完成" };

  // A failed install, update or opening: the Desktop page's
  // own. Home shows no failure card; the status bar says 失败 with the red dot
  // on 操作日志, as for any failure, but for an opening, which its row in the
  // sidebar marks; the Desktop page shows the failure though it was not open
  // when the job failed.
  const failedAt = async (id, kind, error) => {
    const opening = kind === "claude-desktop-start";
    const marked = sidebar.locator(".status-icon[data-state=fail]");
    await page.getByRole("button", { name: "首页", exact: true }).click();
    await page.locator(".welcome").waitFor();
    await setJob({ id, kind, running: false, stage: "失败", message: "Claude Desktop 未完成", error });
    if (opening) await marked.waitFor();
    else await page.locator(".status-bar .status-message.is-fail").waitFor();
    assert.equal(await marked.count(), opening ? 1 : 0, `${kind}: the row's mark`);
    assert.equal(await page.locator(".status-bar .status-message.is-fail").count(), opening ? 0 : 1, `${kind}: the status bar's 失败`);
    assert.equal(await page.locator(".status-bar .status-log-dot").count(), opening ? 0 : 1, `${kind}: the status bar's red dot`);
    assert.equal(await page.locator(".welcome .start-error, .welcome .failure-card").count(), 0, `${kind}: home shows no failure`);
    await desktopEntry.click();
    const failed = page.locator(".claude-desktop-view .environment-veil.with-card .failure-card");
    await failed.waitFor();
    assert.ok((await failed.innerText()).includes("软件源无法连接"), `${kind}: the Desktop page shows the failure`);
    assert.equal(await page.locator(".claude-desktop-view .connection-banner").count(), 0, `${kind}: said once`);
    await failed.getByRole("button", { name: "关闭", exact: true }).click();
    await failed.waitFor({ state: "detached" });
    assert.equal(await marked.count(), 0, `${kind}: the mark goes with the card`);
    await page.locator(".claude-desktop-view .desktop-not-started").getByRole("button", { name: "打开", exact: true }).waitFor();
  };
  await failedAt("install-failed", "claude-desktop-install", "安装 Claude Desktop 失败，原因是软件源无法连接");
  await failedAt("update-failed", "claude-desktop-update", "更新 Claude Desktop 失败，原因是软件源无法连接");
  await failedAt("open-failed", "claude-desktop-start", "打开 Claude Desktop 失败，原因是软件源无法连接");
  // A failure with its card (tools) closes there too, and stays closed for
  // that job after leaving the page and coming back (live test L41, 12-12).
  await page.getByRole("button", { name: "首页", exact: true }).click();
  await setJob({ id: "install-card", kind: "claude-desktop-install", running: false, stage: "失败", message: "Claude Desktop 未完成",
    error: "安装 Claude Desktop 失败，原因是软件源无法连接",
    failure: { level: "error", lead: "安装 Claude Desktop 失败", reason: "软件源无法连接", tools: ["install-desktop"] } });
  await page.locator(".status-bar .status-message.is-fail").waitFor();
  await desktopEntry.click();
  const card = page.locator(".claude-desktop-view .failure-card");
  await card.waitFor();
  await card.getByRole("button", { name: "关闭", exact: true }).click();
  await card.waitFor({ state: "detached" });
  await page.getByRole("button", { name: "首页", exact: true }).click();
  await page.locator(".welcome").waitFor();
  await desktopEntry.click();
  await page.locator(".claude-desktop-view").waitFor();
  await page.waitForTimeout(400);
  assert.equal(await card.count(), 0, "a closed failure card stays closed for its job");
  assert.deepEqual(errors, []);
  console.log("PASS: a Claude Desktop install shows its bar on the Desktop page only, its opening its wait there; home, browser and status bar stay quiet; claude.ai, the browser, the Desktop entry and the project menu stay usable; during the install 新建终端, closing a terminal (header and row), 添加项目, 打开文件, 恢复编辑器, 重命名, 编辑项目, 移除项目 and a session's 置顶 run and send their requests, while during the update, the Desktop's opening and another job they wait (a plain terminal's close stays, the project menu opens; the browser's buttons wait only for a job that restarts it); environment jobs unchanged; 停止安装 stops the install alone (back to 下载并安装, or to the installed Desktop after 修复安装) with no failure anywhere, and is not offered during an update.");
} finally {
  await browser.close();
}
