// Showing a Claude Desktop never starts it: the Desktop page and
// another account's panel show 未启动 and 打开 for an installed app that does
// not run, send no start and open no screen connection; 打开 alone starts it,
// and the screen then connects as before (a real RFB display,
// rfb-wire-fixture.mjs). Also: 向右拆分 to a stopped Desktop starts nothing,
// and 关闭实例 / 关闭应用 behave as before. A stand-in backend; nothing here
// reaches a running Cage. With CAGE_SHOTS set to a folder, the states are
// saved there as images (light and dark).
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import path from "node:path";
import { createWorkbench, revealDesktopTitleBar, splitDesktopRight } from "./workbench-fixture.mjs";
import { startDisplay } from "./rfb-wire-fixture.mjs";

const shots = process.env.CAGE_SHOTS || "";
const instance = "b".repeat(24);
const accounts = [{ id: "a".repeat(24), account_id: "a".repeat(24), number: 1, label: "工作账号", running: false, dedicated: false }];
const instances = [
  { id: "default", number: 0, label: "默认 Desktop", running: false, dedicated: false },
  { id: instance, account_id: accounts[0].id, number: 1, label: "工作账号", running: false, dedicated: false, generation: 1 },
];
const desktop = { installed: true, running: false, managed: true, version: "fixture" };
// Every POST to the Desktop endpoints, and every screen connection opened.
const posts = [];
const sockets = [];
// The instance's start runs until released.
let startHeld = false;
const display = await startDisplay(process.env.CAGE_UI_URL || "http://127.0.0.1:5223", { frameInterval: 200, accountScreens: true });
const { browser, page, state, errors } = await createWorkbench({
  url: display.url, mockWebSockets: false, viewport: { width: 1280, height: 800 },
  beforeNavigate: async (page, state) => {
    Object.assign(state.status, { ready: true, vm_running: true, account_desktops_supported: true, desktop_catalog_revision: 1 });
    page.on("websocket", (socket) => sockets.push(new URL(socket.url()).pathname));
    await page.route("**/api/claude-desktop**", (route) => {
      const url = new URL(route.request().url()).pathname;
      if (url.endsWith("/vnc-credentials")) return route.fulfill({ json: { password: "fixture" } });
      if (url.endsWith("/resize")) return route.fulfill({ json: { ok: true } });
      if (route.request().method() === "GET") return route.fulfill({ json: desktop });
      const action = url.split("/").at(-1);
      posts.push(url.replace("/api", ""));
      const job = { id: "desktop-" + posts.length, kind: "claude-desktop-" + action, running: false, message: "已完成" };
      if (action === "start" || action === "stop") desktop.running = instances[0].running = action === "start";
      state.status = { ...state.status, job };
      return route.fulfill({ json: job });
    });
    await page.route("**/api/desktop-instances**", (route) => {
      const url = new URL(route.request().url()).pathname.replace("/api", "");
      if (url === "/desktop-instances") return route.fulfill({ json: { supported: true, accounts, instances, redirects: {} } });
      if (url.endsWith("/vnc-credentials")) return route.fulfill({ json: { password: "fixture", display_scale: 1 } });
      if (url.endsWith("/resize")) return route.fulfill({ json: { ok: true } });
      if (route.request().method() !== "POST") return route.fallback();
      posts.push(url);
      const action = url.split("/").at(-1);
      if (action === "stop") {
        instances[1].running = false;
        return route.fulfill({ json: { id: "instance-stop", running: false } });
      }
      startHeld = true;
      return route.fulfill({ json: { id: "instance-start", running: true } });
    });
    await page.route("**/api/agent/jobs/*", (route) => {
      if (startHeld) return route.fulfill({ json: { id: "instance-start", running: true } });
      instances[1].running = true;
      return route.fulfill({ json: { id: "instance-start", running: false } });
    });
  },
});
page.setDefaultTimeout(10000);

const shot = async (name) => {
  if (!shots) return;
  await fs.mkdir(shots, { recursive: true });
  for (const scheme of ["light", "dark"]) {
    await page.emulateMedia({ colorScheme: scheme });
    await page.waitForTimeout(150);
    await page.screenshot({ path: path.join(shots, `${name}-${scheme}.png`), animations: "disabled" });
  }
  await page.emulateMedia({ colorScheme: "light" });
};
const starts = (target) => posts.filter((post) => post === target).length;
const screens = (target) => sockets.filter((socket) => socket === target).length;
const sidebar = page.locator(".workspace-sidebar");
const deskPage = page.locator(".claude-desktop-view");
const pane = page.locator(`#desktop-pane-${instance}`);
// Long enough for the page's first reads and for a start that used to follow them.
const settle = () => page.waitForTimeout(2000);

try {
  // The default Desktop page: installed, not running. Opening it starts nothing.
  await sidebar.getByRole("button", { name: "Claude Desktop", exact: true }).click();
  await sidebar.getByRole("button", { name: "默认 Desktop", exact: true }).click();
  const deskVeil = deskPage.locator(".desktop-not-started");
  await deskVeil.getByRole("heading", { name: "Claude Desktop 未启动", exact: true }).waitFor();
  const deskOpen = deskVeil.getByRole("button", { name: "打开", exact: true });
  await deskOpen.waitFor();
  await settle();
  assert.equal(starts("/claude-desktop/start"), 0, "opening the page sends no start");
  assert.equal(screens("/api/claude-desktop/vnc"), 0, "no screen connection for a stopped app");
  assert.ok(await deskOpen.isEnabled(), "打开 is offered");
  assert.ok(await deskVeil.getByRole("button", { name: "管理", exact: true }).isEnabled(), "管理 stays under it");
  assert.equal(await deskVeil.getByRole("button").count(), 2, "打开 and 管理 only");
  // The page has a header as the other pages have, under its entry's name.
  const defaultPane = page.locator("#desktop-pane-default"), deskHeader = defaultPane.locator(".app-page-header");
  assert.equal(await deskHeader.getByRole("heading", { level: 1 }).innerText(), "默认 Desktop");
  assert.equal((await deskHeader.boundingBox()).height, 40);
  assert.equal(await defaultPane.getByRole("button", { name: "Desktop 下载", exact: true }).count(), 1, "下载 once, in the header");
  const handle = defaultPane.locator(".desktop-title-tag");
  assert.equal(await handle.isVisible(), false, "no handle beside the header");
  await shot("desktop-not-started");

  // 打开 starts it; the screen connects.
  await deskOpen.click();
  await deskPage.locator(".remote-view .remote-canvas canvas").waitFor();
  await deskVeil.waitFor({ state: "detached" });
  assert.equal(starts("/claude-desktop/start"), 1, "打开 sends one start");
  assert.ok(screens("/api/claude-desktop/vnc") >= 1, "the screen connects");
  // The header closes up into the title bar's handle, which stands in for it.
  await deskHeader.waitFor({ state: "hidden" });
  await handle.waitFor();
  assert.deepEqual(await deskHeader.boundingBox(), await handle.boundingBox(), "the header ends as the handle");
  assert.equal(await defaultPane.locator("button.browser-download-button").count(), 1, "下载 once, in the title bar");

  // Another account's Desktop, stopped: its row shows the panel, starts nothing.
  const row = sidebar.getByRole("button", { name: "#01 工作账号 · 未启动", exact: true });
  await row.click();
  await pane.waitFor();
  const paneVeil = pane.locator(".desktop-not-started");
  await paneVeil.getByRole("heading", { name: "Claude Desktop 未启动", exact: true }).waitFor();
  const paneOpen = paneVeil.getByRole("button", { name: "打开", exact: true });
  await paneOpen.waitFor();
  await settle();
  assert.equal(starts(`/desktop-instances/${instance}/start`), 0, "showing the panel sends no start");
  assert.equal(screens(`/api/desktop-instances/${instance}/vnc`), 0, "no screen connection for a stopped instance");
  assert.equal(await pane.locator(".screen-veil").count(), 0, "no 正在连接画面 or 画面连接已断开");
  assert.equal(await pane.getByRole("button", { name: "关闭实例", exact: true }).count(), 0, "a stopped instance has nothing to close");
  assert.ok(await paneOpen.isEnabled(), "打开 is offered");
  assert.ok(await paneVeil.getByRole("button", { name: "管理", exact: true }).isEnabled(), "管理 stays under it");
  assert.equal(await paneVeil.getByRole("button").count(), 2, "打开 and 管理 only");
  await shot("instance-not-started");

  // 打开 starts it: the same veil waits under 正在打开 Claude Desktop, then
  // the screen connects as before.
  await paneOpen.click();
  await paneVeil.getByRole("heading", { name: "正在打开 Claude Desktop", exact: true }).waitFor();
  assert.equal(starts(`/desktop-instances/${instance}/start`), 1, "打开 sends one start");
  assert.equal(screens(`/api/desktop-instances/${instance}/vnc`), 0, "no screen connection before it runs");
  await shot("instance-opening");
  startHeld = false;
  await pane.locator(".account-desktop-screen .remote-canvas canvas").waitFor();
  await page.waitForFunction((id) => !document.querySelector(`#desktop-pane-${id} .environment-veil`), instance);
  await sidebar.getByRole("button", { name: "#01 工作账号 · 运行中", exact: true }).waitFor();
  assert.ok(screens(`/api/desktop-instances/${instance}/vnc`) >= 1, "the screen connects");
  assert.equal(starts(`/desktop-instances/${instance}/start`), 1);

  // 关闭实例: it asks and stops the instance; the panel stays, under 未启动
  // and 打开, as the default Desktop's page does. 关闭实例 is on
  // the pane's title bar, which comes down at the top edge (unpinned).
  await revealDesktopTitleBar(page, pane);
  await pane.getByRole("button", { name: "关闭实例", exact: true }).click();
  await page.getByRole("dialog", { name: "关闭 #01 工作账号？" }).getByRole("button", { name: "关闭实例", exact: true }).click();
  await sidebar.getByRole("button", { name: "#01 工作账号 · 未启动", exact: true }).waitFor();
  assert.equal(starts(`/desktop-instances/${instance}/stop`), 1);
  await pane.getByRole("heading", { name: "Claude Desktop 未启动", exact: true }).waitFor();
  assert.ok(await pane.isVisible(), "the page stays on the instance");

  // 向右拆分 on the running default Desktop to the stopped instance: both
  // panels show, the instance's under 未启动; nothing starts.
  await sidebar.getByRole("button", { name: "默认 Desktop", exact: true }).click();
  await deskPage.locator(".remote-view .remote-canvas canvas").waitFor();
  await splitDesktopRight(page, defaultPane, "#01 工作账号");
  await paneVeil.getByRole("heading", { name: "Claude Desktop 未启动", exact: true }).waitFor();
  await settle();
  assert.equal(starts(`/desktop-instances/${instance}/start`), 1, "向右拆分 sends no start");
  assert.equal(starts("/claude-desktop/start"), 1, "nor does it start the default Desktop again");
  await shot("side-by-side-not-started");
  await revealDesktopTitleBar(page, pane);
  await pane.getByRole("button", { name: "移出分屏", exact: true }).click();
  await pane.waitFor({ state: "detached" });

  // 关闭应用 of the default Desktop: the page stays, under 未启动 and 打开.
  // Closing covers the screen and moves nothing.
  const defaultRow = sidebar.getByRole("button", { name: "默认 Desktop", exact: true });
  const screenBox = await deskPage.locator(".desktop-screen").boundingBox();
  await page.evaluate(() => {
    window.screenTops = new Set();
    const screen = document.querySelector(".claude-desktop-view .desktop-screen");
    (function look() { window.screenTops.add(screen.getBoundingClientRect().top); requestAnimationFrame(look); })();
  });
  await defaultRow.hover();
  await sidebar.getByRole("group", { name: "默认 Desktop 的操作" }).getByRole("button", { name: "关闭", exact: true }).click();
  await page.getByRole("dialog").getByRole("button", { name: "关闭应用", exact: true }).click();
  await deskVeil.getByRole("heading", { name: "Claude Desktop 未启动", exact: true }).waitFor();
  await settle();
  assert.equal(starts("/claude-desktop/stop"), 1);
  assert.deepEqual(await page.evaluate(() => [...window.screenTops]), [screenBox.y], "the page moved while the app closed");
  await deskHeader.waitFor();
  assert.equal(await handle.isVisible(), false, "the header is back in place of the handle");
  assert.equal(starts("/claude-desktop/start"), 1, "a closed app is not opened again");

  // A numbered Desktop's row and 向右拆分 only show it, so they wait for
  // nothing but the backend (canShowDesktop): usable while a job
  // runs, where the panel's 打开 waits (canDesktopAction).
  const anyRow = sidebar.getByRole("button", { name: /^#01 工作账号 · / });
  state.status = { ...state.status, job: { id: "project-1", kind: "project", running: true, message: "正在打开项目" } };
  await page.waitForFunction(() => document.querySelector(".claude-desktop-view .desktop-not-started button.primary")?.disabled);
  assert.ok(await anyRow.isEnabled(), "the row shows the Desktop during a job");
  await revealDesktopTitleBar(page, defaultPane);
  await defaultPane.getByRole("button", { name: "向右拆分", exact: true }).click();
  const splitChoice = page.getByRole("menu", { name: "向右拆分", exact: true }).getByRole("menuitem", { name: /^#01 工作账号/ });
  assert.ok(await splitChoice.isEnabled(), "向右拆分 too");
  await page.keyboard.press("Escape");
  await splitChoice.waitFor({ state: "detached" });
  await anyRow.click();
  await paneVeil.getByRole("heading", { name: "Claude Desktop 未启动", exact: true }).waitFor();
  assert.ok(await paneOpen.isDisabled(), "打开 waits for the job");
  state.status = { ...state.status, job: { id: "project-1", kind: "project", running: false, message: "已完成" } };
  await page.waitForFunction((id) => document.querySelector(`#desktop-pane-${id} .desktop-not-started button.primary`)?.disabled === false, instance);

  // The environment stopped: the row still shows the Desktop, under the
  // environment's veil. A list that still says it runs connects no screen.
  instances[1].running = true;
  const screensBefore = screens(`/api/desktop-instances/${instance}/vnc`);
  state.status = { ...state.status, vm_running: false, ready: false, job: { id: "stop-1", kind: "stop", running: false, message: "已完成" } };
  const environmentVeil = page.locator(".desktop-veil");
  await environmentVeil.getByRole("heading", { name: "环境已停止", exact: true }).waitFor();
  await sidebar.getByRole("button", { name: "首页", exact: true }).click();
  await pane.waitFor({ state: "detached" });
  assert.ok(await anyRow.isEnabled(), "the row shows the Desktop while the environment is stopped");
  await anyRow.click();
  await pane.waitFor();
  await environmentVeil.getByRole("button", { name: "启动环境", exact: true }).waitFor();
  await paneVeil.getByRole("heading", { name: "Claude Desktop 未启动", exact: true }).waitFor({ state: "attached" });
  assert.ok(await paneOpen.isDisabled(), "打开 waits for the environment");
  const covered = await page.evaluate((id) => {
    const box = document.querySelector(`#desktop-pane-${id}`).getBoundingClientRect();
    const top = document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2);
    return Boolean(top?.closest(".desktop-veil"));
  }, instance);
  assert.ok(covered, "the environment's veil covers the panel");
  await settle();
  assert.equal(screens(`/api/desktop-instances/${instance}/vnc`), screensBefore, "no screen connection under the veil");
  assert.equal(starts(`/desktop-instances/${instance}/start`), 1, "showing it started nothing");
  await shot("instance-environment-stopped");

  assert.deepEqual(errors, []);
  console.log("PASS: the Desktop page and another account's panel show 未启动 and 打开 for a stopped Desktop, with no start and no screen connection; 打开 starts it (正在打开 Claude Desktop) and the screen connects; 向右拆分 starts nothing; 关闭实例 removes the panel and 关闭应用 leaves the page under 未启动; the row and 向右拆分 show the Desktop during a job and while the environment is stopped, under its veil, with no screen connection.");
} catch (error) {
  console.error(JSON.stringify({ posts, sockets, errors, body: await page.locator("body").innerText().catch(() => "") }));
  throw error;
} finally {
  await browser.close();
  await display.close();
}
