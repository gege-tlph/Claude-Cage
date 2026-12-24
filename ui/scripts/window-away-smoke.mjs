// A display on its own GPU output (gpu-head.mjs) while the window is minimized
// or in the tray: its connection stays for KEPT_AFTER_WINDOW, so a short absence costs
// nothing; then it ends, so that the guest's browser does not go on drawing
// for nobody, and comes back with the window. Never a word of a lost or
// returning connection, the keyboard back where it was. A Desktop's app draws
// on without a viewer, so its connection just stays. On the browser page and
// on a Desktop beside an account's browser, over a real RFB server and Playwright's
// page clock; the shell and the backend are stand-ins.
import assert from "node:assert/strict";
import { createWorkbench, splitDesktopRight } from "./workbench-fixture.mjs";
import { startDisplay } from "./rfb-wire-fixture.mjs";
import { KEPT_AFTER_WINDOW } from "../src/screen-connection.mjs";

const ids = ["a".repeat(24), "b".repeat(24)];
const accounts = ids.map((id, index) => ({ id, number: index + 1, label: ["工作", "实验室"][index], status: "ready", enabled: true }));
const instances = [
  { id: "default", number: 0, label: "默认 Desktop", running: false },
  ...ids.map((id, index) => ({ id, account_id: id, number: index + 1, label: accounts[index].label, running: true, generation: 1,
    ...(index ? { browser_profile: true, browser_standalone: true, browser_only: true, browser_running: true, account_bound: true } : {}) })),
];
const display = await startDisplay(process.env.CAGE_UI_URL || "http://127.0.0.1:5198", { frameInterval: 200, accountScreens: true, name: "gpu-head-0" });
const { browser, page, errors } = await createWorkbench({
  url: display.url, mockWebSockets: false, viewport: { width: 1280, height: 860 },
  clientContext: { mode: "local", connection_id: "local", client_platform: "windows", server_platform: "windows", connection: { state: "disconnected" } },
  nativeRequest: async (body) => body?.action === "gpuHead" ? true : body?.action === "gpuHeadStill" ? false : null,
  beforeNavigate: async (page, state) => {
    await page.clock.install();
    Object.assign(state.status, { ready: true, vm_running: true, local_vm_storage: true, account_desktops_supported: true, desktop_catalog_revision: 1 });
    state.tabs = [{ id: "page", kind: "web", title: "Example", url: "https://page.example.com/" }];
    state.active = "page";
    const screenOf = (route) => {
      const path = new URL(route.request().url()).pathname;
      if (path.endsWith("/vnc-credentials")) return route.fulfill({ json: { password: "fixture", display_scale: 1 } });
      return path.endsWith("/resize") ? route.fulfill({ json: { ok: true } }) : null;
    };
    await page.route("**/api/audio", (route) => route.fulfill({ status: 503, body: "" }));
    await page.route("**/api/claude-accounts*", (route) => route.fulfill({ json: { accounts, detection_status: "ready", scheduling: { mode: "balanced", switch_policy: "ask" } } }));
    await page.route("**/api/claude-desktop**", (route) => screenOf(route) || route.fulfill({ json: { installed: true, running: false, version: "1.0", managed: true, failed: false } }));
    await page.route("**/api/desktop-instances**", (route) => new URL(route.request().url()).pathname === "/api/desktop-instances"
      ? route.fulfill({ json: { supported: true, accounts, instances, redirects: {} } }) : screenOf(route) || route.fallback());
  },
});
page.setDefaultTimeout(10_000);

// The shell says that the window went or came (cageWindowVisible), or
// the browser does (document.hidden).
const shell = (visible) => page.evaluate((visible) => {
  window.cageWindowVisible = visible;
  window.dispatchEvent(new Event("cage-window-visibility"));
}, visible);
const tab = (visible) => page.evaluate((visible) => {
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => visible ? "visible" : "hidden" });
  Object.defineProperty(document, "hidden", { configurable: true, get: () => !visible });
  document.dispatchEvent(new Event("visibilitychange"));
}, visible);
const open = () => display.stats.connections - display.stats.closed;
const settle = () => page.waitForTimeout(300);
const pass = async (ms) => { await page.clock.runFor(ms); await settle(); };
// Until left ms before the limit (after it, when negative), counted from the absence's start.
const passLimit = async (left) => { await page.clock.fastForward(KEPT_AFTER_WINDOW - 5000); await pass(5000 - left); };
// Everything the screens ever say about their connection.
const listen = () => page.evaluate(() => {
  window.said = [];
  const look = () => {
    for (const node of document.querySelectorAll(".remote-reconnecting, .environment-veil.screen-veil:not(.screen-pending), .notice")) {
      const text = node.textContent.trim();
      if (/已断开|重新连接/.test(text) && !window.said.includes(text)) window.said.push(text);
    }
  };
  new MutationObserver(look).observe(document.body, { subtree: true, childList: true, attributes: true, attributeFilter: ["class"] });
});
const screens = async (scope, count) => {
  await page.waitForFunction(([scope, count]) => [...document.querySelectorAll(`${scope} .remote-canvas canvas`)].filter((canvas) => canvas.width > 0).length === count, [scope, count]);
  await settle();
};
const typed = (key) => display.stats.events.filter((event) => event.type === "key" && event.down && event.symbol === key.charCodeAt(0)).map((event) => event.connection);

// One place with count screens. hide: how the window goes and comes; kept: how
// many of the screens stay connected however long it is away.
async function absences(name, scope, count, hide, kept = 0) {
  await screens(scope, count);
  await pass(1500);
  const made = display.stats.connections;
  const focusedPane = () => page.evaluate((scope) => {
    const active = document.activeElement;
    return active?.closest(".remote-canvas") && active.closest(scope) ? active.closest("[id^=desktop-pane-]")?.id || "browser" : "";
  }, scope);
  const target = page.locator(`${scope} .remote-canvas canvas`).last();
  await target.click({ position: { x: 200, y: 200 } });
  const pane = await focusedPane();
  assert.ok(pane, `${name}: the screen has the keyboard`);

  // Short absences, however many: the same connections.
  for (let time = 0; time < 3; time++) {
    await hide(false);
    await passLimit(1000);
    assert.equal(open(), count, `${name}: a connection ended before the limit`);
    await hide(true);
    await pass(500);
  }
  assert.equal(display.stats.connections, made, `${name}: a short absence made a new connection`);
  assert.equal(await focusedPane(), pane, `${name}: the keyboard left the screen`);

  // Away for longer: every one that rests ends, and none is tried again meanwhile.
  await hide(false);
  await passLimit(1000);
  assert.equal(open(), count);
  await pass(1500);
  assert.equal(open(), kept, `${name}: screens connected after the limit`);
  await page.clock.fastForward(600_000);
  await settle();
  assert.equal(display.stats.connections, made, `${name}: a hidden window connected again`);
  await hide(true);
  await screens(scope, count);
  await pass(1500);
  assert.equal(open(), count);
  assert.equal(display.stats.connections, made + count - kept, `${name}: one new connection for each screen that rested`);
  assert.equal(await focusedPane(), pane, `${name}: the keyboard did not come back to the screen`);
  const key = name.at(-1);
  await page.keyboard.press(key);
  await settle();
  assert.ok(typed(key).at(-1) > made, `${name}: a key does not reach the new connection`);

  // The limit counts from the last time the window went.
  await hide(false);
  await passLimit(1000);
  assert.equal(open(), count, `${name}: the next absence is cut short`);
  await hide(true);
  await pass(500);
  assert.equal(display.stats.connections, made + count - kept);
}

try {
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  await screens("body", 1);
  await listen();
  await absences("browser page a", "body", 1, shell);
  await absences("browser page b", "body", 1, tab);

  // The keyboard in the address bar stays there.
  const address = page.locator(".chrome input").first();
  await address.focus();
  await shell(false);
  await passLimit(-1000);
  assert.equal(open(), 0);
  await shell(true);
  await screens("body", 1);
  await pass(1500);
  assert.ok(await address.evaluate((node) => node === document.activeElement), "the keyboard left the address bar");

  await page.getByRole("button", { name: "Claude Desktop", exact: true }).click();
  await page.getByRole("button", { name: /#01 工作/ }).first().click();
  const pane = page.locator(`#desktop-pane-${ids[0]}`);
  await pane.locator(".remote-canvas canvas").waitFor();
  await splitDesktopRight(page, pane, /实验室/);
  await pass(3000);
  await absences("Desktop and account browser c", ".account-desktop-pane", 2, shell, 1);

  assert.deepEqual(await page.evaluate(() => window.said), [], "the screens spoke of their connection");
  assert.deepEqual(errors, []);
  console.log(`A GPU output's connection outlives a hidden window by ${KEPT_AFTER_WINDOW / 60_000} minutes, each time anew; after that it ends without a word and is back with the window, the keyboard with it, on the browser page and in an account's browser; a Desktop beside it stays connected.`);
} finally {
  await browser.close();
  await display.close();
}
