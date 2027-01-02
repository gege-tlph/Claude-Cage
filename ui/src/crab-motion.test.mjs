import assert from "node:assert/strict";
import fs from "node:fs";
import test from "node:test";
import { ALARM_MARK, SLEEP_ZS, homeMood, setSplashShowing, splashShown, subscribeSplash, zGlyph } from "./crab-motion.mjs";

const css = fs.readFileSync(new URL("./crab-motion.css", import.meta.url), "utf8");

test("the home page's crab follows the environment", () => {
  assert.equal(homeMood("stopped"), "sleep");
  assert.equal(homeMood("busy"), "work");
  assert.equal(homeMood("connecting"), "work");
  assert.equal(homeMood("ready"), "idle");
  assert.equal(homeMood(""), "", "no status yet: a still mark");
});

test("a z is a top row, a diagonal from the upper right and a bottom row of whole cells", () => {
  assert.deepEqual(zGlyph(5, 2, 10, 20), [
    { x: 10, y: 20, width: 10, height: 2 },
    { x: 16, y: 22, width: 2, height: 2 },
    { x: 14, y: 24, width: 2, height: 2 },
    { x: 12, y: 26, width: 2, height: 2 },
    { x: 10, y: 28, width: 10, height: 2 },
  ]);
});

test("the three z's grow toward the upper right, the first inside the cage above the crab", () => {
  const boxes = SLEEP_ZS.map(rects => ({ x: rects[0].x, y: rects[0].y, size: rects[0].width }));
  for (let index = 1; index < boxes.length; index++) {
    assert.ok(boxes[index].size > boxes[index - 1].size, "larger");
    assert.ok(boxes[index].x > boxes[index - 1].x + boxes[index - 1].size - 1, "to the right");
    assert.ok(boxes[index].y + boxes[index].size < boxes[index - 1].y + boxes[index - 1].size, "higher");
  }
  const [first] = boxes;
  // Between the right bar (ends at 71) and the frame (inside from 89.1),
  // below the frame's top (inside from 15.9) and above the crab (29.5),
  // with room to start below its place and to rise above it.
  const rise = Number(css.match(/\.cage-mark-z-1 \{ --z-rise: (\d+)px; \}/)[1]);
  assert.ok(first.x >= 71 && first.x + first.size <= 89.1);
  assert.ok(first.y - rise >= 15.9 && first.y + first.size + rise <= 29.5);
  for (const rects of SLEEP_ZS) for (const rect of rects) {
    for (const value of Object.values(rect)) assert.ok(Number.isInteger(value), "whole units");
  }
});

test("each mood has its motion, and without motion the z's stay", () => {
  for (const [selector, animation] of [
    [":where(.crab-work) .cage-mark-crab", "crab-bob"],
    [":where(.crab-sleep) .cage-mark-body", "crab-breathe"],
    [":where(.crab-sleep, .crab-wake) .cage-mark-z", "crab-z"],
    [":where(.crab-wake) .cage-mark-crab", "crab-hop"],
    [":where(.crab-idle) .cage-mark-eyes", "crab-idle-blink"],
    [":where(.crab-idle) .cage-mark-gaze", "crab-glance"],
    [":where(.crab-hello) .cage-mark-claw", "crab-wave"],
  ]) {
    const rule = css.slice(css.indexOf(selector + " {"));
    assert.ok(css.includes(selector + " {"), selector);
    assert.match(rule.slice(0, rule.indexOf("}")), new RegExp(`animation: ${animation} `), selector);
    assert.ok(css.includes(`@keyframes ${animation} {`), animation);
  }
  // The z's are drawn where they rest: only the animation hides them, so
  // with it stopped (reduced motion) all three show.
  assert.doesNotMatch(css.slice(css.indexOf(".cage-mark-z rect {"), css.indexOf(".cage-mark-z-1")), /opacity/);
  assert.match(css, /@media \(prefers-reduced-motion: reduce\) \{\s*\.cage-mark,\s*\.cage-mark \* \{\s*animation: none !important;/);
  // Steps only, transform and opacity only, in the crab's own keyframes.
  for (const [, body] of css.matchAll(/@keyframes crab-(?!cage)[\w-]+ \{([\s\S]*?)\n\}/g)) {
    for (const [, property] of body.matchAll(/([\w-]+):/g)) assert.ok(["transform", "opacity"].includes(property), property);
  }
});

test("the hello waits while the startup splash covers the page", () => {
  const seen = [];
  const stop = subscribeSplash(() => seen.push(splashShown()));
  setSplashShowing(true);
  setSplashShowing(true);
  setSplashShowing(false);
  stop();
  setSplashShowing(true);
  setSplashShowing(false);
  assert.deepEqual(seen, [true, false]);
});

test("the alarm's \"!\" stands right of the cage, its dot a cell under its bar", () => {
  const [bar, dot] = ALARM_MARK;
  // The cage's frame ends at 92.7 (cage-logo.jsx).
  assert.ok(bar.x > 92.7 && dot.x === bar.x && dot.width === bar.width);
  assert.equal(bar.height, 3 * bar.width);
  assert.equal(dot.y - (bar.y + bar.height), bar.width);
  assert.equal(dot.height, dot.width);
});

test("the first run draws the mark as the home page does: no tile, and a crab that moves", () => {
  const read = (name) => fs.readFileSync(new URL(name, import.meta.url), "utf8");
  for (const [file, selector] of [["style.css", ".welcome-logo"], ["ferry-setup.css", ".setup-choice-logo"], ["account.css", ".account-welcome-logo"], ["startup-brand.css", ".startup-brand .cage-mark"]]) {
    const rule = read(file).match(new RegExp(`^${selector.replaceAll(".", "\\.")} \\{([^}]*)\\}`, "m"))?.[1] ?? "";
    assert.match(rule, /--cage-mark-tile: transparent;/, `${selector} has a tile`);
    assert.doesNotMatch(rule, /box-shadow|border-radius/, `${selector} looks like a box`);
  }
  for (const [file, name] of [["ferry-setup.jsx", "setup-choice-logo"], ["account.jsx", "ferry-card-mark account-welcome-logo"]])
    assert.match(read(file), new RegExp(`<CageLogo className="${name}" mood="idle" hello="setup" />`), `the crab of ${name} stands still`);
});
