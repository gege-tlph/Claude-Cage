// What lies over a guest's own picture (gpu-head.mjs): the shell draws the
// picture over the page and leaves out only what the page reports, so a layer
// that is not reported cannot be seen. A Desktop's title bar, down or pinned,
// its handle and its name in a split, on the default Desktop, an account's
// browser and a plugin's application; a plugin's window folded to its head,
// wherever it stands. The bar and its tabs stay for as long as the picture
// does and must not keep the shell copying it; a menu over the picture does,
// for its shadow. With a pinned bar a failure above the picture is read whole.
// The shell and the backend are stand-ins; nothing here reaches a running
// Cage. CAGE_SHOTS: a folder for screenshots.
import assert from "node:assert/strict";
import { createWorkbench, revealDesktopTitleBar, splitDesktopRight } from "./workbench-fixture.mjs";
import { startDisplay } from "./rfb-wire-fixture.mjs";

const shots = process.env.CAGE_SHOTS || "";
const browserID = "a".repeat(24), desktopID = "b".repeat(24);
const accounts = [{ id: browserID, number: 1, label: "工作", status: "ready", enabled: true, browser_profile: true, browser_instance_id: browserID },
  { id: desktopID, number: 2, label: "实验室", status: "ready", enabled: true }];
const instances = [
  { id: "default", number: 0, label: "默认 Desktop", running: true },
  { id: browserID, account_id: browserID, number: 1, label: "工作", browser_profile: true, browser_standalone: true, browser_only: true, browser_running: true, account_bound: true, dedicated: true, running: true, generation: 1 },
  { id: desktopID, account_id: desktopID, number: 2, label: "实验室", running: true, generation: 1 },
];
const plugins = [
  { name: "codex-app", display_name: "Codex", kind: "guest", supported: true, enabled: true, permissions: [], tools: [],
    contributes: { views: [], desktop_apps: [{ id: "codex", title: "Codex", icon: false, source: "apt", schemes: ["codex"] }] } },
  { name: "notes", display_name: "笔记", kind: "guest", supported: true, enabled: true, version: "0.1.0", permissions: [], tools: [],
    contributes: { views: [{ id: "pad", title: "便签", presentation: "floating", url: "about:blank", width: 320, height: 260 }], desktop_apps: [] } },
];
const failed = (lead, tool) => ({ level: "error", lead, reason: "原因是下载安装包时连接中断，已下载 131 MB（32 秒）", next: "换一个节点后重试", tools: [tool] });

const display = await startDisplay(process.env.CAGE_UI_URL || "http://127.0.0.1:5198", { frameInterval: 1000, accountScreens: true, name: "gpu-head-0" });
const reports = [];
let pictures = 0, job = null;
const { browser, page, state, errors } = await createWorkbench({
  url: display.url, mockWebSockets: false, viewport: { width: 1280, height: 860 },
  clientContext: { mode: "local", connection_id: "local", client_platform: "windows", server_platform: "windows", connection: { state: "disconnected" } },
  nativeRequest: async (body) => {
    if (body?.action === "gpuHead") { reports.push(body); return true; }
    // The shell says no: every request for the picture is counted, none given.
    if (body?.action === "gpuHeadStill") { pictures++; return false; }
    return null;
  },
  beforeNavigate: async (page, state) => {
    await page.addInitScript(() => {
      window.chrome = window.chrome || {};
      window.chrome.webview = Object.assign(new EventTarget(), { postMessage() {}, releaseBuffer() {} });
    });
    Object.assign(state.status, { ready: true, vm_running: true, local_vm_storage: true, account_desktops_supported: true, desktop_catalog_revision: 1 });
    state.tabs = [{ id: "page", kind: "web", title: "Example", url: "https://page.example.com/" }];
    state.active = "page";
    const sized = (route) => { display.resize(route.request().postDataJSON()); return route.fulfill({ json: { ok: true } }); };
    const screenOf = (route) => {
      const path = new URL(route.request().url()).pathname;
      if (path.endsWith("/vnc-credentials")) return route.fulfill({ json: { password: "fixture", display_scale: 1 } });
      return path.endsWith("/resize") ? sized(route) : null;
    };
    await page.route("**/api/browser/resize", sized);
    await page.route("**/api/audio", (route) => route.fulfill({ status: 503, body: "" }));
    await page.route("**/api/claude-accounts*", (route) => route.fulfill({ json: { accounts, detection_status: "ready", scheduling: { mode: "balanced", switch_policy: "ask" } } }));
    await page.route("**/api/agent/jobs/*", (route) => route.fulfill({ json: job }));
    await page.route("**/api/claude-desktop**", (route) => screenOf(route) || route.fulfill({ json: { installed: true, running: true, version: "1.0", managed: true, failed: false } }));
    await page.route("**/api/desktop-instances**", (route) => {
      const path = new URL(route.request().url()).pathname;
      if (path === "/api/desktop-instances") return route.fulfill({ json: { supported: true, accounts, instances, redirects: {} } });
      if (route.request().method() !== "POST" || path.endsWith("/resize")) return screenOf(route) || route.fallback();
      job = { id: "job-ip", kind: "desktop-instance-" + path.split("/").at(-1), target: browserID, running: true, stage: "", message: "" };
      state.status = { ...state.status, job };
      return route.fulfill({ json: job });
    });
    await page.route("**/api/host-tools**", (route) => route.fulfill({ json: { directory: "/tmp/plugins", enabled: true, running: true, available: true, folders: [], plugins, catalog: [], entries: [], drafts: [], problems: [], grants: [] } }));
    await page.route("**/api/desktop-apps/**", (route) => new URL(route.request().url()).pathname.endsWith("/running")
      ? route.fulfill({ json: { "codex-app/codex": true } })
      : screenOf(route) || route.fulfill({ json: { id: "d".repeat(24), installed: true, running: true, version: "1.0", failed: false } }));
  },
});
page.setDefaultTimeout(10_000);
const shot = async (name) => { if (shots) await page.screenshot({ path: `${shots}/${name}.png` }); };

// How much of what selector names in pane (its own canvas) the picture leaves
// out: 1 is all of it. corners: the pixels at its corners the picture leaves
// out as well, which show nothing of the page. Rounded corners and the ring
// of pixels their curve crosses are no part of either.
async function opened(selector, pane = "body") {
  return page.evaluate(({ reports, selector, pane }) => {
    const layer = document.querySelector(`${pane} ${selector}`)?.getBoundingClientRect();
    const canvas = [...document.querySelectorAll(`${pane} .remote-canvas canvas`)].find((c) => c.getBoundingClientRect().width > 0)?.getBoundingClientRect();
    if (!layer || !canvas) return null;
    const { holes } = reports.filter((r) => !r.hide && Math.abs(r.rect.x - canvas.left) < 2).at(-1) || { holes: [] };
    const open = (x, y) => holes.some((h) => x >= h.x && x < h.x + h.w && y >= h.y && y < h.y + h.h);
    const round = 20, over = { left: Math.max(layer.left, canvas.left), right: Math.min(layer.right, canvas.right), top: Math.max(layer.top, canvas.top), bottom: Math.min(layer.bottom, canvas.bottom) };
    let points = 0, shown = 0;
    for (let y = over.top + 0.5; y < over.bottom; y++) {
      const side = y - layer.top < round && layer.top > canvas.top || layer.bottom - y < round ? Math.min(round, (layer.right - layer.left) / 2 - 1) : 1;
      for (let x = over.left + side; x < over.right - side; x += 2) { points++; if (open(x, y)) shown++; }
    }
    const corners = [[layer.left, layer.bottom - 1], [layer.right - 1, layer.bottom - 1]].filter(([x, y]) => open(x + 0.5, y + 0.5)).length;
    return { share: points ? shown / points : 0, points, corners };
  }, { reports: reports.slice(-40), selector, pane });
}
const shows = async (message, selector, pane, { within = 1500 } = {}) => {
  const until = Date.now() + within;
  let got;
  while (!((got = await opened(selector, pane))?.share === 1 && got.points)) {
    assert.ok(Date.now() < until, `${message}: ${JSON.stringify(got)}`);
    await page.waitForTimeout(30);
  }
  return got;
};
// Pictures asked for in a second and a half, once what went before is over.
const asked = async () => {
  await page.waitForTimeout(700);
  const before = pictures;
  await page.waitForTimeout(1500);
  return pictures - before;
};
const away = async () => { await page.mouse.move(760, 560); };
const pin = (pane) => pane.locator(".desktop-toolbar-pin").click();
// No text of the failure lies under the title bar.
const readable = (pane) => pane.evaluate((pane) => {
  const bar = pane.querySelector(".desktop-title-bar").getBoundingClientRect();
  return [...pane.querySelectorAll(".desktop-failure :is(.failure-card-lead, .failure-card-next, button)")].map((text) => text.getBoundingClientRect())
    .every((r) => r.top >= bar.bottom || r.bottom <= bar.top || r.left >= bar.right || r.right <= bar.left);
});

try {
  const main = page.locator("#desktop-pane-default"), other = page.locator("#desktop-pane-" + browserID);
  const openMain = () => page.locator(".account-desktop-row", { hasText: "默认 Desktop" }).getByRole("button").first().click();
  await page.getByRole("button", { name: "Claude Desktop", exact: true }).click();
  await openMain();
  await main.locator(".remote-canvas canvas").waitFor();
  // The fixture has no sound: its notice, which casts a shadow, goes first.
  const notice = page.locator(".notice");
  await notice.first().waitFor({ timeout: 5000 }).catch(() => {});
  while (await notice.count()) await notice.first().locator(".icon-button").click();
  await away();

  // Alone, unpinned: the handle.
  assert.equal((await shows("the handle", ".desktop-title-handle", "#desktop-pane-default", { within: 6000 })).corners, 0, "the handle's corners show the page behind the picture");
  assert.equal(await asked(), 0, "the handle keeps the shell copying the picture");

  // Down, then pinned.
  await revealDesktopTitleBar(page, main);
  assert.equal((await shows("the bar coming down", ".desktop-title-bar", "#desktop-pane-default")).corners, 0, "the bar's corners show the page behind the picture");
  await shot("title-bar-down");
  await pin(main);
  await away();
  await page.waitForTimeout(900);
  await shows("the pinned bar", ".desktop-title-bar", "#desktop-pane-default");
  assert.equal(await asked(), 0, "the pinned bar keeps the shell copying the picture");
  // A menu over the picture casts a shadow on it, which needs what is there now.
  await main.getByRole("button", { name: "向右拆分", exact: true }).click();
  await shows("the menu under the pinned bar", ".desktop-split-menu", "body");
  assert.ok(await asked() >= 3, "the picture under a menu is not kept current");
  await main.getByRole("button", { name: "向右拆分", exact: true }).click();
  await away();
  assert.equal(await asked(), 0, "the picture is still copied after the menu closed");

  // A failure above the picture, under the pinned bar.
  state.status = { ...state.status, job: { id: "u1", kind: "claude-desktop-update", target: "default", running: false, error: "joined", failure: failed("更新 Claude Desktop 失败", "update-desktop") } };
  await main.locator(".desktop-failure .failure-card").waitFor();
  await page.waitForTimeout(400);
  assert.ok(await readable(main), "the default Desktop's bar lies over its failure");
  await shot("title-bar-pinned-over-failure");
  await main.locator(".desktop-failure").getByRole("button", { name: "关闭", exact: true }).click();
  await main.locator(".desktop-failure").waitFor({ state: "detached" });
  await pin(main);
  await away();
  await page.waitForFunction(() => !document.querySelector(".desktop-title-float[data-shown]"));

  // A split: a name on each half; the right one is an account's browser.
  await splitDesktopRight(page, main, /工作/);
  await other.locator(".remote-canvas canvas").waitFor();
  await away();
  await shows("the left half's name", ".desktop-title-tag", "#desktop-pane-default", { within: 6000 });
  await shows("the right half's name", ".desktop-title-tag", "#desktop-pane-" + browserID, { within: 6000 });
  assert.equal(await asked(), 0, "the halves' names keep the shell copying the picture");
  await shot("title-bar-split-names");
  await revealDesktopTitleBar(page, other);
  await shows("the account browser's bar", ".desktop-title-bar", "#desktop-pane-" + browserID);
  await pin(other);
  // The account browser's failure while it runs on.
  await other.locator(".account-browser-actions > button").first().click();
  await page.locator(".account-browser-menu").getByRole("menuitem", { name: "查询出口 IP", exact: true }).click();
  await page.waitForTimeout(600);
  assert.ok(job, "the exit's page was not asked for");
  job = { ...job, running: false, stage: "失败", error: "joined", failure: { ...failed("打开账号浏览器失败", "log"), target: browserID } };
  state.status = { ...state.status, job };
  await other.locator(".desktop-failure .failure-card").waitFor();
  await page.waitForTimeout(400);
  assert.ok(await readable(other), "the account browser's bar lies over its failure");
  await shot("title-bar-account-browser-failure");

  // A plugin's application: its bar, and its failure above the picture.
  state.status = { ...state.status, job: { running: false } };
  await page.locator(".workspace-sidebar .sidebar-link", { hasText: "Codex" }).first().click();
  const app = page.locator(".plugin-desktop-app");
  const appPane = app.locator(".account-desktop-pane");
  await app.locator(".remote-canvas canvas").waitFor();
  await shows("the application's handle", ".desktop-title-handle", ".plugin-desktop-app", { within: 6000 });
  await revealDesktopTitleBar(page, appPane);
  await pin(appPane);
  await away();
  await shows("the application's pinned bar", ".desktop-title-bar", ".plugin-desktop-app");
  state.status = { ...state.status, job: { id: "u2", kind: "desktop-app-update", target: "codex-app/codex", running: true, message: "" } };
  await page.waitForTimeout(1500);
  state.status = { ...state.status, job: { id: "u2", kind: "desktop-app-update", target: "codex-app/codex", running: false, error: "joined", failure: failed("更新 Codex 失败", "update-app") } };
  await app.locator(".desktop-failure .failure-card").waitFor();
  await page.waitForTimeout(400);
  assert.ok(await readable(app), "the application's bar lies over its failure");
  await shot("title-bar-application-failure");

  // Without motion the bar is there at once, with no transition to tell of it.
  await page.emulateMedia({ reducedMotion: "reduce" });
  state.status = { ...state.status, job: { running: false } };
  await openMain();
  await main.locator(".remote-canvas canvas").waitFor();
  await away();
  await shows("the handle again", ".desktop-title-handle", "#desktop-pane-default", { within: 6000 });
  await page.waitForTimeout(900);
  await revealDesktopTitleBar(page, main);
  await shows("the bar without motion", ".desktop-title-bar", "#desktop-pane-default", { within: 300 });
  await page.emulateMedia({ reducedMotion: "no-preference" });

  // A plugin's window over the browser's picture: open, then folded, at every
  // height within the distance of two rows of points.
  await page.locator(".workspace-sidebar .sidebar-link", { hasText: "浏览器" }).first().click();
  await page.locator(".remote-canvas canvas").first().waitFor();
  await page.locator(".sidebar-link", { hasText: "便签" }).first().click();
  const head = page.locator(".plugin-floating-head");
  const drag = async (to) => {
    const box = await head.boundingBox();
    await page.mouse.move(box.x + 60, box.y + 12);
    await page.mouse.down();
    await page.mouse.move(box.x + 60, box.y + 12 + to - Math.round(box.y), { steps: 3 });
    await page.mouse.up();
    await page.mouse.move(500, 20);
  };
  await drag(200);
  await shows("the open plugin window", ".plugin-floating-window", "body", { within: 3000 });
  await page.locator(".plugin-floating-btn").first().click();
  for (let y = 130; y < 180; y += 6) {
    await drag(y);
    await shows(`the folded plugin window at ${y}`, ".plugin-floating-window", "body");
  }
  await shot("plugin-window-folded");
  assert.deepEqual(errors, []);
  console.log("title bar, tabs and folded plugin windows over a guest's picture: pass");
} catch (error) {
  await shot("failed");
  throw error;
} finally {
  await browser.close();
  await display.close();
}
