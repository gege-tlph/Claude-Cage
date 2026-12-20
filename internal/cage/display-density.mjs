import { execFileSync, spawn } from "node:child_process";
import { existsSync, mkdirSync, renameSync, writeFileSync } from "node:fs";
import path from "node:path";

// Chromium applies an XSETTINGS density in steps of 1/64.
export function displayDensity(value) {
  return typeof value === "number" && value >= 0.75 && value <= 4 ? Math.round(value * 64) / 64 : null;
}

export function densitySettings(scale, theme = "") {
  const dpi = Math.round(scale * 96 * 1024);
  let output = `Xft/DPI ${dpi}\nGdk/WindowScalingFactor 1\nGdk/UnscaledDPI ${dpi}\nXft/Antialias 1\nXft/Hinting 1\nXft/HintStyle "hintslight"\nXft/RGBA "none"\n`;
  if (theme === "dark") output += 'Net/ThemeName "Adwaita-dark"\nGtk/ApplicationPreferDarkTheme 1\n';
  else if (theme === "light") output += 'Net/ThemeName "Adwaita"\nGtk/ApplicationPreferDarkTheme 0\n';
  return output;
}

// The display's connected output in an `xrandr --query` listing: VNC-0 on
// Xtigervnc, XWAYLAND0 on a GPU output.
export const connectedOutput = (query) => /^(\S+) connected/m.exec(String(query ?? ""))?.[1] || "VNC-0";

// Rootful Xwayland presents one X screen to sway. Openbox does not
// composite the windows inside it. Chromium checks for a compositor on
// startup: without one, autofill popups get an opaque black rectangle.
// Keep the compositor with the browser session, on this display only. It
// stays through changes of the screen's size: gpu-display's switch_mode
// draws the screen in the same batch as the switch.
const COMPOSITOR = "/usr/bin/xcompmgr";

export function startBrowserCompositor(query, { start = spawn, run = execFileSync, exists = existsSync } = {}) {
  if (!connectedOutput(query).startsWith("XWAYLAND") || !exists(COMPOSITOR)) return null;
  const child = start(COMPOSITOR, ["-n"], { stdio: ["ignore", "ignore", "inherit"] });
  child.on("error", error => console.warn("Browser compositor:", error.message));
  // Wait for the X selection, rather than assuming the child is ready
  // once it has been spawned. A broken helper must not block the browser.
  try {
    run("/usr/bin/python3", ["-c", `
import time
from Xlib.display import Display
d = Display()
selection = d.intern_atom("_NET_WM_CM_S%d" % d.get_default_screen())
for _ in range(50):
    if d.get_selection_owner(selection):
        break
    time.sleep(.01)
else:
    raise SystemExit("X11 compositor did not become ready")
`], { timeout: 1500 });
  } catch (error) {
    console.warn("Browser compositor:", error.message);
  }
  return child;
}

// Whether the GPU outputs draw on the host's GPU: gpu-display's heads.json
// says so; one written before it did is from an accelerated device.
export const outputsAccelerated = (heads) => {
  try {
    return JSON.parse(String(heads)).accelerated !== false;
  } catch {
    return true;
  }
};

// Chromium's switches for the display of that listing. On an accelerated
// GPU output it draws through the host's GPU, whose clock answers GL timer
// queries. Chromium times each frame's presentation by them, finds the time
// outside the frame's own and counts the frame as never shown. Its
// full-screen notice then never counts as shown either, and Chromium leaves
// full screen 1.5 s after entering it. Without the queries a frame's
// presentation time is its completion, on this display's clock. An output
// of the 2D device draws in software, as Xtigervnc does.
export function outputFlags(query, accelerated = true) {
  return accelerated && connectedOutput(query).startsWith("XWAYLAND")
    ? ["--disable-gl-extensions=GL_EXT_disjoint_timer_query,GL_ARB_timer_query,GL_EXT_timer_query"]
    : [];
}

// Chromium keeps WebGL off on Mesa's software driver (llvmpipe): pages on a
// display without a 3D device had no WebGL at all. These switches allow it
// there and keep compositing and raster in software.
export const softwareGLFlags = ["--ignore-gpu-blocklist", "--disable-gpu-compositing", "--disable-gpu-rasterization"];

// Whether the browser display draws with a 3D device: gpu-display's listing
// when it runs the outputs, else the VNC display, which has one only when
// started with a render node.
export function displayHasGPU(heads, displayServer) {
  if (String(heads ?? "").trim()) return outputsAccelerated(heads);
  return /(^|\s)-rendernode\s/.test(String(displayServer ?? ""));
}

// A renderer chosen in the environment profile, or WebGL turned off there,
// is left as chosen.
export function webGLFlags(flags, hasGPU) {
  if (hasGPU || flags.some(flag => /^--(?:use-gl=|use-angle=|disable-webgl$|disable-3d-apis$)/.test(flag))) return [];
  return softwareGLFlags;
}

// A display's pixel density is an XSETTINGS value, and Chromium follows a
// change without restarting. Each viewer can then have the density of its own
// screen. Without xsettingsd the display keeps the density it started with.
export function createDisplaySettings({
  file, initial, initialTheme = "", available = existsSync("/usr/bin/xsettingsd"),
  start = () => spawn("/usr/bin/xsettingsd", ["--config=" + file], { stdio: "ignore" }), restart = 1000,
}) {
  let scale = initial, theme = initialTheme === "light" || initialTheme === "dark" ? initialTheme : "", child, timer, closed = false;
  const write = () => {
    writeFileSync(file + ".new", densitySettings(scale, theme));
    renameSync(file + ".new", file);
  };
  const run = () => {
    const current = child = start();
    // Applications fall back to 96 DPI while no manager owns the settings.
    const ended = () => {
      if (child !== current) return;
      child = undefined;
      if (!closed) timer = setTimeout(run, restart);
    };
    current.on("error", ended);
    current.on("exit", ended);
  };
  if (available) {
    mkdirSync(path.dirname(file), { recursive: true });
    write();
    run();
  }
  return {
    available,
    get scale() { return scale; },
    get theme() { return theme; },
    set(value) {
      if (!available || value === scale) return scale;
      scale = value;
      write();
      // A manager that is being restarted reads the new file when it starts.
      child?.kill("SIGHUP");
      return scale;
    },
    setTheme(value) {
      const next = value === "light" || value === "dark" ? value : "";
      if (!available || next === theme) return theme;
      theme = next;
      write();
      child?.kill("SIGHUP");
      return theme;
    },
    close() {
      closed = true;
      clearTimeout(timer);
      child?.kill();
    },
  };
}
