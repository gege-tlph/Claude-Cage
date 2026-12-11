// A Claude Desktop install (and its opening) shows its progress on the Claude Desktop page alone
// (user 12-12): the page's veil with the bar. The home page shows no install
// card and no progress line, the browser no progress line, the status bar no
// step; claude.ai, the browser, the Desktop entry and the project menu stay
// usable, while what the backend refuses during a job (a terminal, a project,
// the editor) waits. Any other job still shows as before. A stand-in for the
// backend; nothing here reaches a running Cage. With CAGE_SHOTS set to a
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
const installing = {
  id: "install-1", kind: "claude-desktop-install", running: true, stage: "安装 Claude Desktop", message: "正在下载并安装 Claude Desktop…",
  setup_progress: { phase: "desktop", label: "正在下载并安装 Claude Desktop", received: 420, total: 1000 },
};
const { browser, page, state, errors } = await createWorkbench({
  beforeNavigate: async (page, fixture) => {
    Object.assign(fixture.status, { ready: true, vm_running: true, safety: open, account_desktops_supported: true, desktop_catalog_revision: 1 });
    fixture.tabs = [{ id: "web-1", kind: "web", title: "Example", url: "https://example.com/" }];
    fixture.active = "web-1";
    await page.emulateMedia({ colorScheme: theme });
    await page.route("**/api/claude-desktop**", route => {
      const path = new URL(route.request().url()).pathname.replace("/api", "");
      if (path.endsWith("/vnc-credentials")) return route.fulfill({ json: { password: "fixture1" } });
      if (route.request().method() === "GET") return route.fulfill({ json: desktop });
      posts.push(path);
      if (path === "/claude-desktop/install") fixture.status.job = { ...installing };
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
const projectMore = sidebar.locator(".project-more-button").first();
const statusText = page.locator(".status-bar .status-message");
const installVeil = page.locator(".claude-desktop-view .environment-veil");
const assertQuietElsewhere = async (where) => {
  assert.equal(await page.locator(".progress-line").count(), 0, `${where}: no progress line`);
  assert.equal(await page.locator(".setup-progress").count(), 0, `${where}: no install card`);
  assert.equal(await page.getByText("正在安装环境").count(), 0, `${where}: no 正在安装环境`);
  assert.equal(await statusText.filter({ hasText: "Claude Desktop" }).count(), 0, `${where}: the status bar says nothing of the install`);
};
try {
  // Install from the Desktop page.
  await desktopEntry.click();
  await page.getByRole("button", { name: "下载并安装", exact: true }).click();
  await installVeil.getByRole("heading", { name: "正在安装 Claude Desktop", exact: true }).waitFor();
  await page.waitForFunction(() => document.querySelector(".claude-desktop-view .environment-veil [role=progressbar]")?.getAttribute("aria-valuenow") === "42");
  assert.equal(await installVeil.locator(".environment-veil-detail").innerText(), "正在下载并安装 Claude Desktop");
  // The job is seen everywhere once 添加项目 waits for it.
  await page.waitForFunction(() => document.querySelector('.workspace-sidebar [aria-label="添加项目"]')?.disabled);
  await assertQuietElsewhere("Desktop page");
  await shot("desktop-page");

  // Home: the greeting, no install card, no line, no step.
  await sidebar.getByRole("button", { name: "首页", exact: true }).click();
  await page.locator('.welcome[data-environment="ready"]').waitFor();
  await assertQuietElsewhere("home");
  assert.equal(await page.locator(".welcome .home-greeting").count(), 1, "the greeting stays");
  assert.equal(await page.locator(".home-greeting-state").count(), 0, "no state line under the greeting");
  await shot("home");
  // What needs no job stays usable; what the backend refuses meanwhile waits.
  assert.ok(await claudeWeb.isEnabled(), "claude.ai stays usable");
  assert.ok(await desktopEntry.isEnabled(), "the Desktop entry stays usable");
  assert.ok(await addProject.isDisabled(), "添加项目 waits: the backend refuses projects during a job");
  assert.ok(await newTerminal.isDisabled(), "新建终端 waits: the backend refuses terminals during a job");
  assert.ok(await projectMore.isEnabled(), "the project menu opens");
  await projectMore.click();
  const menu = page.locator("#project-action-menu");
  for (const name of ["置顶", "外观"]) assert.ok(await menu.getByRole("menuitem", { name, exact: true }).isEnabled(), name + " is kept on this computer");
  for (const name of ["打开文件", "重命名", "编辑项目", "移除项目"]) assert.ok(await menu.getByRole("menuitem", { name, exact: true }).isDisabled(), name + " waits");
  await page.keyboard.press("Escape");
  await menu.waitFor({ state: "detached" });
  const start = page.locator(".start-project-box button.primary");
  assert.ok(await start.isDisabled(), "the home button waits (a terminal or a start)");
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

  // Opening the default Desktop is the page's own too (user 12-12): its
  // wait there, nothing elsewhere.
  state.status.job = { id: "open-1", kind: "claude-desktop-start", running: true, stage: "打开 Claude Desktop", message: "正在打开 Claude Desktop…" };
  await installVeil.getByRole("heading", { name: "正在打开 Claude Desktop", exact: true }).waitFor();
  await assertQuietElsewhere("Desktop page while it opens");
  await sidebar.getByRole("button", { name: "首页", exact: true }).click();
  await page.locator('.welcome[data-environment="ready"]').waitFor();
  await assertQuietElsewhere("home while the Desktop opens");
  assert.ok(await claudeWeb.isEnabled(), "claude.ai stays usable while the Desktop opens");

  // Any other job shows as before: the install card, the line, the step.
  state.status.job = { id: "setup-1", kind: "setup", running: true, stage: "准备环境", message: "正在安装系统软件…",
    setup_progress: { phase: "packages", label: "正在安装系统软件", received: 10, total: 100 } };
  await sidebar.getByRole("button", { name: "首页", exact: true }).click();
  await page.locator(".setup-progress").waitFor();
  assert.ok(await page.locator(".progress-line").count() > 0, "an environment job keeps the line");
  await statusText.filter({ hasText: "准备环境" }).waitFor();
  assert.ok(await claudeWeb.isDisabled(), "an environment job still holds claude.ai");
  assert.ok(await desktopEntry.isDisabled(), "an environment job still holds the Desktop entry");
  assert.deepEqual(errors, []);
  console.log("PASS: a Claude Desktop install shows its bar on the Desktop page only, its opening its wait there; home, browser and status bar stay quiet; claude.ai, the browser, the Desktop entry and the project menu stay usable; terminals and projects wait; environment jobs unchanged.");
} finally {
  await browser.close();
}
