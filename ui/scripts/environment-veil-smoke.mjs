// The browser and Claude Desktop pages under the environment's veil (10a):
// a stop keeps the page and names 正在停止环境 then 环境已停止
// with 启动环境; the sidebar opens both pages while stopped; a start says
// 正在启动环境, the network check 正在检查网络, and the veil stays until the
// browser has reloaded its error-page tabs (browser_reloading). The Desktop
// install shows the same animation with a bar.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const gate = mode => ({ gate: { mode, until: new Date(Date.now() + 3600000).toISOString() } });
const desktop = { installed: true, running: false };
const starts = [];
const { browser, page, state, errors } = await createWorkbench({
  beforeNavigate: async (page, state) => {
    Object.assign(state.status, { ready: true, vm_running: true, safety: gate("open") });
    state.tabs = [{ id: "web-1", kind: "web", title: "Example", url: "https://example.com/" }];
    state.active = "web-1";
    await page.route("**/api/claude-desktop", route => route.fulfill({ json: desktop }));
    await page.route("**/api/desktop-instances", route => route.fulfill({ json: { supported: false, instances: [] } }));
    await page.route("**/api/start", route => {
      starts.push(route.request().postDataJSON());
      state.status.job = { id: "start-" + starts.length, kind: "start", running: true, message: "正在验证代理出口…" };
      return route.fulfill({ json: { id: state.status.job.id } });
    });
  },
});
// The environment's veil, not the screen's own (screen-connection-smoke.mjs).
const veil = page.locator(".environment-veil:not(.screen-veil)");
const title = name => veil.getByRole("heading", { name, exact: true });
const home = page.locator(".welcome");
try {
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  await page.getByRole("tab", { name: /Example/ }).or(page.getByText("Example", { exact: true })).first().waitFor();
  assert.equal(await veil.count(), 0, "a running environment with the network open shows the page");

  state.status.job = { id: "stop-1", kind: "stop", running: true, message: "正在停止环境…" };
  await title("正在停止环境").waitFor();
  assert.equal(await veil.locator(".environment-veil-detail").innerText(), "", "the step that repeats the title is not shown");
  state.status.job = { id: "stop-1", kind: "stop", running: false };
  Object.assign(state.status, { ready: false, vm_running: false });
  state.tabs = []; state.active = "";
  await title("环境已停止").waitFor();
  await page.waitForTimeout(1500);
  assert.equal(await home.count(), 0, "a stop no longer jumps to the home page");
  assert.ok(await veil.evaluate(node => node.classList.contains("resting")), "stopped is at rest");

  // Home, then back through the sidebar while stopped.
  await page.getByRole("button", { name: "首页", exact: true }).click();
  await home.waitFor();
  const browserLink = page.getByRole("button", { name: "打开浏览器", exact: true });
  assert.ok(await browserLink.isEnabled(), "the browser entry stays clickable while stopped");
  await browserLink.click();
  await title("环境已停止").waitFor();
  await page.getByRole("button", { name: /^Claude Desktop/ }).first().click();
  await page.locator(".desktop-veil").getByRole("heading", { name: "环境已停止", exact: true }).waitFor();

  // Start from the veil: starting, then checking, then the reload of tabs.
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  await veil.getByRole("button", { name: "启动环境", exact: true }).click();
  await title("正在启动环境").waitFor();
  assert.equal(starts.length, 1);
  // Until polling sees the accepted start, its own line only repeats the
  // title and none is shown; the job's step follows.
  await veil.locator(".environment-veil-detail").getByText("正在验证代理出口…", { exact: true }).waitFor({ timeout: 5000 });
  Object.assign(state.status, { ready: true, vm_running: true, safety: gate("checking") });
  state.tabs = [{ id: "web-2", kind: "web", title: "Example", url: "https://example.com/" }];
  state.active = "web-2";
  await title("正在检查网络").waitFor();
  // The veil covers the web page only: a menu the header opens floats over
  // it (z 6 under .chrome's z 5 used to hide 浏览器菜单, 12-12).
  await page.getByRole("button", { name: "浏览器菜单", exact: true }).click();
  const menu = page.locator(".browser-more-menu:not([hidden])");
  await menu.waitFor();
  assert.ok(await menu.evaluate(node => {
    const r = node.getBoundingClientRect();
    return node.contains(document.elementFromPoint(r.left + r.width / 2, r.bottom - 12));
  }), "浏览器菜单 floats over the veil");
  await page.keyboard.press("Escape");
  await menu.waitFor({ state: "detached" }).catch(() => menu.waitFor({ state: "hidden" }));
  Object.assign(state.status, { safety: gate("open"), browser_reloading: true });
  state.status.job = { id: "start-1", kind: "start", running: false };
  await page.waitForTimeout(2500);
  assert.ok(await title("正在检查网络").isVisible(), "the veil waits for the tabs to reload");
  state.status.browser_reloading = false;
  await veil.waitFor({ state: "detached" });
  assert.ok(await page.locator(".browser-lane:not(.browser-held)").isVisible(), "the browser comes back with its tabs");

  // The Desktop install: the same animation with a bar.
  Object.assign(desktop, { installed: false });
  state.status.job = { id: "install-1", kind: "claude-desktop-install", running: true, message: "正在下载并安装 Claude Desktop…",
    setup_progress: { phase: "desktop", label: "正在下载并安装 Claude Desktop", received: 620, total: 1000 } };
  await page.getByRole("button", { name: /^Claude Desktop/ }).first().click();
  const install = page.locator(".claude-desktop-view .environment-veil");
  await install.getByRole("heading", { name: "正在安装 Claude Desktop", exact: true }).waitFor();
  assert.equal(await install.getByRole("progressbar").getAttribute("aria-valuenow"), "62");
  assert.deepEqual(errors, []);
  console.log("The environment veil keeps the browser and Desktop pages through stop, start, the network check and the tab reload; the Desktop install shows a bar.");
} finally {
  await browser.close();
}
