import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath, pathToFileURL } from "node:url";

const { CAGE_BROWSER_TEST_PLAYWRIGHT, CAGE_BROWSER_TEST_CHROMIUM } = process.env;
const css = (name) => fileURLToPath(new URL(`../src/${name}`, import.meta.url));

// Mirrors the markup DesktopTitleBar (desktop-title-bar.jsx) renders in a
// numbered account Desktop's pane: pinned, a header row above the screen;
// unpinned, a floating bar and its tab over the screen's top.
const bar = `<strong class="account-desktop-title">#01 Work</strong>
  <span class="account-browser-actions"><button>Browser</button></span>
  <button>Close</button>
  <button class="icon-button desktop-toolbar-pin" aria-label="Pin">p</button>`;
const pane = ({ pinned, shown = false, split = false }) => pinned
  ? `<header class="desktop-title-bar account-browser-header">${bar}</header><div class="account-desktop-screen"></div>`
  : `<div class="desktop-title-float"${shown ? " data-shown" : ""}>
      <header class="desktop-title-bar account-browser-header">${bar}</header>
      ${split ? `<span class="desktop-title-tag">#01 Work</span>` : `<span class="desktop-title-tag desktop-title-handle"></span>`}
    </div>
    <div class="account-desktop-screen"></div>`;
const page1 = (opts, rtl = false) => `
  <style>body { margin: 0; height: 100vh; } .account-desktop-shell { height: 100vh; }</style>
  <div dir="${rtl ? "rtl" : "ltr"}" class="account-desktop-shell">
    <div class="account-desktop-panes">
      <section class="account-desktop-pane">${pane(opts)}</section>
    </div>
  </div>`;

test("a Desktop title bar is a row when pinned and floats over the screen's top when not (user 12-13)", {
  skip: !CAGE_BROWSER_TEST_PLAYWRIGHT || !CAGE_BROWSER_TEST_CHROMIUM,
}, async (t) => {
  const { chromium } = await import(pathToFileURL(CAGE_BROWSER_TEST_PLAYWRIGHT));
  const browser = await chromium.launch({ executablePath: CAGE_BROWSER_TEST_CHROMIUM });
  t.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 960, height: 640 }, reducedMotion: "reduce" });
  const load = async (html) => {
    await page.setContent(html);
    await page.addStyleTag({ path: css("style.css") });
    await page.addStyleTag({ path: css("claude-desktop.css") });
  };

  await load(page1({ pinned: true }));
  const pinnedScreen = await page.locator(".account-desktop-screen").boundingBox();
  const header = await page.locator("header").boundingBox();
  assert.ok(header.height > 0 && pinnedScreen.y >= header.height, "the pinned bar sits above the screen");
  assert.equal(header.width, 960, "the pinned bar is a full row");

  for (const rtl of [false, true]) {
    await load(page1({ pinned: false }, rtl));
    const screen = await page.locator(".account-desktop-screen").boundingBox();
    assert.equal(screen.y, 0);
    assert.equal(screen.height, 640, "an unpinned bar leaves the screen the full height");
    // Hidden: above the top edge, invisible, and the pointer passes through.
    const hidden = await page.locator("header").boundingBox();
    assert.ok(hidden.y + hidden.height <= 0, `the hidden bar is above the pane (rtl=${rtl}): ${JSON.stringify(hidden)}`);
    assert.equal(await page.locator("header").evaluate((node) => getComputedStyle(node).pointerEvents), "none");
    const handle = await page.locator(".desktop-title-tag").boundingBox();
    assert.ok(Math.abs(handle.x + handle.width / 2 - 480) <= 1, "the handle is centred");
    assert.ok(handle.height <= 12, "the handle is small");

    await load(page1({ pinned: false, shown: true }, rtl));
    const shown = await page.locator("header").boundingBox();
    assert.equal(shown.y, 0, "the shown bar comes down to the pane's top");
    assert.ok(shown.width < 960 - 24 + 1, "the bar is as wide as its content, inside the pane");
    assert.ok(Math.abs(shown.x + shown.width / 2 - 480) <= 1, `the bar is centred (rtl=${rtl})`);
    assert.equal((await page.locator(".account-desktop-screen").boundingBox()).height, 640, "showing the bar does not resize the screen");
    const pin = await page.getByRole("button", { name: "Pin" }).boundingBox();
    assert.ok(pin.x >= shown.x && pin.x + pin.width <= shown.x + shown.width, "the pin is inside the bar");
    assert.equal(await page.locator(".desktop-title-tag").evaluate((node) => getComputedStyle(node).opacity), "0");
  }

  // A split: each half has its own tab, with the name, over its own screen;
  // a pinned half and an unpinned half keep their own heights.
  await load(`
    <style>body { margin: 0; height: 100vh; } .account-desktop-shell { height: 100vh; }</style>
    <div class="account-desktop-shell">
      <div class="account-desktop-panes">
        <section class="account-desktop-pane split-default-pane">${pane({ pinned: false, split: true })}</section>
        <section class="account-desktop-pane">${pane({ pinned: true })}</section>
      </div>
    </div>
  `);
  const [left, right] = await page.locator(".account-desktop-pane").evaluateAll((nodes) => nodes.map((node) => node.getBoundingClientRect().toJSON()));
  const tab = await page.locator(".desktop-title-tag").boundingBox();
  assert.ok(tab.x >= left.x && tab.x + tab.width <= left.x + left.width, "the tab stays over its own half");
  assert.ok(Math.abs(tab.x + tab.width / 2 - (left.x + left.width / 2)) <= 1, "the tab is centred on its half");
  assert.equal(await page.locator(".desktop-title-tag").textContent(), "#01 Work");
  const [leftScreen, rightScreen] = await page.locator(".account-desktop-screen").evaluateAll((nodes) => nodes.map((node) => node.getBoundingClientRect().toJSON()));
  assert.equal(leftScreen.y, 0);
  assert.equal(leftScreen.height, 640);
  assert.ok(rightScreen.y > 0 && rightScreen.y < 64, "the pinned half keeps its row");
  assert.ok(right.x >= left.x + left.width - 1);
});
