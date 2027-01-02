import assert from "node:assert/strict";
import fs from "node:fs";
import test from "node:test";
import { CLOSED_UP, headerForm, headerHolds, screenSettled, turned } from "./app-page-header.mjs";
import { screenConnection } from "./screen-connection.mjs";
import { STANDING } from "./gpu-head.mjs";

const css = fs.readFileSync(new URL("./app-page-header.css", import.meta.url), "utf8");

test("a page has its header unless the application runs", () => {
  assert.deepEqual(headerForm(false), { away: false, moving: false });
  assert.deepEqual(headerForm(undefined), { away: false, moving: false });
  assert.deepEqual(headerForm(true), { away: true, moving: false });
});

test("the header turns once, and is there at once where motion is reduced", () => {
  const up = headerForm(false);
  const closing = turned(up, true);
  assert.deepEqual(closing, { away: true, moving: true });
  assert.equal(turned(closing, true), closing, "told again, it goes on");
  assert.deepEqual(turned(closing, false), { away: false, moving: true }, "turned round on its way");
  assert.deepEqual(turned(up, true, true), { away: true, moving: false });
});

test("下载 is in the header or in the title bar, never in both", () => {
  assert.equal(headerHolds(headerForm(false)), true);
  assert.equal(headerHolds({ away: true, moving: true }), true, "until the bar stands in");
  assert.equal(headerHolds(headerForm(true)), false);
  assert.equal(headerHolds({ away: false, moving: true }), true, "from the start as it opens");
});

test("the header waits for the picture, and not for a screen that is lost", () => {
  let now = 0;
  const timers = [], clock = { setTimeout: (run, delay) => timers.push({ at: now + delay, run }) , clearTimeout: (id) => { if (timers[id - 1]) timers[id - 1].run = null; } };
  const pass = (until) => { for (const timer of [...timers].sort((a, b) => a.at - b.at)) if (timer.run && timer.at <= until) { now = timer.at; const { run } = timer; timer.run = null; run(); } now = until; };
  let shown, attempt;
  const screen = screenConnection({ onChange: (next) => { shown = next; }, onAttempt: (id) => { attempt = id; }, timers: clock, now: () => now });
  assert.equal(screenSettled(screen.state()), false, "not wanted yet");
  screen.resume();
  assert.equal(screenSettled(shown), false, "just opened");
  pass(450);
  assert.equal(shown.veil, "waiting");
  assert.equal(screenSettled(shown), false, "正在连接画面");
  screen.connected(attempt);
  screen.framed(attempt);
  assert.equal(shown.shown, true);
  assert.equal(screenSettled(shown), true);
  pass(5000);
  screen.failed(attempt);
  assert.equal(shown.frozen, true);
  assert.equal(screenSettled(shown), true, "the last picture still shows");
  assert.equal(screenSettled({ veil: "resting" }), true, "画面连接已断开: the bar has 关闭");
  assert.equal(screenSettled(undefined), false);
});

test("the styles take as long as the header does", () => {
  const [, duration, delay] = css.match(/--closing: (\d+)ms cubic-bezier\([^)]*\) (\d+)ms;/);
  assert.equal(Number(duration) + Number(delay), CLOSED_UP);
  const waits = [...css.matchAll(/visibility 0s (\d+)ms|color \d+ms linear (\d+)ms/g)].map((m) => Number(m[1] || m[2]));
  assert.equal(waits.length, 3);
  assert.ok(waits.every((wait) => wait === CLOSED_UP), waits.join());
  assert.match(css, /\[data-reduced-motion="true"\]/);
  assert.match(css, /@media \(prefers-reduced-motion: reduce\)/);
});

test("over a guest's own picture the header is followed like the title bar", () => {
  assert.ok(STANDING.split(", ").includes(".app-page-header"));
  // Never see-through there: its box itself does not fade.
  const box = css.match(/\.management-header\.app-page-header\[data-away\] \{([^}]*)\}/)[1];
  assert.doesNotMatch(box, /opacity|clip-path|scale/);
});
