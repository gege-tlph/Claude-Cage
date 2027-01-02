import { reducedMotion } from "./status-phase.mjs";

// motion.css opens and closes <details> by its height with interpolate-size,
// which the web view of macOS does not have: there it jumps open. This module
// measures the height instead, and motion.css moves between the two lengths.
// Where interpolate-size exists (WebView2) nothing is installed.

// As in fold.jsx: a little over the 200 ms of motion.css, since a hidden
// window sends no transitionend.
const MOVE_MS = 220;

export const needsDetailsMotion = (supports) =>
  !supports("interpolate-size", "allow-keywords") && supports("selector(::details-content)");

// moveDetails runs in the same step as the change, before anything is drawn.
// quiet does something without this module hearing of it.
export function moveDetails(details, { quiet, still = reducedMotion, setTimer = setTimeout, clearTimer = clearTimeout, timers, heights }) {
  const { style, dataset } = details, open = details.open;
  const settle = () => { timers.delete(details); delete dataset.moving; style.removeProperty("--details-height"); };
  const set = (pixels) => { dataset.moving = ""; style.setProperty("--details-height", `${pixels}px`); };
  const height = () => details.getBoundingClientRect().height;
  // On its way already, it turns round where it is.
  const moving = timers.has(details);
  clearTimer(timers.get(details));
  if (still() || "instant" in dataset) { settle(); return; }
  if (!moving) {
    // WebKit gives no height while a transition is on its way, and a closed
    // one has none: measured open, with the transitions off (motion.css).
    dataset.measure = open ? "open" : "close";
    if (!open) quiet(() => { details.open = true; });
    const full = height();
    set(0);
    const content = full - height();
    heights.set(details, content);
    if (!open) { set(content); height(); }
    delete dataset.measure;
    height();
    if (!open) quiet(() => { details.open = false; });
  }
  set(open ? heights.get(details) : 0);
  timers.set(details, setTimer(settle, MOVE_MS));
}

export function installDetailsMotion(root = document, supports = (...args) => CSS.supports(...args)) {
  if (!needsDetailsMotion(supports)) return false;
  const timers = new Map(), heights = new WeakMap();
  const observer = new MutationObserver((records) => {
    for (const details of new Set(records.map((record) => record.target))) {
      if (details.localName === "details" && details.isConnected) moveDetails(details, { timers, heights, quiet: (change) => { change(); observer.takeRecords(); } });
    }
  });
  observer.observe(root, { subtree: true, attributes: true, attributeFilter: ["open"] });
  return true;
}
