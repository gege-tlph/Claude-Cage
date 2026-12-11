// The remote screen while its connection comes and goes (screen-connection.mjs,
// user 12-12), over a real RFB server (rfb-wire-fixture.mjs) that can hang,
// refuse, drop and flap its connections. The page's clock is Playwright's, so
// the 10 s attempt timeout, the 5 s retries and the 30 s reopen are jumped
// over instead of waited for.
//   (a) a hanging first connection: nothing for 0.4 s, then 正在连接画面
//   (b) a blip: the last frame under 正在重新连接, no veil, nothing sent or
//       kept meanwhile, the held button released and focus given back after
//   (c) a screen away for 5 s: 画面连接已断开 + 重新连接画面; retries change
//       nothing; the button spins while it retries
//   (d) flapping: the veil stays; from the frozen frame it escalates once
//   (e) the Claude Desktop page: a closed app is named at once; after 30 s
//       the veil also offers 重新打开 Claude Desktop
// Screenshots (light and dark) go to CAGE_SCREEN_SHOTS when it is set.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import path from "node:path";
import { createWorkbench } from "./workbench-fixture.mjs";
import { startDisplay } from "./rfb-wire-fixture.mjs";

const shots = process.env.CAGE_SCREEN_SHOTS || "";
const display = await startDisplay(process.env.CAGE_UI_URL || "http://127.0.0.1:5198", { frameInterval: 200 });
const desktop = { installed: true, running: true, managed: true, version: "fixture" };
const desktopActions = [];
let desktopReads = 0;
const { browser, page, state, errors } = await createWorkbench({
  url: display.url, mockWebSockets: false, viewport: { width: 1280, height: 800 },
  beforeNavigate: async (page, state) => {
    await page.clock.install();
    Object.assign(state.status, { ready: true, vm_running: true });
    state.tabs = [{ id: "page", kind: "web", title: "Screen", url: "https://example.test/" }];
    state.active = "page";
    await page.route("**/api/browser/resize", route => route.fulfill({ json: { ok: true } }));
    await page.route("**/api/claude-desktop**", route => {
      const url = new URL(route.request().url()).pathname;
      if (url.endsWith("/vnc-credentials")) return route.fulfill({ json: { password: "fixture" } });
      if (url.endsWith("/resize")) return route.fulfill({ json: { ok: true } });
      if (route.request().method() === "GET") { desktopReads++; return route.fulfill({ json: desktop }); }
      desktopActions.push(url);
      return route.fulfill({ json: { id: "desktop-" + desktopActions.length } });
    });
    await page.route("**/api/desktop-instances", route => route.fulfill({ json: { supported: false, instances: [] } }));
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
    await page.screenshot({ path: path.join(shots, `${name}-${scheme}.png`) });
    await hide("");
  }
  await page.emulateMedia({ colorScheme: "light" });
};
// What the screen shows, each time it changes: the veil, the frozen frame and
// whether a live canvas is there.
const watch = (scope) => page.evaluate((scope) => {
  window.screenLog = [];
  const read = () => {
    const view = document.querySelector(`${scope} .remote-view`);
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
// Jumps the page's clock, then lets the attempt that started run for real.
const jump = async (ms) => { await page.clock.fastForward(ms); await settle(400); };
// A connection younger than STABLE_AFTER (1 s) that drops is a flap.
const steady = () => settle(1200);
const eventsOf = (connection) => display.stats.events.filter(event => event.connection === connection);

const view = page.locator(".browser-lane .remote-view");
const veil = view.locator(".environment-veil.screen-veil");
const title = name => view.getByRole("heading", { name, exact: true });
const reconnect = view.getByRole("button", { name: "重新连接画面", exact: true });
const frozen = view.locator(".remote-frozen");
const label = view.locator(".remote-reconnecting");
const canvas = view.locator(".remote-canvas canvas");
const live = async () => {
  await veil.waitFor({ state: "detached" });
  await page.waitForFunction(() => !document.querySelector(".browser-lane .remote-frozen.shown"));
  await canvas.waitFor();
};

try {
  // (a) A first connection that hangs: the waiting veil is there at once but
  // shows only after 0.4 s.
  display.mode("hang");
  await watch(".browser-lane");
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  await title("正在连接画面").waitFor();
  await page.waitForFunction(() => document.querySelector(".browser-lane .screen-veil:not(.screen-pending)"));
  {
    const entries = await log();
    const pending = entries.find(entry => entry.veil === "pending"), shown = entries.find(entry => entry.veil === "waiting");
    assert.ok(pending, "the waiting veil starts pending");
    assert.ok(entries.indexOf(pending) < entries.indexOf(shown), "nothing shows before the pending time is over");
    const waited = shown.t - pending.t;
    assert.ok(waited >= 380 && waited < 1500, `the veil shows after 0.4 s (${Math.round(waited)} ms)`);
  }
  await settle(1500); // the cage has drawn itself
  await shot("first-connect-veil");

  // The hung attempt is given up after 10 s; the screen has been away 5 s:
  // the resting veil, its button not taking the keyboard.
  await jump(10_000);
  await title("画面连接已断开").waitFor();
  await reconnect.waitFor();
  assert.equal(await reconnect.evaluate(node => node === document.activeElement), false, "the button is not focused");
  assert.equal(await veil.evaluate(node => node.classList.contains("resting")), true);

  // The button retries at once: its icon spins, its text stays, and a failure
  // brings it back without a message.
  await reconnect.click();
  await reconnect.locator("svg.spin").waitFor();
  assert.equal(await reconnect.innerText(), "重新连接画面");
  await jump(10_000);
  await page.waitForFunction(() => !document.querySelector(".browser-lane .screen-veil button svg.spin"));
  assert.ok(await title("画面连接已断开").isVisible());
  // (The fixture has no sound: 声音连接未能建立 may show, and is not the screen's.)
  assert.deepEqual((await page.locator(".notice").allInnerTexts()).filter(text => text.includes("画面")), [],
    "no message for a failed retry");
  display.mode("serve");
  await reconnect.click();
  await live();
  assert.deepEqual(errors, []);

  // (b) A blip with the keyboard on the screen and a drag in progress.
  await canvas.click({ position: { x: 300, y: 300 } });
  await page.waitForFunction(() => document.activeElement?.closest(".browser-lane .remote-canvas"));
  const box = await canvas.boundingBox();
  await page.mouse.move(box.x + 400, box.y + 300);
  await page.mouse.down();
  await page.mouse.move(box.x + 420, box.y + 310, { steps: 3 });
  await settle(150);
  const oldConnection = display.stats.connections;
  const lastDrag = eventsOf(oldConnection).filter(event => event.type === "pointer").at(-1);
  assert.equal(lastDrag.mask & 1, 1, "the drag reached the guest");
  await watch(".browser-lane");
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
  await page.keyboard.press("b");
  await frozen.click({ position: { x: 200, y: 200 } });
  // A dropped file is told the state, not a reason that is not so.
  await frozen.evaluate(node => {
    const data = new DataTransfer();
    data.items.add(new File(["x"], "note.txt", { type: "text/plain" }));
    node.dispatchEvent(new DragEvent("dragover", { bubbles: true, cancelable: true, dataTransfer: data }));
    node.dispatchEvent(new DragEvent("drop", { bubbles: true, cancelable: true, dataTransfer: data }));
  });
  await page.locator(".notice").getByText("正在重新连接画面", { exact: true }).waitFor();
  await settle(800);
  display.mode("serve");
  await page.waitForFunction(() => !document.querySelector(".browser-lane .remote-reconnecting"));
  await live();
  await settle(300);
  {
    const entries = await log();
    assert.ok(entries.every(entry => entry.veil === "-" || entry.veil === "none"), "no veil through a blip: " + JSON.stringify(entries));
    const newConnection = display.stats.connections;
    assert.ok(newConnection > oldConnection);
    const sent = eventsOf(newConnection);
    assert.equal(sent.filter(event => event.type === "key").length, 0, "keys pressed meanwhile are not sent later");
    const pointers = sent.filter(event => event.type === "pointer");
    assert.equal(pointers[0]?.mask, 0, "the held button is released first");
    assert.ok(Math.abs(pointers[0].x - lastDrag.x) <= 1 && Math.abs(pointers[0].y - lastDrag.y) <= 1,
      `where the drag was (${pointers[0].x},${pointers[0].y} vs ${lastDrag.x},${lastDrag.y})`);
    assert.ok(pointers.every(event => event.mask === 0), "no click from the gap is replayed");
    assert.ok(await page.evaluate(() => Boolean(document.activeElement?.closest(".browser-lane .remote-canvas"))),
      "the keyboard goes back to the screen");
  }

  // The keyboard taken elsewhere meanwhile stays there.
  await steady();
  display.mode("refuse");
  display.drop();
  await label.waitFor();
  // Without motion the label changes colour instead of pulsing.
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.keyboard.press("x");
  assert.deepEqual(await label.evaluate(node => [node.classList.contains("pulse"), getComputedStyle(node).animationName]), [true, "none"]);
  await page.emulateMedia({ reducedMotion: "no-preference" });
  const address = page.locator(".browser-chrome input").first();
  await address.click();
  display.mode("serve");
  await live();
  await settle(300);
  assert.ok(await address.evaluate(node => node === document.activeElement), "focus in the address bar is not taken");

  // (c) Away for 5 s: the resting veil; retries every 5 s change nothing.
  await steady();
  display.mode("refuse");
  display.drop();
  await label.waitFor();
  await title("画面连接已断开").waitFor({ timeout: 7000 });
  assert.equal(await label.count(), 0);
  const restingVeil = await veil.elementHandle();
  const refused = display.stats.refused;
  await jump(5_000);
  await jump(5_000);
  assert.ok(display.stats.refused >= refused + 2, `retries go on (${display.stats.refused - refused})`);
  assert.ok(await restingVeil.evaluate(node => node.isConnected), "the same veil stays");
  assert.equal(await title("画面连接已断开").count(), 1);
  assert.equal(await reconnect.innerText(), "重新连接画面");
  assert.equal(await reconnect.locator("svg.spin").count(), 0, "automatic retries do not spin the button");
  await shot("resting-veil");
  // The header's menus open over the veil (浏览器菜单, with 恢复编辑器).
  const menuButton = page.getByRole("button", { name: "浏览器菜单", exact: true });
  await menuButton.click();
  const item = page.getByRole("menuitem", { name: "新建无痕标签", exact: true });
  await item.waitFor();
  assert.ok(await item.evaluate(node => {
    const box = node.getBoundingClientRect();
    return node.contains(document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2));
  }), "the browser menu is over the veil");
  await menuButton.click();
  display.mode("serve");
  await jump(5_000);
  await live();

  // (d) Flapping under the veil: the picture never shows between two veils.
  await steady();
  display.mode("refuse");
  display.drop();
  await title("画面连接已断开").waitFor({ timeout: 7000 });
  await watch(".browser-lane");
  display.mode("flap", 300);
  await jump(5_000);
  await settle(800);
  await jump(5_000);
  await settle(800);
  {
    const entries = await log();
    assert.ok(entries.every(entry => entry.veil === "resting"), "the veil stays through a flapping connection: " + JSON.stringify(entries));
  }
  // From the frozen frame a flap escalates once, to the veil, and stays.
  display.mode("serve");
  await jump(5_000);
  await live();
  await steady();
  await watch(".browser-lane");
  display.mode("flap", 300);
  display.drop();
  await title("画面连接已断开").waitFor({ timeout: 7000 });
  await settle(1500);
  {
    const entries = await log();
    const first = entries.findIndex(entry => entry.veil === "resting");
    assert.ok(entries.slice(0, first).some(entry => entry.frozen !== "-"), "first the frozen frame");
    assert.ok(entries.slice(first).every(entry => entry.veil === "resting"), "then the veil, for good: " + JSON.stringify(entries));
  }
  display.mode("serve");
  await jump(5_000);
  await live();
  assert.deepEqual(errors, []);

  // (e) The Claude Desktop page.
  await page.getByRole("button", { name: /^Claude Desktop/ }).first().click();
  const desk = page.locator(".claude-desktop-view .remote-view");
  const deskTitle = name => desk.getByRole("heading", { name, exact: true });
  await desk.locator(".remote-canvas canvas").waitFor();
  await page.waitForFunction(() => !document.querySelector(".claude-desktop-view .screen-veil"));
  // A drop reads the app's state at once: away for 5 s, the veil.
  await steady();
  const reads = desktopReads;
  display.mode("refuse");
  display.drop();
  await page.waitForFunction(() => document.querySelector(".claude-desktop-view .remote-reconnecting"));
  await settle(300);
  assert.ok(desktopReads > reads, "the page reads the app's state at the drop");
  await deskTitle("画面连接已断开").waitFor({ timeout: 7000 });
  const reopen = desk.getByRole("button", { name: "重新打开 Claude Desktop", exact: true });
  assert.equal(await reopen.count(), 0, "not before 30 s");
  await jump(30_000);
  await reopen.waitFor();
  assert.equal(await deskTitle("画面连接已断开").count(), 1);
  // Under 重新连接画面 it is as tall as it, in the same type (user 12-12).
  const retry = desk.getByRole("button", { name: "重新连接画面", exact: true });
  const [reopenBox, retryBox] = [await reopen.boundingBox(), await retry.boundingBox()];
  assert.equal(reopenBox.height, retryBox.height, "重新打开 Claude Desktop is as tall as 重新连接画面");
  assert.equal(await reopen.evaluate(node => getComputedStyle(node).fontSize), await retry.evaluate(node => getComputedStyle(node).fontSize));
  await shot("desktop-reopen");
  await reopen.click();
  await settle(1500);
  assert.ok(desktopActions.some(action => action.endsWith("/claude-desktop/stop")), "reopen stops the app: " + desktopActions);
  assert.ok(desktopActions.some(action => action.endsWith("/claude-desktop/start")), "then starts it: " + desktopActions);
  display.mode("serve");
  await jump(5_000);
  await page.waitForFunction(() => !document.querySelector(".claude-desktop-view .screen-veil"));

  // A closed app is named by the page, not as a dropped screen.
  await steady();
  await watch(".claude-desktop-view");
  desktop.running = false;
  display.mode("refuse");
  display.drop();
  // 未启动 and 打开 (user 12-12), in a veil of its own (.desktop-not-started).
  await page.locator(".claude-desktop-view .desktop-not-started").getByRole("button", { name: "打开", exact: true }).waitFor({ timeout: 3000 });
  {
    const entries = await log();
    assert.ok(entries.every(entry => entry.veil !== "resting"), "no 画面连接已断开 for a closed app");
  }
  assert.deepEqual(errors, []);
  console.log("PASS: the screen shows nothing for a quick connection, the last frame through a blip (nothing sent or kept, the drag released, focus back), the resting veil after 5 s with unchanging retries, the veil through flapping, and on the Desktop page the app's own state or 重新打开 Claude Desktop after 30 s.");
} catch (error) {
  console.error({ errors, stats: { ...display.stats, events: display.stats.events.slice(-20) }, log: await log().catch(() => null) });
  throw error;
} finally {
  await browser.close();
  await display.close();
}
