// The environment's network closes by itself, is checked again and opens: one
// look on every page from the closure to the reopening. The states follow each
// other as the backend goes through them (internal/workbench
// network_interruption.go, network_recovery.go recoverNetwork and
// finishNetworkRecovery, safety.go runSafetyCheck, jobs.go finishLocked; for
// another network adapter proxy_interface.go applyProxyInterfaceObservation
// and rebindProxyInterface, proxy.go applyProxy).
// CAGE_SHOTS=<folder> saves screenshots there; ONLY=<text> runs the cases
// whose name holds it; CAGE_SMOKE_PARALLEL: how many at a time (2).
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { createWorkbench } from "./workbench-fixture.mjs";

const shots = process.env.CAGE_SHOTS;
if (shots) await fs.mkdir(shots, { recursive: true });
const workspace = "/Users/shihao/.claude-cage-workspace";
// What the gate closes for when its lease ran out (internal/cage gate.go).
const REASON = "检查或监测授权已到期";
const REBOUND = "物理网卡已变化，正在重新绑定代理并检查出口";
const LONG = "宿主出口采样失败：原因是连接所选节点超时（端口没有应答）。解决建议：检查本机网络，或换一个节点。";
const iso = (seconds) => new Date(Date.now() + seconds * 1000).toISOString();
const time = (value, options) => new Date(value).toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit", ...options });
const FAILURE = { level: "error", lead: "联网检查未通过", reason: "原因是本次采样超时，未取得出口地址", next: "换一个节点", tools: ["recheck", "settings:network"] };
let jobs = 0;
const gate = (status, mode, reason = "") => { status.safety = { ...status.safety, gate: { mode, reason, until: iso(mode === "closed" ? -1 : 120) } }; };
const waits = (status, seconds) => ({ recovery_status: `自动重检将在 ${seconds} 秒后尝试`, next: iso(seconds) });
const backend = {
  opens(status) {
    gate(status, "open");
    delete status.network_interruption;
    if (status.job.running) status.job = { ...status.job, running: false, message: "已完成", stage: "" };
  },
  // The monitor's own closure, which it checks again after 15 seconds.
  closes(status) {
    gate(status, "closed", REASON);
    status.network_interruption = { reason: REASON, closed_at: iso(0), ...waits(status, 15) };
  },
  queues(status, kind = "network-recovery") {
    status.job = { id: "check-" + ++jobs, kind, running: true, message: "正在准备…", stage: kind === "safety" ? "检查联网条件" : "恢复联网" };
    const { recovery_status, next, ...kept } = status.network_interruption;
    status.network_interruption = kind === "safety" ? kept : { ...kept, recovery_status: "正在执行自动完整重检，通过后恢复联网" };
  },
  checks(status) {
    status.job = { ...status.job, message: "正在重新检查环境与出口，通过后自动恢复联网…", stage: "检查网络" };
    gate(status, "checking");
  },
  fails(status, seconds = 30) {
    const manual = status.job.kind === "safety";
    status.job = { ...status.job, running: false, message: manual ? "检查联网条件失败" : "恢复联网失败", stage: manual ? "检查联网条件失败" : "恢复联网失败",
      error: "联网检查未通过，原因是本次采样超时，未取得出口地址。解决建议：换一个节点", failure: FAILURE };
    gate(status, "closed", "本次采样超时");
    const { reason, closed_at } = status.network_interruption;
    // A check by hand that failed leaves no other on its way.
    status.network_interruption = { reason, closed_at, last_checked_at: iso(0), last_error: "本次采样超时", ...(manual ? {} : waits(status, seconds)) };
  },
  // Another network adapter: the gate is closed and the job queued at once.
  // It applies the node in use again, which closes the gate twice more, and
  // checks. The record of the closure goes on through it.
  rebinds(status) {
    gate(status, "closed", REBOUND);
    const { reason = REBOUND, closed_at = iso(0), last_error, last_checked_at } = status.network_interruption || {};
    status.network_interruption = { reason, closed_at, ...(last_error && { last_error, last_checked_at }) };
    status.job = { id: "net-" + ++jobs, kind: "proxy-network", running: true, message: "正在准备…", stage: "恢复代理连接" };
  },
  binds(status) { status.job = { ...status.job, message: "正在识别物理网卡并重新绑定代理…", stage: "绑定网卡" }; },
  applies(status) {
    gate(status, "closed", "代理节点已变更，等待重新检查");
    status.job = { ...status.job, message: "节点已应用，正在重新检查环境出口…", stage: "检查出口" };
  },
  rebindFails(status, seconds = 15) {
    status.job = { ...status.job, running: false, message: "恢复代理连接失败", stage: "恢复代理连接失败",
      error: "代理节点已保存，外网尚未恢复；请重新检查联网条件：恢复联网失败，原因是等待响应超时。解决建议：请重新检测；仍失败时导出诊断包。" };
    gate(status, "closed", "等待响应超时");
    status.network_interruption = { ...status.network_interruption, last_checked_at: iso(0), last_error: status.job.error, next: iso(seconds) };
  },
  pauses(status) {
    Object.assign(status, { network_paused: true, network_paused_at: iso(0) });
    gate(status, "closed", "已手动暂停外网；离线终端和文件仍可使用");
    delete status.network_interruption;
  },
};

const cases = [], failures = [];
const run = (name, options, scenario) => { if (!process.env.ONLY || name.includes(process.env.ONLY)) cases.push([name, options, scenario]); };
async function play([name, { lang = "zh-CN", scheme = "light", width = 1280, forced = false, prepare }, scenario]) {
  const tray = [];
  const { browser, page, state, errors } = await createWorkbench({
    viewport: { width, height: 820 },
    clientContext: { mode: "local", connection_id: "local", client_platform: "windows", server_platform: "windows", connection: { state: "disconnected" } },
    nativeRequest: async ({ action, connection_id, ...said }) => { if (action === "trayState") tray.push(said); return null; },
    cliRequest: async (route, path) => route.fulfill({ json: { sessions: path === "/cli/sessions" ? [
      { id: "12345678-1234-4321-aaaa-123456789001", workspace, title: "整理发布说明", updated_at: iso(-600), revision: 1 },
    ] : [], notice: "" } }),
    async beforeNavigate(page, state) {
      page.setDefaultTimeout(10000);
      await page.emulateMedia({ colorScheme: scheme, forcedColors: forced ? "active" : "none" });
      await page.addInitScript(() => Object.defineProperty(navigator, "platform", { get: () => "Win32" }));
      state.language = { language: lang, active: lang, system: "zh-CN" };
      Object.assign(state.status, { ready: true, vm_running: true, job: { id: "before", kind: "start", running: false, message: "已完成" },
        location: { ip: "203.0.113.24", country: lang === "en" ? "United States" : "美国", city: lang === "en" ? "Los Angeles" : "洛杉矶", checked_at: iso(-60) },
        safety: { exit_ip: "203.0.113.24" } });
      state.terminals = [{ id: "one", title: "终端 1", workspace }];
      backend.opens(state.status);
      prepare?.(state);
    },
  });
  const chip = page.locator(".status-network"), menu = page.locator(".status-network-menu"), card = page.locator(".failure-card");
  // Every look of every frame: what the user sees of the network.
  const watch = () => page.evaluate(() => {
    window.__looks = [];
    const text = (selector) => document.querySelector(selector)?.innerText.replace(/\s+/g, " ").trim() || "";
    const look = () => {
      const card = document.querySelector(".failure-card");
      if (card) card.__same ||= window.__cards = (window.__cards || 0) + 1;
      const now = JSON.stringify({
        chip: text(".status-network"), shield: document.querySelector(".status-network .environment-shield")?.classList.value.replace(/lucide\S*\s*/g, "").trim(),
        dot: document.querySelector(".account-status-dot")?.classList[1], avatar: document.querySelector(".account-trigger")?.title,
        line: text(".home-greeting-state"), state: text(".environment-status-line"), stateDot: document.querySelector(".environment-status-line .status-dot")?.classList[1],
        badge: document.querySelector(".environment-shield-badge .environment-shield")?.classList.value.replace(/lucide\S*\s*/g, "").trim(),
        button: text(".start-project-row .primary"), edge: Boolean(document.querySelector(".progress-line, .step-edge")),
        card: card?.__same || 0, level: card?.dataset.level || "", note: [...document.querySelectorAll(".failure-card-next")].map((part) => part.innerText).join("|"),
        message: text(".status-message"), unread: Boolean(document.querySelector(".status-log-dot")),
      });
      if (window.__looks.at(-1) !== now) window.__looks.push(now);
      requestAnimationFrame(look);
    };
    look();
  });
  const looks = async () => (await page.evaluate(() => window.__looks)).map((look) => JSON.parse(look));
  // The page has read the state the backend is in now.
  const read = async () => {
    const reads = () => state.requests.filter(({ path }) => path === "/status").length, before = reads();
    while (reads() === before) await page.waitForTimeout(40);
    await page.waitForTimeout(200);
  };
  const go = async (step, ...rest) => { backend[step](state.status, ...rest); await read(); };
  const tag = `${lang === "en" ? "en" : "zh"}-${forced ? "forced" : scheme}-${width}`;
  const shot = async (label) => {
    if (!shots) return;
    await page.waitForTimeout(500);
    await page.screenshot({ path: `${shots}/net-outage-${label}-${tag}.png` });
  };
  try {
    await chip.waitFor();
    await page.locator(".startup-splash").waitFor({ state: "detached" });
    await page.waitForTimeout(300);
    await scenario({ page, state, tray, chip, menu, card, watch, looks, read, go, shot });
    assert.deepEqual(errors, []);
    console.log("PASS: " + name);
  } catch (error) {
    failures.push(name);
    console.log(`FAIL: ${name}\n  ${error.message.split("\n").slice(0, 14).join("\n  ")}`);
  } finally {
    await browser.close();
  }
}
const each = (looks, key) => [...new Set(looks.map((look) => look[key]))];

run("home: one look from the closure to the reopening", {}, async ({ page, state, tray, chip, card, watch, looks, go, shot }) => {
  await watch();
  await go("closes");
  assert.equal((await looks()).at(-1).chip, "外网已关闭", "the place stays while there is no exit");
  await card.waitFor();
  await shot("home");
  const closed = tray.length;
  assert.deepEqual(tray.at(-1), { environment: "running", status: "外网已关闭", network: "", outage: true, workbench: true });
  await go("queues");
  await go("checks");
  await shot("home-checking");
  await go("fails", 30);
  const next = time(state.status.network_interruption.next);
  await shot("home-failed");
  await go("queues");
  await go("checks");
  const during = (await looks()).slice(1);
  for (const [key, values] of Object.entries({
    chip: ["外网已关闭"], shield: ["environment-shield outage"], dot: ["outage"], avatar: ["外网已关闭"],
    state: ["外网已关闭"], stateDot: ["outage"], badge: ["environment-shield outage"], button: ["新建终端"], edge: [false], message: [""], unread: [false],
    // The same card on the screen all the time.
    card: [during[0].card], level: ["error"],
  })) assert.deepEqual(each(during, key), values, `${key} changed during the outage`);
  assert.deepEqual(each(during, "line"), ["外网已关闭", "正在检查网络"]);
  const notes = each(during, "note");
  assert.match(notes[0], new RegExp(`^首次关闭原因：${REASON} · 下次重检：\\d\\d:\\d\\d$`));
  assert.equal(notes[1], `首次关闭原因：${REASON} · 正在重检`);
  assert.equal(notes[2], `首次关闭原因：${REASON} · 下次重检：${next}|解决建议：换一个节点`);
  // What the last recheck found stays while the next one runs.
  assert.equal(notes[3], `首次关闭原因：${REASON} · 正在重检|解决建议：换一个节点`);
  assert.equal(notes.length, 4);
  assert.match(await card.locator(".failure-card-lead").innerText(), /^外网已关闭，原因是本次采样超时/);
  assert.equal(tray.length, closed, "the tray changed during the outage: " + JSON.stringify(tray.slice(closed)));
  // Each recheck is still in the log and spoken.
  assert.equal(await page.locator(".status-announcer").innerText(), "恢复联网");
  await go("opens");
  await card.waitFor({ state: "detached" });
  const back = (await looks()).at(-1);
  assert.deepEqual([back.chip, back.shield, back.dot, back.line, back.message], ["外网已放行 · 美国 · 洛杉矶", "environment-shield healthy", "open", "", ""]);
  assert.deepEqual(tray.at(-1), { environment: "running", status: "运行中", network: "外网已放行", outage: false, workbench: true });
});

run("another network adapter: one look through every attempt to bind the node again", {}, async ({ page, state, tray, card, watch, looks, go, read, shot }) => {
  await watch();
  await go("rebinds");
  await card.waitFor();
  const closed = tray.length;
  assert.deepEqual(tray.at(-1), { environment: "running", status: "外网已关闭", network: "", outage: true, workbench: true });
  await go("binds");
  await shot("rebind");
  await go("applies");
  await go("checks");
  await go("rebindFails", 15);
  await shot("rebind-failed");
  await go("rebinds");
  await go("applies");
  await go("rebindFails", 30);
  const next = time(state.status.network_interruption.next);
  const during = (await looks()).slice(1);
  for (const [key, values] of Object.entries({
    chip: ["外网已关闭"], shield: ["environment-shield outage"], dot: ["outage"], avatar: ["外网已关闭"],
    state: ["外网已关闭"], stateDot: ["outage"], badge: ["environment-shield outage"], button: ["新建终端"], edge: [false], message: [""], unread: [false],
    card: [during[0].card], level: ["error"], line: ["正在检查网络", "外网已关闭"],
  })) assert.deepEqual(each(during, key), values, `${key} changed during the outage`);
  assert.equal(tray.length, closed, "the tray changed during the outage: " + JSON.stringify(tray.slice(closed)));
  assert.equal(during.at(-1).note, `首次关闭原因：${REBOUND} · 下次重检：${next}|解决建议：请重新检测；仍失败时导出诊断包`);
  assert.match(await card.locator(".failure-card-lead").innerText(), /^外网已关闭，原因是等待响应超时$/);
  // The user's own node, while the network is closed: the job of the user's.
  Object.assign(state.status.job, { id: "own", kind: "proxy", running: true, message: "正在应用内置代理节点…", stage: "应用节点", error: "" });
  await read();
  const own = (await looks()).at(-1);
  assert.deepEqual([own.shield, own.avatar, own.card], ["environment-shield", "应用中", 0]);
  await go("opens");
  assert.equal((await looks()).at(-1).chip, "外网已放行 · 美国 · 洛杉矶");
  assert.equal(await card.count(), 0);
});

run("another network adapter, seen from a terminal", { lang: "en", scheme: "dark", width: 820 }, async ({ page, state, card, watch, looks, go, shot }) => {
  // The card reads the failure from its text: all of it in English.
  await go("rebinds");
  await go("rebindFails", 1);
  await card.waitFor();
  await shot("rebind-failed");
  assert.match(await card.innerText(), /Suggestion: /);
  assert.doesNotMatch(await card.innerText(), /\p{Script=Han}/u);
  await page.locator(".workspace-sidebar").getByText("终端 1", { exact: true }).first().click();
  await page.locator(".xterm").first().waitFor();
  await watch();
  await go("rebinds");
  await go("binds");
  await shot("terminal-rebind");
  assert.ok(await page.locator(".status-bar").evaluate((bar) => bar.scrollWidth <= bar.clientWidth), "the bar overflows");
  await go("checks");
  await go("rebindFails");
  const seen = (await looks()).slice(1);
  assert.deepEqual([each(seen, "chip"), each(seen, "shield"), each(seen, "unread")], [["Internet access closed"], ["environment-shield outage"], [false]]);
  assert.equal(seen.at(-1).message, "", "the failed attempt stays in the bar");
  // Over with the pause, as any recheck.
  await go("pauses");
  assert.equal((await looks()).at(-1).message, "", "the failed attempt came up: " + state.status.job.message);
});

run("home: 重新检测 on the card keeps the card, and answers on its button", { lang: "en", scheme: "dark", width: 820 }, async ({ page, state, card, watch, looks, go, shot }) => {
  await page.route("**/api/safety/check", async (route) => { backend.queues(state.status, "safety"); await route.fulfill({ json: state.status.job }); });
  await go("closes");
  await shot("home");
  await watch();
  const button = card.locator(".action-button").first();
  await button.click();
  await page.waitForFunction(() => document.querySelector(".failure-card .action-button")?.getAttribute("aria-busy") === "true");
  // The button's own reads of the status are not the page's.
  const line = (text) => page.locator(".home-greeting-state", { hasText: text }).waitFor();
  await line("Checking the network");
  await go("checks");
  assert.equal(await button.getAttribute("aria-busy"), "true", "the button forgot what it does");
  assert.equal(await button.evaluate((node) => getComputedStyle(node).opacity), "1");
  await shot("home-checking");
  await go("fails");
  await line("Internet access closed");
  const seen = await looks();
  assert.equal(each(seen, "card").length, 1, "the card went away: " + JSON.stringify(each(seen, "card")));
  assert.deepEqual(each(seen, "chip"), ["Internet access closed"]);
  assert.deepEqual(each(seen, "line"), ["Internet access closed", "Checking the network"]);
  assert.equal(each(seen, "message").join(), "", "the status bar says the check beside the home page");
  assert.match(seen.at(-1).note, /^First closed because: .*\|Suggestion: /);
  await shot("home-failed");
});

run("home: 重新检测 clicked on and on asks once, also as the network opens", {}, async ({ page, state, card }) => {
  let asked = 0;
  await page.route("**/api/safety/check", async (route) => {
    asked += 1;
    if (asked > 1) return route.fulfill({ json: state.status.job });
    backend.queues(state.status, "safety"); backend.checks(state.status);
    setTimeout(() => backend.opens(state.status), 1300);
    await route.fulfill({ json: state.status.job });
  });
  for (let round = 0; round < 4; round++) {
    asked = 0;
    backend.closes(state.status);
    await card.waitFor();
    await page.waitForTimeout(300);
    const box = await card.locator(".action-button").first().boundingBox(), at = [box.x + box.width / 2, box.y + box.height / 2];
    await page.mouse.click(...at);
    while (await card.count()) { await page.waitForTimeout(60); await page.mouse.click(...at); }
    await page.waitForTimeout(500);
    assert.equal(asked, 1, "the network that had opened was closed for another check, round " + round);
  }
});

run("home: the outage comes before the settings file that could not be read", {}, async ({ state, card, go }) => {
  state.status.settings_notice = { level: "warn", lead: "设置文件没有读出", reason: "原因是 workbench.json 被其他程序占用或无法访问", next: "关闭占用该文件的程序" };
  await go("closes");
  await card.nth(1).waitFor();
  assert.deepEqual((await card.allInnerTexts()).map((text) => text.slice(0, 5)), ["外网已关闭", "设置文件没"]);
});

run("the popup: why, and when it is checked again", {}, async ({ page, state, chip, menu, go, read, shot }) => {
  await go("closes");
  await chip.click();
  const why = menu.locator(".status-outage"), first = () => menu.evaluate((node) => node.firstElementChild.className);
  assert.equal(await first(), "status-outage");
  assert.equal(await why.innerText().then((text) => text.replace(/\s*\n\s*/g, "|")), `${REASON}|下次重检：${time(state.status.network_interruption.next)}`);
  assert.equal(await why.getByRole("img").getAttribute("aria-label"), "外网已关闭");
  assert.equal(await chip.getByRole("img").getAttribute("aria-label"), "外网已关闭");
  await shot("menu");
  const width = await menu.evaluate((node) => node.offsetWidth);
  await go("queues");
  assert.equal(await why.locator("small").innerText(), "正在重检");
  await shot("menu-checking");
  await go("fails", 30);
  // Of a long reason only its few words, the rest in the tooltip; the time is
  // over and the backend waits for something else: no clock time.
  state.status.network_interruption.reason = LONG;
  delete state.status.network_interruption.next;
  state.status.network_interruption.recovery_status = "自动重检正在等待内存压力缓解";
  await read();
  assert.equal(await why.locator("small").innerText(), "自动重检正在等待内存压力缓解");
  assert.equal(await why.locator("strong").innerText(), "连接所选节点超时");
  assert.equal(await why.locator("strong").getAttribute("title"), LONG);
  assert.ok(await why.evaluate((node) => node.scrollWidth <= node.clientWidth), "the reason is cut off");
  await shot("menu-waiting");
  delete state.status.network_interruption.recovery_status;
  await read();
  assert.equal(await why.locator("small").count(), 0);
  // The clock the user chose.
  state.settings.clock_12_hour = true;
  backend.closes(state.status);
  await page.reload();
  await chip.click();
  assert.match(await why.locator("small").innerText(), /^下次重检：\d\d:\d\d\s[AP]M$/);
  assert.equal(await menu.evaluate((node) => node.offsetWidth), width);
  await go("opens");
  assert.equal(await menu.locator(".status-outage").count(), 0);
});

run("another page: the bar says the recheck while it runs, and nothing of its failure", { lang: "en", width: 820 }, async ({ page, chip, menu, watch, looks, go, shot }) => {
  await page.locator(".workspace-sidebar").getByText("终端 1", { exact: true }).first().click();
  await page.locator(".xterm").first().waitFor();
  await go("closes");
  await watch();
  await go("queues");
  await go("checks");
  await shot("terminal-checking");
  // Nothing on the bar is cut off or pushed out.
  assert.ok(await page.locator(".status-bar").evaluate((bar) => bar.scrollWidth <= bar.clientWidth), "the bar overflows");
  assert.ok(await chip.evaluate((node) => node.scrollWidth <= node.clientWidth), "the network item is cut off");
  await go("fails");
  const seen = await looks();
  assert.deepEqual(each(seen, "chip"), ["Internet access closed"]);
  assert.deepEqual(each(seen, "unread"), [false]);
  const messages = each(seen, "message");
  assert.equal(messages[0], "");
  assert.equal(seen.at(-1).message, "", "the failed recheck stays in the bar: " + messages);
  assert.ok(messages.length >= 2 && messages.every((text) => !/fail/i.test(text)), messages.join("|"));
  await chip.click();
  await menu.waitFor();
  await shot("terminal-menu");
  await page.keyboard.press("Escape");
  // One the user asked for says that it failed: no card does here.
  await go("queues", "safety");
  await go("fails");
  assert.match((await looks()).at(-1).message, /fail/i);
});

run("the network check: the same shield, a clock time only", { scheme: "dark" }, async ({ page, state, chip, menu, go, shot }) => {
  await go("closes");
  await go("queues");
  await go("fails", 60);
  await chip.click();
  await menu.getByRole("button", { name: "网络检查", exact: true }).click();
  const panel = page.getByRole("dialog", { name: "网络与隔离检查" });
  await panel.getByText(`下次重检：${time(state.status.network_interruption.next)}`, { exact: true }).waitFor();
  await panel.getByText("首次关闭原因：" + REASON).waitFor();
  assert.equal(await panel.locator(".safety-summary.outage .environment-shield.outage").count(), 1);
  await shot("panel");
  await go("queues");
  await go("checks");
  assert.equal(await panel.locator(".safety-summary.outage .environment-shield.outage").count(), 1);
  assert.equal(await panel.locator(".safety-summary h3").innerText(), "外网已关闭");
  await panel.getByRole("button", { name: "取消检测并关闭外网" }).waitFor();
});

run("the user's pause ends the outage and what is left of its rechecks", {}, async ({ chip, page, card, go }) => {
  await go("closes");
  await go("queues");
  await go("fails");
  await go("pauses");
  assert.equal(await chip.innerText(), "外网已暂停");
  assert.equal(await chip.locator(".environment-shield.warning").count(), 1);
  assert.equal(await card.count(), 0, "the failed recheck came up");
  assert.equal(await page.locator(".status-message").count(), 0);
});

run("closed without the backend's word, or for another job, it is as before", {}, async ({ chip, state, go, read, watch, looks }) => {
  await go("closes");
  delete state.status.network_interruption;
  await read();
  assert.equal(await chip.innerText().then((text) => text.replace(/\s+/g, " ")), "外网已关闭 · 美国 · 洛杉矶");
  assert.equal(await chip.locator(".environment-shield:not(.outage, .warning)").count(), 1);
  // A node applied while the network was open: the job closes it.
  await go("opens");
  await watch();
  state.status.job = { id: "apply", kind: "proxy", running: true, message: "正在应用代理节点…", stage: "应用节点" };
  backend.closes(state.status);
  await read();
  assert.ok(!each(await looks(), "shield").some((shield) => shield.includes("outage")), "a closure of a job's own was red");
});

for (const lang of ["zh-CN", "en"]) run(`a stopped environment is named, and not on its way up (${lang})`, { lang, width: 820, scheme: lang === "en" ? "dark" : "light" }, async ({ page, state, chip, menu, read, shot }) => {
  const words = lang === "en" ? { stopped: "Environment stopped", check: "Network check" } : { stopped: "环境已停止", check: "网络检查" };
  const says = () => chip.innerText().then((text) => text.replace(/\s+/g, " "));
  Object.assign(state.status, { vm_running: false, ready: false, job: { id: "stop", kind: "stop", running: false }, safety: {} });
  await read();
  assert.equal(await says(), words.stopped);
  await shot("stopped");
  // The check is still reached from it.
  await chip.click();
  await menu.getByRole("button", { name: words.check, exact: true }).waitFor();
  await page.keyboard.press("Escape");
  state.status.job = { id: "start", kind: "start", running: true, message: "正在启动环境…", stage: "启动环境" };
  await read();
  assert.match(await says(), new RegExp("^" + words.check));
});

run("high contrast: the shield's and the dot's shapes tell it", { forced: true }, async ({ page, go, shot }) => {
  const looks = () => page.evaluate(() => {
    const canvas = getComputedStyle(document.body).backgroundColor, shield = document.querySelector(".status-network .environment-shield");
    const dot = getComputedStyle(document.querySelector(".environment-status-line .status-dot"));
    return { canvas, stroke: getComputedStyle(shield).stroke, paths: shield.innerHTML, filled: dot.backgroundColor === dot.borderTopColor };
  });
  const open = await looks();
  await go("closes");
  await shot("home");
  const closed = await looks();
  assert.notEqual(closed.stroke, closed.canvas);
  assert.notEqual(closed.paths, open.paths);
  assert.deepEqual([open.filled, closed.filled], [false, true]);
});

let turn = 0;
await Promise.all(Array.from({ length: Number(process.env.CAGE_SMOKE_PARALLEL) || 2 }, async () => {
  while (turn < cases.length) await play(cases[turn++]);
}));
if (failures.length) throw new Error("failed: " + failures.join("; "));
console.log("network outage smoke passed");
