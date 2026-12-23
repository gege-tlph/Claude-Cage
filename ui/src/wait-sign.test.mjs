import assert from "node:assert/strict";
import test from "node:test";
import { beginWait } from "./wait-sign.mjs";

// A clock that moves only when told, and what the sign showed when.
function bench() {
  let time = 0, next = 0;
  const waiting = new Map(), said = [];
  const timers = { setTimeout: (run, delay) => { waiting.set(++next, { at: time + delay, run }); return next; }, clearTimeout: (id) => waiting.delete(id) };
  const to = async (when) => {
    for (;;) {
      const due = [...waiting].filter(([, item]) => item.at <= when).sort((a, b) => a[1].at - b[1].at)[0];
      if (!due) break;
      waiting.delete(due[0]);
      time = due[1].at;
      due[1].run();
      await Promise.resolve();
    }
    time = when;
    await Promise.resolve();
  };
  return { said, to, end: beginWait((on) => said.push([time, on]), { timers, now: () => time }) };
}

test("a wait over within 400 ms shows nothing", async () => {
  const { said, to, end } = bench();
  await to(399);
  await end();
  await to(5000);
  assert.deepEqual(said, []);
});

test("one that shows stays at least 400 ms", async () => {
  const { said, to, end } = bench();
  await to(450);
  let over = false;
  const ended = end().then(() => { over = true; });
  await to(790);
  assert.equal(over, false, "what comes next waits for the sign");
  await to(800);
  await ended;
  assert.deepEqual(said, [[400, true], [800, false]]);
  const long = bench();
  await long.to(3000);
  await long.end();
  assert.deepEqual(long.said, [[400, true], [3000, false]]);
});
