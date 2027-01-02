import assert from "node:assert/strict";
import test from "node:test";
import { rememberDragRelease, reorderedTap } from "./reordered-tap.mjs";

const at = (now, body) => { const real = performance.now; performance.now = () => now; try { return body(); } finally { performance.now = real; } };
const event = (currentTarget, more = {}) => ({ pointerType: "mouse", button: 0, buttons: 0, isPrimary: true, pointerId: 1, currentTarget, target: currentTarget, ...more });
// Whether a press that comes gap ms after a release starts no drag.
const tap = (gap, press = {}, release = {}) => { const handle = {}; at(1000, () => rememberDragRelease(event(handle, release))); return at(1000 + gap, () => reorderedTap(event(handle, press))); };

test("a tap whose release came first starts no drag", () => {
  assert.equal(tap(2), true);
  assert.equal(tap(30), true);
});

test("every other press drags as before", () => {
  assert.equal(tap(31), false, "a second tap");
  assert.equal(tap(2, { buttons: 1 }), false, "a press still held, as Windows always reports it");
  assert.equal(tap(2, { pointerId: 2 }), false, "another pointer");
  assert.equal(tap(2, { pointerType: "touch" }), false, "a finger");
  assert.equal(tap(2, {}, { button: 2 }), false, "after another button");
  const handle = {};
  assert.equal(at(1000, () => reorderedTap(event(handle))), false, "nothing was released");
  at(1000, () => rememberDragRelease(event(handle)));
  assert.equal(at(1001, () => reorderedTap(event({}))), false, "released somewhere else");
  assert.equal(at(1001, () => reorderedTap(event(handle))), true);
  assert.equal(at(1002, () => reorderedTap(event(handle))), false, "a release counts once");
});

test("a tab it happens to is still chosen, once, unless something else comes", async () => {
  const heard = new Map(), doc = { addEventListener: (type, listener, { signal }) => { heard.set(type, listener); signal.addEventListener("abort", () => heard.delete(type)); } };
  let clicks = 0;
  const tab = { matches: () => true, contains: (node) => node === tab, ownerDocument: doc, isConnected: true, disabled: false, click: () => { clicks += 1; } };
  const press = () => { at(1000, () => rememberDragRelease(event(tab))); assert.equal(at(1001, () => reorderedTap(event(tab), tab)), true); };
  const wait = () => new Promise((done) => setTimeout(done, 110));
  press(); await wait();
  assert.deepEqual([clicks, heard.size], [1, 0]);
  press(); heard.get("click")(); await wait();
  assert.deepEqual([clicks, heard.size], [1, 0], "the web view sent the click itself");
});
