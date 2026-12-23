// placeUnder floats a panel under the button that opened it, as Modal's
// anchor and the ⋯ menu do (收藏夹 and 下载 used to open at fixed
// places of the window): its top 6px below the button, kept 8px inside the
// window; it grows no lower than the window.
export const PLACE_GAP = 6;
export const PLACE_MARGIN = 8;

// anchoredLeft is where a popup under a button starts: under a button in the
// left half of its area (region: the sidebar, or the workbench right of it)
// its left edge is on the button's, so it does not reach back over the
// sidebar; elsewhere its right edge is on the button's. Kept PLACE_MARGIN
// inside the window. Shared by placeUnder, Modal's anchor and
// useAnchoredPlacement.
export function anchoredLeft(button, width, viewportWidth, region = { left: 0, right: viewportWidth }) {
  const left = button.left ?? button.right;
  const wanted = (left + button.right) / 2 < (region.left + region.right) / 2 ? left : button.right - width;
  return Math.max(PLACE_MARGIN, Math.min(wanted, viewportWidth - width - PLACE_MARGIN));
}

// regionOf is the area a button sits in: the sidebar, or the workbench right
// of it (the whole window without a sidebar shown).
export function regionOf(button, doc = globalThis.document) {
  const width = doc?.documentElement?.clientWidth || globalThis.innerWidth || 0;
  const sidebar = [...(doc?.querySelectorAll?.(".workspace-sidebar") || [])]
    .filter((node) => !node.closest?.(".sidebar-peek"))
    .map((node) => node.getBoundingClientRect()).find((box) => box.width > 0);
  if (!sidebar) return { left: 0, right: width };
  const left = button.left ?? button.right;
  return left >= sidebar.right - 1 ? { left: sidebar.right, right: width } : { left: sidebar.left, right: sidebar.right };
}

export function placementUnder(button, panelWidth, viewport, region) {
  const left = anchoredLeft(button, panelWidth, viewport.width, region);
  const top = button.bottom + PLACE_GAP;
  return { left: Math.round(left), top: Math.round(top), maxHeight: Math.max(0, Math.floor(viewport.height - top - PLACE_MARGIN)) };
}

export function placeUnder(button, panel) {
  if (!button || !panel) return;
  // offsetWidth: the opening animation scales the panel, its box would read
  // narrower and leave it a few pixels right of the button.
  const box = button.getBoundingClientRect();
  const { left, top, maxHeight } = placementUnder(box, panel.offsetWidth,
    { width: window.innerWidth, height: window.innerHeight }, regionOf(box));
  panel.style.left = `${left}px`;
  panel.style.right = "auto";
  panel.style.top = `${top}px`;
  panel.style.maxHeight = `${maxHeight}px`;
}
