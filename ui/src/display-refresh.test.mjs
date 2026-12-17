import assert from "node:assert/strict";
import test from "node:test";
import { createRefreshReporter } from "./display-refresh.mjs";

const settle = () => new Promise((resolve) => setImmediate(resolve));

function harness(fail = () => false) {
  const sent = [], timers = [];
  const reporter = createRefreshReporter({
    send: async (hz) => {
      sent.push(hz);
      if (fail(hz, sent.length)) throw new Error("unreachable");
    },
    setTimer: (fn) => { timers.push(fn); return timers.length; },
    clearTimer: () => {},
  });
  return { reporter, sent, timers };
}

test("the rate is named once the environment is up, and again after each start", async () => {
  const { reporter, sent } = harness();
  reporter.rate(240);
  await settle();
  assert.deepEqual(sent, []);
  reporter.environment(true);
  await settle();
  assert.deepEqual(sent, [240]);
  reporter.environment(true);
  reporter.rate(240);
  await settle();
  assert.deepEqual(sent, [240]);
  reporter.environment(false);
  reporter.environment(true);
  await settle();
  assert.deepEqual(sent, [240, 240]);
});

test("a changed rate is named while the environment is up", async () => {
  const { reporter, sent } = harness();
  reporter.environment(true);
  reporter.rate(60);
  await settle();
  reporter.rate(144);
  await settle();
  assert.deepEqual(sent, [60, 144]);
});

test("an unknown rate is never named", async () => {
  const { reporter, sent } = harness();
  reporter.environment(true);
  for (const value of [null, undefined, 0, -1, NaN, "fast"]) reporter.rate(value);
  await settle();
  assert.deepEqual(sent, []);
});

test("a failed report is tried again a few times, then waits for a change", async () => {
  const { reporter, sent, timers } = harness(() => true);
  reporter.environment(true);
  reporter.rate(120);
  await settle();
  for (let i = 0; i < 10 && timers.length; i++) {
    timers.shift()();
    await settle();
  }
  assert.equal(sent.length, 6);
  reporter.rate(60);
  await settle();
  assert.equal(sent.at(-1), 60);
});

test("a disposed reporter names nothing", async () => {
  const { reporter, sent } = harness();
  reporter.dispose();
  reporter.environment(true);
  reporter.rate(120);
  await settle();
  assert.deepEqual(sent, []);
});

// Reports that end when the test says so.
function pending() {
  const reports = [], timers = [];
  const reporter = createRefreshReporter({
    send: (hz) => new Promise((resolve, reject) => reports.push({ hz, resolve, reject })),
    setTimer: (fn) => { timers.push(fn); return timers.length; },
    clearTimer: () => {},
  });
  return { reporter, reports, timers };
}

test("a report that ends after the environment stopped is not kept for the next one", async () => {
  const { reporter, reports } = pending();
  reporter.environment(true);
  reporter.rate(240);
  assert.equal(reports.length, 1);
  reporter.environment(false);
  reporter.environment(true);
  // The sender is still taken by the report to the stopped environment.
  assert.equal(reports.length, 1);
  reports[0].resolve();
  await settle();
  assert.deepEqual(reports.map(report => report.hz), [240, 240]);
  reports[1].resolve();
  await settle();
  reporter.rate(240);
  await settle();
  assert.equal(reports.length, 2);
});

test("a late answer while the environment is down leaves the rate to be named at the next start", async () => {
  const { reporter, reports } = pending();
  reporter.environment(true);
  reporter.rate(144);
  reporter.environment(false);
  reports[0].resolve();
  await settle();
  assert.equal(reports.length, 1);
  reporter.environment(true);
  await settle();
  assert.deepEqual(reports.map(report => report.hz), [144, 144]);
});

test("a late failure for a stopped environment schedules no retry", async () => {
  const { reporter, reports, timers } = pending();
  reporter.environment(true);
  reporter.rate(120);
  reporter.environment(false);
  reporter.environment(true);
  reports[0].reject(new Error("environment stopped"));
  await settle();
  assert.equal(timers.length, 0);
  assert.deepEqual(reports.map(report => report.hz), [120, 120]);
});

test("a rate changed while a report is out is named when it ends", async () => {
  const { reporter, reports } = pending();
  reporter.environment(true);
  reporter.rate(60);
  reporter.rate(165);
  assert.equal(reports.length, 1);
  reports[0].resolve();
  await settle();
  assert.deepEqual(reports.map(report => report.hz), [60, 165]);
});
