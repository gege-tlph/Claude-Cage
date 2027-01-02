import { reducedMotion } from "./status-phase.mjs";

// The face of a .picked-slide row (motion.css) is anchored to the chosen
// button. WebView2 lets it slide when another one is chosen; the web view of
// macOS knows anchors, but moves the face there at once. This module slides
// it there. Installed only where interpolate-size is missing too, which is
// how the two are told apart (details-motion.mjs).

// As the transition in motion.css.
const TIMING = { duration: 200, easing: "cubic-bezier(0.22, 1, 0.36, 1)", pseudoElement: "::before" };
const PROPERTIES = ["left", "top", "width"];
const chosen = /(^|\s)selected(\s|$)/;

export const needsPickedMotion = (supports) => !supports("interpolate-size", "allow-keywords") && supports("anchor-scope", "all");

// The button that was chosen before these changes, of one row.
export function pickedBefore(records) {
  for (const { target, attributeName, oldValue } of records) {
    const now = target.getAttribute(attributeName);
    if (attributeName === "class" ? chosen.test(oldValue || "") && !chosen.test(now || "") : oldValue === "true" && now !== "true") return target;
  }
  return null;
}

// Where the face starts: the way from the old button to the new one, taken off
// where it is now. An underline keeps its place from top to bottom.
export function faceBefore(now, old, next, row) {
  const anchored = Math.abs(now.top - (next.top - row.top)) < 2;
  return { left: now.left + old.left - next.left, top: now.top + (anchored ? old.top - next.top : 0), width: now.width + old.width - next.width };
}

const read = (row) => { const style = getComputedStyle(row, "::before"); return Object.fromEntries(PROPERTIES.map((name) => [name, parseFloat(style[name])])); };
const lengths = (place) => Object.fromEntries(PROPERTIES.map((name) => [name, `${place[name]}px`]));

function slide(row, records, playing) {
  const before = pickedBefore(records), next = row.querySelector(':scope > :is([aria-pressed="true"], [aria-selected="true"], [aria-checked="true"], .selected)');
  const running = playing.get(row), moving = running?.playState === "running";
  // On its way already, it goes on from where it is.
  const from = moving ? read(row) : null;
  running?.cancel(); playing.delete(row);
  if (!next || !before || next === before || reducedMotion()) return;
  const now = read(row);
  // This web view slides it by itself after all.
  if (row.getAnimations({ subtree: true }).some((one) => one.transitionProperty && one.effect?.pseudoElement === "::before" && one.effect.target === row)) return;
  if (!PROPERTIES.every((name) => Number.isFinite(now[name]))) return;
  const start = from || faceBefore(now, before.getBoundingClientRect(), next.getBoundingClientRect(), row.getBoundingClientRect());
  playing.set(row, row.animate([lengths(start), lengths(now)], TIMING));
}

export function installPickedMotion(root = document, supports = (...args) => CSS.supports(...args)) {
  if (!needsPickedMotion(supports)) return false;
  const playing = new WeakMap();
  new MutationObserver((records) => {
    const rows = new Map();
    for (const record of records) {
      const row = record.target.parentElement;
      if (row?.classList.contains("picked-slide")) rows.set(row, [...(rows.get(row) || []), record]);
    }
    for (const [row, changes] of rows) if (row.isConnected) slide(row, changes, playing);
  }).observe(root, { subtree: true, attributes: true, attributeOldValue: true, attributeFilter: ["aria-pressed", "aria-selected", "aria-checked", "class"] });
  return true;
}
