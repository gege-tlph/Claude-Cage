// The refresh rate of the screen showing this window, in Hz, as the Windows
// shell gives it (HostRefresh.cs: window.cageHostRefresh, then the event
// cage-host-refresh, at each page load and when it changes), or null: another
// shell, a page in a browser, or a screen that reports none.
export function hostRefresh(win = globalThis) {
  const hz = win?.cageHostRefresh;
  return Number.isInteger(hz) && hz > 1 ? hz : null;
}

// Calls changed(hz) each time the rate changes (hz may be null). Returns the
// function that stops.
export function watchHostRefresh(changed, win = globalThis) {
  let last = hostRefresh(win);
  const update = () => {
    const hz = hostRefresh(win);
    if (hz === last) return;
    last = hz;
    changed(hz);
  };
  win?.addEventListener?.("cage-host-refresh", update);
  return () => win?.removeEventListener?.("cage-host-refresh", update);
}
