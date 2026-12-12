// placeUnder floats a panel under the button that opened it, as Modal's
// anchor and the ⋯ menu do (user 12-14: 收藏夹 and 下载 opened at fixed
// places of the window): its top 6px below the button, its right edge on the
// button's, kept 8px inside the window; it grows no lower than the window.
export const PLACE_GAP = 6;
export const PLACE_MARGIN = 8;

export function placementUnder(button, panelWidth, viewport) {
  const left = Math.max(PLACE_MARGIN, Math.min(button.right - panelWidth, viewport.width - panelWidth - PLACE_MARGIN));
  const top = button.bottom + PLACE_GAP;
  return { left: Math.round(left), top: Math.round(top), maxHeight: Math.max(0, Math.floor(viewport.height - top - PLACE_MARGIN)) };
}

export function placeUnder(button, panel) {
  if (!button || !panel) return;
  // offsetWidth: the opening animation scales the panel, its box would read
  // narrower and leave it a few pixels right of the button.
  const { left, top, maxHeight } = placementUnder(button.getBoundingClientRect(), panel.offsetWidth,
    { width: window.innerWidth, height: window.innerHeight });
  panel.style.left = `${left}px`;
  panel.style.right = "auto";
  panel.style.top = `${top}px`;
  panel.style.maxHeight = `${maxHeight}px`;
}
