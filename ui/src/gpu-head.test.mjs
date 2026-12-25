import assert from "node:assert/strict";
import test from "node:test";
import { BY_NAME, cornerSteps, drawsBox, gpuHead, intersect, layerOf, layerOpening, outlineOpening, paintStill, report, samplePoints, sameReport, showsNothing, showsOver, STANDING, STEP, takeGpuStill, trackGpuHead } from "./gpu-head.mjs";

const rect = (left, top, right, bottom) => ({ left, top, right, bottom });

// A window and document for the tracker: frames, a clock, intervals and
// listeners the test runs by hand.
function fakeWindow(extra = {}) {
  const frames = [], intervals = [], listeners = [];
  const events = {
    addEventListener: (type, f) => listeners.push([type, f]),
    removeEventListener: (type, f) => { const i = listeners.findIndex(([t, g]) => t === type && g === f); if (i >= 0) listeners.splice(i, 1); },
  };
  const win = {
    now: 1000,
    performance: { now: () => win.now },
    requestAnimationFrame: (f) => { frames.push(f); return frames.length; },
    cancelAnimationFrame: () => {},
    setInterval: (f) => { intervals.push(f); return intervals.length; },
    clearInterval: (id) => { intervals[id - 1] = null; },
    MutationObserver: class { constructor(f) { win.mutated = f; } observe(target, options) { win.observed = options; } disconnect() { win.mutated = null; } },
    ...events,
    ...extra,
  };
  // Runs the next frame at time now.
  const run = (now) => { win.now = now; frames.shift()(now); };
  const fire = (type, target) => { for (const [t, f] of [...listeners]) if (t === type) f({ type, target }); };
  return { win, frames, intervals, listeners, run, fire, events };
}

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

test("the page's device pixels per CSS pixel go along when known", () => {
  const base = { head: 1, shown: true, canvas: rect(0, 0, 100, 50), frame: rect(0, 0, 100, 50), holes: [] };
  assert.equal(report({ ...base, dpr: 1.875 }).dpr, 1.875);
  assert.equal("dpr" in report(base), false);
  assert.equal("dpr" in report({ ...base, dpr: NaN }), false);
  assert.equal("dpr" in report({ ...base, dpr: 0 }), false);
});

test("positions keep their fractions for the shell to round", () => {
  // A 1540-pixel canvas at 150 %: 1026.667 CSS pixels wide from 263.167.
  const canvas = rect(263.16668701171875, 80, 1289.8334350585938, 781.3333740234375);
  const r = report({ head: 0, shown: true, canvas, frame: rect(0, 0, 2000, 2000), holes: [] });
  assert.equal(r.rect.x, 263.16668701171875);
  assert.equal(Math.round((r.rect.x + r.rect.w) * 1.5) - Math.round(r.rect.x * 1.5), 1540);
  assert.equal(Math.round((r.rect.y + r.rect.h) * 1.5) - Math.round(r.rect.y * 1.5), 1052);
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
function element(name, parent, position = "static", box = rect(0, 0, 100, 100)) {
  const e = { name, parentElement: parent, position, children: [], getBoundingClientRect: () => box };
  e.contains = (other) => { for (let o = other; o; o = o.parentElement) if (o === e) return true; return false; };
  parent?.children.push(e);
  return e;
}

test("a layer is its outermost positioned ancestor outside the screen's path", () => {
  const body = element("body"), app = element("app", body, "relative"), toolbar = element("toolbar", app);
  const menu = element("menu", toolbar, "absolute"), item = element("item", menu), label = element("label", item);
  const pane = element("pane", app), screen = element("screen", pane), portal = element("portal", body, "fixed"), inner = element("inner", portal, "absolute");
  const position = (e) => e.position;
  assert.equal(layerOf(label, screen, position, 10, 10), menu);
  assert.equal(layerOf(inner, screen, position, 10, 10), portal);
  const plain = element("plain", toolbar);
  assert.equal(layerOf(plain, screen, position, 10, 10), plain);
});

test("an ancestor whose box is not where the layer shows only places it", () => {
  const position = (e) => e.position;
  const body = element("body"), pane = element("pane", body, "relative"), screen = element("screen", pane);
  // A Desktop's title bar hangs in a wrapper without height.
  const float = element("float", pane, "absolute", rect(272, 0, 1280, 0));
  const bar = element("bar", float, "absolute", rect(653, 0, 899, 44)), pin = element("pin", bar);
  assert.equal(layerOf(pin, screen, position, 700, 20), bar);
  assert.equal(layerOf(bar, screen, position, 653, 0), bar);
  const narrow = element("narrow", pane, "absolute", rect(500, 0, 500, 400)), list = element("list", narrow, "absolute", rect(500, 10, 700, 90));
  assert.equal(layerOf(list, screen, position, 600, 50), list);
  // A list reaching out of its panel: the panel where the panel is, the list
  // where only the list is.
  const panel = element("panel", body, "fixed", rect(100, 100, 400, 300)), options = element("options", panel, "absolute", rect(120, 280, 380, 420)), option = element("option", options);
  assert.equal(layerOf(option, screen, position, 200, 290), panel);
  assert.equal(layerOf(option, screen, position, 200, 350), options);
});

const styles = (own = {}, pseudo = {}) => (e, which) => which ? pseudo[which] : { opacity: "1", backgroundColor: "rgba(0, 0, 0, 0)", backgroundImage: "none", boxShadow: "none", ...own };

test("an element that shows nothing is no layer", () => {
  const empty = { tagName: "DIV", childNodes: [] };
  // The layer that keeps the pointer while a button is held: see-through, empty.
  assert.equal(showsNothing(empty, styles()), true);
  assert.equal(showsNothing(empty, styles({ backgroundColor: "color(srgb 0 0 0 / 0)" })), true);
  assert.equal(showsNothing(empty, styles({ backgroundColor: "rgba(0, 0, 0, 0.4)" })), false);
  assert.equal(showsNothing(empty, styles({ backgroundColor: "rgb(255, 0, 0)" })), false);
  assert.equal(showsNothing(empty, styles({ backgroundColor: "color(srgb 0.8 0.4 0)" })), false);
  assert.equal(showsNothing(empty, styles({ backgroundImage: "linear-gradient(red, blue)" })), false);
  assert.equal(showsNothing(empty, styles({ boxShadow: "rgb(0, 0, 0) 0px 0px 4px 0px" })), false);
  assert.equal(showsNothing(empty, styles({ backdropFilter: "blur(4px)" })), false);
  assert.equal(showsNothing(empty, styles({ borderTopWidth: "1px", borderTopStyle: "solid", borderTopColor: "rgb(255, 0, 0)" })), false);
  assert.equal(showsNothing(empty, styles({ borderTopWidth: "1px", borderTopStyle: "solid", borderTopColor: "rgba(0, 0, 0, 0)" })), true);
  // A resize handle: its line is an ::after that shows only under the pointer.
  assert.equal(showsNothing(empty, styles({}, { "::after": { content: '""', backgroundColor: "rgba(0, 0, 0, 0)" } })), true);
  assert.equal(showsNothing(empty, styles({}, { "::after": { content: '""', backgroundColor: "rgb(200, 100, 60)" } })), false);
  assert.equal(showsNothing(empty, styles({}, { "::before": { content: '"x"', backgroundColor: "rgba(0, 0, 0, 0)" } })), false);
  assert.equal(showsNothing(empty, styles({}, { "::before": { content: "none" } })), true);
  // Content of its own, or of children the pointer passes through.
  assert.equal(showsNothing({ tagName: "DIV", childNodes: [{ nodeType: 3, nodeValue: " 文字 " }] }, styles()), false);
  assert.equal(showsNothing({ tagName: "DIV", childNodes: [{ nodeType: 3, nodeValue: "\n  " }] }, styles()), true);
  assert.equal(showsNothing({ tagName: "DIV", childNodes: [{ nodeType: 1 }] }, styles()), false);
  assert.equal(showsNothing({ tagName: "svg", childNodes: [] }, styles()), false);
  assert.equal(showsNothing({ tagName: "IMG", childNodes: [] }, styles()), false);
  // A text input kept out of sight: no opacity, nothing in it.
  assert.equal(showsNothing({ tagName: "TEXTAREA", childNodes: [] }, styles({ opacity: "0" })), true);
  assert.equal(showsNothing({ tagName: "TEXTAREA", childNodes: [] }, styles()), false);
  // A menu fading in holds its items: it counts from the first frame.
  assert.equal(showsNothing({ tagName: "DIV", childNodes: [{ nodeType: 1 }] }, styles({ opacity: "0" })), false);
  assert.equal(showsNothing({ tagName: "DIV", childNodes: [{ nodeType: 3, nodeValue: "提示" }] }, styles({ opacity: "0" })), false);
  assert.equal(drawsBox(undefined), false);
});

test("the picture opens for layers that show, not for see-through ones", () => {
  const shown = { tagName: "DIV", childNodes: [], style: { opacity: "1", position: "fixed", backgroundColor: "rgb(30, 30, 30)", backgroundImage: "none", boxShadow: "none" },
    getBoundingClientRect: () => rect(100, 100, 220, 180), contains: () => false, parentElement: null };
  const capture = { tagName: "DIV", childNodes: [], style: { opacity: "1", position: "fixed", backgroundColor: "rgba(0, 0, 0, 0)", backgroundImage: "none", boxShadow: "none" },
    getBoundingClientRect: () => rect(0, 0, 500, 400), contains: () => false, parentElement: null };
  const { win, frames, events } = fakeWindow({ getComputedStyle: (e, pseudo) => pseudo ? undefined : e.style });
  const canvas = { getBoundingClientRect: () => rect(10, 10, 410, 310) };
  const screen = { contains: (e) => e === canvas || e === screen };
  canvas.parentElement = screen;
  const container = { querySelector: () => canvas, getBoundingClientRect: () => rect(0, 0, 500, 400) };
  let over = capture;
  const doc = { ...events, body: {}, visibilityState: "visible", elementFromPoint: (x, y) => over === shown ? (x >= 100 && x < 220 && y >= 100 && y < 180 ? shown : canvas) : over };
  const posts = [];
  const stop = trackGpuHead({ _fbName: "gpu-head-0" }, container, { post: (r) => posts.push(r), isShown: () => true, doc, win });
  frames.shift()(1000);
  // The see-through layer is over the whole screen: the picture stays whole.
  assert.deepEqual(posts[0].holes, []);
  over = shown;
  win.now = 2100; win.mutated();
  frames.shift()(2100);
  assert.deepEqual(posts[1].holes, [{ x: 100, y: 100, w: 120, h: 80 }]);
  stop();
});

test("a layer under one that shows nothing keeps its opening", () => {
  const shown = { tagName: "ASIDE", childNodes: [], style: { opacity: "1", position: "fixed", backgroundColor: "rgb(30, 30, 30)", backgroundImage: "none", boxShadow: "none" },
    getBoundingClientRect: () => rect(100, 100, 220, 180), contains: () => false, parentElement: null };
  const capture = { tagName: "DIV", childNodes: [], style: { opacity: "1", position: "fixed", backgroundColor: "rgba(0, 0, 0, 0)", backgroundImage: "none", boxShadow: "none" },
    getBoundingClientRect: () => rect(0, 0, 500, 400), contains: () => false, parentElement: null };
  const { win, frames, events } = fakeWindow({ getComputedStyle: (e, pseudo) => pseudo ? undefined : e.style });
  const canvas = { getBoundingClientRect: () => rect(10, 10, 410, 310) };
  const screen = { contains: (e) => e === canvas || e === screen };
  canvas.parentElement = screen;
  const container = { querySelector: () => canvas, getBoundingClientRect: () => rect(0, 0, 500, 400) };
  const onPanel = (x, y) => x >= 100 && x < 220 && y >= 100 && y < 180;
  // A button held on the screen: noVNC's capture layer is over everything.
  const doc = { ...events, body: {}, visibilityState: "visible",
    elementFromPoint: () => capture,
    elementsFromPoint: (x, y) => onPanel(x, y) ? [capture, shown, canvas, screen] : [capture, canvas, screen] };
  const posts = [];
  const stop = trackGpuHead({ _fbName: "gpu-head-0" }, container, { post: (r) => posts.push(r), isShown: () => true, doc, win });
  frames.shift()(1000);
  assert.deepEqual(posts[0].holes, [{ x: 100, y: 100, w: 120, h: 80 }]);
  stop();
});

test("the tracker reports changes only, and hides when it stops", () => {
  const { win, run, listeners, intervals, events } = fakeWindow({ getComputedStyle: () => ({ position: "static" }) });
  let canvasRect = rect(10, 10, 410, 310);
  const canvas = { getBoundingClientRect: () => canvasRect };
  const screen = { contains: (e) => e === canvas || e === screen };
  canvas.parentElement = screen;
  const container = { querySelector: () => canvas, getBoundingClientRect: () => rect(0, 0, 500, 400) };
  const doc = { ...events, body: {}, visibilityState: "visible", elementFromPoint: () => canvas };
  const posts = [];
  let shown = true;
  const stop = trackGpuHead({ _fbName: "gpu-head-3" }, container, { post: (r) => posts.push(r), isShown: () => shown, doc, win });
  run(1000); run(1016);
  assert.equal(posts.length, 1);
  assert.deepEqual(posts[0], { head: 3, rect: { x: 10, y: 10, w: 400, h: 300 }, clip: { x: 10, y: 10, w: 400, h: 300 }, holes: [] });
  canvasRect = rect(20, 10, 420, 310); run(1032);
  assert.equal(posts.length, 2);
  shown = false; run(1048);
  assert.deepEqual(posts[2], { head: 3, hide: true });
  stop();
  assert.deepEqual(posts.at(-1), { head: 3, hide: true });
  assert.equal(listeners.length, 0);
  assert.ok(intervals.every((f) => f === null));
  assert.equal(trackGpuHead({ _fbName: "x11" }, container, { post: () => assert.fail(), isShown: () => true, doc, win })(), undefined);
});

test("frames are measured while something may move, then only by the poll", () => {
  const { win, frames, intervals, run, fire, events } = fakeWindow({ getComputedStyle: () => ({ position: "static" }) });
  let canvasRect = rect(10, 10, 410, 310);
  const canvas = { getBoundingClientRect: () => canvasRect };
  const screen = { contains: (e) => e === canvas || e === screen };
  canvas.parentElement = screen;
  const container = { querySelector: () => canvas, getBoundingClientRect: () => rect(0, 0, 500, 400) };
  const doc = { ...events, body: {}, visibilityState: "visible", elementFromPoint: () => canvas };
  const posts = [];
  const stop = trackGpuHead({ _fbName: "gpu-head-1" }, container, { post: (r) => posts.push(r), isShown: () => true, doc, win });
  // Frame by frame for a while after it starts, then none.
  let now = 1000;
  while (frames.length) run(now += 16);
  assert.ok(now >= 1500 && now < 1600, `last frame at ${now}`);
  // The poll still sees a move that gave no sign.
  canvasRect = rect(30, 10, 430, 310);
  win.now = 2000; intervals[0]();
  assert.deepEqual(posts.at(-1).rect, { x: 30, y: 10, w: 400, h: 300 });
  assert.equal(frames.length, 0);
  // An animation far from the screen wakes nothing; one over it does, for longer.
  const far = { getBoundingClientRect: () => rect(600, 0, 700, 50), contains: () => false };
  const over = { getBoundingClientRect: () => rect(100, 100, 200, 200), contains: () => false };
  fire("animationstart", far);
  assert.equal(frames.length, 0);
  win.now = 3000; fire("animationstart", over);
  assert.equal(frames.length, 1);
  now = 3000;
  while (frames.length) run(now += 16);
  assert.ok(now >= 4000 && now < 4100, `last frame at ${now}`);
  // The page's changes and its size wake it too.
  win.now = 5000; win.mutated();
  assert.equal(frames.length, 1);
  run(5016);
  win.now = 6000; fire("resize", win);
  assert.equal(frames.length, 1);
  stop();
});

// A screen in a container, a layer that can be put over it, and a tracker
// with its posts.
function setup({ takeStill = null, post, display, paint } = {}) {
  const fake = fakeWindow({ getComputedStyle: (e, pseudo) => pseudo ? undefined : (e.style || { position: "static", opacity: "1" }) });
  const state = { canvasRect: rect(10, 10, 410, 310), layer: null };
  const canvas = { getBoundingClientRect: () => state.canvasRect };
  const screen = { contains: (e) => e === canvas || e === screen };
  canvas.parentElement = screen;
  const container = { querySelector: () => canvas, getBoundingClientRect: () => rect(0, 0, 500, 400) };
  const doc = { ...fake.events, body: {}, visibilityState: "visible",
    elementFromPoint: (x, y) => {
      const l = state.layer, r = l?.getBoundingClientRect();
      return l && x >= r.left && x < r.right && y >= r.top && y < r.bottom ? l : canvas;
    } };
  const posts = [], painted = [];
  const client = { _fbName: "gpu-head-0", cageFramebufferSize: { width: 600, height: 450 }, _display: display };
  const stop = trackGpuHead(client, container, {
    post: post || ((r) => { posts.push(r); }), isShown: () => true, takeStill,
    paint: paint || ((c, bitmap) => { painted.push([bitmap, `${c.cageFramebufferSize.width}x${c.cageFramebufferSize.height}`]); return `${c.cageFramebufferSize.width}x${c.cageFramebufferSize.height}`; }),
    doc, win: fake.win });
  return { ...fake, state, canvas, screen, container, doc, posts, painted, client, stop };
}

test("a hidden page reports the hide by the poll, and the shell can ask for the report again", () => {
  const t = setup();
  let now = 1000;
  while (t.frames.length) t.run(now += 16);
  const shown = t.posts.at(-1);
  assert.equal(shown.head, 0);
  assert.ok(shown.rect);
  // Hidden: the frame asked for never runs, the poll measures.
  t.doc.visibilityState = "hidden";
  t.fire("visibilitychange", t.doc);
  assert.equal(t.frames.length, 1);
  t.win.now = now += 250; t.intervals[0]();
  assert.deepEqual(t.posts.at(-1), { head: 0, hide: true });
  const count = t.posts.length;
  // Asked again while hidden: the hide again.
  t.fire("cage-gpu-heads-report", t.win);
  t.win.now = now += 250; t.intervals[0]();
  assert.equal(t.posts.length, count + 1);
  assert.deepEqual(t.posts.at(-1), { head: 0, hide: true });
  // Shown: the pending frame reports the head.
  t.doc.visibilityState = "visible";
  t.run(now += 16);
  assert.deepEqual(t.posts.at(-1), shown);
  while (t.frames.length) t.run(now += 16);
  // Asked again while nothing changed: the same report goes once more.
  const before = t.posts.length;
  t.fire("cage-gpu-heads-report", t.win);
  while (t.frames.length) t.run(now += 16);
  assert.equal(t.posts.length, before + 1);
  assert.deepEqual(t.posts.at(-1), shown);
  t.stop();
});

const menu = (box) => ({ tagName: "DIV", childNodes: [{ nodeType: 1 }], parentElement: null, contains: () => false,
  style: { opacity: "1", position: "fixed", backgroundColor: "rgb(40, 40, 40)", backgroundImage: "none", boxShadow: "none" },
  getBoundingClientRect: () => box.current });

test("a layer opens the picture on the next frame and its opening follows it frame by frame", () => {
  const t = setup();
  t.run(1000);
  assert.deepEqual(t.posts.at(-1).holes, []);
  // A menu fades in from a little lower and smaller: found at once.
  while (t.frames.length) t.run(t.win.now + 16);
  const box = { current: rect(100, 106, 216, 186) };
  t.state.layer = menu(box);
  t.win.now = 2000; t.win.mutated([{ target: {} }]);
  t.run(2016);
  assert.deepEqual(t.posts.at(-1).holes, [{ x: 100, y: 106, w: 116, h: 80 }]);
  // Its animation moves it, with no change to the page: the opening follows.
  box.current = rect(98, 100, 218, 180);
  t.run(2032);
  assert.deepEqual(t.posts.at(-1).holes, [{ x: 98, y: 100, w: 120, h: 80 }]);
  // It leaves the document: looked for again, the picture is whole.
  t.state.layer.isConnected = false;
  t.state.layer = null;
  t.run(2048);
  t.run(2100);
  assert.deepEqual(t.posts.at(-1).holes, []);
  t.stop();
});

test("layers the pointer goes through open the picture too", () => {
  const t = setup();
  // An icon's hint over the screen's left edge; no point's hit finds it.
  const box = { current: rect(0, 100, 40, 130) };
  const hint = { ...menu(box), style: { display: "block", visibility: "visible", position: "fixed" } };
  const hidden = { ...menu({ current: rect(0, 0, 0, 0) }), style: { display: "none" } };
  const zone = { ...menu({ current: rect(10, 10, 410, 310) }), style: { display: "block", visibility: "hidden" } };
  let asked = "";
  t.doc.querySelectorAll = (selector) => { asked = selector; return [hint, hidden, zone]; };
  t.run(1000);
  assert.equal(asked, BY_NAME);
  assert.deepEqual(t.posts.at(-1).holes, [{ x: 10, y: 100, w: 30, h: 30 }]);
  // It moves with no change to the page: the opening follows.
  box.current = rect(4, 120, 44, 150);
  t.run(1016);
  assert.deepEqual(t.posts.at(-1).holes, [{ x: 10, y: 120, w: 34, h: 30 }]);
  t.stop();
});

test("a layer the pointer goes through shows when laid out, visible and over the view", () => {
  const view = rect(10, 10, 410, 310);
  const screen = {};
  const at = (r, style, contains = () => false) => ({ getBoundingClientRect: () => r, contains, style });
  const styleOf = (e) => e.style;
  assert.equal(showsOver(at(rect(0, 100, 40, 130), { display: "block", visibility: "visible" }), view, screen, styleOf), true);
  assert.equal(showsOver(at(rect(0, 100, 40, 130), { display: "none" }), view, screen, styleOf), false);
  assert.equal(showsOver(at(rect(0, 100, 40, 130), { display: "block", visibility: "hidden" }), view, screen, styleOf), false);
  assert.equal(showsOver(at(rect(0, 0, 0, 0), { display: "block", visibility: "visible" }), view, screen, styleOf), false);
  assert.equal(showsOver(at(rect(0, 400, 40, 430), { display: "block", visibility: "visible" }), view, screen, styleOf), false);
  // A drop zone fading out (opacity on its way to 0) still shows.
  assert.equal(showsOver(at(rect(10, 10, 410, 310), { display: "block", visibility: "visible", opacity: "0.2" }), view, screen, styleOf), true);
  // A standing one counts beside the view, a title bar still above it.
  const bar = { ...at(rect(100, -56, 340, -12), { display: "block", visibility: "visible" }), matches: (selector) => selector === STANDING };
  assert.equal(showsOver(bar, view, screen, styleOf), true);
  assert.equal(showsOver({ ...bar, style: { display: "block", visibility: "hidden" } }, view, screen, styleOf), false);
  // One holding the screen is no layer over it.
  assert.equal(showsOver(at(rect(0, 0, 500, 400), { display: "block", visibility: "visible" }, (e) => e === screen), view, screen, styleOf), false);
});

test("changes inside the screen look for no layers", () => {
  const t = setup();
  t.run(1000);
  while (t.frames.length) t.run(t.win.now + 16);
  t.win.mutated([{ target: t.canvas }]);
  assert.equal(t.frames.length, 0);
  t.win.mutated([{ target: t.canvas }, { target: {} }]);
  assert.equal(t.frames.length, 1);
  t.stop();
});

test("a report waits for the answer to the one before; only the latest follows", async () => {
  const answers = [], sent = [];
  const t = setup({ post: (r) => { sent.push(r); return new Promise((resolve) => answers.push(resolve)); } });
  t.run(1000);
  assert.equal(sent.length, 1);
  for (const [i, x] of [20, 30, 40].entries()) { t.state.canvasRect = rect(x, 10, x + 400, 310); t.run(1016 + i * 16); }
  assert.equal(sent.length, 1);
  answers.shift()(true);
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(sent.length, 2);
  assert.equal(sent[1].rect.x, 40);
  // The hide at the end goes at once.
  t.stop();
  assert.deepEqual(sent.at(-1), { head: 0, hide: true });
});

const tick = () => new Promise((resolve) => setImmediate(resolve));

test("a press on the page outside the screen takes the picture; one on the screen does not", async () => {
  let taken = 0;
  const t = setup({ takeStill: async () => { taken++; return { bitmap: { id: taken, close() {} } }; } });
  t.run(1000);
  t.fire("pointerdown", t.canvas);
  await tick();
  assert.equal(taken, 0);
  t.win.now = 2000; t.fire("pointerdown", {});
  await tick();
  assert.equal(taken, 1);
  assert.equal(t.painted.length, 1);
  // At most one every 250 ms.
  t.win.now = 2100; t.fire("pointerdown", {});
  await tick();
  assert.equal(taken, 1);
  t.stop();
});

test("a layer about to open on hover has the picture taken for under it", async () => {
  let taken = 0;
  const t = setup({ takeStill: async () => { taken++; return { bitmap: { id: taken, close() {} } }; } });
  t.run(1000);
  t.win.now = 2000; t.fire("cage-layer-soon", {});
  await tick();
  assert.equal(taken, 1);
  assert.equal(t.painted.length, 1);
  t.stop();
});

test("the picture in the canvas counts as fresh for two seconds after it was asked for", async () => {
  const t = setup({ takeStill: async () => ({ bitmap: { close() {} } }) });
  t.run(1000);
  assert.equal(t.stop.pictureFresh(), false);
  t.win.now = 2000; t.fire("pointerdown", {});
  await tick();
  assert.equal(t.painted.length, 1);
  const stop = t.stop;
  t.win.now = 3900;
  assert.equal(stop.pictureFresh(), true);
  t.win.now = 4100;
  assert.equal(stop.pictureFresh(), false);
  stop();
});

test("while the canvas moves its picture stands in for the head, until it holds still", async () => {
  const closed = [];
  let taken = 0;
  const t = setup({ takeStill: async () => { taken++; return { bitmap: { id: taken, close() { closed.push(this.id); } } }; } });
  t.run(1000);
  // The press on the pane's edge, then the drag.
  t.win.now = 1100; t.fire("pointerdown", {});
  await tick();
  assert.equal(taken, 1);
  // Each step is a frame woken by the container's size, as when a pane is
  // dragged.
  const step = (at) => { t.win.now = at; if (!t.frames.length) t.fire("resize", t.win); t.run(at); };
  let now = 1200, x = 10;
  t.state.canvasRect = rect(x += 8, 10, 410, 310); step(now += 16);
  assert.equal(t.posts.at(-1).still, undefined);
  t.state.canvasRect = rect(x += 8, 10, 410, 310); step(now += 16);
  assert.equal(t.posts.at(-1).still, true);
  // The framebuffer follows the new size: the picture is drawn again over it.
  t.client.cageFramebufferSize = { width: 580, height: 450 };
  t.state.canvasRect = rect(x += 8, 10, 410, 310); step(now += 16);
  assert.deepEqual(t.painted.at(-1), [t.painted[0][0], "580x450"]);
  assert.equal(t.posts.at(-1).still, true);
  // It holds: after 150 ms the head shows again.
  step(now += 100);
  assert.equal(t.posts.at(-1).still, true);
  step(now += 60);
  assert.equal(t.posts.at(-1).still, undefined);
  assert.equal(taken, 1);
  // A move long after the last picture takes a new one, and shows the head
  // until it is there.
  now = 9000;
  t.state.canvasRect = rect(x += 8, 10, 410, 310); step(now += 16);
  t.state.canvasRect = rect(x += 8, 10, 410, 310); step(now += 16);
  assert.equal(t.posts.at(-1).still, undefined);
  await tick();
  assert.equal(taken, 2);
  assert.deepEqual(closed, [1]);
  t.state.canvasRect = rect(x += 8, 10, 410, 310); step(now += 16);
  assert.equal(t.posts.at(-1).still, true);
  t.stop();
  assert.deepEqual(closed, [1, 2]);
});

test("after a move the picture stays until the guest has the size asked, and a moment more", async () => {
  const t = setup({ takeStill: async () => ({ bitmap: { close() {} } }) });
  t.run(1000);
  t.win.now = 1100; t.fire("pointerdown", {});
  await tick();
  const step = (at) => { t.win.now = at; if (!t.frames.length) t.fire("resize", t.win); t.run(at); };
  t.client.cageAskedSize = () => ({ width: 640, height: 450 });
  let now = 1200, x = 10;
  t.state.canvasRect = rect(x += 8, 10, 410, 310); step(now += 16);
  t.state.canvasRect = rect(x += 8, 10, 410, 310); step(now += 16);
  assert.equal(t.posts.at(-1).still, true);
  // The canvas holds; the framebuffer is still at the old size.
  step(now += 400);
  assert.equal(t.posts.at(-1).still, true);
  // It arrives: the picture stays 150 ms more, measured without a page event.
  t.client.cageFramebufferSize = { width: 640, height: 450 };
  assert.ok(t.frames.length);
  t.run(now += 16);
  assert.equal(t.posts.at(-1).still, true);
  t.run(now += 100);
  assert.equal(t.posts.at(-1).still, true);
  t.run(now += 60);
  assert.equal(t.posts.at(-1).still, undefined);
  t.stop();
});

test("a guest that keeps another size shows the head one second after the move", async () => {
  const t = setup({ takeStill: async () => ({ bitmap: { close() {} } }) });
  t.run(1000);
  t.win.now = 1100; t.fire("pointerdown", {});
  await tick();
  const step = (at) => { t.win.now = at; if (!t.frames.length) t.fire("resize", t.win); t.run(at); };
  t.client.cageAskedSize = () => ({ width: 640, height: 450 });
  let now = 1200, x = 10;
  t.state.canvasRect = rect(x += 8, 10, 410, 310); step(now += 16);
  t.state.canvasRect = rect(x += 8, 10, 410, 310); step(now += 16);
  const moved = now;
  while (t.frames.length && now < moved + 2000) t.run(now += 16);
  const shown = t.posts.findIndex((p, i) => i > 0 && !p.still && t.posts[i - 1].still);
  assert.ok(shown > 0);
  assert.equal(t.posts.at(-1).still, undefined);
  // The last frame measured with the picture is within 150 ms + 1 s of the move.
  assert.ok(now - moved <= 150 + 1000 + 150 + 16, `measured until ${now - moved} ms`);
  t.stop();
});

test("without pictures a move shows the head as it goes", () => {
  const t = setup();
  t.run(1000);
  for (let i = 1; i <= 4; i++) { t.state.canvasRect = rect(10 + i * 8, 10, 410, 310); t.run(1000 + i * 16); }
  assert.ok(t.posts.every((p) => !p.still));
  t.stop();
});

test("the picture goes over the whole framebuffer in noVNC's buffer", () => {
  const calls = [];
  const display = {
    _backbuffer: { width: 600, height: 400 },
    _drawCtx: { drawImage: (...args) => calls.push(["draw", ...args]) },
    _damage: (...args) => calls.push(["damage", ...args]),
    flip: () => calls.push(["flip"]),
  };
  const bitmap = { width: 300, height: 200 };
  assert.equal(paintStill({ _display: display, cageFramebufferSize: { width: 600, height: 400 } }, bitmap), "600x400");
  assert.deepEqual(calls, [["draw", bitmap, 0, 0, 600, 400], ["damage", 0, 0, 600, 400], ["flip"]]);
  assert.equal(paintStill({ _display: display, cageFramebufferSize: { width: 0, height: 0 } }, bitmap), "");
  assert.equal(paintStill({}, bitmap), "");
  // A disposed display: its buffer is 0×0 and nothing is drawn.
  display._backbuffer.width = display._backbuffer.height = 0;
  assert.equal(paintStill({ _display: display, cageFramebufferSize: { width: 600, height: 400 } }, bitmap), "");
  assert.equal(calls.length, 3);
});

test("a picture that arrives after the display was disposed is closed, not drawn", async () => {
  let closed = 0, flips = 0;
  const backbuffer = { width: 600, height: 450 };
  const display = {
    _backbuffer: backbuffer, _drawCtx: { drawImage() {} }, _damage() {},
    // A canvas of 0×0 as drawImage's source throws, as in the browser.
    flip() { if (!backbuffer.width) throw new Error("InvalidStateError"); flips++; },
  };
  const t = setup({ display, paint: paintStill, takeStill: async () => ({ bitmap: { close() { closed++; } } }) });
  t.run(1000);
  t.win.now = 2000; t.fire("pointerdown", {});
  await tick();
  assert.deepEqual([flips, closed], [1, 0]);
  // The disconnect disposed the display; the page has not stopped the tracker yet.
  backbuffer.width = backbuffer.height = 0;
  t.win.now = 2500; t.fire("pointerdown", {});
  await tick();
  // Not drawn; the picture before it and the late one are both closed.
  assert.deepEqual([flips, closed], [1, 2]);
  t.stop();
});

test("a picture whose drawing throws is closed, and nothing is left unhandled", async () => {
  let closed = 0;
  const t = setup({ paint: () => { throw new Error("InvalidStateError"); }, takeStill: async () => ({ bitmap: { close() { closed++; } } }) });
  t.run(1000);
  t.win.now = 2000; t.fire("pointerdown", {});
  await tick(); await tick();
  assert.equal(closed, 1);
  t.stop();
});

// The page's side of WebView2's shared buffers.
function fakeWebview() {
  const listeners = new Set(), released = [];
  return {
    released,
    addEventListener: (type, f) => listeners.add(f),
    removeEventListener: (type, f) => listeners.delete(f),
    releaseBuffer: (b) => released.push(b),
    deliver: (additionalData, buffer) => { for (const f of [...listeners]) f({ additionalData, getBuffer: () => buffer }); },
    get listening() { return listeners.size; },
  };
}
const stillWin = { createImageBitmap: async (data) => ({ data, close() {} }), ImageData: class { constructor(data, width, height) { Object.assign(this, { data, width, height }); } },
  setTimeout, clearTimeout };

test("a picture comes as a shared buffer for this request, which is released", async () => {
  const webview = fakeWebview();
  let asked;
  const native = (action, extra) => { asked = [action, extra]; return Promise.resolve({ width: 2, height: 1 }); };
  const pending = takeGpuStill(3, { native, webview, win: stillWin });
  assert.equal(asked[0], "gpuHeadStill");
  assert.equal(asked[1].head, 3);
  const buffer = new Uint8Array([1, 2, 3, 255, 4, 5, 6, 255]).buffer;
  // Another request's buffer is not this one's.
  webview.deliver({ still: asked[1].still + 1000, width: 2, height: 1 }, new ArrayBuffer(8));
  webview.deliver({ still: asked[1].still, width: 2, height: 1 }, buffer);
  const picture = await pending;
  assert.equal(picture.width, 2);
  assert.deepEqual([...picture.bitmap.data.data], [1, 2, 3, 255, 4, 5, 6, 255]);
  assert.deepEqual(webview.released, [buffer]);
  assert.equal(webview.listening, 0);
});

test("no picture: the shell said no, a buffer of the wrong size, no WebView2", async () => {
  const webview = fakeWebview();
  assert.equal(await takeGpuStill(0, { native: () => Promise.resolve(false), webview, win: stillWin }), null);
  assert.equal(await takeGpuStill(0, { native: () => Promise.reject(new Error("x")), webview, win: stillWin }), null);
  let id;
  const pending = takeGpuStill(0, { native: (a, e) => { id = e.still; return new Promise(() => {}); }, webview, win: stillWin });
  const wrong = new ArrayBuffer(4);
  webview.deliver({ still: id, width: 2, height: 1 }, wrong);
  assert.equal(await pending, null);
  assert.deepEqual(webview.released, [wrong]);
  assert.equal(await takeGpuStill(0, { native: () => assert.fail(), webview: undefined, win: stillWin }), null);
  assert.equal(webview.listening, 0);
});

test("outer shadows extend the opening, inset shadows do not, and the view clips it", () => {
  const t = setup();
  const panel = menu({ current: rect(100, 100, 216, 186) });
  panel.style.boxShadow = "rgba(0, 0, 0, 0.56) 0px 28px 72px 0px, rgb(0, 0, 0) 0px 6px 20px 0px, inset 0px 0px 150px 0px";
  t.state.layer = panel;
  t.run(1000);
  assert.deepEqual(t.posts.at(-1).holes, [{ x: 10, y: 20, w: 314, h: 290 }]);
  t.stop();
});

test("stationary overlays refresh behind a guest page change without a drag or a stream of placement reports", async () => {
  let taken = 0;
  const t = setup({ takeStill: async () => ({ bitmap: { id: ++taken, close() {} } }) });
  t.state.layer = menu({ current: rect(100, 100, 216, 186) });
  t.run(1000);
  await tick();
  t.run(1100);
  await tick();
  assert.equal(taken, 1);
  t.run(1600);
  await tick();
  assert.deepEqual(t.painted.map(([b]) => b.id), [1, 2]);
  assert.equal(t.frames.length, 0);
  t.win.now = 1850; t.intervals[0]();
  await tick();
  assert.equal(t.painted.at(-1)[0].id, 3);
  assert.equal(t.posts.length, 1);
  t.doc.visibilityState = "hidden";
  t.win.now = 2100; t.intervals[0]();
  await tick();
  assert.equal(taken, 3);
  t.doc.visibilityState = "visible";
  t.state.layer = null; t.win.mutated(); t.run(2500);
  await tick();
  assert.equal(taken, 3);
  t.stop();
});

test("a rounded layer that clips its content opens in steps along its corners", () => {
  for (const radius of [6, 16, 30]) {
    const r = rect(100, 50, 416, 366), px = `${radius}px`;
    const style = { boxShadow: "rgba(255, 255, 255, 0.09) 0px 1px 0px 0px inset", overflowX: "hidden", overflowY: "hidden",
      borderTopLeftRadius: px, borderTopRightRadius: px, borderBottomRightRadius: px, borderBottomLeftRadius: px };
    const opening = layerOpening(r, style);
    assert.equal(opening.length, 1 + 2 * cornerSteps(radius));
    const covered = (x, y) => opening.some((o) => x >= o.left && x < o.right && y >= o.top && y < o.bottom);
    // Corner centres, to measure each point against the curve.
    const centres = [[r.left + radius, r.top + radius], [r.right - radius, r.top + radius], [r.right - radius, r.bottom - radius], [r.left + radius, r.bottom - radius]];
    const beyond = (x, y) => {
      const [cx, cy] = centres.reduce((a, c) => Math.hypot(x - c[0], y - c[1]) < Math.hypot(x - a[0], y - a[1]) ? c : a);
      const inCorner = (x < r.left + radius || x > r.right - radius) && (y < r.top + radius || y > r.bottom - radius);
      return inCorner ? Math.hypot(x - cx, y - cy) - radius : -1;
    };
    for (let x = r.left + 0.25; x < r.right; x += 0.5) {
      for (let y = r.top + 0.25; y < r.bottom; y += 0.5) {
        const outside = beyond(x, y);
        // Every point of the rounded box is open; the steps reach less than
        // a pixel beyond the curve.
        if (outside <= 0) assert.ok(covered(x, y), `inside at ${x},${y}`);
        else if (outside >= 1) assert.ok(!covered(x, y), `radius ${radius}: beyond the curve at ${x},${y}`);
      }
    }
  }
});

test("a pill opens without a middle band; a layer that does not clip, or casts a shadow, opens as its box", () => {
  const pill = rect(0, 0, 140, 36);
  const clipped = { overflowX: "hidden", overflowY: "hidden", borderTopLeftRadius: "999px", borderTopRightRadius: "999px", borderBottomRightRadius: "999px", borderBottomLeftRadius: "999px" };
  const steps = layerOpening(pill, clipped);
  assert.equal(steps.length, 2 * cornerSteps(18));
  assert.ok(steps.every((o) => o.top >= 0 && o.bottom <= 36 && o.left >= 0 && o.right <= 140));
  assert.ok(steps.some((o) => o.left === 0 && o.right === 140));
  assert.deepEqual(layerOpening(pill, { ...clipped, overflowX: "visible", overflowY: "visible" }), [pill]);
  assert.deepEqual(layerOpening(pill, { ...clipped, borderTopLeftRadius: "0px" }), [pill]);
  assert.deepEqual(layerOpening(pill, { ...clipped, boxShadow: "rgba(0, 0, 0, 0.2) 0px 4px 0px 0px" }), [rect(0, 0, 140, 40)]);
});

// A layer that stays over the screen (STANDING): opaque, rounded below, with
// a shadow.
const standing = (box, style = {}) => ({ tagName: "HEADER", childNodes: [{ nodeType: 1 }], parentElement: null, contains: () => false,
  matches: (selector) => selector === STANDING,
  style: { display: "flex", visibility: "visible", opacity: "1", position: "absolute", backgroundColor: "rgb(255, 255, 255)", backgroundImage: "none",
    boxShadow: "rgba(0, 0, 0, 0.18) 0px 8px 24px 0px", overflowX: "visible", overflowY: "visible",
    borderTopLeftRadius: "0px", borderTopRightRadius: "0px", borderBottomRightRadius: "12px", borderBottomLeftRadius: "12px", ...style },
  getBoundingClientRect: () => box.current });

test("a standing layer opens only within its outline, on the screen's own pixels", () => {
  const style = standing({}).style, radius = 12;
  for (const scale of [1, 1.25, 1.5, 2]) {
    for (const r of [rect(653.5, 0, 898.6, 44), rect(100, 50, 340, 94)]) {
      const opening = outlineOpening(r, style, scale), pixels = (v) => Math.round(v * scale);
      const covered = (x, y) => opening.some((o) => x >= pixels(o.left) && x < pixels(o.right) && y >= pixels(o.top) && y < pixels(o.bottom));
      const [left, top, right, bottom] = [r.left, r.top, r.right, r.bottom].map(pixels), round = radius * scale;
      for (let y = top - 2; y < bottom + 40; y++) {
        for (let x = left - 40; x < right + 40; x++) {
          const within = x >= left && x < right && y >= top && y < bottom;
          // The pixel's corner farthest from its rounded corner's centre.
          const cx = x + 0.5 < (left + right) / 2 ? left + round : right - round, cy = bottom - round;
          const far = Math.hypot(Math.max(0, Math.abs(x + 0.5 - cx) + 0.5), Math.max(0, y + 1 - cy));
          const cornered = y >= cy && (x < left + round || x >= right - round);
          if (!within || cornered && far > round + 0.15) assert.ok(!covered(x, y), `scale ${scale}: open outside the outline at ${x},${y}`);
          else if (!cornered || far < round - 0.01) assert.ok(covered(x, y), `scale ${scale}: closed inside the outline at ${x},${y}`);
        }
      }
    }
  }
  // Square on every side, one rectangle; no box, no opening.
  assert.deepEqual(outlineOpening(rect(10, 10, 60, 30), {}, 1), [rect(10, 10, 60, 30)]);
  assert.deepEqual(outlineOpening(rect(10, 0, 60, 0), style, 1), []);
  // Radii larger than the box shrink together: a pill.
  const pill = outlineOpening(rect(0, 0, 100, 20), { borderTopLeftRadius: "999px", borderTopRightRadius: "999px", borderBottomRightRadius: "999px", borderBottomLeftRadius: "999px" }, 1);
  assert.equal(pill.at(0).top, 0);
  assert.equal(pill.at(-1).bottom, 20);
  assert.ok(pill.some((o) => o.left === 0 && o.right === 100), "the middle rows are as wide as the box");
  assert.ok(pill[0].left > 4 && pill.at(-1).left > 4);
});

test("a title bar is followed from above the screen, and while down the shell copies no picture", async () => {
  let taken = 0;
  const t = setup({ takeStill: async () => ({ bitmap: { id: ++taken, close() {} } }) });
  const box = { current: rect(100, -56, 340, -12) }, name = { current: rect(180, 0, 260, 30) };
  const bar = standing(box, { opacity: "0" }), tag = standing(name, { borderBottomRightRadius: "8px", borderBottomLeftRadius: "8px" });
  t.doc.querySelectorAll = () => [bar, tag];
  const lowest = () => Math.max(0, ...t.posts.at(-1).holes.map((h) => h.y + h.h));
  let now = 1000;
  // At rest: the tab alone, for as long as it takes.
  while (t.frames.length) { t.run(now += 16); await tick(); }
  assert.equal(lowest(), 30);
  for (let i = 0; i < 20; i++) { t.win.now = now += 250; t.intervals[0](); await tick(); }
  assert.equal(taken, 0);
  // It comes down: one attribute changes, and its place on every frame after.
  bar.style.opacity = "0"; t.win.mutated([{ target: bar }]);
  t.run(now += 16);
  for (const [top, opacity] of [[-40, "0.3"], [-20, "0.7"], [0, "1"]]) {
    box.current = rect(100, top, 340, top + 44); bar.style.opacity = opacity;
    tag.style.opacity = String(1 - opacity);
    t.run(now += 16); await tick();
    assert.equal(lowest(), Math.max(top + 44 > 10 ? top + 44 : 0, opacity === "1" ? 0 : 30));
  }
  // See-through on the way, it shows the canvas: one picture for that.
  assert.equal(taken, 1);
  while (t.frames.length) { t.run(now += 16); await tick(); }
  for (let i = 0; i < 20; i++) { t.win.now = now += 250; t.intervals[0](); await tick(); }
  assert.equal(taken, 1, "a bar that stays down keeps the shell copying the picture");
  // Only the bar is open: no shadow below it, no tab under it.
  assert.equal(lowest(), 44);
  assert.equal(Math.min(...t.posts.at(-1).holes.map((h) => h.x)), 100);
  // A menu over the same picture has its background kept current, as ever.
  t.state.layer = menu({ current: rect(100, 60, 216, 146) });
  t.win.mutated([{ target: {} }]);
  while (t.frames.length) { t.run(now += 16); await tick(); }
  const during = taken;
  for (let i = 0; i < 4; i++) { t.win.now = now += 250; t.intervals[0](); await tick(); }
  assert.equal(taken, during + 4);
  t.state.layer = null;
  t.win.mutated([{ target: {} }]);
  t.run(now += 48); await tick();
  const after = taken;
  while (t.frames.length) { t.run(now += 16); await tick(); }
  for (let i = 0; i < 8; i++) { t.win.now = now += 250; t.intervals[0](); await tick(); }
  assert.equal(taken, after);
  t.stop();
});

test("the attribute a title bar comes down by wakes the tracker: without motion no transition does", () => {
  const t = setup();
  assert.ok(t.win.observed.attributeFilter.includes("data-shown"));
  t.stop();
});

test("a layer between two rows or columns of points is found by name", () => {
  // Folded to its head a plugin's window is 36 px high, a menu with one entry
  // 44, a list with one 46; the volume's panel is 46 wide.
  for (const [name, width, height] of [[".plugin-floating-window", 228, 36], [".popup-menu", 216, 44], [".inline-select-list", 160, 46], [".audio-volume-panel", 46, 126]]) {
    const t = setup();
    t.state.canvasRect = rect(10, 10, 490, 390);
    const [columns, rows] = [0, 1].map((axis) => [...new Set(samplePoints(t.state.canvasRect, STEP).map((point) => point[axis]))]);
    const clear = (lines, length) => lines.find((at, i) => lines[i + 1] - at > length + 0.5) + 0.25;
    const left = width < STEP ? clear(columns, width) : 100, top = height < STEP ? clear(rows, height) : 100;
    assert.ok(Number.isFinite(left) && Number.isFinite(top), `${name} fits between the points`);
    const layer = { ...menu({ current: rect(left, top, left + width, top + height) }), style: { display: "flex", visibility: "visible", opacity: "1", position: "fixed" } };
    t.state.layer = layer;
    t.run(1000);
    assert.deepEqual(t.posts.at(-1).holes, [], `${name}: no point meets it`);
    t.doc.querySelectorAll = (selector) => selector.split(", ").includes(name) ? [layer] : [];
    t.win.mutated([{ target: {} }]);
    t.run(1100);
    assert.deepEqual(t.posts.at(-1).holes, [{ x: left, y: top, w: width, h: height }], name);
    t.stop();
  }
});
