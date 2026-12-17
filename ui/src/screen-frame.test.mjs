import assert from "node:assert/strict";
import test from "node:test";
import { blankFrame, freezeFrame, heldPointer, onFirstFrame, releaseFrame, releasePointer } from "./screen-frame.mjs";

// noVNC's Display: flip() draws now, or queues while decoded images wait.
class Display {
  constructor() { this.queue = []; this.draws = 0; }
  pending() { return this.queue.length > 0; }
  flip(fromQueue) {
    if (this.queue.length && !fromQueue) this.queue.push("flip");
    else this.draws++;
  }
}

test("the first frame is the first flip that draws, queued or not", () => {
  const display = new Display();
  let frames = 0;
  onFirstFrame({ _display: display }, () => frames++);
  display.queue.push("image");
  display.flip();
  assert.equal(frames, 0, "a flip queued behind an image has not drawn yet");
  display.flip(true);
  assert.equal(frames, 1);
  display.queue.length = 0;
  display.flip();
  assert.equal(frames, 1, "once");
  assert.equal(Object.hasOwn(display, "flip"), false, "noVNC's own flip is back");
  assert.equal(display.draws, 2);
});

test("watching can stop before any frame, and a client without a display is left alone", () => {
  const display = new Display();
  let frames = 0;
  const stop = onFirstFrame({ _display: display }, () => frames++);
  stop();
  display.flip();
  assert.equal(frames, 0);
  assert.doesNotThrow(() => onFirstFrame({}, () => frames++)());
});

test("the last frame moves into the frozen layer without its focus and cursor", () => {
  const removed = [];
  const canvas = {
    width: 1600, height: 1000, style: { margin: "", removeProperty: name => removed.push(name) },
    removeAttribute: name => removed.push(name),
  };
  let children = [];
  const frame = { replaceChildren: (...nodes) => { children = nodes; }, querySelectorAll: () => children };
  assert.equal(freezeFrame(canvas, frame), true);
  assert.deepEqual(children, [canvas]);
  assert.deepEqual(removed.sort(), ["cursor", "tabindex"]);
  assert.equal(canvas.style.margin, "auto");
  assert.equal(freezeFrame({ ...canvas, width: 0 }, frame), false, "a connection that drew nothing leaves no frame");
  assert.deepEqual(children, [canvas]);
});

test("a frozen frame's pixels are released when the layer lets it go or a newer one replaces it", () => {
  const canvas = (width, height) => ({ width, height, style: { margin: "", removeProperty() {} }, removeAttribute() {} });
  let children = [];
  const frame = { replaceChildren: (...nodes) => { children = nodes; }, querySelectorAll: () => children };
  const first = canvas(1600, 1000), second = canvas(1280, 800);
  freezeFrame(first, frame);
  freezeFrame(second, frame);
  assert.deepEqual(children, [second]);
  assert.deepEqual([first.width, first.height], [0, 0], "the replaced frame still holds its pixels");
  assert.deepEqual([second.width, second.height], [1280, 800]);
  releaseFrame(frame);
  assert.deepEqual(children, []);
  assert.deepEqual([second.width, second.height], [0, 0]);
  assert.doesNotThrow(() => releaseFrame(null));
});

// Listeners by type, as an EventTarget keeps them.
function target(extra = {}) {
  const listeners = new Map();
  return {
    ...extra,
    addEventListener(type, fn) { listeners.set(type, [...(listeners.get(type) || []), fn]); },
    removeEventListener(type, fn) { listeners.set(type, (listeners.get(type) || []).filter(other => other !== fn)); },
    fire(type, event) { for (const fn of listeners.get(type) || []) fn(event); },
    count: type => (listeners.get(type) || []).length,
  };
}

test("a held button is followed in framebuffer pixels until it is released", () => {
  // A 1600×1000 framebuffer shown at 800×500 from (100, 50).
  const canvas = { width: 1600, height: 1000, getBoundingClientRect: () => ({ left: 100, top: 50, width: 800, height: 500 }) };
  const container = target({ querySelector: () => canvas });
  const view = target();
  const pointer = heldPointer(container, view);
  container.fire("pointermove", { buttons: 0, clientX: 300, clientY: 300 });
  assert.equal(pointer.held(), null);
  container.fire("pointerdown", { buttons: 1, clientX: 200, clientY: 100 });
  assert.deepEqual(pointer.held(), { x: 200, y: 100 });
  view.fire("pointermove", { buttons: 1, clientX: 500, clientY: 300 });
  assert.deepEqual(pointer.held(), { x: 800, y: 500 });
  view.fire("pointermove", { buttons: 1, clientX: 2000, clientY: -10 });
  assert.deepEqual(pointer.held(), { x: 1599, y: 0 }, "a drag beyond the screen stays on its edge");
  view.fire("pointerup", { buttons: 0, clientX: 500, clientY: 300 });
  assert.equal(pointer.held(), null);
  assert.equal(view.count("pointermove"), 0, "the window is no longer followed");
  pointer.dispose();
  assert.equal(container.count("pointerdown"), 0);
});

test("a held button is released once on the new connection, where it was", () => {
  const sent = [];
  const messages = { pointerEvent: (sock, x, y, mask) => sent.push([sock, x, y, mask]) };
  const noted = [];
  const client = { _rfbConnectionState: "connected", _sock: "socket", cageNotePointer: (x, y) => noted.push([x, y]) };
  assert.equal(releasePointer(client, { x: 12, y: 34 }, messages), true);
  assert.deepEqual(sent, [["socket", 12, 34, 0]]);
  assert.deepEqual(noted, [[12, 34]], "the next connection repeats where it was released");
  assert.equal(releasePointer(client, null, messages), false, "nothing held, nothing sent");
  assert.equal(releasePointer({ ...client, _rfbConnectionState: "connecting" }, { x: 1, y: 1 }, messages), false);
  assert.equal(sent.length, 1);
});

test("a frame painted over in one colour, when it has pixels and a 2D context", () => {
  const calls = [];
  const context = { set fillStyle(v) { calls.push(["fill", v]); }, fillRect: (...a) => calls.push(["rect", ...a]) };
  const canvas = { width: 640, height: 400, getContext: (kind) => kind === "2d" ? context : null };
  assert.equal(blankFrame(canvas), true);
  assert.deepEqual(calls, [["fill", "#000"], ["rect", 0, 0, 640, 400]]);
  assert.equal(blankFrame({ width: 0, height: 400, getContext: () => context }), false);
  assert.equal(blankFrame({ width: 10, height: 10, getContext: () => null }), false);
  assert.equal(blankFrame(null), false);
});
