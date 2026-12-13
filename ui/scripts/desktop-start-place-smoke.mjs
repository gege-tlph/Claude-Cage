// A start ends on the page it was asked from (live test L06, 12-12). After a
// stop on the Claude Desktop page, 启动环境 there leaves the user on that
// page: the browser restores its tabs with new ids, and those are no new
// tabs that open the browser page. While the environment starts, the page
// shows the start's veil and opens no screen connection on the app's state
// from before the stop (画面连接已断开 and 重新打开 Claude Desktop came up
// under it). The same start from the browser page ends on the browser. A tab
// that opens later, in use, still shows the browser page as before.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const gate = mode => ({ gate: { mode, until: new Date(Date.now() + 3600000).toISOString() } });
const desktop = { installed: true, running: true, managed: true, version: "fixture" };
// Screen connections asked for (each RemoteView reads its credentials first).
let screens = 0;
let starts = 0;
const { browser, page, state, errors } = await createWorkbench({
  beforeNavigate: async (page, state) => {
    Object.assign(state.status, { ready: true, vm_running: true, local_vm_storage: true, safety: gate("open") });
    state.tabs = [{ id: "web-1", kind: "web", title: "Example", url: "https://example.com/" }];
    state.active = "web-1";
    await page.route("**/api/environment/guest-systems", route => route.fulfill({ json: { fresh: false, available: false } }));
    await page.route("**/api/desktop-instances", route => route.fulfill({ json: { supported: false, instances: [] } }));
    await page.route("**/api/claude-desktop**", route => {
      const path = new URL(route.request().url()).pathname;
      if (path.endsWith("/vnc-credentials")) {
        screens++;
        return route.fulfill({ json: { password: "fixture" } });
      }
      if (path.endsWith("/resize")) return route.fulfill({ json: { ok: true } });
      if (!state.status.vm_running) return route.fulfill({ status: 409, contentType: "text/plain; charset=utf-8", body: "请先启动环境" });
      return route.fulfill({ json: desktop });
    });
    await page.route("**/api/start", route => {
      starts++;
      state.status.job = { id: "start-" + starts, kind: "start", running: true, message: "正在启动环境…" };
      return route.fulfill({ json: { id: state.status.job.id } });
    });
  },
});
const desktopView = page.locator(".claude-desktop-view");
const desktopVeil = page.locator(".desktop-veil");
const browserVeil = page.locator(".environment-veil:not(.screen-veil):not(.desktop-veil)");
const browserLane = page.locator("section.browser-lane:not(.browser-held)");
const lostScreen = page.getByText("画面连接已断开", { exact: true });
const reopen = page.getByRole("button", { name: "重新打开 Claude Desktop", exact: true });
const stop = async () => {
  state.status.job = { id: "stop-" + starts, kind: "stop", running: false };
  Object.assign(state.status, { ready: false, vm_running: false });
  // The app closes with the environment.
  desktop.running = false;
  state.tabs = []; state.active = "";
};
// The start as the backend reports it: the machine first, then ready with
// the network check, then done. The browser restores its tab with a new id.
const start = async (tabId) => {
  await page.waitForTimeout(300);
  state.status.vm_running = true;
  await page.waitForTimeout(2600);
  assert.equal(screens, screensBefore, "no screen connection while the environment starts");
  assert.equal(await lostScreen.isVisible(), false, "no 画面连接已断开 while the environment starts");
  assert.equal(await reopen.isVisible(), false, "no 重新打开 Claude Desktop while the environment starts");
  state.status.ready = true;
  state.tabs = [{ id: tabId, kind: "web", title: "Example", url: "https://example.com/" }];
  state.active = tabId;
  await page.waitForTimeout(2600);
  state.status.job = { ...state.status.job, running: false, message: "已完成" };
};
let screensBefore = 0;
try {
  await page.getByRole("button", { name: /^Claude Desktop/ }).first().click();
  await desktopView.waitFor();
  await page.waitForFunction(() => document.querySelector(".claude-desktop-view .desktop-screen"));
  await page.waitForTimeout(800);
  assert.ok(screens >= 1, "the running app's screen connects");

  // Stopped and started on the Desktop page.
  await stop();
  await desktopVeil.getByRole("heading", { name: "环境已停止", exact: true }).waitFor();
  screensBefore = screens;
  await desktopVeil.getByRole("button", { name: "启动环境", exact: true }).click();
  await desktopVeil.getByRole("heading", { name: "正在启动环境", exact: true }).waitFor();
  await start("web-7");
  await desktopVeil.waitFor({ state: "detached" });
  // Several polls after the start.
  await page.waitForTimeout(4000);
  assert.ok(await desktopView.isVisible(), "the Desktop page stays after a start from it");
  assert.equal(await browserLane.isVisible(), false, "the restored tab does not open the browser page");
  await page.locator(".desktop-not-started").getByRole("heading", { name: "Claude Desktop 未启动", exact: true }).waitFor();
  assert.equal(screens, screensBefore, "an app that is not running after the start opens no screen");
  assert.equal(await lostScreen.isVisible(), false, "no 画面连接已断开 after the start");

  // A tab opened in use shows the browser page, as before.
  state.tabs.push({ id: "web-8", kind: "web", title: "Second", url: "https://example.org/" });
  state.active = "web-8";
  await browserLane.waitFor({ timeout: 15000 });
  assert.equal(await desktopView.isVisible(), false, "a new tab leaves the Desktop page");

  // Stopped and started on the browser page: the browser shows again.
  await stop();
  await browserVeil.getByRole("heading", { name: "环境已停止", exact: true }).waitFor();
  screensBefore = screens;
  await browserVeil.getByRole("button", { name: "启动环境", exact: true }).click();
  await browserVeil.getByRole("heading", { name: "正在启动环境", exact: true }).waitFor();
  await start("web-9");
  await browserLane.waitFor();
  await page.waitForTimeout(3000);
  assert.ok(await browserLane.isVisible(), "the browser page stays after a start from it");
  assert.equal(await page.locator(".welcome").isVisible(), false, "no home page after a start from the browser");

  assert.deepEqual(errors, []);
  console.log("A start from the Desktop page ends there, with no screen connection while the environment starts; from the browser page it ends on the browser; a new tab in use still opens the browser.");
} finally {
  await browser.close();
}
