import assert from "node:assert/strict";
import test from "node:test";
import { hostRefresh, watchHostRefresh } from "./host-refresh.mjs";

function shellWindow(value) {
  const listeners = new Map();
  return {
    cageHostRefresh: value,
    addEventListener: (type, f) => listeners.set(f, type),
    removeEventListener: (type, f) => listeners.delete(f),
    // As the shell does: the value, then the event.
    publish(hz) { this.cageHostRefresh = hz; for (const [f, type] of [...listeners]) if (type === "cage-host-refresh") f(); },
    get listening() { return listeners.size; },
  };
}

test("the rate is the shell's, else none", () => {
  assert.equal(hostRefresh(shellWindow(240)), 240);
  assert.equal(hostRefresh(shellWindow(59)), 59);
  for (const value of [undefined, null, 0, 1, 59.94, "144", -60, NaN]) assert.equal(hostRefresh(shellWindow(value)), null, String(value));
  assert.equal(hostRefresh({}), null);
  assert.equal(hostRefresh(undefined), null);
});

test("watchers hear changes only, until they stop", () => {
  const win = shellWindow(60);
  const heard = [];
  const stop = watchHostRefresh((hz) => heard.push(hz), win);
  win.publish(60);
  win.publish(240);
  win.publish(240);
  win.publish(null);
  win.publish(144);
  assert.deepEqual(heard, [240, null, 144]);
  stop();
  assert.equal(win.listening, 0);
  win.publish(60);
  assert.deepEqual(heard, [240, null, 144]);
  // A page with no shell: nothing to hear, nothing to stop.
  assert.equal(typeof watchHostRefresh(() => assert.fail(), {}), "function");
});
