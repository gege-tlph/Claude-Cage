import assert from "node:assert/strict";
import test from "node:test";
import { LoadingPoll, loadingReadDelay } from "./browser-loading.mjs";

const settle = () => new Promise(resolve => setImmediate(resolve));

// A poll whose reads answer when the test says so, with timers the test fires.
function fixture({ pending = () => false } = {}) {
  const reads = [], applied = [], timers = [], cleared = [];
  const poll = new LoadingPoll({
    read: () => new Promise((resolve, reject) => reads.push({ resolve, reject })).then(answer => { applied.push(answer); }),
    pending,
    setTimer: (run, delay) => { const timer = { run, delay }; timers.push(timer); return timer; },
    clearTimer: timer => cleared.push(timer),
  });
  return { poll, reads, applied, timers, cleared };
}

test("a slow answer is applied, and changes reported meanwhile read once more", async () => {
  const { poll, reads, applied } = fixture();
  poll.request();
  // Status changes and openings reported while the first read is out.
  poll.request();
  poll.request();
  poll.request();
  assert.equal(reads.length, 1);
  reads[0].resolve("first");
  await settle();
  assert.deepEqual(applied, ["first"]);
  assert.equal(reads.length, 2);
  reads[1].resolve("second");
  await settle();
  assert.deepEqual(applied, ["first", "second"]);
  assert.equal(reads.length, 2);
});

test("while a tab loads, the next read starts the delay after the last answer", async () => {
  let loading = true;
  const { poll, reads, applied, timers } = fixture({ pending: () => loading });
  poll.request();
  await settle();
  // An answer slower than the delay: nothing is scheduled while it is out.
  assert.equal(timers.length, 0);
  reads[0].resolve("slow");
  await settle();
  assert.deepEqual(applied, ["slow"]);
  assert.equal(timers.length, 1);
  assert.equal(timers[0].delay, loadingReadDelay);
  assert.equal(loadingReadDelay, 1200);
  timers[0].run();
  assert.equal(reads.length, 2);
  loading = false;
  reads[1].resolve("done");
  await settle();
  assert.equal(timers.length, 1);
});

test("a reported change reads at once instead of waiting for the delay", async () => {
  const { poll, reads, timers, cleared } = fixture({ pending: () => true });
  poll.request();
  reads[0].resolve("loading");
  await settle();
  assert.equal(timers.length, 1);
  poll.request();
  assert.deepEqual(cleared, [timers[0]]);
  assert.equal(reads.length, 2);
  reads[1].resolve("loading");
  await settle();
  assert.equal(timers.length, 2);
});

test("a failed read lets the next one run", async () => {
  const { poll, reads, timers } = fixture({ pending: () => true });
  poll.request();
  poll.request();
  reads[0].reject(new Error("Browser command timed out: Runtime.evaluate"));
  await settle();
  assert.equal(reads.length, 2);
  reads[1].reject(new Error("Session closed"));
  await settle();
  assert.equal(timers.length, 1);
  timers[0].run();
  assert.equal(reads.length, 3);
});

test("a read that throws at once still ends", async () => {
  let calls = 0;
  const poll = new LoadingPoll({
    read: () => { calls++; if (calls === 1) throw new Error("No split controller"); },
    pending: () => false,
  });
  poll.request();
  await settle();
  poll.request();
  await settle();
  assert.equal(calls, 2);
});
