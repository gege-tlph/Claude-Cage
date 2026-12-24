import assert from "node:assert/strict";
import fs from "node:fs";
import test from "node:test";
import { LOOPS, crabLoops, nextChange } from "./crab-loops.mjs";

const css = ["crab-motion.css", "holiday.css"].map((name) => fs.readFileSync(new URL(name, import.meta.url), "utf8")).join("\n");

// The offsets of a loop's keyframes as the browser gives them, 0 and 1 included.
function offsetsOf(name) {
  const body = css.slice(css.indexOf(`@keyframes ${name} {`)).split("\n}")[0];
  const percents = [...body.matchAll(/([\d.]+)%(?=[^{}]*\{)/g)].map(([, value]) => Number(value) / 100);
  return [...new Set([0, ...percents, 1])].sort((a, b) => a - b);
}
const durations = { "crab-breathe": 3600, "crab-z": 3600, "crab-idle-blink": 16400, "crab-glance": 11300 };

// A page's clock: timers run on time, or late by what the test says.
function clock() {
  let at = 0, id = 0;
  const waiting = new Map();
  return {
    now: () => at,
    waiting,
    timers: {
      setTimeout: (run, ms) => { waiting.set(++id, { run, due: at + ms }); return id; },
      clearTimeout: (timer) => waiting.delete(timer),
    },
    run(ms, late = 0) {
      const end = at + ms;
      for (;;) {
        const [next] = [...waiting].filter(([, timer]) => timer.due + late <= end).sort((a, b) => a[1].due - b[1].due);
        if (!next) break;
        waiting.delete(next[0]);
        at = Math.max(at, next[1].due + late);
        next[1].run();
      }
      at = end;
    },
  };
}

// A CSS animation that is running, as the browser hands it out.
function animation(name, { delay = 0, currentTime = 0 } = {}) {
  let time = currentTime;
  return {
    animationName: name, playState: "running", writes: [],
    pause() { this.playState = "paused"; },
    get currentTime() { return time; },
    set currentTime(value) { time = value; this.writes.push(value); },
    effect: {
      getTiming: () => ({ delay, duration: durations[name] || 1000 }),
      getKeyframes: () => (LOOPS.has(name) ? offsetsOf(name) : [0, 1]).map((computedOffset) => ({ computedOffset })),
    },
  };
}
// The keyframe shown at a time: -1 in the delay, else round and keyframe.
function shown(loop, time) {
  const { delay, duration } = loop.effect.getTiming(), into = time - delay;
  if (into < 0) return "-1";
  const round = Math.floor(into / duration), part = into / duration - round;
  return `${round}:${loop.effect.getKeyframes().findLastIndex(({ computedOffset }) => computedOffset <= part)}`;
}
const mark = (...animations) => ({ animations, getAnimations() { return this.animations; } });

test("every endless animation of the resting crab is held, the working one's are not", () => {
  const endless = new Map();
  for (const [, selector, body] of css.matchAll(/^(:where\([^\n{]*)\{([^}]*)\}/gm)) {
    const name = body.match(/animation: ([\w-]+) [^;]*infinite/)?.[1];
    if (name) endless.set(name, selector);
  }
  const resting = [...endless].filter(([, selector]) => !selector.includes(".crab-work")).map(([name]) => name);
  assert.deepEqual(resting.sort(), [...LOOPS].sort());
  for (const name of LOOPS) assert.equal(Number(css.match(new RegExp(`animation: ${name} ([\\d.]+)s`))[1]) * 1000, durations[name], name);
});

test("a loop changes at its delay, at each keyframe and at each new round", () => {
  const loop = { delay: 600, duration: 1000, offsets: [0, 0.25, 0.5, 1] };
  assert.equal(nextChange(0, loop), 600);
  assert.equal(nextChange(600, loop), 850);
  assert.equal(nextChange(850, loop), 1100);
  assert.equal(nextChange(1100, loop), 1600);
  assert.equal(nextChange(1600, loop), 1850);
});

test("held loops show at any moment what they would running, and are written to only when that changes", () => {
  const page = clock();
  const loops = [animation("crab-breathe"), animation("crab-z"), animation("crab-z", { delay: 600 }), animation("crab-z", { delay: 1200 }),
    animation("crab-idle-blink"), animation("crab-glance")];
  crabLoops(mark(...loops), { still: () => false, timers: page.timers, now: page.now });
  let late = 0;
  for (let at = 1; at <= 40_000; at++) {
    page.run(1);
    for (const loop of loops) {
      assert.equal(loop.playState, "paused");
      if (shown(loop, loop.currentTime) !== shown(loop, at)) late++;
    }
  }
  const writes = loops.reduce((sum, loop) => sum + loop.writes.length, 0);
  // Two milliseconds at most behind the keyframe, once per change.
  assert.ok(late <= 2 * writes, `${late} ms late over ${writes} changes`);
  // 40 s of frames at 240 Hz are 9600.
  assert.ok(writes < 350, `${writes} changes in 40 s`);
});

test("a timer that comes late goes straight to the present, once", () => {
  const page = clock(), blink = animation("crab-idle-blink");
  crabLoops(mark(blink), { still: () => false, timers: page.timers, now: page.now });
  const before = blink.writes.length;
  page.run(60_000, 50_000);
  assert.equal(blink.writes.length, before + 1);
  assert.equal(shown(blink, blink.currentTime), shown(blink, 3806 + 50_000));
});

test("while nobody sees it nothing waits, and it goes on from where it stood", () => {
  const page = clock(), breath = animation("crab-breathe");
  let hidden = false;
  const loops = crabLoops(mark(breath), { still: () => hidden, timers: page.timers, now: page.now });
  page.run(1000);
  hidden = true;
  loops.look();
  assert.equal(page.waiting.size, 0);
  const writes = breath.writes.length;
  page.run(600_000);
  assert.equal(breath.writes.length, writes);
  hidden = false;
  loops.look();
  page.run(790);
  assert.equal(breath.writes.length, writes, "1.79 s into its breath, not yet at 1.8 s");
  page.run(20);
  assert.equal(breath.writes.length, writes + 1);
  assert.ok(Math.abs(breath.currentTime - 1800) < 5);
  loops.stop();
  assert.equal(page.waiting.size, 0);
});

test("one that starts while nobody sees it is held at once and moves afterwards", () => {
  const page = clock(), here = mark();
  let hidden = true;
  const loops = crabLoops(here, { still: () => hidden, timers: page.timers, now: page.now });
  const breath = animation("crab-breathe");
  here.animations = [breath];
  loops.take({ animationName: "crab-breathe" });
  page.run(5000);
  assert.equal(breath.playState, "paused");
  assert.equal(breath.currentTime, 0);
  hidden = false;
  loops.look();
  page.run(1810);
  assert.ok(breath.currentTime >= 1800);
});

test("a loop another animation replaced is left alone; the one that comes after it is taken", () => {
  const page = clock(), here = mark(animation("crab-breathe"), animation("crab-idle-blink"));
  const loops = crabLoops(here, { still: () => false, timers: page.timers, now: page.now });
  page.run(1000);
  const [breath, gone] = here.animations;
  gone.playState = "idle";
  const writes = gone.writes.length;
  const wave = animation("crab-wave"), next = animation("crab-idle-blink");
  here.animations = [breath, wave, next];
  loops.take({ animationName: "crab-wave" });
  assert.equal(next.playState, "running", "a one-off starting is no reason to look");
  loops.take({ animationName: "crab-idle-blink" });
  assert.equal(wave.playState, "running", "a one-off plays by itself");
  assert.equal(next.playState, "paused");
  page.run(810);
  assert.ok(Math.abs(breath.currentTime - 1800) < 5, "the breath kept its time");
  page.run(30_000);
  assert.equal(gone.writes.length, writes);
  for (const each of here.animations) each.playState = "idle";
  page.run(10_000);
  assert.equal(page.waiting.size, 0, "nothing left to move, nothing waits");
});
