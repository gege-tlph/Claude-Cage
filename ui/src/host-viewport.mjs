// The size of the page's control in the Windows shell, in device pixels
// (MainWindow.cs PublishViewport: window.cageHostViewport = {width, height},
// then the event cage-host-viewport, at each page load and when the control's
// size changes), or null: another shell, a page in a browser, or none yet.
export function hostViewport(win = globalThis) {
  const v = win?.cageHostViewport;
  const whole = (n) => Number.isInteger(n) && n > 0 && n <= 65536;
  return v && whole(v.width) && whole(v.height) ? { width: v.width, height: v.height } : null;
}

// At a fractional screen scale WebView2 lays the page out on whole DIPs: a
// control 1993 pixels wide at 150% holds a page of 1329 DIPs, 1994 pixels,
// whose last column falls outside the window (likewise the last row). The
// rounding adds less than one DIP plus a pixel; a page larger than the
// control by that much is fitted to the control, in CSS pixels. Any other
// difference is a size the shell has not reported yet: that side stays null,
// as laid out.
export function fittedSize(host, page, ratio) {
  if (!host || !page || !(ratio > 0)) return { width: null, height: null };
  const fit = (shown, laid) => {
    const over = laid * ratio - shown;
    return over > 0.01 && over < ratio + 1 ? shown / ratio : null;
  };
  return { width: fit(host.width, page.width), height: fit(host.height, page.height) };
}

// Keeps the workbench inside the part of the page the window shows: sets
// --host-visible-width and --host-visible-height on the root element
// (style.css .app, remote-hosts.css .client-shell) while the page overhangs
// the control, and removes them otherwise. The page's size is the visual
// viewport's, which carries the fraction. Returns the function that stops.
export function fitHostViewport(win = globalThis, root = win?.document?.documentElement) {
  if (!root?.style || !win?.addEventListener) return () => {};
  let applied = "null:null";
  const set = (name, css) => (css === null ? root.style.removeProperty(name) : root.style.setProperty(name, `${css}px`));
  const update = () => {
    const vv = win.visualViewport;
    const page = vv ? { width: vv.width, height: vv.height } : { width: win.innerWidth, height: win.innerHeight };
    const size = fittedSize(hostViewport(win), page, win.devicePixelRatio);
    const key = `${size.width}:${size.height}`;
    if (key === applied) return;
    applied = key;
    set("--host-visible-width", size.width);
    set("--host-visible-height", size.height);
  };
  win.addEventListener("cage-host-viewport", update);
  win.addEventListener("resize", update);
  win.visualViewport?.addEventListener?.("resize", update);
  update();
  return () => {
    win.removeEventListener("cage-host-viewport", update);
    win.removeEventListener("resize", update);
    win.visualViewport?.removeEventListener?.("resize", update);
    root.style.removeProperty("--host-visible-width");
    root.style.removeProperty("--host-visible-height");
  };
}
