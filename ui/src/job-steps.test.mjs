import assert from "node:assert/strict";
import test from "node:test";
import { aboutJob, clock, desktopPercent, progressShare, stalledMinutes, stepCount, STALL_MS } from "./job-steps.mjs";

const job = (...states) => ({ steps: states.map((state, index) => ({ key: "k" + index, label: "L" + index, state })) });

test("step count names the step under way", () => {
  assert.equal(stepCount({}), null);
  assert.deepEqual(stepCount(job("", "", "")), { done: 0, total: 3, at: 1 });
  assert.deepEqual(stepCount(job("done", "running", "")), { done: 1, total: 3, at: 2 });
  assert.deepEqual(stepCount(job("done", "failed", "")), { done: 1, total: 3, at: 2 });
  assert.deepEqual(stepCount(job("done", "done", "done")), { done: 3, total: 3, at: 3 });
});

test("clock reads minutes and hours", () => {
  assert.equal(clock(0), "0:00");
  assert.equal(clock(21_400), "0:21");
  assert.equal(clock(192_000), "3:12");
  assert.equal(clock(3_729_000), "1:02:09");
  assert.equal(clock(-5), "0:00");
});

test("a step goes quiet only after two minutes", () => {
  assert.equal(stalledMinutes(STALL_MS - 1), 0);
  assert.equal(stalledMinutes(STALL_MS), 2);
  assert.equal(stalledMinutes(400_000), 6);
});

test("the edge shows done steps and the running one", () => {
  assert.deepEqual(progressShare(job("done", "running", "", "")), { done: 0.25, current: 0.25 });
  assert.deepEqual(progressShare(job("done", "failed", "", "")), { done: 0.25, current: 0 });
  assert.equal(progressShare({}), null);
});

test("the About page holds the update jobs' details", () => {
  assert.equal(aboutJob({ kind: "environment-tools" }), true);
  assert.equal(aboutJob({ kind: "claude-desktop-update" }), true);
  assert.equal(aboutJob({ kind: "start" }), false);
  assert.equal(aboutJob(null), false);
});

test("a Desktop install's bar reads as a percent", () => {
  assert.equal(desktopPercent({ setup_progress: { phase: "desktop", received: 455, total: 1000 } }), 45);
  assert.equal(desktopPercent({ setup_progress: { phase: "desktop", received: 0, total: 1000 } }), 0);
  assert.equal(desktopPercent({ setup_progress: { phase: "image", received: 5, total: 10 } }), null);
  assert.equal(desktopPercent({}), null);
});

test("an application's install shows its percent as the Desktop's does", () => {
  assert.equal(desktopPercent({ setup_progress: { phase: "desktop-app", received: 495, total: 1000 } }), 49);
  assert.equal(desktopPercent({ setup_progress: { phase: "tools", received: 495, total: 1000 } }), null);
});
