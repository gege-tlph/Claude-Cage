// The crab's moods: one set of motion for every place the mark moves
// (cage-logo.jsx draws them, crab-motion.css moves them).
//   sleep  eyes shut, breathing, z's rising: a state that waits for the
//          user (every resting veil, the home page while stopped)
//   work   the startup animation: a wait (the splash, a waiting veil, the
//          home page while the environment starts or connects)
//   idle   awake and still, blinking now and then: the home page when ready
//   alarm  eyes wide, a red "!" over the cage's corner: a failure that waits
//          for the user (a veil that names one). It starts once and then
//          holds still.
// Two moments play once on their own: wake, when sleep gives way to another
// mood, and hello, the claws waving when the user arrives at the home page.

// How long the one-shot moments last (crab-motion.css plays them).
export const WAKE_MS = 560;
export const HELLO_MS = 900;
export const ALARM_MS = 600;

// The home page's crab for the environment's state (main.jsx data-environment).
export function homeMood(environment) {
  return { stopped: "sleep", busy: "work", connecting: "work", ready: "idle" }[environment] || "";
}

// A pixel "z" of n×n cells, each `cell` units, its top left at x, y: the top
// row, the diagonal from the upper right to the lower left, the bottom row.
export function zGlyph(n, cell, x, y) {
  const rects = [{ x, y, width: n * cell, height: cell }];
  for (let row = 1; row < n - 1; row++) rects.push({ x: x + (n - 1 - row) * cell, y: y + row * cell, width: cell, height: cell });
  rects.push({ x, y: y + (n - 1) * cell, width: n * cell, height: cell });
  return rects;
}

// The three z's above the crab's head, small to large toward the upper
// right: the first inside the cage, the others over its corner.
export const SLEEP_ZS = [zGlyph(5, 2, 74, 18), zGlyph(5, 3, 90, -11), zGlyph(5, 4, 107, -36)];

// The "!" over the cage's upper right corner, where the sleeping crab's
// z's rise, in pixels of the icon (6 units): a bar three high and, a pixel
// under it, its dot, just clear of the frame.
export const ALARM_MARK = [{ x: 98, y: -22, width: 6, height: 18 }, { x: 98, y: 2, width: 6, height: 6 }];

// Whether the startup splash still covers the page: the hello waits for it,
// or it would wave under the splash at startup (startup-splash.jsx).
let splashShowing = false;
const splashListeners = new Set();
export function setSplashShowing(showing) {
  if (splashShowing === showing) return;
  splashShowing = showing;
  for (const listener of splashListeners) listener();
}
export const splashShown = () => splashShowing;
export function subscribeSplash(listener) {
  splashListeners.add(listener);
  return () => splashListeners.delete(listener);
}
