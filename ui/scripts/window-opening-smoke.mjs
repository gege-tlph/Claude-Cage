import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createWorkbench, revealDesktopTitleBar, splitDesktopRight } from "./workbench-fixture.mjs";

// Opening a window: an account's browser and a numbered Desktop go the same
// way. Its page and its row in the sidebar show at once, waiting under the
// veil; the picture or the failure's card then takes the same place. 重新打开
// waits there again, 关闭 goes back (a browser) or leaves 未启动 (a Desktop),
// and a user who left meanwhile is not brought back: the row says what became
// of it. A failure while the picture still runs stays at the top of the page.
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
const instances = () => [
  { id: "default", number: 0, label: "默认 Desktop" },
  { id: browserID, account_id: browserID, number: 1, label: "工作", browser_profile: true, browser_standalone: true, browser_only: true, account_bound: true, dedicated: true, proxy_node_id: "jp" },
  { id: desktopID, account_id: desktopID, number: 2, label: "实验室" },
  ...made,
].map((entry) => ({ ...entry, running: running.has(entry.id), browser_running: Boolean(entry.browser_profile) && running.has(entry.id), generation: 1 }));

const exitFailure = (lead) => ({ level: "error", lead, reason: "原因是所选节点没有通过出口检查：出口位于中国大陆", subject: "日本 01",
  account: { number: 1, label: "工作" }, next: "在「网络与代理」查看该节点，或在账号设置里换一个出口", tools: ["account-exit", "settings:network", "log"], target: browserID });
const sessionFailure = { level: "error", lead: "打开 Claude Desktop 失败", reason: "原因是环境的桌面会话没有启动", account: { number: 2, label: "实验室" },
  next: "重启环境", tools: ["restart", "diagnostics"] };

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

// The one job of the backend: it ends when the test says so.
let job = null;
const asked = [];
const begin = (kind, target) => {
  job = { id: "job-" + (asked.length + 1), kind, target, running: true, stage: "", message: "" };
  asked.push(target + ":" + kind);
  state.status = { ...state.status, job };
  return job;
};
const end = async (failure = null) => {
  await eventually(() => job?.running, "no job to end");
  if (!failure) running.add(job.target);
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
  if (route.request().method() !== "POST") return route.fallback();
  if (action === "stop") {
    running.delete(target);
    return route.fulfill({ json: { id: "stop", running: false } });
  }
  return route.fulfill({ json: begin("desktop-instance-" + action, target) });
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
const states = { working: "· 处理中", failed: "· 打开失败", running: "· 运行中", stopped: "· 未启动" };
for (const window of windows) {
  window.row = (value = "") => nav.locator(".account-desktop-row > .sidebar-link").filter({ hasText: window.label.slice(4) })
    .and(value ? page.getByRole("button", { name: value === "running" && window.name === "browser" ? window.label : window.label + " " + tr(states[value]), exact: true }) : page.getByRole("button"));
}

try {
  if (english) state.language = { ...state.language, language: "en", active: "en" };
  state.status = { ...state.status, ready: true, vm_running: true, account_desktops_supported: true, desktop_catalog_revision: 1 };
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
      await eventually(async () => (await window.row(value).getAttribute("aria-pressed")) === "true", `${name}: its row is not lit while ${value}`);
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
    assert.equal(await onHome(), true, `${name}: the failure pulled the user back`);
    assert.equal(await page.locator(".failure-card").count(), 0, `${name}: home repeats the failure`);
    if (name === "browser") await shot("row-failed");
    // Its row leads to the card; a folded list says it on its header.
    if (name === "desktop") {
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
  const [first, second] = windows;
  running.delete(desktopID);
  state.status = { ...state.status, desktop_catalog_revision: state.status.desktop_catalog_revision + 1 };
  await second.row("stopped").waitFor();
  await second.open();
  await heading(second.pane, second.waiting).waitFor();
  await page.evaluate(() => {
    window.veils = [];
    const look = () => document.querySelectorAll("[id^=desktop-pane-] .environment-veil").forEach((node) => {
      const at = node.querySelector(".environment-veil-stage").getBoundingClientRect();
      window.veils.push({ title: node.querySelector("h2")?.textContent || "", continued: node.classList.contains("continued"), first: node.dataset.first ||= String(window.veils.length), y: Math.round(at.y) });
    });
    look();
    new MutationObserver(look).observe(document.body, { subtree: true, childList: true, attributes: true, attributeFilter: ["class"] });
  });
  await end();
  await second.row("running").waitFor();
  await page.waitForTimeout(600);
  const veils = await page.evaluate(() => window.veils);
  assert.ok(!veils.some((veil) => veil.title === second.stopped), "未启动 flashed on the way to the picture");
  assert.ok(veils.filter((veil) => veil.title !== second.waiting).every((veil) => veil.continued), "a veil drew its cage again: " + JSON.stringify(veils));
  assert.equal(new Set(veils.map((veil) => veil.y)).size, 1, "the crab moved: " + JSON.stringify(veils));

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
  const [cardBox, pictureBox] = [await top.boundingBox(), await first.pane.locator(".account-desktop-screen").boundingBox()];
  assert.ok(cardBox.y + cardBox.height <= pictureBox.y + 1, "the card covers the picture");
  await shot("browser-failed-while-running");
  await button(top, tr("关闭")).click();
  await top.waitFor({ state: "detached" });
  await first.row("running").waitFor();

  // A split: the right half waits and fails on its own.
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
  await shot("split-failed");
  await button(half, tr("重新打开")).click();
  await heading(second.pane, second.waiting).waitFor();
  await end(sessionFailure);
  await half.waitFor();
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
  assert.equal(await nav.locator(".desktop-create-fields").count(), 0);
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
