// A remote screen whose picture reaches the host directly: the guest's
// display has its own GPU output (desktop name gpu-head-N), which the
// Windows shell draws over the screen's canvas. The connection still
// carries input, clipboard and the display's size; the canvas holds only the
// head's picture as the shell took it now and then (paintStill).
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

// The report for the shell: null hides the window. still: the canvas holds
// the head's picture (paintStill) and shows it in its place while it moves.
// dpr: device pixels per CSS pixel as the page has them (devicePixelRatio),
// which holds Windows' text size as well as the screen's scale and the zoom.
export function report({ head, shown, canvas, frame, holes, still = false, dpr }) {
  if (!shown || head < 0 || !canvas) return null;
  const view = intersect(canvas, frame);
  if (!view) return null;
  return {
    head,
    rect: box(canvas),
    clip: box(view),
    holes: holes.map((h) => intersect(h, view)).filter(Boolean).map(box),
    ...(still ? { still: true } : {}),
    ...(Number.isFinite(dpr) && dpr > 0 ? { dpr } : {}),
  };
}

export const sameReport = (a, b) => JSON.stringify(a) === JSON.stringify(b);

// The layer over the screen that hit, the element at x, y, belongs to: its
// outermost positioned (fixed or absolute) ancestor short of those holding
// the screen, whose box is the layer's even where it overflows its parent;
// else hit itself. An ancestor whose own box is not at x, y only places the
// layer (a wrapper without height, a panel its list reaches out of): its box
// would open the picture beside the layer, or nowhere.
export function layerOf(hit, screen, position, x, y) {
  let layer = hit;
  for (let e = hit; e && !e.contains(screen); e = e.parentElement) {
    const p = position(e);
    if ((p === "fixed" || p === "absolute") && inside([e.getBoundingClientRect()], x, y)) layer = e;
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

// Layers that stay over the screen for as long as it shows: a Desktop's title
// bar, and the tab under it (its name or a handle); 展开侧栏 and the tab that
// stands for it; the page's header closing up into the bar or opening out of
// it. They are filled without any see-through (claude-desktop.css,
// sidebar-corner.css, app-page-header.css) and open the picture only within their
// outline (outlineOpening), so nothing of the canvas shows with them and they
// need no picture of the head in it.
export const STANDING = ".app-page-header, .desktop-title-bar, .desktop-title-tag, .sidebar-corner-tab, .sidebar-corner-panel";

// Layers looked for by name, as the points can miss them. Some let the
// pointer through, so no hit finds them: an icon's hint, the composition
// being typed, a tab being dragged and where it would go, the veil of a lost
// connection as it fades out. The others are lower or narrower than the points
// are apart (STEP), or can be: the standing ones, a plugin's window folded to
// its head, the volume's panel, a menu or a list with one entry, a notice of
// one line. A new layer that can be so small belongs here.
export const BY_NAME = `.icon-hint, .notice, .remote-preedit, .split-ghost, .split-drop-zone, .split-drop, ${STANDING}, .plugin-floating-window, .audio-volume-panel, .popup-menu, .inline-select-list, .workbench-veil.leaving`;
// How far apart the points that look for layers are, at most: closer ones
// take longer on every change of the page.
export const STEP = 48;

// Whether such a layer shows over view: laid out, not hidden, meeting it,
// and not holding the screen. A layer fading out stays until it is hidden. A
// standing one counts beside the view too: a title bar slides in from above,
// and is followed from the first frame it meets it.
export function showsOver(e, view, screen, styleOf) {
  if (e.contains?.(screen)) return false;
  const style = styleOf(e);
  if (!style || style.display === "none" || style.visibility === "hidden") return false;
  const r = e.getBoundingClientRect();
  return r.right > r.left && r.bottom > r.top && Boolean(e.matches?.(STANDING) || intersect(r, view));
}

const inside = (rects, x, y) => rects.some((r) => x >= r.left && x < r.right && y >= r.top && y < r.bottom);
const edges = (r) => ({ left: r.left, top: r.top, right: r.right, bottom: r.bottom });
const samePlace = (a, b) => Boolean(a && b) && a.left === b.left && a.top === b.top && a.right === b.right && a.bottom === b.bottom;

// A computed corner radius in px: the smaller of its two lengths, a
// percentage taken of the box's smaller side.
function cornerRadius(value, width, height) {
  const lengths = String(value ?? "").trim().split(/\s+/).map((part) => {
    const n = parseFloat(part);
    if (!Number.isFinite(n) || n <= 0) return 0;
    return part.endsWith("%") ? n / 100 * Math.min(width, height) : n;
  });
  return Math.min(...lengths);
}

// Steps along a rounded corner of this radius, at equal angles: a step
// reaches beyond the curve by up to the radius times sqrt(1 + sin(a)) - 1,
// a its angle, which stays under 1 px with one step per 1.25 px of radius
// (radii up to 30 px; larger ones keep 24 steps).
export const cornerSteps = (radius) => Math.min(24, Math.max(1, Math.ceil(0.8 * radius)));

// The opening a layer needs, as rectangles: DWM draws over the WebView and
// cuts the head only in rectangles. An outer shadow goes in the opening:
// cutting it at the border box leaves dark squares at rounded corners; blur
// extends about three standard deviations. A layer without one that clips
// its content to rounded corners opens in steps along them: outside the
// curve the head's live picture shows, not the one taken a moment ago.
// Computed lengths are px.
export function layerOpening(r, style) {
  const box = edges(r), width = r.right - r.left, height = r.bottom - r.top;
  if (width <= 0 || height <= 0) return [box];
  const shadow = style?.boxShadow;
  let outer = false;
  for (const part of shadow && shadow !== "none" ? shadow.split(/,(?![^(]*\))/) : []) {
    if (part.includes("inset")) continue;
    const lengths = part.match(/-?[\d.]+px/g);
    if (!lengths || lengths.length < 2) continue;
    const [x, y, blur = 0, spread = 0] = lengths.map(parseFloat);
    const reach = Math.ceil(1.5 * blur + spread);
    box.left = Math.min(box.left, r.left + x - reach);
    box.right = Math.max(box.right, r.right + x + reach);
    box.top = Math.min(box.top, r.top + y - reach);
    box.bottom = Math.max(box.bottom, r.bottom + y + reach);
    outer = true;
  }
  const clips = [style?.overflowX, style?.overflowY].every((value) => value && value !== "visible");
  if (outer || !clips) return [box];
  const radius = Math.min(width / 2, height / 2,
    ...["TopLeft", "TopRight", "BottomRight", "BottomLeft"].map((corner) => cornerRadius(style[`border${corner}Radius`], width, height)));
  if (!(radius >= 1)) return [box];
  // Each step spans the rows from the curve at one angle to the next, as
  // wide as the curve at its lower row: every pixel of the layer is inside.
  const rects = height > 2 * radius ? [{ left: r.left, top: r.top + radius, right: r.right, bottom: r.bottom - radius }] : [];
  const steps = cornerSteps(radius);
  let depth = 0;
  for (let step = 1; step <= steps; step++) {
    const angle = step / steps * Math.PI / 2;
    const next = radius - radius * Math.cos(angle), inset = radius - radius * Math.sin(angle);
    rects.push({ left: r.left + inset, top: r.top + depth, right: r.right - inset, bottom: r.top + next });
    rects.push({ left: r.left + inset, top: r.bottom - next, right: r.right - inset, bottom: r.bottom - depth });
    depth = next;
  }
  return rects;
}

// The opening of a standing layer (STANDING): its border box without the
// corners, row by row of the screen's pixels, scale of them to a CSS pixel. A
// pixel its curve crosses by more than a tenth stays the head's: open, it
// would show the canvas, and with it a picture taken long ago, for as long as
// the layer stays. Its shadow is left out for the same reason. Rows as wide
// as the one before join it. Computed lengths are px.
export function outlineOpening(r, style, scale = 1) {
  const [left, top, right, bottom] = [r.left, r.top, r.right, r.bottom].map((edge) => Math.round(edge * scale));
  const width = right - left, height = bottom - top;
  if (width <= 0 || height <= 0) return [];
  const [tl, tr, br, bl] = ["TopLeft", "TopRight", "BottomRight", "BottomLeft"]
    .map((corner) => scale * cornerRadius(style?.[`border${corner}Radius`], r.right - r.left, r.bottom - r.top));
  // Radii that do not fit a side together shrink as one, as in CSS.
  const fit = Math.min(1, width / (tl + tr), width / (bl + br), height / (tl + bl), height / (tr + br));
  const inset = (radius, depth) => depth < radius ? Math.ceil(radius - Math.sqrt(radius * radius - (radius - depth) ** 2) - 0.1) : 0;
  const rows = [];
  for (let y = 0; y < height; y++) {
    const start = left + Math.max(inset(tl * fit, y), inset(bl * fit, height - 1 - y));
    const end = right - Math.max(inset(tr * fit, y), inset(br * fit, height - 1 - y));
    const last = rows.at(-1);
    if (last?.left === start && last.right === end) last.bottom++;
    else if (end > start) rows.push({ left: start, top: top + y, right: end, bottom: top + y + 1 });
  }
  return rows.map((row) => ({ left: row.left / scale, top: row.top / scale, right: row.right / scale, bottom: row.bottom / scale }));
}

// The head's picture as the shell took it (takeGpuStill), drawn over the
// whole framebuffer in noVNC's own buffer: it then scales and moves with the
// canvas like any picture, and noVNC keeps it when the framebuffer changes
// size. Under the page's layers and in a moving canvas it stands in for the
// head, which the shell can only draw over the page, a frame or more later.
export function paintStill(client, bitmap) {
  const display = client?._display, size = client?.cageFramebufferSize;
  // A disconnect disposes the display (its buffer 0×0) before the page
  // stops the tracker: a picture arriving then is not drawn, as flip() could
  // not copy from that buffer.
  const buffer = display?._backbuffer;
  if (!display?._drawCtx || !(size?.width > 0 && size?.height > 0) || !(buffer?.width > 0 && buffer?.height > 0)) return "";
  display._drawCtx.drawImage(bitmap, 0, 0, size.width, size.height);
  display._damage(0, 0, size.width, size.height);
  display.flip();
  return `${size.width}x${size.height}`;
}

// How long frames keep being measured after something that can move the
// canvas or cover it: the page's changes, sizes, scrolling, visibility, the
// end of a transition or animation (SETTLE ms), the start of one on an
// element that holds the screen or overlaps it (RUN ms; one that runs longer
// is measured at its end, and every POLL ms in between, like anything that
// gives no sign at all).
const SETTLE = 500, RUN = 1000, POLL = 250;
const MOVES = ["transitionrun", "animationstart"];
const SETTLES = ["transitionend", "transitioncancel", "animationend", "animationcancel"];
// Layers are looked for again after the page changed, at most every
// RESAMPLE ms; those found are measured on every frame, so a menu that
// slides or grows in keeps its opening.
const RESAMPLE = 32;
// The canvas moves when its place changed on two measured frames less than
// STEADY ms apart; the move ends STEADY ms after the last change. A picture
// taken up to FRESH ms before a move began stands in for the head during
// it; else one is taken then. Pictures are taken at most every GAP ms.
const STEADY = 150, FRESH = 2000, GAP = 250;
// The guest takes the size its viewer asked for (client.cageAskedSize) a
// moment after the canvas stopped, and its first frames at a new size are
// blank: the picture keeps standing in until the framebuffer has that size
// and for AFTER ms more, at most HOLD ms after the move ended.
const AFTER = 150, HOLD = 1000;

// Watches one connected client. post(report|null) is called when the report
// changes; when it returns a promise, the next report waits for it and only
// the latest one is sent. isShown() is the screen's own state (on view,
// picture shown). takeStill() resolves to the head's picture ({ bitmap }) or
// null: taken when the pointer goes down on the page outside the screen (a
// menu or a drag may follow), while layers other than standing ones cover the
// screen, and when the canvas starts to move. Frames are measured only while
// something may be moving, else every POLL ms.
export function trackGpuHead(client, container, { post, isShown, takeStill = null, paint = paintStill, doc = document, win = window }) {
  const head = gpuHead(client?._fbName);
  if (head < 0) return () => {};
  let last, frame = 0, until = 0, layers = [], stale = true, sampled = -Infinity, stopped = false;
  let sending = false, queued = null;
  // The canvas's place on the last measured frame, when it last changed,
  // and the first change of the latest run of changes and their number.
  let place = null, changed = -Infinity, began = -Infinity, changes = 0;
  // The framebuffer's size on the last measured frame, and when it changed.
  let framebuffer = "", sizedAt = -Infinity;
  // The picture in the canvas: when it was asked for, its bitmap and the
  // framebuffer size it was drawn at; a request on its way.
  let still = null, asking = false, asked = -Infinity;
  const clock = () => win.performance.now();
  const styleOf = (e, pseudo) => win.getComputedStyle(e, pseudo);
  const position = (e) => styleOf(e).position;
  const findLayers = (screen, view) => {
    const found = new Map(), empty = new Map();
    const blank = (e) => {
      if (!empty.has(e)) empty.set(e, showsNothing(e, styleOf));
      return empty.get(e);
    };
    const beyond = (e) => !e || screen.contains(e) || e.contains(screen);
    for (const [x, y] of samplePoints(view, STEP)) {
      if (inside([...found.values()], x, y)) continue;
      let hit = doc.elementFromPoint(x, y);
      if (beyond(hit)) continue;
      // What shows can lie under an element that shows nothing: noVNC's
      // capture layer covers the whole page while a button is held on the
      // screen, and the layers under it keep their openings.
      if (blank(hit)) hit = doc.elementsFromPoint?.(x, y).find((e) => beyond(e) || !blank(e));
      if (beyond(hit)) continue;
      const layer = layerOf(hit, screen, position, x, y);
      found.set(layer, edges(layer.getBoundingClientRect()));
    }
    for (const e of doc.querySelectorAll?.(BY_NAME) || []) {
      if (!found.has(e) && showsOver(e, view, screen, styleOf)) found.set(e, edges(e.getBoundingClientRect()));
    }
    return [...found.keys()];
  };
  const send = (next) => {
    if (sending) { queued = next; return; }
    const answer = post(next);
    if (typeof answer?.then !== "function") return;
    sending = true;
    const done = () => {
      sending = false;
      const waiting = queued;
      queued = null;
      if (waiting && !stopped) send(waiting);
    };
    answer.then(done, done);
  };
  // A picture not drawn is closed. Drawing can also throw when the display
  // is torn down meanwhile; the picture then counts as not drawn.
  const draw = (bitmap) => {
    let size = "";
    try { size = paint(client, bitmap); } catch { size = ""; }
    if (size) still = { ...still, bitmap, size };
    else if (still?.bitmap !== bitmap) bitmap.close?.();
  };
  const ask = (now = clock(), refresh = false) => {
    if (!takeStill || asking || stopped || now - asked < GAP) return;
    asking = true; asked = now;
    Promise.resolve().then(takeStill).then((picture) => {
      asking = false;
      if (stopped || !picture?.bitmap) { picture?.bitmap?.close?.(); return; }
      still?.bitmap?.close?.();
      still = { at: now };
      draw(picture.bitmap);
      // Refreshing the background must not start another run of animation frames.
      if (!refresh) wake();
    }, () => { asking = false; });
  };
  const measure = (now) => {
    const canvas = container.querySelector("canvas");
    const screen = canvas?.parentElement || container;
    const visible = doc.visibilityState !== "hidden" && isShown();
    const rect = canvas?.getBoundingClientRect();
    const bounds = container.getBoundingClientRect();
    const holes = [];
    // Whether the canvas shows with one of them: around it, under its shadow
    // or through it.
    let canvasShows = false;
    if (visible && rect) {
      const view = intersect(rect, bounds);
      if (view && stale && now - sampled >= RESAMPLE) {
        layers = findLayers(screen, view);
        stale = false; sampled = now;
      }
      for (const layer of layers) {
        if (layer.isConnected === false) { stale = true; wake(); continue; }
        const style = styleOf(layer), standing = layer.matches?.(STANDING), opacity = Number(style?.opacity ?? 1);
        // A title bar that is up, or the tab under one that is down.
        if (standing && opacity === 0) continue;
        const opening = standing ? outlineOpening(layer.getBoundingClientRect(), style, win.devicePixelRatio || 1)
          : layerOpening(layer.getBoundingClientRect(), style);
        holes.push(...opening);
        if (view && !(standing && opacity === 1)) canvasShows ||= opening.some((hole) => intersect(hole, view));
      }
    }
    if (rect && place && !samePlace(rect, place)) {
      if (now - changed >= STEADY) { began = now; changes = 0; }
      changes++; changed = now;
    }
    if (rect) place = edges(rect);
    const size = client.cageFramebufferSize;
    const sized = size ? `${size.width}x${size.height}` : "";
    if (sized !== framebuffer) { framebuffer = sized; sizedAt = now; }
    const moving = changes >= 2 && now - changed < STEADY;
    if (moving && !(still?.at >= began - FRESH)) ask(now);
    const wanted = client.cageAskedSize?.();
    const behind = Boolean(wanted && size) && (wanted.width !== size.width || wanted.height !== size.height);
    const holding = !moving && changes >= 2 && now - changed < STEADY + HOLD && (behind || now - sizedAt < AFTER);
    // Frames keep being measured until the hold ends.
    if (holding) until = Math.max(until, now + AFTER);
    // noVNC kept the picture at its pixel size when the framebuffer changed
    // size: it is drawn again over the whole of it.
    if (still?.bitmap && size && still.size !== sized) draw(still.bitmap);
    const next = report({ head, shown: visible, canvas: rect, frame: bounds, holes,
      still: (moving || holding) && still?.at >= began - FRESH && Boolean(still?.size), dpr: win.devicePixelRatio });
    // Guest navigation does not mutate the WebView. Keep the background
    // current even for a stationary overlay. The idle poll also measures it;
    // ask limits reads to one in flight and one per GAP. Keep resize holds.
    // Each read copies the head's whole picture: standing layers alone, which
    // show nothing of it, do not ask for any.
    if (next && canvasShows && !moving && !holding) ask(now, true);
    if (!sameReport(next, last)) {
      last = next;
      send(next ?? { head, hide: true });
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
  // (it holds it) or cover it (it overlaps it); it may also change the
  // layers over it.
  const near = (e) => {
    const t = e?.target;
    if (!t?.getBoundingClientRect) return true;
    if (t.contains?.(container)) return true;
    const r = t.getBoundingClientRect(), c = container.getBoundingClientRect();
    return Boolean(intersect(r, c));
  };
  const moves = (e) => { if (near(e)) { stale = true; wake(RUN); } };
  const settling = (e) => { if (near(e)) { stale = true; wake(); } };
  const resized = () => wake();
  // A press on the page, not on the screen: a menu may open over the screen
  // or a drag move it.
  const pressed = (e) => {
    const screen = container.querySelector("canvas")?.parentElement || container;
    if (e?.target && screen.contains?.(e.target)) return;
    if (doc.visibilityState !== "hidden" && isShown()) ask();
  };
  // A layer is about to open without a press (the sidebar on hover).
  const soon = () => { if (doc.visibilityState !== "hidden" && isShown()) ask(); };
  // The shell dropped what it had shown, or can show a head it could not
  // before: the next report goes to it even when it is the last one sent.
  const again = () => { last = undefined; stale = true; wake(); };
  // Changes inside the screen (noVNC's cursor) put nothing over it.
  const observer = new win.MutationObserver((records) => {
    const screen = container.querySelector("canvas")?.parentElement;
    if (screen && records?.length && records.every((r) => screen.contains?.(r.target))) return;
    stale = true; wake();
  });
  observer.observe(doc.body, { subtree: true, childList: true, attributes: true, attributeFilter: ["class", "style", "hidden", "open", "data-shown"] });
  const sizes = win.ResizeObserver ? new win.ResizeObserver(resized) : null;
  sizes?.observe(container);
  const listen = [[win, "resize", settling], [doc, "scroll", settling], [doc, "visibilitychange", settling],
    [doc, "pointerdown", pressed], [win, "cage-gpu-heads-report", again], [win, "cage-layer-soon", soon],
    ...MOVES.map((type) => [doc, type, moves]), ...SETTLES.map((type) => [doc, type, settling])];
  for (const [target, type, f] of listen) target.addEventListener(type, f, { capture: true, passive: true });
  // A hidden page runs no animation frames: one asked for stays pending
  // until the page shows, and the hide is measured here meanwhile.
  const poll = win.setInterval(() => { if (!frame || doc.visibilityState === "hidden") measure(clock()); }, POLL);
  wake();
  const stop = () => {
    stopped = true;
    queued = null;
    win.cancelAnimationFrame(frame);
    win.clearInterval(poll);
    observer.disconnect();
    sizes?.disconnect();
    for (const [target, type, f] of listen) target.removeEventListener(type, f, { capture: true });
    still?.bitmap?.close?.();
    post({ head, hide: true });
  };
  // Whether the canvas holds the head's picture as taken less than FRESH ms
  // ago: else the canvas shows an older one, or none.
  stop.pictureFresh = () => Boolean(still?.size) && still.at > clock() - FRESH;
  return stop;
}

// Asks this computer's shell for the head's picture as it is now. The shell
// answers false, or hands the pixels over as a shared buffer (RGBA rows,
// additionalData { still, width, height }) before its answer. Resolves to
// { bitmap, width, height } or null.
let stills = 0;
export function takeGpuStill(head, { native, webview = globalThis.chrome?.webview, win = globalThis, wait = 2000 }) {
  if (!webview?.addEventListener || typeof win.createImageBitmap !== "function") return Promise.resolve(null);
  const id = ++stills;
  return new Promise((resolve) => {
    let timer = 0, done = false;
    const finish = (value) => {
      if (done) { value?.bitmap?.close?.(); return; }
      done = true;
      webview.removeEventListener("sharedbufferreceived", received);
      win.clearTimeout(timer);
      resolve(value);
    };
    const received = (event) => {
      const data = event.additionalData;
      if (data?.still !== id) return;
      const buffer = event.getBuffer();
      let picture = null;
      try {
        const { width, height } = data;
        if (width > 0 && height > 0 && buffer?.byteLength === width * height * 4) {
          picture = new win.ImageData(new Uint8ClampedArray(buffer.slice(0)), width, height);
        }
      } catch { picture = null; }
      finally { webview.releaseBuffer?.(buffer); }
      if (!picture) { finish(null); return; }
      win.createImageBitmap(picture).then((bitmap) => finish({ bitmap, width: picture.width, height: picture.height }), () => finish(null));
    };
    webview.addEventListener("sharedbufferreceived", received);
    timer = win.setTimeout(() => finish(null), wait);
    native("gpuHeadStill", { head, still: id }).then((answer) => { if (!answer) finish(null); }, () => finish(null));
  });
}
