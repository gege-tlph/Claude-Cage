// Another account's Claude Desktop panel (DesktopPane, account-desktops.jsx)
// while its screen connection comes and goes: the same states, words and
// look as the Desktop page (remote-screen.jsx, screen-connection-smoke.mjs;
// user 12-12), over a real RFB server and Playwright's page clock.
//   first connection hanging: nothing for 0.4 s, then 正在连接画面; given up,
//     画面连接已断开 + 重新连接画面, which retries at once
//   a blip: the last frame under 正在重新连接, no veil, nothing sent or kept,
//     the held button released and the keyboard back on the panel
//   away for 5 s: the resting veil, retries change nothing; no 重新打开
//     Claude Desktop at 30 s (a panel has no reopen action)
//   flapping from the frozen frame: the veil once, for good
//   a restarted instance (new generation): a new connection, no drop shown
// Screenshots (light and dark) go to CAGE_SCREEN_SHOTS when it is set.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import path from "node:path";
import { createWorkbench } from "./workbench-fixture.mjs";
import { startDisplay } from "./rfb-wire-fixture.mjs";

const shots = process.env.CAGE_SCREEN_SHOTS || "";
const instance = "b".repeat(24);
const accounts = [{ id: "a".repeat(24), account_id: "a".repeat(24), number: 1, label: "工作账号", running: true, dedicated: false }];
const instances = [
  { id: "default", number: 0, label: "默认 Desktop", running: false, dedicated: false },
  { id: instance, account_id: accounts[0].id, number: 1, label: "工作账号", running: true, dedicated: false, generation: 1 },
];
const display = await startDisplay(process.env.CAGE_UI_URL || "http://127.0.0.1:5198", { frameInterval: 200, accountScreens: true });
const { browser, page, errors, state } = await createWorkbench({
  url: display.url, mockWebSockets: false, viewport: { width: 1280, height: 800 },
  beforeNavigate: async (page, state) => {
    await page.clock.install();
    Object.assign(state.status, { ready: true, vm_running: true, account_desktops_supported: true, desktop_catalog_revision: 1 });
    await page.route("**/api/claude-desktop**", route => route.fulfill({ json: { installed: true, running: false, version: "fixture" } }));
    await page.route("**/api/desktop-instances**", route => {
      const url = new URL(route.request().url()).pathname.replace("/api", "");
      if (url === "/desktop-instances") return route.fulfill({ json: { supported: true, accounts, instances, redirects: {} } });
      if (url.endsWith("/vnc-credentials")) return route.fulfill({ json: { password: "fixture", display_scale: 1 } });
      if (url.endsWith("/resize")) return route.fulfill({ json: { ok: true } });
      return route.fulfill({ json: { id: "job-instance", running: false } });
    });
  },
});
page.setDefaultTimeout(10000);

const shot = async (name) => {
  if (!shots) return;
  await fs.mkdir(shots, { recursive: true });
  // The fixture has no sound; its 声音连接未能建立 is not part of the picture.
  const hide = visibility => page.evaluate(visibility => document.querySelectorAll(".notice").forEach(node => {
    if (node.textContent.includes("声音")) node.style.visibility = visibility;
  }), visibility);
  for (const scheme of ["light", "dark"]) {
    await page.emulateMedia({ colorScheme: scheme });
    await page.waitForTimeout(120);
    await hide("hidden");
    await page.screenshot({ path: path.join(shots, `account-${name}-${scheme}.png`) });
    await hide("");
  }
  await page.emulateMedia({ colorScheme: "light" });
};
const pane = page.locator(`#desktop-pane-${instance}`);
const screen = pane.locator(".account-desktop-screen");
const scope = `#desktop-pane-${instance} .account-desktop-screen`;
// What the panel's screen shows, each time it changes.
const watch = () => page.evaluate((scope) => {
  window.screenLog = [];
  const read = () => {
    const view = document.querySelector(scope);
    if (!view) return { veil: "none", frozen: "none", canvas: false };
    const veil = view.querySelector(".environment-veil.screen-veil");
    const frozen = view.querySelector(".remote-frozen.shown");
    return {
      veil: !veil ? "-" : veil.classList.contains("screen-pending") ? "pending" : veil.classList.contains("screen-leaving") ? "leaving"
        : veil.classList.contains("waiting") ? "waiting" : "resting",
      frozen: !frozen ? "-" : view.querySelector(".remote-reconnecting") ? "label" : "frame",
      canvas: Boolean(view.querySelector(".remote-canvas canvas")),
    };
  };
  let last = "";
  const note = () => {
    const now = read(), key = JSON.stringify(now);
    if (key !== last) { last = key; window.screenLog.push({ t: performance.now(), ...now }); }
  };
  window.screenObserver?.disconnect();
  window.screenObserver = new MutationObserver(note);
  window.screenObserver.observe(document.body, { subtree: true, childList: true, attributes: true, attributeFilter: ["class"] });
  note();
}, scope);
const log = () => page.evaluate(() => window.screenLog);
const settle = (ms = 250) => page.waitForTimeout(ms);
const jump = async (ms) => { await page.clock.fastForward(ms); await settle(400); };
// A connection younger than STABLE_AFTER (1 s) that drops is a flap.
const steady = () => settle(1200);
const eventsOf = (connection) => display.stats.events.filter(event => event.connection === connection);
const veil = screen.locator(".environment-veil.screen-veil");
const title = name => screen.getByRole("heading", { name, exact: true });
const reconnect = screen.getByRole("button", { name: "重新连接画面", exact: true });
const frozen = screen.locator(".remote-frozen");
const label = screen.locator(".remote-reconnecting");
const canvas = screen.locator(".remote-canvas canvas");
const live = async () => {
  await veil.waitFor({ state: "detached" });
  await page.waitForFunction(scope => !document.querySelector(`${scope} .remote-frozen.shown`), scope);
  await canvas.waitFor();
};

try {
  // A first connection that hangs: the waiting veil only after 0.4 s.
  display.mode("hang");
  await page.getByRole("button", { name: "Claude Desktop", exact: true }).click();
  await page.getByRole("button", { name: "#01 工作账号 · 运行中", exact: true }).click();
  await screen.waitFor();
  await watch();
  await title("正在连接画面").waitFor();
  await page.waitForFunction(scope => document.querySelector(`${scope} .screen-veil:not(.screen-pending)`), scope);
  {
    const entries = await log();
    const shown = entries.find(entry => entry.veil === "waiting");
    const before = entries.slice(0, entries.indexOf(shown));
    assert.ok(before.every(entry => entry.veil === "pending" || entry.veil === "none" || entry.veil === "-"), "nothing shows first: " + JSON.stringify(entries));
  }
  // The panel's own words are gone: the page's veil names the screen.
  assert.equal(await pane.getByText("正在连接…", { exact: true }).count(), 0);
  await settle(1500); // the cage has drawn itself
  await shot("first-connect-veil");

  // Given up after 10 s, away for 5 s: the resting veil, the button not focused.
  await jump(10_000);
  await title("画面连接已断开").waitFor();
  assert.equal(await reconnect.evaluate(node => node === document.activeElement), false, "the button is not focused");
  await reconnect.click();
  await reconnect.locator("svg.spin").waitFor();
  assert.equal(await reconnect.innerText(), "重新连接画面");
  await jump(10_000);
  await page.waitForFunction(scope => !document.querySelector(`${scope} .screen-veil button svg.spin`), scope);
  assert.ok(await title("画面连接已断开").isVisible());
  display.mode("serve");
  await reconnect.click();
  await live();
  // The panel's header stays usable over all of it.
  assert.ok(await pane.getByRole("button", { name: "关闭实例", exact: true }).isVisible());

  // A blip with the keyboard on the panel and a drag in progress.
  await steady();
  await canvas.click({ position: { x: 300, y: 300 } });
  await page.waitForFunction(scope => document.activeElement?.closest(`${scope} .remote-canvas`), scope);
  const box = await canvas.boundingBox();
  await page.mouse.move(box.x + 400, box.y + 300);
  await page.mouse.down();
  await page.mouse.move(box.x + 420, box.y + 310, { steps: 3 });
  await settle(150);
  const oldConnection = display.stats.connections;
  const lastDrag = eventsOf(oldConnection).filter(event => event.type === "pointer").at(-1);
  assert.equal(lastDrag.mask & 1, 1, "the drag reached the guest");
  await watch();
  display.mode("refuse");
  display.drop();
  await label.waitFor();
  assert.equal(await label.innerText(), "正在重新连接");
  assert.equal(await frozen.locator("canvas").count(), 1, "the last frame stays");
  assert.equal(await frozen.evaluate(node => getComputedStyle(node).cursor), "wait");
  assert.ok(await frozen.evaluate(node => node === document.activeElement), "the keyboard waits on the frozen frame");
  await shot("frozen-frame");
  await page.mouse.up();
  await page.keyboard.press("a");
  assert.ok(await label.evaluate(node => node.classList.contains("pulse")), "a key makes the label pulse");
  await frozen.click({ position: { x: 200, y: 200 } });
  await settle(600);
  display.mode("serve");
  await live();
  await settle(300);
  {
    const entries = await log();
    assert.ok(entries.every(entry => entry.veil === "-" || entry.veil === "none"), "no veil through a blip: " + JSON.stringify(entries));
    const sent = eventsOf(display.stats.connections);
    assert.ok(display.stats.connections > oldConnection);
    assert.equal(sent.filter(event => event.type === "key").length, 0, "keys pressed meanwhile are not sent later");
    const pointers = sent.filter(event => event.type === "pointer");
    assert.equal(pointers[0]?.mask, 0, "the held button is released first");
    assert.ok(Math.abs(pointers[0].x - lastDrag.x) <= 1 && Math.abs(pointers[0].y - lastDrag.y) <= 1, "where the drag was");
    assert.ok(pointers.every(event => event.mask === 0), "no click from the gap is replayed");
    assert.ok(await page.evaluate(scope => Boolean(document.activeElement?.closest(`${scope} .remote-canvas`)), scope),
      "the keyboard goes back to the panel");
  }

  // Away for 5 s: the resting veil; retries change nothing; no reopen offer.
  await steady();
  display.mode("refuse");
  display.drop();
  await label.waitFor();
  await title("画面连接已断开").waitFor({ timeout: 7000 });
  const restingVeil = await veil.elementHandle();
  const refused = display.stats.refused;
  await jump(5_000);
  await jump(5_000);
  assert.ok(display.stats.refused >= refused + 2, `retries go on (${display.stats.refused - refused})`);
  assert.ok(await restingVeil.evaluate(node => node.isConnected), "the same veil stays");
  assert.equal(await reconnect.innerText(), "重新连接画面");
  assert.equal(await reconnect.locator("svg.spin").count(), 0, "automatic retries do not spin the button");
  await jump(30_000);
  assert.equal(await screen.getByRole("button", { name: "重新打开 Claude Desktop", exact: true }).count(), 0,
    "a panel offers no reopen");
  await shot("resting-veil");
  display.mode("serve");
  await jump(5_000);
  await live();

  // Flapping from the frozen frame: the veil once, and it stays.
  await steady();
  await watch();
  display.mode("flap", 300);
  display.drop();
  await title("画面连接已断开").waitFor({ timeout: 7000 });
  await jump(5_000);
  await settle(800);
  {
    const entries = await log();
    const first = entries.findIndex(entry => entry.veil === "resting");
    assert.ok(entries.slice(0, first).some(entry => entry.frozen !== "-"), "first the frozen frame");
    assert.ok(entries.slice(first).every(entry => entry.veil === "resting"), "then the veil, for good: " + JSON.stringify(entries));
  }
  display.mode("serve");
  await jump(5_000);
  await live();

  // The instance restarted (a new generation): a new connection to the new
  // app session, with no veil for a quick one.
  await steady();
  const before = display.stats.connections;
  await watch();
  instances[1] = { ...instances[1], generation: 2 };
  state.status.desktop_catalog_revision = 2;
  await jump(3_000);
  for (let tries = 0; tries < 40 && display.stats.connections === before; tries++) await settle(100);
  assert.ok(display.stats.connections > before, "the new session gets a new connection");
  await live();
  {
    const entries = await log();
    assert.ok(entries.every(entry => entry.veil !== "resting" && entry.frozen === "-"), "no drop shown for a new session: " + JSON.stringify(entries));
  }
  assert.deepEqual(errors, []);
  console.log("PASS: an account's Desktop panel shows nothing for a quick connection, 正在连接画面 after 0.4 s, the last frame through a blip (nothing sent or kept, the drag released, focus back), the resting veil after 5 s with unchanging retries and no reopen, the veil once through flapping, and a new connection for a restarted instance.");
} catch (error) {
  console.error({ errors, stats: { ...display.stats, events: display.stats.events.slice(-20) }, log: await log().catch(() => null) });
  throw error;
} finally {
  await browser.close();
  await display.close();
}
