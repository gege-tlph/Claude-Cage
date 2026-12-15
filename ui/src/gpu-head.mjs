// A remote screen whose picture reaches the host directly: the guest's
// display has its own GPU output (desktop name gpu-head-N), which the
// Windows shell draws over the screen's canvas. The connection still
// carries input, clipboard and the display's size; the canvas stays empty.
// This reports where the canvas is, the part of it in view, and
// the page's layers over it (menus, dialogs), which the shell leaves
// uncovered so they stay on top. Positions are in CSS pixels as laid out,
// fractions included: the shell rounds them to the screen's pixels, and a
// canvas of N pixels is then N wide there.

const HEAD = /^gpu-head-(\d{1,2})$/;

// The output index a desktop name stands for, or -1.
export function gpuHead(name) {
  const m = HEAD.exec(String(name ?? ""));
  return m ? Number(m[1]) : -1;
}

const box = (r) => ({ x: r.left, y: r.top, w: r.right - r.left, h: r.bottom - r.top });

export function intersect(a, b) {
  const left = Math.max(a.left, b.left), top = Math.max(a.top, b.top);
  const right = Math.min(a.right, b.right), bottom = Math.min(a.bottom, b.bottom);
  return right > left && bottom > top ? { left, top, right, bottom } : null;
}

// Points to test for layers over a rectangle: a grid of step pixels and the
// edges' midpoints, inside by one pixel.
export function samplePoints(rect, step = 40) {
  const points = [];
  const left = rect.left + 1, top = rect.top + 1, right = rect.right - 1, bottom = rect.bottom - 1;
  if (right <= left || bottom <= top) return points;
  const columns = Math.max(1, Math.ceil((right - left) / step)), rows = Math.max(1, Math.ceil((bottom - top) / step));
  for (let row = 0; row <= rows; row++) {
    for (let column = 0; column <= columns; column++) {
      points.push([left + (right - left) * column / columns, top + (bottom - top) * row / rows]);
    }
  }
  return points;
}

// The report for the shell: null hides the window.
export function report({ head, shown, canvas, frame, holes }) {
  if (!shown || head < 0 || !canvas) return null;
  const view = intersect(canvas, frame);
  if (!view) return null;
  return {
    head,
    rect: box(canvas),
    clip: box(view),
    holes: holes.map((h) => intersect(h, view)).filter(Boolean).map(box),
  };
}

export const sameReport = (a, b) => JSON.stringify(a) === JSON.stringify(b);

// The layer over the screen that hit belongs to: its outermost positioned
// (fixed or absolute) ancestor short of those holding the screen, whose box
// is the layer's even where it overflows its parent; else hit itself.
export function layerOf(hit, screen, position) {
  let layer = hit;
  for (let e = hit; e && !e.contains(screen); e = e.parentElement) {
    const p = position(e);
    if (p === "fixed" || p === "absolute") layer = e;
  }
  return layer;
}

// A computed colour with no alpha: rgba(…, 0), or a colour function's "/ 0".
const clear = (color) => !color || color === "transparent" || /^rgba\(.*,\s*0(\.0+)?\)$/.test(color) || /\/\s*0(\.0+)?\)$/.test(color);

// Whether a box of this computed style shows: a fill, an image, a border, a
// shadow, or what is behind it changed.
export function drawsBox(style) {
  if (!style) return false;
  if (!clear(style.backgroundColor)) return true;
  if (style.backgroundImage && style.backgroundImage !== "none") return true;
  if (style.boxShadow && style.boxShadow !== "none") return true;
  if (style.backdropFilter && style.backdropFilter !== "none") return true;
  return ["Top", "Right", "Bottom", "Left"].some((side) =>
    parseFloat(style[`border${side}Width`]) > 0 && style[`border${side}Style`] !== "none" && !clear(style[`border${side}Color`]));
}

const OWN_PICTURE = /^(img|canvas|video|iframe|object|embed|svg|input|textarea|select|button|progress|meter)$/i;

// Whether the element under a point shows nothing there. It holds nothing
// (no elements, no text) and either has no opacity or draws neither its box
// nor a ::before / ::after: the layer that keeps the pointer for a screen
// while a button is held, a resize handle at rest, a text input kept out of
// sight. The picture needs no opening for it. An element that holds
// something counts even without opacity: a menu fades in from there.
// styleOf(e, pseudo) is the computed style.
export function showsNothing(e, styleOf) {
  for (const node of e.childNodes || []) {
    if (node.nodeType === 1 || (node.nodeType === 3 && node.nodeValue.trim())) return false;
  }
  const style = styleOf(e);
  if (Number(style?.opacity) === 0) return true;
  if (OWN_PICTURE.test(e.tagName || "") || drawsBox(style)) return false;
  return !["::before", "::after"].some((pseudo) => {
    const made = styleOf(e, pseudo);
    if (!made || !made.content || made.content === "none" || made.content === "normal") return false;
    return drawsBox(made) || !/^(""|'')$/.test(made.content);
  });
}

const inside = (rects, x, y) => rects.some((r) => x >= r.left && x < r.right && y >= r.top && y < r.bottom);

// How long frames keep being measured after something that can move the
// canvas or cover it: the page's changes, sizes, scrolling, visibility, the
// end of a transition or animation (SETTLE ms), the start of one on an
// element that holds the screen or overlaps it (RUN ms; one that runs longer
// is measured at its end, and every POLL ms in between, like anything that
// gives no sign at all).
const SETTLE = 500, RUN = 1000, POLL = 250;
const MOVES = ["transitionrun", "animationstart"];
const SETTLES = ["transitionend", "transitioncancel", "animationend", "animationcancel"];

// Watches one connected client. post(report|null) is called when the report
// changes; isShown() is the screen's own state (on view, picture shown).
// Frames are measured only while something may be moving, else every POLL ms.
export function trackGpuHead(client, container, { post, isShown, doc = document, win = window }) {
  const head = gpuHead(client?._fbName);
  if (head < 0) return () => {};
  let last, frame = 0, until = 0, holes = [], stale = true, sampled = 0, stopped = false;
  const clock = () => win.performance.now();
  const styleOf = (e, pseudo) => win.getComputedStyle(e, pseudo);
  const position = (e) => styleOf(e).position;
  const findHoles = (screen, view) => {
    const found = new Map(), empty = new Map();
    for (const [x, y] of samplePoints(view, 48)) {
      if (inside([...found.values()], x, y)) continue;
      const hit = doc.elementFromPoint(x, y);
      if (!hit || screen.contains(hit) || hit.contains(screen)) continue;
      if (!empty.has(hit)) empty.set(hit, showsNothing(hit, styleOf));
      if (empty.get(hit)) continue;
      const layer = layerOf(hit, screen, position);
      const r = layer.getBoundingClientRect();
      found.set(layer, { left: r.left, top: r.top, right: r.right, bottom: r.bottom });
    }
    return [...found.values()];
  };
  const measure = (now) => {
    const canvas = container.querySelector("canvas");
    const screen = canvas?.parentElement || container;
    const visible = doc.visibilityState !== "hidden" && isShown();
    const rect = canvas?.getBoundingClientRect();
    const bounds = container.getBoundingClientRect();
    if (visible && rect) {
      const view = intersect(rect, bounds);
      // Layers come and go with the page's changes; at most five times a
      // second, and once a second for animations without any.
      if (view && (stale ? now - sampled > 200 : now - sampled > 1000)) {
        holes = findHoles(screen, view);
        stale = false; sampled = now;
      }
    }
    const next = report({ head, shown: visible, canvas: rect, frame: bounds, holes });
    if (!sameReport(next, last)) {
      last = next;
      post(next ?? { head, hide: true });
    }
  };
  const tick = (now) => {
    frame = 0;
    if (stopped) return;
    measure(now);
    if (now < until) frame = win.requestAnimationFrame(tick);
  };
  const wake = (ms = SETTLE) => {
    if (stopped) return;
    until = Math.max(until, clock() + ms);
    if (!frame) frame = win.requestAnimationFrame(tick);
  };
  // An element's transition or animation counts if it can move the screen
  // (it holds it) or cover it (it overlaps it).
  const near = (e) => {
    const t = e?.target;
    if (!t?.getBoundingClientRect) return true;
    if (t.contains?.(container)) return true;
    const r = t.getBoundingClientRect(), c = container.getBoundingClientRect();
    return Boolean(intersect(r, c));
  };
  const moving = (e) => { if (near(e)) wake(RUN); };
  const settling = (e) => { if (near(e)) wake(); };
  const observer = new win.MutationObserver(() => { stale = true; wake(); });
  observer.observe(doc.body, { subtree: true, childList: true, attributes: true, attributeFilter: ["class", "style", "hidden", "open"] });
  const sizes = win.ResizeObserver ? new win.ResizeObserver(() => wake()) : null;
  sizes?.observe(container);
  const listen = [[win, "resize", settling], [doc, "scroll", settling], [doc, "visibilitychange", settling],
    ...MOVES.map((type) => [doc, type, moving]), ...SETTLES.map((type) => [doc, type, settling])];
  for (const [target, type, f] of listen) target.addEventListener(type, f, { capture: true, passive: true });
  const poll = win.setInterval(() => { if (!frame) measure(clock()); }, POLL);
  wake();
  return () => {
    stopped = true;
    win.cancelAnimationFrame(frame);
    win.clearInterval(poll);
    observer.disconnect();
    sizes?.disconnect();
    for (const [target, type, f] of listen) target.removeEventListener(type, f, { capture: true });
    post({ head, hide: true });
  };
}
