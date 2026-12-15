import assert from "node:assert/strict";
import test from "node:test";
import { gpuHead, intersect, layerOf, report, samplePoints, sameReport, trackGpuHead } from "./gpu-head.mjs";

const rect = (left, top, right, bottom) => ({ left, top, right, bottom });

test("only gpu-head-N names a GPU output", () => {
  assert.equal(gpuHead("gpu-head-0"), 0);
  assert.equal(gpuHead("gpu-head-15"), 15);
  for (const name of ["", undefined, null, "x11", "alice@(none)", "gpu-head-", "gpu-head-123", " gpu-head-1", "gpu-head-1 "]) assert.equal(gpuHead(name), -1, String(name));
});

test("the report: canvas, the part in view and the layers over it", () => {
  const canvas = rect(100, 50, 900, 550), frame = rect(0, 100, 1000, 500);
  const holes = [rect(80, 300, 200, 700), rect(950, 0, 990, 40)];
  assert.deepEqual(report({ head: 2, shown: true, canvas, frame, holes }), {
    head: 2,
    rect: { x: 100, y: 50, w: 800, h: 500 },
    clip: { x: 100, y: 100, w: 800, h: 400 },
    holes: [{ x: 100, y: 300, w: 100, h: 200 }],
  });
  assert.equal(report({ head: 2, shown: false, canvas, frame, holes }), null);
  assert.equal(report({ head: 2, shown: true, canvas, frame: rect(0, 600, 10, 700), holes }), null);
  assert.equal(report({ head: 2, shown: true, canvas: undefined, frame, holes }), null);
  assert.ok(sameReport(report({ head: 1, shown: true, canvas, frame, holes: [] }), report({ head: 1, shown: true, canvas, frame, holes: [] })));
});

test("samples cover the rectangle's inside, edges included", () => {
  const points = samplePoints(rect(0, 0, 100, 50), 40);
  assert.ok(points.length >= 6);
  for (const [x, y] of points) assert.ok(x >= 1 && x <= 99 && y >= 1 && y <= 49, `${x},${y}`);
  assert.ok(points.some(([x, y]) => x === 1 && y === 1) && points.some(([x, y]) => x === 99 && y === 49));
  assert.deepEqual(samplePoints(rect(0, 0, 1, 1)), []);
  assert.equal(intersect(rect(0, 0, 10, 10), rect(10, 0, 20, 10)), null);
});

// A minimal element tree: contains and parentElement as the DOM has them.
function element(name, parent, position = "static") {
  const e = { name, parentElement: parent, position, children: [] };
  e.contains = (other) => { for (let o = other; o; o = o.parentElement) if (o === e) return true; return false; };
  parent?.children.push(e);
  return e;
}

test("a layer is its outermost positioned ancestor outside the screen's path", () => {
  const body = element("body"), app = element("app", body, "relative"), toolbar = element("toolbar", app);
  const menu = element("menu", toolbar, "absolute"), item = element("item", menu), label = element("label", item);
  const pane = element("pane", app), screen = element("screen", pane), portal = element("portal", body, "fixed"), inner = element("inner", portal, "absolute");
  const position = (e) => e.position;
  assert.equal(layerOf(label, screen, position), menu);
  assert.equal(layerOf(inner, screen, position), portal);
  const plain = element("plain", toolbar);
  assert.equal(layerOf(plain, screen, position), plain);
});

test("the tracker reports changes only, and hides when it stops", () => {
  const frames = [];
  const win = {
    requestAnimationFrame: (f) => { frames.push(f); return frames.length; },
    cancelAnimationFrame: () => {},
    MutationObserver: class { observe() {} disconnect() {} },
    getComputedStyle: () => ({ position: "static" }),
  };
  let canvasRect = rect(10, 10, 410, 310);
  const canvas = { getBoundingClientRect: () => canvasRect };
  const screen = { contains: (e) => e === canvas || e === screen };
  canvas.parentElement = screen;
  const container = { querySelector: () => canvas, getBoundingClientRect: () => rect(0, 0, 500, 400) };
  const doc = { body: {}, visibilityState: "visible", elementFromPoint: () => canvas };
  const posts = [];
  let shown = true;
  const stop = trackGpuHead({ _fbName: "gpu-head-3" }, container, { post: (r) => posts.push(r), isShown: () => shown, doc, win });
  const run = (now) => frames.shift()(now);
  run(1000); run(1016);
  assert.equal(posts.length, 1);
  assert.deepEqual(posts[0], { head: 3, rect: { x: 10, y: 10, w: 400, h: 300 }, clip: { x: 10, y: 10, w: 400, h: 300 }, holes: [] });
  canvasRect = rect(20, 10, 420, 310); run(1032);
  assert.equal(posts.length, 2);
  shown = false; run(1048);
  assert.deepEqual(posts[2], { head: 3, hide: true });
  stop();
  assert.deepEqual(posts.at(-1), { head: 3, hide: true });
  assert.equal(trackGpuHead({ _fbName: "x11" }, container, { post: () => assert.fail(), isShown: () => true, doc, win })(), undefined);
});
