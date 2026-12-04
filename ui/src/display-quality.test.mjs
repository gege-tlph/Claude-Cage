import assert from "node:assert/strict";
import test from "node:test";
import { createMotionQuality, watchMotion, MOVING_QUALITY, STILL_QUALITY } from "./display-quality.mjs";

function clock() {
  let now = 0, timers = [];
  return {
    setTimer: (fn, ms) => { const t = { fn, at: now + ms }; timers.push(t); return t; },
    clearTimer: (t) => { timers = timers.filter(x => x !== t); },
    advance(ms) {
      now += ms;
      for (const t of timers.filter(x => x.at <= now)) { timers = timers.filter(x => x !== t); t.fn(); }
    },
  };
}

test("quality drops while the viewer operates and returns once it stops", () => {
  const c = clock(), applied = [];
  const motion = createMotionQuality({ apply: q => applied.push(q), settle: 700, ...c });
  assert.deepEqual(applied, [STILL_QUALITY]);
  motion.moved();
  c.advance(300);
  motion.moved();
  c.advance(300);
  motion.moved();
  assert.deepEqual(applied, [STILL_QUALITY, MOVING_QUALITY], "one change for a whole gesture");
  c.advance(699);
  assert.equal(motion.quality, MOVING_QUALITY);
  c.advance(1);
  assert.deepEqual(applied, [STILL_QUALITY, MOVING_QUALITY, STILL_QUALITY]);
});

test("a disposed controller changes nothing", () => {
  const c = clock(), applied = [];
  const motion = createMotionQuality({ apply: q => applied.push(q), ...c });
  motion.moved();
  motion.dispose();
  c.advance(5000);
  motion.moved();
  assert.deepEqual(applied, [STILL_QUALITY, MOVING_QUALITY]);
});

test("wheel, a drag and keys count as motion; hovering does not", () => {
  const listeners = {};
  const element = {
    addEventListener: (type, fn) => { listeners[type] = fn; },
    removeEventListener: (type) => { delete listeners[type]; },
  };
  let moved = 0, disposed = false;
  const stop = watchMotion(element, { moved: () => moved++, dispose: () => { disposed = true; } });
  listeners.wheel({});
  listeners.pointermove({ buttons: 0 });
  listeners.pointermove({ buttons: 1 });
  listeners.keydown({});
  assert.equal(moved, 3);
  stop();
  assert.deepEqual(Object.keys(listeners), []);
  assert.equal(disposed, true);
});
