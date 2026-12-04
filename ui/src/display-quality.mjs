// JPEG quality of a remote display while its viewer operates it.
//
// A scrolled page changes the whole screen in every frame, and the display
// server sends each one as JPEG. Lower quality while the viewer scrolls,
// drags or types makes those frames smaller to encode, carry and decode. When
// the viewer stops, the full quality returns, and the server (TigerVNC)
// refreshes the areas it sent with loss without loss once they stand still.
export const STILL_QUALITY = 8;
export const MOVING_QUALITY = 6;
export const SETTLE_MS = 700;

export function createMotionQuality({
  apply, still = STILL_QUALITY, moving = MOVING_QUALITY, settle = SETTLE_MS,
  setTimer = setTimeout, clearTimer = clearTimeout,
}) {
  let current = still, timer, disposed = false;
  apply(still);
  const set = (quality) => {
    if (current === quality || disposed) return;
    current = quality;
    apply(quality);
  };
  return {
    // Each input keeps the lower quality until the display has been left
    // alone for `settle` milliseconds.
    moved() {
      if (disposed) return;
      set(moving);
      clearTimer(timer);
      timer = setTimer(() => { timer = undefined; set(still); }, settle);
    },
    get quality() { return current; },
    dispose() { disposed = true; clearTimer(timer); },
  };
}

// Input on a display element that moves its picture: the wheel, a drag with a
// button held, and keys. Listens before noVNC, which stops wheel events.
export function watchMotion(element, motion) {
  const pointer = (event) => { if (event.buttons) motion.moved(); };
  const options = { capture: true, passive: true };
  element.addEventListener("wheel", motion.moved, options);
  element.addEventListener("pointermove", pointer, options);
  element.addEventListener("keydown", motion.moved, options);
  return () => {
    element.removeEventListener("wheel", motion.moved, options);
    element.removeEventListener("pointermove", pointer, options);
    element.removeEventListener("keydown", motion.moved, options);
    motion.dispose();
  };
}
