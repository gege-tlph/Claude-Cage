// Narrowest Claude Desktop workspace beside another pane, in guest logical
// pixels. Its pages cut off their right side below about 760 (measured on the
// welcome page at half of a split).
export const DESKTOP_MIN_WIDTH = 800;

// The guest reports its running pixel density. Zoom changes its logical workspace size,
// while noVNC fits the resulting framebuffer into the available CSS area.
// A guest that follows its viewer is given pixelRatio, the density of the
// screen showing it: it renders one pixel per screen pixel, and zoom changes
// the density instead of the pixel count. The 优先流畅 setting (configured
// density 1.5) caps a followed density at FLUENT_DENSITY: in software the guest
// composes every frame pixel by pixel, and at 1.25x instead of 1.5x a scrolled
// page with heavy effects (bing.com) runs at about 48 frames per second instead
// of 25–30 (notes/vnc-scroll-measure-1204.md). Screens at 125% or lower stay 1:1.
export const FLUENT_DENSITY = 1.25;

// How much larger than the 1x one the default Claude Desktop's cursor images
// are (noVNC shows them shrunk by this). The app runs with the configured
// density forced (claude-desktop-session.sh) and takes its cursor size from
// the DPI, 16/72 of it, at the nearest size the guest's Adwaita theme has.
// The browser uses the 1x (24) size at any density. Measured 12-13 at 1.5:
// Desktop's arrow 21x29 (size 30), the browser's 16x23. The account Desktops
// (no forced density) were not measured and keep their cursor as it comes.
const CURSOR_SIZES = [24, 30, 36, 48, 72, 96];
export function desktopCursorDensity(density) {
  if (!(density > 1)) return 1;
  const wanted = 96 * density * 16 / 72;
  const size = CURSOR_SIZES.reduce((best, s) => Math.abs(s - wanted) < Math.abs(best - wanted) ? s : best);
  return size / 24;
}
export function displayGeometry({ width, height }, { desktop = false, zoom = 1, density = 2, pixelRatio, minWidth = 0, hostScale = 1 } = {}) {
  if (width < (desktop ? 320 : 160) || height < 240) return null;
  const follow = pixelRatio > 0;
  const automatic = desktop && zoom === "auto" && !follow;
  // An invalid zoom counts as 1; the host scale still applies (upstream 7e7edc8a).
  const zoomFactor = (Number.isFinite(zoom) && zoom > 0 ? zoom : 1) * (follow ? hostScale : 1);
  // A pane narrower than minWidth (Claude Desktop beside another pane) keeps
  // the guest that wide, in its own logical pixels, and grows the height
  // alike: noVNC scales the whole frame down to the pane instead of cutting
  // off its right side.
  if (minWidth > 0 && width / zoomFactor < minWidth) {
    const stretch = minWidth * zoomFactor / width;
    width *= stretch;
    height *= stretch;
  }
  let scale = !follow && desktop && Number.isFinite(density) && density >= 1 && density <= 8
    ? density : density === 1.5 ? 1.5 : 2;
  let ratio = scale / zoomFactor;
  if (follow) ratio = Math.max(1, Math.min(density === 1.5 ? FLUENT_DENSITY : scale, pixelRatio));
  // Native Windows uses guest DPI; Linux follows the host screen density.
  // Only native automatic mode limits allocation to twelve million pixels.
  const limit = Math.min(1, 8192 / (width * ratio), 8192 / (height * ratio),
    automatic ? Math.sqrt(12_000_000 / (width * height * ratio * ratio)) : 1);
  // At exactly 2x and not capped, the frame keeps even sides: a fractional
  // pane (1000.5 CSS px while a split or the sidebar is dragged) would give
  // 2001 pixels, half a CSS pixel on the host canvas and in the guest's
  // logical viewport (upstream b73de2f6). Before the fitting density below.
  const even = ratio === 2 && limit === 1;
  const fit = (pixels) => { const floored = Math.floor(pixels); return even ? floored - (floored & 1) : floored; };
  const pixelsWide = fit(width * ratio * limit);
  const pixelsHigh = fit(height * ratio * limit);
  if (follow) {
    scale = Math.round(Math.max(0.75, Math.min(4, ratio * limit * zoomFactor)) * 64) / 64;
    if (!desktop && hostScale > 1) {
      // Chromium requires at least 160×240 logical pixels and accepts
      // density in 1/64 steps. Round the fitting density down to stay inside the pane.
      const fitting = Math.floor(64 * Math.min(pixelsWide / 160, pixelsHigh / 240)) / 64;
      scale = Math.min(scale, Math.max(0.75, fitting));
    }
  }
  return {
    width: Math.max(desktop ? 320 : Math.ceil(160 * scale), pixelsWide),
    height: Math.max(desktop ? 240 : Math.ceil(240 * scale), pixelsHigh),
    ...(follow ? { scale } : {}),
  };
}

// Reports that the window moved to a screen of another density, or that the
// page zoom changed. A media query matches one ratio only, so each change
// registers the next. A window dragged to another screen keeps its CSS size,
// so no resize follows, and a host WebView may deliver no media change either:
// the ratio is also compared once a second. Returns the function that stops.
export function watchPixelRatio(changed, view = window, { interval = 1000 } = {}) {
  let query, ratio, stopped = false;
  const update = () => {
    if (stopped) return;
    query.removeEventListener?.("change", update);
    listen();
    changed();
  };
  const listen = () => {
    ratio = view.devicePixelRatio;
    query = view.matchMedia(`(resolution: ${ratio}dppx)`);
    query.addEventListener?.("change", update, { once: true });
  };
  listen();
  const timer = view.setInterval?.(() => { if (view.devicePixelRatio !== ratio) update(); }, interval);
  return () => { stopped = true; view.clearInterval?.(timer); query.removeEventListener?.("change", update); };
}

// Serialize guest changes: a slow old request must finish before the newest
// size is applied. Failed changes get bounded retries even without another
// window resize. Disposing never starts another request.
export function displaySizeSync(resize, { onError = () => {}, onSuccess = () => {}, delay = 160 } = {}) {
  let desired, applied = "", timer, busy = false, disposed = false, retries = 0;
  const key = (size) => size ? `${size.width}x${size.height}@${size.scale ?? ""}` : "";
  const schedule = (ms) => { clearTimeout(timer); timer = setTimeout(apply, ms); };
  async function apply() {
    timer = null;
    if (disposed || busy || !desired || key(desired) === applied) return;
    const target = desired;
    let retryDelay;
    busy = true;
    try {
      await resize(target);
      if (!disposed) {
        applied = key(target);
        if (key(desired) === applied) { retries = 0; onSuccess(); }
      }
    } catch (error) {
      if (!disposed && key(desired) === key(target)) {
        onError(error);
        if (retries < 3) retryDelay = 500 * 2 ** retries++;
      }
    } finally {
      busy = false;
      if (!disposed) {
        if (key(desired) !== key(target)) schedule(delay);
        else if (retryDelay !== undefined) schedule(retryDelay);
      }
    }
  }
  return {
    update(size) {
      if (disposed || !size || key(size) === key(desired)) return;
      desired = size;
      // Replace a retry timer, but let an ordinary resize tick fire during a drag.
      if (!busy && (timer == null || retries > 0)) schedule(delay);
      retries = 0;
    },
    retry() { if (!disposed) { applied = ""; retries = 0; schedule(0); } },
    // The newest size this viewer asked for.
    target: () => desired,
    dispose() { disposed = true; clearTimeout(timer); },
  };
}

// Linux GTK3 leaves devicePixelRatio at 1 when X11 scales via Xft.dpi.
// The native shell exposes that multiplier on window.cageHostDisplayScale.
export function hostDisplayScale(view = window) {
  const value = Number(view?.cageHostDisplayScale);
  return Number.isFinite(value) && value > 1 ? Math.min(4, value) : 1;
}

// Keeps a guest display sized for the pane showing it, at the density of the
// screen when the guest follows its viewer (follow). resize(size) applies a
// size and resolves to the guest's reply; a reply without the requested
// density means the guest kept its own, and the viewer sizes for that one.
// The guest may also keep another size than this viewer asked for: a second
// viewer resized it, or its display restarted at the default size. It is
// asked again once after each change and when the user clicks, at most every
// three seconds, so two viewers never take turns. Returns update, retry and
// dispose.
export function followDisplaySize({
  client, container, resize, desktop = false, zoom = () => 1, minWidth = () => 0, density, follow = false,
  onError = () => {}, onSuccess = () => {}, view = window, verifyDelay = 1500,
}) {
  let followScreen = follow, disposed = false, verifyTimer, reasserted = -Infinity;
  const reassert = () => {
    const want = sizeSync.target(), shown = client.cageFramebufferSize;
    if (disposed || !want || !shown?.width || (shown.width === want.width && shown.height === want.height)) return;
    if (view.performance.now() - reasserted < 3000) return;
    reasserted = view.performance.now();
    sizeSync.retry();
  };
  const update = () => {
    if (disposed) return;
    sizeSync.update(displayGeometry(container.getBoundingClientRect(), {
      desktop, zoom: zoom(), minWidth: minWidth(), density,
      hostScale: followScreen ? hostDisplayScale(view) : 1,
      pixelRatio: followScreen ? view.devicePixelRatio : undefined,
    }));
  };
  const sizeSync = displaySizeSync(
    async (size) => {
      const reply = await resize(size);
      if (size.scale !== undefined && reply?.scale !== size.scale && followScreen) {
        followScreen = false;
        update();
      }
    },
    {
      onError,
      onSuccess: () => {
        onSuccess();
        clearTimeout(verifyTimer);
        verifyTimer = setTimeout(reassert, verifyDelay);
      },
    },
  );
  container.addEventListener("pointerdown", reassert, true);
  view.addEventListener?.("cage-display-scale", update);
  const observer = new view.ResizeObserver(update);
  observer.observe(container);
  const unwatch = watchPixelRatio(() => {
    // Rescale the current frame for the new screen at once; the guest's
    // frame for it follows.
    if (!disposed) client.scaleViewport = true;
    update();
  }, view);
  update();
  return {
    update,
    retry: () => sizeSync.retry(),
    dispose() {
      if (disposed) return;
      disposed = true;
      sizeSync.dispose();
      clearTimeout(verifyTimer);
      container.removeEventListener("pointerdown", reassert, true);
      view.removeEventListener?.("cage-display-scale", update);
      observer.disconnect();
      unwatch();
    },
  };
}
