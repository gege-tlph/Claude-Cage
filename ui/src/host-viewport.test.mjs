import assert from "node:assert/strict";
import test from "node:test";
import { fitHostViewport, fittedSize, hostViewport } from "./host-viewport.mjs";

test("the size is the shell's whole pixels, else none", () => {
  assert.deepEqual(hostViewport({ cageHostViewport: { width: 1993, height: 1264 } }), { width: 1993, height: 1264 });
  for (const value of [undefined, null, {}, { width: 1993 }, { width: 0, height: 10 }, { width: 1993.5, height: 1264 }, { width: "1993", height: 1264 }, { width: -1, height: 5 }, { width: 70000, height: 5 }]) {
    assert.equal(hostViewport({ cageHostViewport: value }), null, JSON.stringify(value));
  }
  assert.equal(hostViewport({}), null);
  assert.equal(hostViewport(undefined), null);
});

test("a page rounded up to whole DIPs is fitted to the control", () => {
  // Measured at 150%: control 1993x1264, page 1994x1265 (visual viewport in float32).
  const size = fittedSize({ width: 1993, height: 1264 }, { width: 1329.3333740234375, height: 843.3333129882812 }, 1.5);
  assert.ok(Math.abs(size.width - 1993 / 1.5) < 1e-9);
  assert.ok(Math.abs(size.height - 1264 / 1.5) < 1e-9);
  // 175%: 1003 pixels -> 574 DIPs -> 1005 pixels, two over.
  assert.ok(Math.abs(fittedSize({ width: 1003, height: 1001 }, { width: 1005 / 1.75, height: 1001 / 1.75 }, 1.75).width - 1003 / 1.75) < 1e-9);
});

test("an exact page, a smaller page or a stale size leaves the side as laid out", () => {
  // 1992 / 1.5 = 1328 DIPs exactly.
  assert.deepEqual(fittedSize({ width: 1992, height: 1263 }, { width: 1328, height: 842 }, 1.5), { width: null, height: null });
  // The window grew by three pixels before the shell's new size arrived.
  assert.deepEqual(fittedSize({ width: 1993, height: 1264 }, { width: 1996 / 1.5, height: 1265 / 1.5 }, 1.5), { width: null, height: 1264 / 1.5 });
  // It shrank: the page is smaller than the last reported control.
  assert.deepEqual(fittedSize({ width: 1993, height: 1264 }, { width: 1990 / 1.5, height: 1260 / 1.5 }, 1.5), { width: null, height: null });
  assert.deepEqual(fittedSize(null, { width: 1329, height: 843 }, 1.5), { width: null, height: null });
  assert.deepEqual(fittedSize({ width: 1993, height: 1264 }, { width: 1329, height: 843 }, 0), { width: null, height: null });
});

function shellWindow({ host, page, ratio = 1.5 }) {
  const listeners = new Map(), viewportListeners = new Set(), props = new Map();
  const root = {
    style: {
      setProperty: (name, value) => props.set(name, value),
      removeProperty: (name) => props.delete(name),
    },
  };
  const win = {
    cageHostViewport: host,
    devicePixelRatio: ratio,
    visualViewport: {
      width: page.width, height: page.height,
      addEventListener: (type, f) => viewportListeners.add(f),
      removeEventListener: (type, f) => viewportListeners.delete(f),
    },
    document: { documentElement: root },
    addEventListener: (type, f) => listeners.set(`${type}`, [...(listeners.get(type) ?? []), f]),
    removeEventListener: (type, f) => listeners.set(type, (listeners.get(type) ?? []).filter((g) => g !== f)),
    // As the shell does: the value, then the event.
    publish(size) { this.cageHostViewport = size; for (const f of listeners.get("cage-host-viewport") ?? []) f(); },
    resizePage(width, height) {
      this.visualViewport.width = width; this.visualViewport.height = height;
      for (const f of [...viewportListeners, ...(listeners.get("resize") ?? [])]) f();
    },
    get listening() { return [...listeners.values()].reduce((n, l) => n + l.length, 0) + viewportListeners.size; },
  };
  return { win, props };
}

test("the root carries the fitted size while the page overhangs, and nothing after stop", () => {
  const { win, props } = shellWindow({ host: undefined, page: { width: 1994 / 1.5, height: 1265 / 1.5 } });
  const stop = fitHostViewport(win);
  assert.equal(props.size, 0);
  win.publish({ width: 1993, height: 1264 });
  assert.equal(props.get("--host-visible-width"), `${1993 / 1.5}px`);
  assert.equal(props.get("--host-visible-height"), `${1264 / 1.5}px`);
  // Resized to an exact size: the page fits the control again.
  win.resizePage(1992 / 1.5, 1263 / 1.5);
  win.publish({ width: 1992, height: 1263 });
  assert.equal(props.size, 0);
  // The page's own resize comes before the shell's size.
  win.resizePage(1995 / 1.5, 1263 / 1.5);
  assert.equal(props.size, 0);
  win.publish({ width: 1994, height: 1263 });
  assert.equal(props.get("--host-visible-width"), `${1994 / 1.5}px`);
  assert.equal(props.has("--host-visible-height"), false);
  assert.ok(win.listening > 0);
  stop();
  assert.equal(props.size, 0);
  assert.equal(win.listening, 0);
});

test("another shell or a browser page changes nothing", () => {
  const { win, props } = shellWindow({ host: undefined, page: { width: 1329.33, height: 843.33 } });
  fitHostViewport(win)();
  assert.equal(props.size, 0);
  assert.doesNotThrow(() => fitHostViewport({})());
  assert.doesNotThrow(() => fitHostViewport(undefined)());
});
