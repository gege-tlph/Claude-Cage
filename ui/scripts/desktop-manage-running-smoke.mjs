// Claude Desktop's 管理 while Desktops run (desktop-manage.jsx): on the title
// bar of the default and of a numbered Desktop, and beside 打开 of a numbered
// one that is closed. It holds 修复 and 检查更新, which turns into 更新 with
// the version; the question names the closing when any Desktop runs. An
// account's browser alone has none. A stand-in backend; nothing here reaches a
// running Cage. With CAGE_SHOTS set to a folder, screenshots are saved there.
import assert from "node:assert/strict";
import { createWorkbench, revealDesktopTitleBar } from "./workbench-fixture.mjs";
import { startDisplay } from "./rfb-wire-fixture.mjs";

const shots = process.env.CAGE_SHOTS || "";
const running = "b".repeat(24), closed = "c".repeat(24), browserID = "d".repeat(24);
const accounts = [running, closed, browserID].map((id, i) => ({ id, account_id: id, number: i + 1, label: ["工作", "实验室", "网页"][i], status: "ready", enabled: true }));
const instances = [
  { id: "default", number: 0, label: "默认 Desktop", running: true },
  { id: running, account_id: running, number: 1, label: "工作", running: true, generation: 1 },
  { id: closed, account_id: closed, number: 2, label: "实验室", running: false, generation: 1 },
  { id: browserID, account_id: browserID, number: 3, label: "网页", browser_profile: true, browser_standalone: true, browser_only: true, browser_running: true, account_bound: true, dedicated: true, running: true, generation: 1 },
];
const desktop = { installed: true, running: true, any_running: true, managed: true, version: "1.0.0", failed: false };
let latest = "1.0.0", failCheck = false;
const refused = "检查 Claude Desktop 的更新失败，原因是环境里的端口 18963 被占用。解决建议：重启环境后重试。";
const posts = [];
const display = await startDisplay(process.env.CAGE_UI_URL || "http://127.0.0.1:5223", { frameInterval: 1000, accountScreens: true });
const { browser, page, state, errors } = await createWorkbench({
  url: display.url, mockWebSockets: false, viewport: { width: 1280, height: 800 },
  beforeNavigate: async (page, state) => {
    Object.assign(state.status, { ready: true, vm_running: true, account_desktops_supported: true, desktop_catalog_revision: 1 });
    const screenOf = (route, url) => url.endsWith("/vnc-credentials") ? route.fulfill({ json: { password: "fixture", display_scale: 1 } })
      : url.endsWith("/resize") ? route.fulfill({ json: { ok: true } }) : null;
    await page.route("**/api/claude-accounts*", (route) => route.fulfill({ json: { accounts, detection_status: "ready", scheduling: { mode: "balanced", switch_policy: "ask" } } }));
    await page.route("**/api/claude-desktop**", (route) => {
      const url = new URL(route.request().url()).pathname;
      const answered = screenOf(route, url);
      if (answered) return answered;
      const answer = { version: "1.0.0", latest, update: latest !== "1.0.0" };
      if (url.endsWith("/update") && route.request().method() === "GET") return route.fulfill({ json: answer });
      if (url.endsWith("/window")) return route.fulfill({ json: { hidden: false } });
      if (url.endsWith("/data")) return route.fulfill({ json: { data_bytes: 0, records_bytes: 0 } });
      if (route.request().method() === "GET") return route.fulfill({ json: desktop });
      const action = url.split("/").at(-1);
      posts.push(action);
      if (action === "check") return failCheck ? route.fulfill({ status: 502, contentType: "text/plain; charset=utf-8", body: refused }) : route.fulfill({ json: answer });
      const job = { id: "desktop-" + posts.length, kind: "claude-desktop-" + action, running: false, message: "已完成" };
      state.status = { ...state.status, job };
      return route.fulfill({ json: job });
    });
    await page.route("**/api/desktop-instances**", (route) => {
      const url = new URL(route.request().url()).pathname;
      if (url === "/api/desktop-instances") return route.fulfill({ json: { supported: true, accounts, instances, redirects: {} } });
      return screenOf(route, url) || route.fallback();
    });
  },
});
page.setDefaultTimeout(10000);
const shot = async (name) => { if (shots) await page.screenshot({ path: `${shots}/${name}.png` }); };
const sidebar = page.locator(".workspace-sidebar");
const menu = page.getByRole("menu", { name: "Claude Desktop 管理", exact: true });
const names = async () => (await menu.getByRole("menuitem").allInnerTexts()).map((text) => text.trim().split("\n")[0]);
const dialog = (name) => page.getByRole("dialog", { name, exact: true });
const closing = "Claude Desktop 将关闭并更新，完成后自动重新打开，请确认应用内的工作已保存。";
const row = (name) => sidebar.getByRole("button", { name, exact: true });

try {
  // The default Desktop, running.
  await row("Claude Desktop").click();
  await row("默认 Desktop · 运行中").or(row("默认 Desktop")).first().click();
  const pane = page.locator("#desktop-pane-default");
  await pane.locator(".remote-canvas canvas").first().waitFor();
  await revealDesktopTitleBar(page, pane);
  const manage = pane.getByRole("button", { name: "管理", exact: true });
  await manage.click();
  await menu.waitFor();
  assert.deepEqual(await names(), ["修复", "检查更新"]);
  await menu.getByRole("menuitem", { name: /检查更新/ }).click();
  await menu.getByText("已是最新 · 1.0.0", { exact: true }).waitFor();
  // The bar stays down for as long as its menu is open.
  await page.waitForTimeout(1200);
  assert.ok(await pane.locator(".desktop-title-float[data-shown]").count(), "the title bar stays under its open menu");
  await shot("running-latest");
  latest = "1.1.0";
  await menu.getByRole("menuitem", { name: /检查更新/ }).click();
  const newer = menu.getByRole("menuitem", { name: /^更新/ });
  await newer.waitFor();
  assert.match(await newer.innerText(), /1\.1\.0/);
  await shot("running-newer");
  await newer.click();
  const question = dialog("更新 Claude Desktop？");
  assert.equal((await question.locator(".modal-body").innerText()).trim(), closing);
  await question.getByRole("button", { name: "取消", exact: true }).click();
  await question.waitFor({ state: "detached" });
  assert.deepEqual(posts, ["check", "check"], "取消 sends no update");

  // A numbered Desktop, running: the known version shows at once; 更新应用
  // sends one update.
  await row("#01 工作 · 运行中").click();
  const own = page.locator(`#desktop-pane-${running}`);
  await own.locator(".remote-canvas canvas").first().waitFor();
  await revealDesktopTitleBar(page, own);
  await own.getByRole("button", { name: "管理", exact: true }).click();
  await newer.waitFor();
  await shot("numbered-newer");
  await newer.click();
  await question.getByRole("button", { name: "更新应用", exact: true }).click();
  await question.waitFor({ state: "detached" });
  for (let i = 0; i < 50 && posts.length < 3; i++) await page.waitForTimeout(100);
  assert.deepEqual(posts, ["check", "check", "update"]);

  // A numbered Desktop, closed, while others run: the question names it.
  await row("#02 实验室 · 未启动").click();
  const veil = page.locator(`#desktop-pane-${closed} .desktop-not-started`);
  await veil.getByRole("button", { name: "管理", exact: true }).click();
  await newer.waitFor();
  await shot("closed-newer");
  await newer.click();
  assert.equal((await question.locator(".modal-body").innerText()).trim(), closing);
  await question.getByRole("button", { name: "取消", exact: true }).click();
  await question.waitFor({ state: "detached" });
  // With none running nothing is closed.
  desktop.any_running = desktop.running = false;
  await veil.getByRole("button", { name: "管理", exact: true }).click();
  await newer.click();
  await question.waitFor();
  assert.equal((await question.innerText()).includes("将关闭"), false);
  await question.getByRole("button", { name: "取消", exact: true }).click();
  await question.waitFor({ state: "detached" });
  // A failed check says why and leaves 检查更新.
  latest = "1.0.0";
  failCheck = true;
  await veil.getByRole("button", { name: "管理", exact: true }).click();
  await menu.getByRole("menuitem", { name: /检查更新/ }).click();
  await page.getByText("原因是环境里的端口 18963 被占用").first().waitFor();
  await page.keyboard.press("Escape");
  await menu.waitFor({ state: "detached" });

  // An account's browser alone has no Claude Desktop to manage.
  await sidebar.getByRole("button", { name: /网页/ }).first().click();
  const alone = page.locator(`#desktop-pane-${browserID}`);
  await alone.locator(".remote-canvas canvas").first().waitFor();
  await revealDesktopTitleBar(page, alone);
  assert.equal(await alone.getByRole("button", { name: "管理", exact: true }).count(), 0, "no 管理 on an account's browser");
  assert.deepEqual(errors, []);
  console.log("PASS: 管理 with 修复 and 检查更新 / 更新 on a running default and numbered Desktop and beside 打开 of a closed numbered one; one update sent after its question; a failed check says why.");
} catch (error) {
  console.error(JSON.stringify({ posts, errors, body: await page.locator("body").innerText().catch(() => "") }));
  if (shots) await page.screenshot({ path: `${shots}/failed.png` }).catch(() => {});
  throw error;
} finally {
  await browser.close();
  await display.close?.();
}
