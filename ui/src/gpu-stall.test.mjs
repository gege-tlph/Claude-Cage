import assert from "node:assert/strict";
import test from "node:test";
import { gpuStalled, subscribeGpuStall } from "./gpu-stall.mjs";

function shellWindow(value) {
  const listeners = new Map();
  return {
    cageGpuStalled: value,
    addEventListener: (type, f) => listeners.set(f, type),
    removeEventListener: (type, f) => listeners.delete(f),
    // As the shell does: the value, then the event.
    publish(stalled) { this.cageGpuStalled = stalled; for (const [f, type] of [...listeners]) if (type === "cage-gpu-stall") f(); },
    get listening() { return listeners.size; },
  };
}

test("only the shell's true is a stall", () => {
  assert.equal(gpuStalled(shellWindow(true)), true);
  for (const value of [false, undefined, null, 1, "true"]) assert.equal(gpuStalled(shellWindow(value)), false, String(value));
  assert.equal(gpuStalled({}), false);
  assert.equal(gpuStalled(undefined), false);
});

test("subscribers hear each publish, until they stop", () => {
  const win = shellWindow(false);
  const heard = [];
  const stop = subscribeGpuStall(() => heard.push(gpuStalled(win)), win);
  win.publish(true);
  win.publish(false);
  assert.deepEqual(heard, [true, false]);
  stop();
  assert.equal(win.listening, 0);
  win.publish(true);
  assert.deepEqual(heard, [true, false]);
});
