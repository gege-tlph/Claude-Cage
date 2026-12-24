import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createWorkbench, revealDesktopTitleBar, splitDesktopRight } from "./workbench-fixture.mjs";

// Opening a window: an account's browser, a numbered Desktop, the default
// Desktop and a plugin's application go the same way. Its page and its row in
// the sidebar show at once, waiting under the veil; the picture or the
// failure's card then takes the same place. 重新打开 waits there again, 关闭
// goes back (a browser) or leaves 未启动 (the others), and a user who left
// meanwhile is not brought back: the row of an account's window says what
// became of it. A failure while the picture still runs stays at the top of the
// page.
// A stand-in for the backend; nothing here reaches a running Cage.
// CAGE_SHOTS: a folder for screenshots; CAGE_SHOTS_LANG: zh (default) or en.
const shots = process.env.CAGE_SHOTS || "";
const english = process.env.CAGE_SHOTS_LANG === "en";
const en = english ? JSON.parse(readFileSync(new URL("../src/locales/en.json", import.meta.url), "utf8")) : {};
const tr = (text, ...values) => values.reduce((out, value, i) => out.replace(`{${i}}`, value), en[text] || text);

const browserID = "a".repeat(24), desktopID = "b".repeat(24), madeID = "c".repeat(24);
const accounts = [
  { id: browserID, number: 1, label: "工作", email: "work@example.test", source: "managed", status: "ready", enabled: true, browser_profile: true, browser_instance_id: browserID, proxy_node_id: "jp" },
  { id: desktopID, number: 2, label: "实验室", email: "lab@example.test", source: "managed", status: "ready", enabled: true, desktop_instance_id: desktopID },
];
const made = [];
const running = new Set();
// #02's account has its browser on its Desktop's display.
let besideBrowser = false;
const instances = () => [
  { id: "default", number: 0, label: "默认 Desktop" },
  { id: browserID, account_id: browserID, number: 1, label: "工作", browser_profile: true, browser_standalone: true, browser_only: true, account_bound: true, dedicated: true, proxy_node_id: "jp" },
  { id: desktopID, account_id: desktopID, number: 2, label: "实验室", ...(besideBrowser ? { browser_profile: true, account_bound: true } : {}) },
  ...made,
].map((entry) => ({ ...entry, running: entry.id === "default" ? desktop.running : running.has(entry.id), browser_running: Boolean(entry.browser_profile) && running.has(entry.id), generation: 1, crash: running.has(entry.id) ? undefined : crashes[entry.id] }));
// How an account's window ended by itself, until it opens again.
const crashes = {};
// The Desktops that run on without a window, closed there (Ctrl+W), and every
// look the workbench takes for one.
const hidden = new Set(), looked = [];
const look = (route, target) => { looked.push(target); return route.fulfill({ json: { hidden: hidden.has(target) } }); };

const exitFailure = (lead) => ({ level: "error", lead, reason: "原因是所选节点没有通过出口检查：出口位于中国大陆", subject: "日本 01",
  account: { number: 1, label: "工作" }, next: "在「网络与代理」查看该节点，或在账号设置里换一个出口", tools: ["account-exit", "settings:network", "log"], target: browserID });
const sessionFailure = { level: "error", lead: "打开 Claude Desktop 失败", reason: "原因是环境的桌面会话没有启动", account: { number: 2, label: "实验室" },
  next: "重启环境", tools: ["restart", "diagnostics"] };

const plugin = {
  name: "codex-app", display_name: "Codex", kind: "guest", icon: true, supported: true, enabled: true, permissions: [],
  contributes: { views: [], uri_handlers: [], mcp_servers: [], desktop_apps: [{ id: "codex", title: "Codex", icon: false, source: "apt", schemes: ["codex"] }] },
};
const { browser, page, state, errors } = await createWorkbench({ viewport: { width: 1280, height: 860 } });
page.setDefaultTimeout(10000);
const shot = async (name) => {
  if (!shots) return;
  await page.waitForTimeout(350);
  await page.screenshot({ path: `${shots}/${name}-${english ? "en" : "zh"}.png`, animations: "disabled" });
};
const eventually = async (check, message) => {
  for (let i = 0; i < 120; i++) {
    if (await check()) return;
    await page.waitForTimeout(50);
  }
  assert.fail(message);
};

// The default Desktop and the plugin's application, as the backend reads them.
const desktop = { installed: true, version: "1.0", running: false, failed: false, managed: true };
const app = { id: "d".repeat(24), installed: true, version: "1.0", running: false, failed: false };

// The one job of the backend, and the application's opening, which is none:
// each ends when the test says so.
let job = null;
const asked = [];
const begin = (kind, target) => {
  job = { id: "job-" + (asked.length + 1), kind, target, running: true, stage: "", message: "" };
  asked.push(target + ":" + kind);
  state.status = { ...state.status, job };
  return job;
};
const end = async (failure = null) => {
  await eventually(() => job?.running || app.busy, "no job to end");
  if (app.busy) {
    Object.assign(app, { busy: false, running: !failure, error: failure ? "joined" : "", failure });
    return;
  }
  if (!failure && job.target === "default") desktop.running = true;
  else if (!failure) running.add(job.target);
  if (!failure) hidden.delete(job.target);
  job = { ...job, running: false, ...(failure ? { error: "joined", failure, stage: "失败" } : {}) };
  state.status = { ...state.status, job, desktop_catalog_revision: state.status.desktop_catalog_revision + 1 };
};
await page.route("**/api/agent/jobs/*", (route) => job && route.request().url().endsWith(job.id) ? route.fulfill({ json: job }) : route.fallback());
await page.route("**/api/proxy", (route) => route.request().method() === "GET"
  ? route.fulfill({ json: { selected: "", sources: [{ id: "s", name: "Nodes", nodes: [{ id: "jp", name: "日本 01", protocol: "ss", server: "jp.example.test" }] }] } }) : route.fallback());
await page.route("**/api/claude-accounts*", (route) => route.fulfill({ json: { accounts, detection_status: "ready", scheduling: { mode: "balanced", switch_policy: "ask" } } }));
// A new Desktop's record, before it starts; held, the request hangs.
let makeHeld = null;
await page.route("**/api/desktop-instances", async (route) => {
  if (route.request().method() === "POST") {
    await makeHeld;
    if (!made.length) made.push({ id: madeID, number: 3, label: "待登录 Desktop", pending: true });
    return route.fulfill({ json: instances().find((item) => item.id === madeID) });
  }
  return route.fulfill({ json: { supported: true, instances: instances(), accounts: accounts.map(({ id, number, label }) => ({ id, number, label })), redirects: {} } });
});
await page.route("**/api/desktop-instances/*/*", (route) => {
  const [target, action] = new URL(route.request().url()).pathname.split("/").slice(-2);
  if (action === "vnc-credentials") return route.fulfill({ json: { native_input: false, display_scale: 1 } });
  if (action === "resize") return route.fulfill({ json: { ok: true } });
  if (action === "window") return look(route, target);
  if (route.request().method() !== "POST") return route.fallback();
  if (action === "stop") {
    running.delete(target);
    return route.fulfill({ json: { id: "stop", running: false } });
  }
  return route.fulfill({ json: begin("desktop-instance-" + action, target) });
});

await page.route("**/api/claude-desktop**", (route) => {
  const action = new URL(route.request().url()).pathname.split("/").at(-1);
  if (action === "window") return look(route, "default");
  if (action === "vnc-credentials") return route.fulfill({ json: { native_input: false, display_scale: 1 } });
  if (action === "resize") return route.fulfill({ json: { ok: true } });
  if (action === "data") return route.fulfill({ json: { data_bytes: 0, records_bytes: 0 } });
  if (action === "update" && route.request().method() === "GET") return route.fulfill({ json: { version: "1.0" } });
  if (route.request().method() === "POST") return route.fulfill({ json: begin("claude-desktop-" + action, "default") });
  return route.fulfill({ json: desktop });
});
await page.route("**/api/host-tools**", (route) => route.fulfill({ json: { directory: "/tmp/plugins", enabled: true, available: true, plugins: [plugin], catalog: [], entries: [], drafts: [], grants: [] } }));
await page.route("**/api/host-tools/icon**", (route) => route.fulfill({ contentType: "image/svg+xml",
  body: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64" rx="14" fill="#1f6feb"/><path d="M20 22l12 10-12 10M36 44h10" fill="none" stroke="#fff" stroke-width="5" stroke-linecap="round" stroke-linejoin="round"/></svg>' }));
await page.route("**/api/desktop-apps/**", (route) => {
  const action = new URL(route.request().url()).pathname.split("/").at(-1);
  // As the backend: the opening under way, or the last one that failed.
  if (action === "running") return route.fulfill({ json: { "codex-app/codex": app.running,
    openings: app.action === "start" && (app.busy || app.error) ? { "codex-app/codex": { op: app.op, state: app.busy ? "opening" : "failed" } } : {} } });
  if (action === "vnc-credentials") return route.fulfill({ json: { native_input: false, display_scale: 1 } });
  if (action === "resize") return route.fulfill({ json: { ok: true } });
  if (action === "data") return route.fulfill({ json: { data_bytes: 0, records_bytes: 0 } });
  if (action === "update" && route.request().method() === "GET") return route.fulfill({ json: { version: "1.0" } });
  if (route.request().method() !== "POST") return route.fulfill({ json: app });
  if (action !== "start") return route.fulfill({ json: begin("desktop-app-" + action, "codex-app/codex") });
  asked.push("codex:start");
  Object.assign(app, { busy: true, failed: false, op: "op-" + asked.length, action, error: "", failure: null });
  return route.fulfill({ json: { id: app.op, kind: "desktop-app-start", target: "codex-app/codex", running: true, message: "", local: true } });
});

const nav = page.getByRole("navigation", { name: tr("主导航") });
const veilIn = (pane) => pane.locator(".environment-veil");
const heading = (pane, name) => pane.getByRole("heading", { name, exact: true });
const button = (pane, name) => pane.getByRole("button", { name, exact: true });
const open = tr("打开 {0}", "").trim();
const goHome = async () => {
  await page.getByRole("button", { name: tr("首页"), exact: true }).click();
  await page.locator(".environment-summary").first().waitFor();
};
const onHome = () => page.locator(".environment-summary").first().isVisible();
const crab = (pane) => veilIn(pane).locator(".environment-veil-stage").boundingBox();
const accountsPage = async () => {
  await nav.getByRole("button", { name: tr("Claude 账号管理"), exact: true }).click();
  await page.locator("article.claude-profile").first().waitFor();
};
// The status bar's next look at the job.
const readAgain = async () => {
  await page.waitForResponse((response) => new URL(response.url()).pathname === "/api/status", { timeout: 15000 });
  await page.waitForTimeout(200);
};
// The failed job of an earlier step is followed by one that ends well.
const settled = async () => {
  job = { id: "job-done-" + asked.length, kind: "settings", running: false, stage: "", message: "" };
  state.status = { ...state.status, job };
  await readAgain();
};
// The failure is on the page and on the row, for every window alike: the
// status bar, read after its next look at the job, has neither its words nor
// the log's red dot.
const quiet = async (what) => {
  await readAgain();
  assert.equal(await page.locator(".status-message.is-fail, .status-message.is-warn, .status-log-dot").count(), 0, what + ": the status bar repeats the failure");
};
// The veil stays one element from the wait to the failure and back.
const mark = (pane) => veilIn(pane).evaluate((node) => { node.dataset.smoke = "kept"; });
const kept = async (pane, what) => assert.equal(await veilIn(pane).getAttribute("data-smoke"), "kept", what + ": the veil was drawn again");

// Every window: its page, its row and how the user opens it.
const windows = [{
  name: "browser", pane: page.locator("#desktop-pane-" + browserID), label: "#01 工作",
  waiting: tr("正在打开账号浏览器"), stopped: tr("账号浏览器未启动"),
  lead: tr("打开「{0}」的账号浏览器失败", "#01 工作"), failure: exitFailure("打开账号浏览器失败"), request: browserID + ":desktop-instance-browser",
  async open() {
    await accountsPage();
    await page.locator("article.claude-profile").filter({ hasText: "工作" }).getByRole("button", { name: tr("账号浏览器"), exact: true }).click();
  },
  // 关闭 goes back to the page it was opened from, and its row goes.
  async closed() {
    await page.locator("article.claude-profile").first().waitFor();
    assert.equal(await this.pane.count(), 0);
    assert.equal(await this.row().count(), 0, "the row of a browser that never ran stays");
  },
}, {
  name: "desktop", pane: page.locator("#desktop-pane-" + desktopID), label: "#02 实验室",
  waiting: tr("正在打开 Claude Desktop"), stopped: tr("Claude Desktop 未启动"),
  lead: tr("打开「{0}」的 Claude Desktop 失败", "#02 实验室"), failure: sessionFailure, request: desktopID + ":desktop-instance-start",
  async open() {
    await this.row().click();
    await heading(this.pane, this.stopped).waitFor();
    await button(veilIn(this.pane), open).click();
  },
  // 关闭 stays on its page, with 未启动 and 打开.
  async closed() {
    await heading(this.pane, this.stopped).waitFor();
    assert.equal(await button(veilIn(this.pane), open).isEnabled(), true);
    assert.equal(await this.row().getAttribute("aria-pressed"), "true");
  },
}];
// The default Desktop and an application: one page each, whose row has the
// same marks.
const single = (name, title, sends, request) => ({
  name, waiting: tr("正在打开 {0}", title), stopped: tr("{0} 未启动", title), lead: tr("打开 {0} 失败", title), request,
  pane: page.locator(name === "default" ? ".claude-desktop-view:not(.plugin-desktop-app)" : ".plugin-desktop-app"),
  failure: { level: "error", lead: `打开 ${title} 失败`, reason: "原因未识别", raw: "exit status 1", next: "重新打开", tools: [sends, "diagnostics"] },
  row: (value = "") => name === "default"
    ? value === "running" ? nav.getByRole("button", { name: tr("默认 Desktop"), exact: true }).filter({ hasText: "●" })
      : nav.getByRole("button", { name: tr("默认 Desktop") + (value && value !== "stopped" ? " " + tr(states[value]) : ""), exact: value !== "" })
    : nav.getByRole("button", { name: tr("打开 {0}", title) + (value && value !== "stopped" ? " " + tr(states[value]) : ""), exact: value !== "" }),
  async open() {
    await this.row().click();
    await heading(this.pane, this.stopped).waitFor();
    await button(veilIn(this.pane), open).click();
  },
  async closed() {
    await heading(this.pane, this.stopped).waitFor();
    assert.equal(await button(veilIn(this.pane), open).isEnabled(), true);
    assert.equal(await button(veilIn(this.pane), tr("管理")).count(), 1);
  },
});
const states = { working: "· 处理中", failed: "· 打开失败", running: "· 运行中", stopped: "· 未启动" };
windows.push(single("default", "Claude Desktop", "open-desktop", "default:claude-desktop-start"), single("app", "Codex", "open-app", "codex:start"));
for (const window of windows) {
  window.marked = !window.row;
  window.row ||= (value = "") => nav.locator(".account-desktop-row > .sidebar-link").filter({ hasText: window.label.slice(4) })
    .and(value ? page.getByRole("button", { name: value === "running" && window.name === "browser" ? window.label : window.label + " " + tr(states[value]), exact: true }) : page.getByRole("button"));
}

try {
  if (english) state.language = { ...state.language, language: "en", active: "en" };
  state.status = { ...state.status, local_vm_storage: true, ready: true, vm_running: true, account_desktops_supported: true, desktop_catalog_revision: 1 };
  await page.reload();
  await nav.waitFor();
  await nav.locator(".account-desktop-nav > .sidebar-link[aria-expanded=false]").click();
  await windows[1].row("stopped").waitFor();

  for (const window of windows) {
    const { name, pane } = window;
    const failed = pane.locator(".environment-veil.with-card .failure-card");
    const waits = async () => {
      await heading(pane, window.waiting).waitFor();
      assert.equal(await veilIn(pane).evaluate((node) => node.classList.contains("waiting")), true);
      assert.equal(await failed.count(), 0);
    };
    const lit = async (value) => {
      await window.row(value).waitFor();
      await eventually(async () => window.marked ? (await window.row(value).getAttribute("aria-pressed")) === "true"
        : window.row().evaluate((node) => node.parentElement.classList.contains("active")), `${name}: its row is not lit while ${value}`);
    };

    // At once: the page under its veil, and the row, lit.
    await window.open();
    await waits();
    await lit("working");
    await eventually(() => asked.at(-1) === window.request, `${name}: ${asked}`);
    assert.equal(await page.locator(".notice").count(), 0);
    await mark(pane);
    const at = await crab(pane);
    await shot(name + "-waits");

    // It fails: the card takes the place of the title and the dots.
    await end(window.failure);
    await failed.waitFor();
    await lit("failed");
    await kept(pane, name);
    assert.equal(await window.row("failed").locator(".status-icon[data-state=fail]").count(), 1);
    assert.equal(await veilIn(pane).getByRole("heading").count(), 0, `${name}: the card leaves the title`);
    assert.equal(await page.locator(".notice").count(), 0, `${name}: the failure is said in the corner too`);
    assert.equal(await page.locator(".connection-banner, .desktop-failure").count(), 0);
    assert.ok((await failed.locator(".failure-card-lead b").textContent()).startsWith(window.lead), await failed.textContent());
    assert.ok((await failed.locator(".failure-card-next").textContent()).length > 4);
    assert.equal(await veilIn(pane).evaluate((node) => node.classList.contains("resting")), true, `${name}: the crab still works`);
    await page.waitForTimeout(350);
    const now = await crab(pane), card = await failed.boundingBox(), screen = await veilIn(pane).boundingBox();
    assert.ok(Math.abs(now.y - at.y) < 1 && Math.abs(now.x - at.x) < 1, `${name}: the crab moved from ${at.y} to ${now.y}`);
    assert.ok(card.width >= 620 && card.width <= 680, `${name}: the card is ${card.width} wide`);
    assert.ok(Math.abs(card.x + card.width / 2 - (screen.x + screen.width / 2)) < 1, `${name}: the card is off the middle`);
    // The crab keeps its place, so each line more of a longer text puts the
    // two a little lower: up to four lines stay near the middle.
    const middle = (now.y + card.y + card.height) / 2 - (screen.y + screen.height / 2);
    assert.ok(Math.abs(middle) < 45, `${name}: the crab and the card sit ${middle}px off the middle`);
    await eventually(() => button(failed, tr("重新打开")).isEnabled(), `${name}: 重新打开 waits for nothing`);
    await quiet(name);
    await shot(name + "-failed");

    // 重新打开: the card goes, the same page waits.
    await button(failed, tr("重新打开")).click();
    await waits();
    await lit("working");
    await kept(pane, name + " again");

    // The user leaves meanwhile: it fails, and they stay where they are.
    await goHome();
    await end(window.failure);
    await window.row("failed").waitFor();
    await quiet(name + " from home");
    assert.equal(await onHome(), true, `${name}: the failure pulled the user back`);
    assert.equal(await page.locator(".failure-card").count(), 0, `${name}: home repeats the failure`);
    if (name === "browser" || name === "app") await shot(name === "app" ? "app-row-failed" : "row-failed");
    // Its row leads to the card; a folded list says it on its header.
    if (name === "desktop" || name === "default") {
      const header = nav.locator(".account-desktop-nav > .sidebar-link");
      await header.click();
      await header.locator(".status-icon[data-state=fail]").waitFor();
      await header.click();
    }
    await window.row("failed").click();
    await failed.waitFor();
    await button(failed, tr("关闭")).click();
    await failed.waitFor({ state: "detached" });
    await window.closed();
    assert.equal(await window.row("failed").count(), 0, `${name}: the mark outlives the card`);

    // Again, and back to the veil by its row while it waits.
    await window.open();
    await waits();
    await goHome();
    await window.row("working").click();
    await waits();
    // It opens while the user is away: no page changes, the row says it runs.
    await goHome();
    await end();
    await window.row("running").waitFor();
    assert.equal(await onHome(), true, `${name}: the success pulled the user back`);
    await window.row("running").click();
    await pane.locator(".remote-canvas").waitFor();
    assert.equal(await pane.locator(".desktop-not-started").count(), 0);
  }

  // In view, the picture follows the wait without a step by 未启动, and no
  // veil draws its cage again.
  const [first, second, main, plugged] = windows;
  await page.evaluate(() => {
    window.veils = [];
    const look = () => document.querySelectorAll(".environment-veil").forEach((node) => {
      const at = node.querySelector(".environment-veil-stage").getBoundingClientRect();
      if (at.height) window.veils.push({ title: node.querySelector("h2")?.textContent || "", continued: node.classList.contains("continued"), y: Math.round(at.y) });
    });
    new MutationObserver(look).observe(document.body, { subtree: true, childList: true, attributes: true, attributeFilter: ["class"] });
  });
  for (const window of [second, main, plugged]) {
    await goHome();
    running.delete(desktopID);
    desktop.running = app.running = false;
    state.status = { ...state.status, desktop_catalog_revision: state.status.desktop_catalog_revision + 1 };
    await second.row("stopped").waitFor();
    await window.open();
    await heading(window.pane, window.waiting).waitFor();
    await page.waitForTimeout(300);
    await page.evaluate(() => { window.veils = []; });
    await end();
    await window.pane.locator(".remote-canvas").waitFor();
    await page.waitForTimeout(600);
    const veils = await page.evaluate(() => window.veils);
    assert.ok(veils.length, window.name + ": no veil was seen");
    assert.ok(!veils.some((veil) => veil.title === window.stopped), window.name + ": 未启动 flashed on the way to the picture");
    assert.ok(veils.filter((veil) => veil.title !== window.waiting).every((veil) => veil.continued), `${window.name}: a veil drew its cage again: ${JSON.stringify(veils)}`);
    assert.equal(new Set(veils.map((veil) => veil.y)).size, 1, `${window.name}: the crab moved: ${JSON.stringify(veils)}`);
  }
  running.add(desktopID);
  desktop.running = true;
  state.status = { ...state.status, desktop_catalog_revision: state.status.desktop_catalog_revision + 1 };
  await second.row("running").waitFor();

  // A request fails while the picture runs: the card is at the top of the
  // page, off the picture, and 关闭 leaves the page as it is.
  await first.row("running").click();
  await revealDesktopTitleBar(page, first.pane);
  await first.pane.locator(".account-browser-actions > button").first().click();
  await page.locator(".account-browser-menu").getByRole("menuitem", { name: tr("查询出口 IP"), exact: true }).click();
  await eventually(() => asked.at(-1) === browserID + ":desktop-instance-browser-ip", "the exit's page was not asked for");
  assert.equal(await first.pane.locator(".desktop-not-started").count(), 0, "a running browser went under the veil");
  await end(exitFailure("打开账号浏览器失败"));
  running.add(browserID);
  const top = first.pane.locator(".desktop-failure .failure-card.compact");
  await top.waitFor();
  await page.waitForTimeout(350);
  const [cardBox, pictureBox] = [await top.boundingBox(), await first.pane.locator(".account-desktop-screen").boundingBox()];
  assert.ok(cardBox.y + cardBox.height <= pictureBox.y + 1, "the card covers the picture");
  await shot("browser-failed-while-running");
  await button(top, tr("关闭")).click();
  await top.waitFor({ state: "detached" });
  await first.row("running").waitFor();

  // Desktop beside its account's browser, which can cover it: 打开 ▾ and the
  // account's card ask for Desktop while it runs, over its picture. Its row
  // only shows the page, and so does the card of one without a browser.
  const shares = async (value) => {
    besideBrowser = value;
    state.status = { ...state.status, desktop_catalog_revision: state.status.desktop_catalog_revision + 1 };
    await readAgain();
  };
  const cardButton = () => page.locator("article.claude-profile").filter({ hasText: "实验室" }).getByRole("button", { name: "Claude Desktop", exact: true });
  const picture = second.pane.locator(".remote-canvas");
  await settled();
  await shares(true);
  let sent = asked.length;
  await second.row("running").click();
  await picture.waitFor();
  await picture.evaluate((node) => { node.dataset.smoke = "kept"; });
  const forward = async () => {
    await revealDesktopTitleBar(page, second.pane);
    await second.pane.locator(".account-browser-actions > button").first().click();
    const menu = page.locator(".account-browser-menu");
    assert.deepEqual(await menu.getByRole("menuitem").allTextContents(), ["浏览器窗口", "查询出口 IP", "claude.ai", "Claude Desktop"].map((name) => tr(name)));
    await shot("desktop-beside-browser-menu");
    await menu.getByRole("menuitem", { name: "Claude Desktop", exact: true }).click();
    sent++;
    await eventually(() => asked.length === sent && asked.at(-1) === second.request, `Desktop was not asked for: ${asked}`);
    assert.equal(await second.pane.locator(".desktop-not-started").count(), 0, "a running Desktop went under the veil");
  };
  assert.equal(asked.length, sent, "the row asked for Desktop");
  await forward();
  await end();
  await readAgain();
  await forward();
  await end({ level: "error", lead: "打开 Claude Desktop 失败", reason: "原因是窗口 3 秒内没有切到前面", account: { number: 2, label: "实验室" },
    next: "重新打开；仍失败时导出诊断包", tools: ["diagnostics", "log"] });
  const behind = second.pane.locator(".desktop-failure .failure-card.compact");
  await behind.waitFor();
  assert.ok((await behind.textContent()).includes(tr("原因是窗口 3 秒内没有切到前面")), await behind.textContent());
  await shot("desktop-stays-behind");
  await eventually(() => button(behind, tr("重新打开")).isEnabled(), "重新打开 waits for nothing");
  await button(behind, tr("重新打开")).click();
  await behind.waitFor({ state: "detached" });
  await end();
  sent++;
  assert.equal(asked.length, sent);
  assert.equal(await picture.getAttribute("data-smoke"), "kept", "the picture was drawn again");
  await readAgain();
  await accountsPage();
  await cardButton().click();
  await picture.waitFor();
  await eventually(() => asked.length === sent + 1 && asked.at(-1) === second.request, `the card did not ask for Desktop: ${asked}`);
  await end();
  await readAgain();
  await shares(false);
  await accountsPage();
  await cardButton().click();
  await picture.waitFor();
  await page.waitForTimeout(300);
  assert.equal(asked.length, sent + 1, "a Desktop without a browser was asked for");

  // Desktop closed its window and runs on, over an empty picture: its row, on
  // its own page too, and its account's card bring the window back. While the
  // window is there they only look, and nothing on the page changes.
  await readAgain();
  const noWindow = { level: "error", lead: "打开 Claude Desktop 失败", reason: "原因是 Claude Desktop 在运行，但 10 秒内没有显示窗口",
    next: "关闭此 Desktop 后重新打开", tools: ["diagnostics", "log"] };
  for (const [window, target] of [[second, desktopID], [main, "default"]]) {
    const { name, pane } = window, canvas = pane.locator(".remote-canvas"), failure = pane.locator(".desktop-failure .failure-card.compact");
    // At least one look for the click, and what it leads to.
    const click = async (press, brings) => {
      const looks = looked.length, before = asked.length;
      await press();
      await eventually(() => looked.length > looks && looked.at(-1) === target, `${name}: nobody looked for its window`);
      if (brings) await eventually(() => asked.length === before + 1 && asked.at(-1) === window.request, `${name}: the window was not asked for: ${asked.slice(before)}`);
      else await page.waitForTimeout(400);
      assert.equal(asked.length, before + (brings ? 1 : 0), `${name}: ${asked.slice(before)}`);
    };
    const row = () => window.row("running").click();
    await goHome();
    await click(row, false);
    await canvas.waitFor();
    await canvas.evaluate((node) => { node.dataset.smoke = "kept"; });
    await click(row, false);
    assert.equal(await pane.locator(".desktop-not-started, .desktop-failure").count(), 0, `${name}: its page changed`);
    hidden.add(target);
    await click(() => window.row("running").click(), true);
    await window.row("working").waitFor();
    await shot(name + "-window-comes-back");
    await end();
    await window.row("running").waitFor();
    await pane.locator(".desktop-not-started").waitFor({ state: "detached" });
    assert.equal(await failure.count(), 0);
    // It does not come: the card is above the picture.
    hidden.add(target);
    await click(row, true);
    await end(name === "desktop" ? { ...noWindow, account: { number: 2, label: "实验室" } } : noWindow);
    await failure.waitFor();
    assert.ok((await failure.textContent()).includes(tr(noWindow.reason)), await failure.textContent());
    await shot(name + "-window-stays-away");
    await eventually(() => button(failure, tr("重新打开")).isEnabled(), `${name}: 重新打开 waits for nothing`);
    const before = asked.length;
    await button(failure, tr("重新打开")).click();
    await eventually(() => asked.length === before + 1 && asked.at(-1) === window.request, `${name}: 重新打开 asked for ${asked.slice(before)}`);
    await failure.waitFor({ state: "detached" });
    await end();
    await window.row("running").waitFor();
    // From another page: only the click there, and only while it is hidden.
    await goHome();
    hidden.add(target);
    await click(row, true);
    await end();
    await window.row("running").waitFor();
    assert.equal(await canvas.count(), 1);
    if (name !== "desktop") continue;
    hidden.add(target);
    await accountsPage();
    await click(() => cardButton().click(), true);
    await end();
    await window.row("running").waitFor();
  }
  await readAgain();

  // An update fails while the default Desktop, then the application, runs on.
  const timedOut = (title, tool) => ({ level: "error", lead: `更新 ${title} 失败`, reason: `原因是下载并更新 ${title} 时连接超时`,
    next: "换一个节点后重试", tools: ["settings:network", tool] });
  for (const [window, kind, target, failure] of [[main, "claude-desktop-update", "default", timedOut("Claude Desktop", "update-desktop")],
    [plugged, "desktop-app-update", "codex-app/codex", timedOut("Codex", "update-app")]]) {
    await window.row().click();
    await window.pane.locator(".remote-canvas").waitFor();
    begin(kind, target);
    await heading(window.pane, tr("正在更新 {0}", window === main ? "Claude Desktop" : "Codex")).waitFor();
    await end(failure);
    const above = window.pane.locator(".desktop-failure .failure-card.compact");
    await above.waitFor();
    await window.pane.locator(".remote-canvas").waitFor();
    await page.waitForTimeout(350);
    const [cardBox, screenBox] = [await above.boundingBox(), await window.pane.locator(".desktop-screen").boundingBox()];
    assert.ok(cardBox.y + cardBox.height <= screenBox.y + 1, window.name + ": the card covers the picture");
    assert.equal(await window.pane.locator(".with-card").count(), 0);
    await shot(window.name + "-update-failed-while-running");
    await button(above, tr("关闭")).click();
    await above.waitFor({ state: "detached" });
    await window.pane.locator(".remote-canvas").waitFor();
  }

  await settled();

  // A run that ends by itself: its page names the cause, and 关闭 leaves
  // 未启动, also after leaving the page, until another run ends so.
  for (const [window, own, reason, lead, why] of [[main, desktop, { failure_reason: "oom-kill", memory_mib: 4096 }, tr("{0} 已被系统关闭", "Claude Desktop"), tr("原因是环境内存不足（共 {0}）", "4.0 GB")],
    [plugged, app, { failure_reason: "exit-code", failure_status: 133 }, tr("{0} 意外退出", "Codex"), tr("原因是程序被信号 {0} 结束", 5)]]) {
    Object.assign(own, { running: false, failed: true, failure_id: "run1", ...reason, ...(own === app ? { busy: false, error: "", failure: null } : {}) });
    await goHome();
    await window.row().click();
    const ended = window.pane.locator(".environment-veil.with-card .failure-card");
    await ended.waitFor();
    const said = await ended.locator(".failure-card-lead").textContent();
    assert.ok(said.startsWith(lead) && said.includes(why), said);
    await shot(window.name + "-ended");
    await button(ended, tr("关闭")).click();
    await window.closed();
    await goHome();
    await window.row().click();
    await window.closed();
    assert.equal(await ended.count(), 0, window.name + ": a closed card came back");
    own.failure_id = "run2";
    await ended.waitFor();
    await button(ended, tr("重新打开")).click();
    await heading(window.pane, window.waiting).waitFor();
    Object.assign(own, { failed: false });
    await end();
    await window.pane.locator(".remote-canvas").waitFor();
    assert.equal(await window.pane.locator(".failure-card").count(), 0);
  }

  // The same of an account's browser and a numbered Desktop, which the list
  // of the windows names: their rows are marked too, also while the user is
  // elsewhere.
  states.ended = "· 意外退出";
  const changed = () => { state.status = { ...state.status, desktop_catalog_revision: state.status.desktop_catalog_revision + 1 }; };
  const endsItself = (id, crash) => { running.delete(id); crashes[id] = crash; changed(); };
  for (const [window, id, crash, lead, why, tools] of [
    [first, browserID, { failure_reason: "signal", failure_status: 11, browser: true }, tr("「{0}」的账号浏览器意外退出", first.label), tr("原因是程序被信号 {0} 结束", 11), ["重新打开", "导出诊断包", "操作日志"]],
    [second, desktopID, { failure_reason: "exit-code", failure_status: 137 }, tr("「{0}」的 Claude Desktop 意外退出", second.label), tr("原因是程序被信号 {0} 结束", 9), ["重新打开", "导出诊断包", "操作日志"]],
    [second, desktopID, { failure_reason: "oom-kill", memory_mib: 4096 }, tr("「{0}」的 Claude Desktop 已被系统关闭", second.label), tr("原因是环境内存不足（共 {0}）", "4.0 GB"), ["计算资源", "重新打开"]],
  ]) {
    const ended = window.pane.locator(".environment-veil.with-card .failure-card");
    await window.row("running").click();
    await window.pane.locator(".remote-canvas").waitFor();
    endsItself(id, { ...crash, failure_id: crash.failure_reason + "-1" });
    await ended.waitFor();
    await window.row("ended").locator(".status-icon[data-state=fail]").waitFor();
    const said = await ended.locator(".failure-card-lead").textContent();
    assert.ok(said.startsWith(lead) && said.includes(why), said);
    assert.deepEqual(await ended.locator(".failure-card-tools button").allTextContents(), [...tools, "关闭"].map((name) => tr(name)));
    await shot(`${window.name}-ended-${crash.failure_reason}`);
    // 关闭 leaves its page with 未启动, also after leaving it, until another
    // run ends so.
    await button(ended, tr("关闭")).click();
    await heading(window.pane, window.stopped).waitFor();
    assert.equal(await window.row("ended").count(), 0, window.name + ": the mark outlives the card");
    await goHome();
    endsItself(id, { ...crash, failure_id: crash.failure_reason + "-2" });
    await window.row("ended").waitFor();
    assert.equal(await onHome(), true, window.name + ": the end of a run pulled the user away");
    await window.row("ended").click();
    await ended.waitFor();
    await eventually(() => button(ended, tr("重新打开")).isEnabled(), window.name + ": 重新打开 waits for nothing");
    await button(ended, tr("重新打开")).click();
    await heading(window.pane, window.waiting).waitFor();
    await eventually(() => asked.at(-1) === window.request, `${window.name}: ${asked}`);
    delete crashes[id];
    await end();
    await window.pane.locator(".remote-canvas").waitFor();
    assert.equal(await window.pane.locator(".failure-card").count(), 0);
  }

  // An install that fails: the same place, over 下载并安装.
  Object.assign(app, { running: false, installed: false });
  await goHome();
  await plugged.row().click();
  await button(plugged.pane, tr("下载并安装")).click();
  await page.getByRole("dialog").getByRole("button", { name: tr("下载并安装"), exact: true }).click();
  await heading(plugged.pane, tr("正在安装 {0}", "Codex")).waitFor();
  await end({ ...timedOut("Codex", "install-app"), lead: "安装 Codex 失败", reason: "原因是下载并安装 Codex 时连接超时" });
  const install = plugged.pane.locator(".environment-veil.with-card .failure-card");
  await install.waitFor();
  await button(install, tr("安装 {0}", "Codex")).waitFor();
  await button(install, tr("关闭")).click();
  await button(plugged.pane, tr("下载并安装")).waitFor();

  await settled();

  // A split: the right half waits and fails on its own.
  await first.row("running").click();
  running.delete(desktopID);
  state.status = { ...state.status, desktop_catalog_revision: state.status.desktop_catalog_revision + 1 };
  await second.row("stopped").waitFor();
  await splitDesktopRight(page, first.pane, second.label, tr("向右拆分"));
  await heading(second.pane, second.stopped).waitFor();
  const left = await first.pane.boundingBox();
  await first.pane.locator(".remote-canvas").evaluate((node) => { node.dataset.smoke = "kept"; });
  await button(veilIn(second.pane), open).click();
  await heading(second.pane, second.waiting).waitFor();
  await shot("split-waits");
  await end(sessionFailure);
  const half = second.pane.locator(".environment-veil.with-card .failure-card");
  await half.waitFor();
  assert.deepEqual(await first.pane.boundingBox(), left, "the other half moved");
  assert.equal(await first.pane.locator(".remote-canvas").getAttribute("data-smoke"), "kept", "the other half was drawn again");
  assert.equal(await first.pane.locator(".failure-card").count(), 0);
  const [halfCard, halfPane] = [await half.boundingBox(), await second.pane.boundingBox()];
  assert.ok(halfCard.x >= halfPane.x && halfCard.x + halfCard.width <= halfPane.x + halfPane.width, "the card leaves its half");
  await eventually(() => button(half, tr("重新打开")).isEnabled(), "the half's 重新打开 waits for nothing");
  // Its buttons are on one line, 关闭 at the end; where they take two, 关闭 is
  // on the first.
  const lines = async (card) => {
    const tops = await card.locator(".failure-card-tools button").evaluateAll((all) => all.map((node) => Math.round(node.getBoundingClientRect().top)));
    assert.equal(tops.at(-1), tops[0], "关闭 is not on the first line");
    const box = await card.boundingBox(), last = await button(card, tr("关闭")).boundingBox();
    assert.ok(last.x + last.width <= box.x + box.width, "关闭 leaves the card");
    return new Set(tops).size;
  };
  const count = await lines(half);
  if (!english) assert.equal(count, 1, "the buttons take two lines");
  await quiet("split");
  await shot("split-failed");
  // The same with one button more, on the veil and over a picture.
  await button(half, tr("重新打开")).click();
  await heading(second.pane, second.waiting).waitFor();
  await end({ ...exitFailure("打开 Claude Desktop 失败"), account: sessionFailure.account });
  await half.waitFor();
  assert.equal(await half.locator(".failure-card-tools button").count(), 5);
  const five = await lines(half);
  if (!english) assert.equal(five, 1, "five buttons take two lines");
  await revealDesktopTitleBar(page, first.pane);
  await first.pane.locator(".account-browser-actions > button").first().click();
  await page.locator(".account-browser-menu").getByRole("menuitem", { name: tr("查询出口 IP"), exact: true }).click();
  await eventually(() => asked.at(-1) === browserID + ":desktop-instance-browser-ip", "the exit's page was not asked for");
  await end(exitFailure("打开账号浏览器失败"));
  const over = first.pane.locator(".desktop-failure .failure-card.compact");
  await over.waitFor();
  const above = await lines(over);
  if (!english) assert.equal(above, 1, "five buttons over a picture take two lines");
  await shot("split-failed-both");
  await button(over, tr("关闭")).click();
  await over.waitFor({ state: "detached" });
  await button(half, tr("关闭")).click();
  await heading(second.pane, second.stopped).waitFor();
  assert.equal(await page.locator("[id^=desktop-pane-]").count(), 2, "关闭 left the split");

  // A small window: the whole card can be reached, its buttons included.
  await button(veilIn(second.pane), open).click();
  await end(sessionFailure);
  await half.waitFor();
  await second.row("failed").waitFor();
  // Alone again: 退出分屏 keeps the browser.
  await revealDesktopTitleBar(page, first.pane);
  await first.pane.getByRole("button", { name: tr("退出分屏"), exact: true }).click();
  await second.pane.waitFor({ state: "detached" });
  await page.setViewportSize({ width: 900, height: 600 });
  await goHome();
  await accountsPage();
  running.delete(browserID);
  state.status = { ...state.status, desktop_catalog_revision: state.status.desktop_catalog_revision + 1 };
  await first.row("running").waitFor({ state: "detached" });
  for (const height of [600, 320]) {
    await page.setViewportSize({ width: 900, height });
    await first.open();
    await end(exitFailure("打开账号浏览器失败"));
    const card = first.pane.locator(".environment-veil.with-card .failure-card");
    await card.waitFor();
    const last = button(card, tr("关闭"));
    await last.scrollIntoViewIfNeeded();
    const [box, view] = [await last.boundingBox(), await veilIn(first.pane).boundingBox()];
    assert.ok(box.y >= view.y && box.y + box.height <= view.y + view.height + 1, `${height}: 关闭 is cut off`);
    assert.ok(await veilIn(first.pane).evaluate((node) => node.scrollWidth <= node.clientWidth), `${height}: the page scrolls sideways`);
    if (height === 600) {
      await veilIn(first.pane).evaluate((node) => { node.scrollTop = 0; });
      await shot("browser-failed-900x600");
    }
    await last.click();
    await card.waitFor({ state: "detached" });
  }
  await page.setViewportSize({ width: 1280, height: 860 });

  // A new Desktop has its row and its page before the controller has made its
  // record, and keeps both when it has.
  let letMake;
  makeHeld = new Promise((resolve) => { letMake = resolve; });
  await nav.getByRole("button", { name: tr("新建 Desktop"), exact: true }).click();
  await nav.getByRole("button", { name: tr("打开 Desktop"), exact: true }).click();
  const fresh = page.locator("[id^=desktop-pane-]");
  await heading(fresh, tr("正在打开 Claude Desktop")).waitFor();
  const freshRow = nav.locator(".account-desktop-row").filter({ hasText: tr("待登录 Desktop") });
  await freshRow.waitFor();
  assert.equal(await freshRow.locator("button[aria-pressed=true]").count(), 1);
  await nav.locator(".desktop-create-fields").waitFor({ state: "detached" });
  await mark(fresh);
  letMake();
  await page.locator("#desktop-pane-" + madeID).waitFor();
  await kept(fresh, "a new Desktop");
  await end(sessionFailure);
  await fresh.locator(".failure-card").waitFor();
  // Asked again, the same Desktop starts: no second one is made.
  await button(fresh, tr("重新打开")).click();
  await end();
  await page.locator(`#desktop-pane-${madeID} .desktop-not-started`).waitFor({ state: "detached" });
  assert.equal(await freshRow.count(), 1);
  assert.deepEqual(asked.slice(-2), Array(2).fill(madeID + ":desktop-instance-start"));
  assert.deepEqual(errors, []);
  console.log("window opening smoke: PASS");
} catch (error) {
  if (shots) await page.screenshot({ path: `${shots}/error.png` }).catch(() => {});
  throw error;
} finally {
  await browser.close();
}
