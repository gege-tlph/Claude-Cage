// Whether this computer's GPU display has stopped answering, as the Windows
// shell gives it (MainWindow.cs: window.cageGpuStalled, then the event
// cage-gpu-stall, at each page load and when it changes); false in another
// shell or a page in a browser.
export function gpuStalled(win = globalThis) {
  return win?.cageGpuStalled === true;
}

// Calls changed() on each event; returns the function that stops. Fits
// useSyncExternalStore with gpuStalled.
export function subscribeGpuStall(changed, win = globalThis) {
  win?.addEventListener?.("cage-gpu-stall", changed);
  return () => win?.removeEventListener?.("cage-gpu-stall", changed);
}
