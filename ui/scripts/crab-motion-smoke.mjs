// The crab's moods wherever the mark moves (crab-motion.mjs):
//   (a) the home page while stopped: asleep, three z's rising; no wave on
//       arriving asleep; without motion (the system's or the app's setting)
//       nothing moves and the z's stay in place. Its loops are held and
//       moved by a timer (crab-loops.mjs), not run for every frame of the
//       screen; none moves while the window is hidden or settings cover it
//   (b) 启动环境 on the home page: it wakes once, then works while busy
//   (c) ready: idle; each arrival at the home page waves once (hello)
//   (d) the browser and Desktop veils at rest: asleep; 启动环境 from the
//       veil wakes the crab into work without shutting the cage again
//   (e) the startup splash: work, the cage shutting
// Frame strips (light above, dark below) and whole pages go to
// CAGE_CRAB_SHOTS when it is set. Each strip holds every animation of the
// page at the times under the frames; wake and hello are shown by giving a
// held logo their class, as the component does for their 560/900 ms.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import path from "node:path";
import { createWorkbench, openSettings } from "./workbench-fixture.mjs";

const shots = process.env.CAGE_CRAB_SHOTS || "";
const schemes = ["light", "dark"];
const windowShown = (page, shown) => page.evaluate(shown => {
  window.cageWindowVisible = shown;
  window.dispatchEvent(new Event("cage-window-visibility"));
}, shown);
// ahead: animations held further on, by name (the z's in full flight while
// the crab wakes). The window counts as hidden meanwhile, so that the crab's
// own timer does not move them.
const holdAt = async (page, t, ahead = {}) => {
  await windowShown(page, false);
  await page.evaluate(([t, ahead]) => document.getAnimations().forEach(a => {
    a.ran ??= a.playState === "running";
    a.pause();
    a.currentTime = t + (ahead[a.animationName] || 0);
  }), [t, ahead]);
};
const play = async page => {
  await page.evaluate(() => document.getAnimations().forEach(a => { if (a.ran) a.play(); }));
  await windowShown(page, true);
};
// The mark's animations without an end: their states, and whether the
// picture moves within ms (asleep it does at least every 0.4 s).
const endless = logo => logo.evaluate(node => node.getAnimations({ subtree: true })
  .filter(a => a.effect.getTiming().iterations === Infinity).map(a => ({ state: a.playState, time: a.currentTime })));
const held = async logo => (await endless(logo)).map(loop => loop.state);
const moves = async (logo, ms = 1000) => {
  const before = await endless(logo);
  await logo.page().waitForTimeout(ms);
  return (await endless(logo)).some((loop, index) => loop.time !== before[index]?.time);
};
const style = (locator, property) => locator.evaluate((node, property) => getComputedStyle(node)[property], property);

// One strip: the logo and the room its z's take, at each time, in both
// colour schemes. prepare/undo run around each scheme (giving the logo a
// one-shot class).
async function strip(browser, page, logo, name, title, times, { prepare, undo, ahead } = {}) {
  if (!shots) return;
  const rows = [];
  for (const scheme of schemes) {
    await page.emulateMedia({ colorScheme: scheme });
    await page.waitForTimeout(150);
    if (prepare) await prepare();
    const box = await logo.boundingBox();
    const size = box.width;
    const clip = { x: box.x - size * 0.22, y: box.y - size * 0.46, width: size * 1.6, height: size * 1.62 };
    const frames = [];
    for (const t of times) {
      await holdAt(page, t, ahead);
      frames.push({ t, src: "data:image/png;base64," + (await page.screenshot({ clip })).toString("base64") });
    }
    await play(page);
    if (undo) await undo();
    rows.push({ scheme, frames, paper: await page.evaluate(() => getComputedStyle(document.querySelector(".welcome, .environment-veil, .startup-splash") || document.body).backgroundColor) });
  }
  await page.emulateMedia({ colorScheme: "light" });
  const sheet = await browser.newPage({ deviceScaleFactor: 1 });
  await sheet.setContent(`<body style="margin:0;font:13px system-ui,'Microsoft YaHei';background:#f0f0f0">
    <div id="s" style="display:inline-flex;flex-direction:column;gap:10px;padding:12px">
      <div style="color:#333">${title}</div>
      ${rows.map(row => `<div style="display:flex;gap:8px">${row.frames.map(frame => `
        <figure style="margin:0;text-align:center;color:#666">
          <img src="${frame.src}" style="display:block;background:${row.paper}">
          <figcaption>${row.scheme} ${frame.t} ms</figcaption>
        </figure>`).join("")}</div>`).join("")}
    </div></body>`);
  await fs.mkdir(shots, { recursive: true });
  await sheet.locator("#s").screenshot({ path: path.join(shots, `${name}.png`) });
  await sheet.close();
}

// The whole window in both schemes, every animation held at t.
async function whole(page, name, t) {
  if (!shots) return;
  await fs.mkdir(shots, { recursive: true });
  for (const scheme of schemes) {
    await page.emulateMedia({ colorScheme: scheme });
    await page.waitForTimeout(150);
    await holdAt(page, t);
    await page.screenshot({ path: path.join(shots, `${name}-${scheme}.png`), scale: "css" });
    await play(page);
  }
  await page.emulateMedia({ colorScheme: "light" });
}

// Gives a logo a one-shot mood's class for a strip, and takes it back.
const swap = (logo, from, to) => logo.evaluate((node, [from, to]) => node.setAttribute("class", node.getAttribute("class").replace(from, to)), [from, to]);

const desktop = { installed: true, running: false };
let releaseStart = () => {};
const { browser, page, state, errors } = await createWorkbench({
  deviceScaleFactor: 2, viewport: { width: 1280, height: 800 },
  clientContext: { mode: "local", connection_id: "local", client_platform: "windows", server_platform: "windows" },
  async beforeNavigate(page, state) {
    state.status.local_vm_storage = true;
    delete state.account.guest_system;
    state.tabs = [{ id: "web-1", kind: "web", title: "Example", url: "https://example.com/" }];
    await page.route("**/api/environment/guest-systems", route => route.fulfill({ json: { fresh: false, available: false } }));
    await page.route("**/api/claude-desktop", route => route.fulfill({ json: desktop }));
    await page.route("**/api/desktop-instances", route => route.fulfill({ json: { supported: false, instances: [] } }));
    // The home page's crab, each time its mood changes, and its waves.
    await page.addInitScript(() => {
      window.crabMoods = [];
      window.crabWaves = 0;
      let mood = "", waving = false;
      setInterval(() => {
        const logo = document.querySelector(".welcome-logo");
        const now = logo?.getAttribute("data-crab-mood") || "";
        if (now !== mood) window.crabMoods.push(mood = now);
        const wave = Boolean(logo?.classList.contains("crab-hello"));
        if (wave && !waving) window.crabWaves++;
        waving = wave;
      }, 15);
    });
  },
});
page.setDefaultTimeout(10000);
const homeLogo = page.locator(".welcome .welcome-logo");
const moods = () => page.evaluate(() => window.crabMoods.filter(Boolean));
const waves = () => page.evaluate(() => window.crabWaves);
try {
  // (a) Stopped: asleep, three z's of five-by-five cells.
  await page.locator('.welcome[data-environment="stopped"] .home-greeting .welcome-logo[data-crab-mood="sleep"]').waitFor();
  assert.equal(await homeLogo.locator(".cage-mark-z").count(), 3);
  for (const z of await homeLogo.locator(".cage-mark-z").all()) assert.equal(await z.locator("rect").count(), 5);
  assert.equal(await style(homeLogo.locator(".cage-mark-z-1"), "animationName"), "crab-z");
  assert.equal(await style(homeLogo.locator(".cage-mark-body"), "animationName"), "crab-breathe");
  assert.match(await style(homeLogo.locator(".cage-mark-eyes"), "transform"), /^matrix\(1, 0, 0, 0\.15/);
  assert.equal(await homeLogo.locator(".cage-mark-intro").count(), 0, "the home page's cage is already shut");
  await page.waitForTimeout(1500);
  assert.equal(await waves(), 0, "a sleeping crab does not wave");
  assert.deepEqual(await held(homeLogo), Array(4).fill("paused"), "the breath and the z's run for every frame of the screen");
  assert.ok(await moves(homeLogo));
  await windowShown(page, false);
  assert.equal(await moves(homeLogo), false, "the crab moves in a hidden window");
  await windowShown(page, true);
  assert.ok(await moves(homeLogo), "the crab stays still after the window came back");
  await openSettings(page);
  assert.equal(await moves(homeLogo), false, "the crab moves under the settings");
  await page.keyboard.press("Escape");
  await page.getByRole("region", { name: "设置", exact: true }).waitFor({ state: "hidden" });
  assert.ok(await moves(homeLogo), "the crab stays still after the settings closed");
  await strip(browser, page, homeLogo, "sleep-home", "sleep · 首页「环境已停止」时（64 px）· 一个循环 3.6 s", [0, 400, 800, 1200, 1600, 2000, 2400, 2800, 3200]);
  await whole(page, "home-stopped", 2000);
  await strip(browser, page, homeLogo, "wake-home", "wake · 首页按「启动环境」时，一次（560 ms），之后 work", [0, 80, 150, 220, 300, 380, 450, 560], {
    prepare: () => swap(homeLogo, "crab-sleep", "crab-wake"), undo: () => swap(homeLogo, "crab-wake", "crab-sleep"), ahead: { "crab-z": 2000 },
  });

  // Without motion: still, the z's in place. The system's setting, then the app's.
  await page.emulateMedia({ reducedMotion: "reduce" });
  for (const z of await homeLogo.locator(".cage-mark-z").all()) {
    assert.equal(await style(z, "animationName"), "none");
    assert.equal(await style(z, "opacity"), "1", "the z's stay without motion");
  }
  assert.equal(await style(homeLogo.locator(".cage-mark-body"), "animationName"), "none");
  assert.match(await style(homeLogo.locator(".cage-mark-eyes"), "transform"), /^matrix\(1, 0, 0, 0\.15/);
  await strip(browser, page, homeLogo, "sleep-still", "sleep 不动画（系统或设置里减少动态效果）：z 留在原处", [0]);
  await page.emulateMedia({ reducedMotion: "no-preference" });
  await page.waitForFunction(() => document.documentElement.dataset.reducedMotion === "false");
  assert.equal(await style(homeLogo.locator(".cage-mark-z-2"), "animationName"), "crab-z");
  await page.evaluate(() => { document.documentElement.dataset.reducedMotion = "true"; });
  assert.equal(await style(homeLogo.locator(".cage-mark-z-2"), "animationName"), "none");
  assert.equal(await style(homeLogo.locator(".cage-mark-z-2"), "opacity"), "1");
  await page.evaluate(() => { document.documentElement.dataset.reducedMotion = "false"; });
  assert.ok(await moves(homeLogo), "the crab stays still after motion was allowed again");
  assert.deepEqual(await held(homeLogo), Array(4).fill("paused"));

  // (b) 启动环境, held: the crab wakes once, then works.
  const startGate = new Promise(resolve => { releaseStart = resolve; });
  await page.route("**/api/start", async route => { await startGate; await route.fallback(); });
  await page.getByRole("button", { name: "启动环境", exact: true }).click();
  await page.locator('.welcome[data-environment="busy"] .welcome-logo[data-crab-mood="work"]').waitFor();
  assert.deepEqual(await moods(), ["sleep", "wake", "work"]);
  assert.equal(await homeLogo.locator(".cage-mark-zzz").count(), 0, "awake, the z's are gone");
  assert.equal(await style(homeLogo.locator(".cage-mark-crab"), "animationName"), "crab-bob");
  await strip(browser, page, homeLogo, "work-home", "work · 首页「正在准备环境」时（与启动画面同一套：起伏、走路、眨眼）", [0, 300, 600, 900, 3050]);
  await whole(page, "home-busy", 300);

  // (c) Ready: idle, no wave (not an arrival); arriving again waves once.
  releaseStart();
  await page.locator('.welcome[data-environment="ready"] .welcome-logo[data-crab-mood="idle"]').waitFor();
  assert.equal(await style(homeLogo.locator(".cage-mark-eyes"), "animationName"), "crab-idle-blink");
  assert.equal(await style(homeLogo.locator(".cage-mark-gaze"), "animationName"), "crab-glance");
  assert.equal(await waves(), 0, "becoming ready is not an arrival");
  assert.deepEqual(await held(homeLogo), ["paused", "paused"], "the blinks and glances run for every frame of the screen");
  assert.ok(await moves(homeLogo, 4500), "the idle crab does not blink");
  await page.waitForTimeout(600);
  await strip(browser, page, homeLogo, "idle-home", "idle · 首页「环境已就绪」时：不规则眨眼（含一次连眨）、偶尔左右看", [0, 3850, 4500, 8650, 8800, 8980, 9300, 13950]);
  await whole(page, "home-ready", 4500);
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  await homeLogo.waitFor({ state: "hidden" });
  await page.getByRole("button", { name: "首页", exact: true }).click();
  await page.locator(".welcome .welcome-logo.crab-hello").waitFor();
  assert.equal(await style(homeLogo.locator(".cage-mark-claw-left"), "animationName"), "crab-wave");
  await page.locator(".welcome .welcome-logo.crab-hello").waitFor({ state: "detached" });
  await page.waitForTimeout(1200);
  assert.equal(await waves(), 1, "one wave per arrival");
  await strip(browser, page, homeLogo, "hello-home", "hello · 每次回到首页挥钳两下（900 ms，睡着时不挥）", [0, 100, 200, 300, 400, 500, 600, 700, 900], {
    prepare: () => swap(homeLogo, "crab-idle", "crab-idle crab-hello"), undo: () => swap(homeLogo, " crab-hello", ""),
  });

  // (d) The browser's veil opens on a wait (the cage shuts, work), then
  // rests (asleep, nothing shut again); then the Desktop page's at rest.
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  const veil = page.locator(".environment-veil:not(.screen-veil):not(.desktop-veil)");
  const veilLogo = veil.locator(".cage-mark");
  state.status.job = { id: "stop-1", kind: "stop", running: true, message: "正在停止环境…" };
  await veil.getByRole("heading", { name: "正在停止环境", exact: true }).waitFor();
  assert.equal(await veilLogo.getAttribute("data-crab-mood"), "work");
  assert.ok(await veilLogo.evaluate(node => node.classList.contains("cage-mark-intro")), "a veil that opens on a wait shuts the cage");
  assert.equal(await style(veilLogo.locator(".cage-mark-frame"), "animationName"), "crab-cage-frame");
  state.status.job = { id: "stop-1", kind: "stop", running: false };
  Object.assign(state.status, { ready: false, vm_running: false });
  await veil.getByRole("heading", { name: "环境已停止", exact: true }).waitFor();
  assert.equal(await veilLogo.getAttribute("data-crab-mood"), "sleep", "falling asleep needs no transition");
  assert.equal(await veilLogo.locator(".cage-mark-z").count(), 3);
  assert.equal(await style(veilLogo.locator(".cage-mark-frame"), "strokeDashoffset"), "0px");
  await page.waitForTimeout(1200);
  await strip(browser, page, veilLogo, "sleep-veil", "sleep · 浏览器页遮罩「环境已停止」（88 px）· 一个循环 3.6 s", [0, 400, 800, 1200, 1600, 2000, 2400, 2800, 3200]);
  await strip(browser, page, veilLogo, "wake-veil", "wake · 遮罩上按「启动环境」时，一次（560 ms），之后 work；笼子不重画", [0, 80, 150, 220, 300, 380, 450, 560], {
    prepare: () => swap(veilLogo, "crab-sleep", "crab-wake"), undo: () => swap(veilLogo, "crab-wake", "crab-sleep"), ahead: { "crab-z": 2000 },
  });
  await whole(page, "veil-browser-stopped", 2000);
  await page.getByRole("button", { name: /^Claude Desktop/ }).first().click();
  const desktopVeil = page.locator(".desktop-veil");
  await desktopVeil.getByRole("heading", { name: "环境已停止", exact: true }).waitFor();
  assert.equal(await desktopVeil.locator(".cage-mark").getAttribute("data-crab-mood"), "sleep");
  assert.equal(await desktopVeil.locator(".cage-mark-intro").count(), 0, "a veil at rest shows the cage shut");
  await page.waitForTimeout(1200);
  assert.deepEqual(await held(desktopVeil.locator(".cage-mark")), Array(4).fill("paused"));
  assert.ok(await moves(desktopVeil.locator(".cage-mark")));
  await whole(page, "veil-desktop-stopped", 2000);

  // 启动环境 from the browser's veil: rest becomes a wait; the crab wakes
  // into work and the cage stays shut.
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  await veil.getByRole("heading", { name: "环境已停止", exact: true }).waitFor();
  assert.ok(await moves(veilLogo), "the crab stays still on a page shown again");
  await page.unroute("**/api/start");
  await page.route("**/api/start", route => {
    state.status.job = { id: "start-veil", kind: "start", running: true, message: "正在验证代理出口…" };
    return route.fulfill({ json: { id: "start-veil" } });
  });
  await page.evaluate(() => {
    const seen = window.veilMoods = [];
    const look = () => {
      const mood = document.querySelector(".environment-veil:not(.desktop-veil) .cage-mark")?.getAttribute("data-crab-mood");
      if (mood && mood !== seen.at(-1)) seen.push(mood);
      if (mood !== "work") setTimeout(look, 15);
    };
    look();
  });
  const veilMoods = page.waitForFunction(() => window.veilMoods.at(-1) === "work" && window.veilMoods);
  // Awaited below; if a step before fails, its error is the one reported.
  veilMoods.catch(() => {});
  await veil.getByRole("button", { name: "启动环境", exact: true }).click();
  await veil.getByRole("heading", { name: "正在启动环境", exact: true }).waitFor();
  assert.deepEqual(await (await veilMoods).jsonValue(), ["sleep", "wake", "work"]);
  assert.equal(await veil.locator(".cage-mark-intro").count(), 0, "the cage is not shut again");
  assert.equal(await style(veilLogo.locator(".cage-mark-frame"), "animationName"), "none");
  assert.equal(await style(veilLogo.locator(".cage-mark-frame"), "strokeDashoffset"), "0px");
  await page.waitForTimeout(300);
  await strip(browser, page, veilLogo, "work-veil", "work · 遮罩「正在启动环境」（与启动画面相同）", [0, 300, 600, 900, 3050]);

  assert.deepEqual(errors, []);
} finally {
  releaseStart();
  await browser.close();
}

// (e) The startup splash: work, the cage shutting, as before; continuing
// the desktop window's splash, every part starts as far in as it has got.
for (const handoff of [false, true]) {
  const { browser, page, errors } = await createWorkbench({
    deviceScaleFactor: 2, viewport: { width: 1280, height: 800 }, waitForReady: false,
    beforeNavigate: async page => {
      if (handoff) await page.addInitScript(() => { window.cageStartupSplash = { background: "#fbfaf7", dark: false, shown: Date.now() - 2000 }; });
      await page.route("**/api/status", () => {});
    },
  });
  try {
    const logo = page.locator(".startup-splash .cage-mark");
    await logo.waitFor();
    assert.equal(await logo.getAttribute("data-crab-mood"), "work");
    assert.ok(await logo.evaluate(node => node.classList.contains("cage-mark-intro")), "the splash shuts the cage");
    assert.equal(await style(logo.locator(".cage-mark-frame"), "animationName"), "crab-cage-frame");
    if (handoff) {
      for (const part of [".cage-mark-crab", ".cage-mark-legs-a", ".cage-mark-eyes", ".cage-mark-frame", ".cage-mark-bar-2"]) {
        assert.ok(parseFloat(await style(logo.locator(part), "animationDelay")) < -1, part + " carries on from the window's splash");
      }
    } else {
      await strip(browser, page, logo, "splash", "启动画面（未改动）：笼子合上，之后 work", [0, 250, 500, 750, 1000, 3050]);
    }
    assert.deepEqual(errors, []);
  } finally {
    await browser.close();
  }
}
console.log("The crab sleeps on the stopped home page and the resting veils (z's kept without motion), wakes once into work on 启动环境 without shutting the cage again, idles when ready, waves once per arrival, and the splash keeps its animation.");
