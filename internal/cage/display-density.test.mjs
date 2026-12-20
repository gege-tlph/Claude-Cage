import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { EventEmitter } from "node:events";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { setTimeout as pause } from "node:timers/promises";
import test from "node:test";
import { connectedOutput, createDisplaySettings, densitySettings, displayDensity, displayHasGPU, outputFlags, outputsAccelerated, softwareGLFlags, startBrowserCompositor, webGLFlags } from "./display-density.mjs";

test("only the browser on Xwayland starts a compositor and waits for its selection", () => {
  const calls = [], child = new EventEmitter();
  const opts = {
    exists: () => true,
    start: (path, args) => { calls.push([path, args]); return child; },
    run: (path, args, options) => {
      calls.push(path);
      assert.match(args[1], /_NET_WM_CM_S/);
      assert.ok(options.timeout > 0);
    },
  };
  const gpu = "XWAYLAND0 connected 1280x800+0+0";
  assert.equal(startBrowserCompositor("VNC-0 connected", opts), null);
  assert.equal(startBrowserCompositor("", opts), null);
  assert.equal(startBrowserCompositor(gpu, { ...opts, exists: () => false }), null);
  assert.deepEqual(calls, []);
  assert.equal(startBrowserCompositor(gpu, opts), child);
  assert.deepEqual(calls, [["/usr/bin/xcompmgr", ["-n"]], "/usr/bin/python3"]);
});

function fakeManager() {
  const child = new EventEmitter();
  child.signals = [];
  child.kill = signal => { child.signals.push(signal ?? "SIGTERM"); };
  return child;
}

test("the connected output names the display's kind and Chromium's switches for it", () => {
  const xvnc = "Screen 0: minimum 32 x 32, current 1540 x 1052, maximum 32768 x 32768\nVNC-0 connected primary 1540x1052+0+0 0mm x 0mm\n   mode-1540x1052  60.00*+\n";
  const gpu = "Screen 0: minimum 16 x 16, current 1540 x 1052, maximum 32767 x 32767\nXWAYLAND0 connected 1540x1052+0+0 677mm x 381mm\n   mode-1540x1052  60.00* \nVirtual-1 disconnected (normal left inverted right x axis y axis)\n";
  assert.equal(connectedOutput(xvnc), "VNC-0");
  assert.equal(connectedOutput(gpu), "XWAYLAND0");
  for (const none of ["", undefined, "Virtual-1 disconnected (normal)\n"]) assert.equal(connectedOutput(none), "VNC-0");
  assert.deepEqual(outputFlags(xvnc), []);
  assert.deepEqual(outputFlags(""), []);
  assert.deepEqual(outputFlags(gpu), ["--disable-gl-extensions=GL_EXT_disjoint_timer_query,GL_ARB_timer_query,GL_EXT_timer_query"]);
  assert.deepEqual(outputFlags(gpu, false), []);
  assert.deepEqual(outputFlags(xvnc, true), []);
});

test("heads.json says whether the GPU outputs are accelerated", () => {
  assert.equal(outputsAccelerated('{"outputs":8,"accelerated":false,"heads":[]}'), false);
  assert.equal(outputsAccelerated('{"outputs":8,"accelerated":true,"heads":[]}'), true);
  // Written before the field existed: the 3D device only.
  assert.equal(outputsAccelerated('{"outputs":8,"heads":[]}'), true);
  assert.equal(outputsAccelerated(""), true);
  assert.equal(outputsAccelerated(undefined), true);
});

test("densities are bounded and take Chromium's 1/64 steps", () => {
  assert.equal(displayDensity(2), 2);
  assert.equal(displayDensity(1.8), 1.796875);
  assert.equal(displayDensity(0.75), 0.75);
  for (const value of [0.74, 4.01, NaN, Infinity, "2", undefined, null]) assert.equal(displayDensity(value), null);
  const base = 'Xft/DPI 147456\nGdk/WindowScalingFactor 1\nGdk/UnscaledDPI 147456\nXft/Antialias 1\nXft/Hinting 1\nXft/HintStyle "hintslight"\nXft/RGBA "none"\n';
  assert.equal(densitySettings(1.5), base);
  assert.equal(
    densitySettings(1.5, "dark"),
    base + 'Net/ThemeName "Adwaita-dark"\nGtk/ApplicationPreferDarkTheme 1\n',
  );
  assert.equal(
    densitySettings(1.5, "light"),
    base + 'Net/ThemeName "Adwaita"\nGtk/ApplicationPreferDarkTheme 0\n',
  );
});

test("theme updates write xsettings theme lines and clear them when reset", t => {
  const directory = mkdtempSync(join(tmpdir(), "cage-density-theme-"));
  t.after(() => rmSync(directory, { recursive: true, force: true }));
  const file = join(directory, "xsettings.conf"), managers = [];
  const settings = createDisplaySettings({
    file,
    initial: 2,
    initialTheme: "dark",
    available: true,
    start: () => { managers.push(fakeManager()); return managers.at(-1); },
  });
  assert.equal(settings.theme, "dark");
  assert.equal(readFileSync(file, "utf8"), densitySettings(2, "dark"));
  assert.equal(settings.setTheme("light"), "light");
  assert.equal(readFileSync(file, "utf8"), densitySettings(2, "light"));
  assert.deepEqual(managers[0].signals, ["SIGHUP"]);
  assert.equal(settings.setTheme("light"), "light");
  assert.deepEqual(managers[0].signals, ["SIGHUP"]);
  assert.equal(settings.setTheme(""), "");
  assert.equal(readFileSync(file, "utf8"), densitySettings(2));
  assert.deepEqual(managers[0].signals, ["SIGHUP", "SIGHUP"]);
  settings.close();

  const unavailable = createDisplaySettings({
    file: join(directory, "unused.conf"),
    initial: 1.5,
    initialTheme: "light",
    available: false,
    start: () => assert.fail("started"),
  });
  assert.equal(unavailable.setTheme("dark"), "light");
});

test("a change is written before the manager is told to reload", t => {
  const directory = mkdtempSync(join(tmpdir(), "cage-density-"));
  t.after(() => rmSync(directory, { recursive: true, force: true }));
  const file = join(directory, "settings", "xsettings.conf"), managers = [];
  const settings = createDisplaySettings({ file, initial: 2, available: true, start: () => { managers.push(fakeManager()); return managers.at(-1); } });
  assert.equal(readFileSync(file, "utf8"), densitySettings(2));
  assert.equal(settings.set(1.25), 1.25);
  assert.equal(readFileSync(file, "utf8"), densitySettings(1.25));
  assert.deepEqual(managers[0].signals, ["SIGHUP"]);
  // An unchanged density leaves applications alone.
  assert.equal(settings.set(1.25), 1.25);
  assert.deepEqual(managers[0].signals, ["SIGHUP"]);
  settings.close();
  assert.deepEqual(managers[0].signals, ["SIGHUP", "SIGTERM"]);
});

test("a manager that ends is started again with the current density", async t => {
  const directory = mkdtempSync(join(tmpdir(), "cage-density-"));
  t.after(() => rmSync(directory, { recursive: true, force: true }));
  const file = join(directory, "xsettings.conf"), managers = [];
  const settings = createDisplaySettings({ file, initial: 2, available: true, restart: 5, start: () => { managers.push(fakeManager()); return managers.at(-1); } });
  managers[0].emit("exit", 1);
  assert.equal(settings.set(1), 1);
  await pause(30);
  assert.equal(managers.length, 2);
  assert.equal(readFileSync(file, "utf8"), densitySettings(1));
  settings.close();
  managers[1].emit("exit", 0);
  await pause(30);
  assert.equal(managers.length, 2);
});

test("a display without a settings manager keeps its density", () => {
  const settings = createDisplaySettings({ file: "/nonexistent/xsettings.conf", initial: 1.5, available: false, start: () => assert.fail("started") });
  assert.equal(settings.available, false);
  assert.equal(settings.set(1), 1.5);
  settings.close();
});

const tools = ["/usr/bin/Xtigervnc", "/usr/bin/xsettingsd", "/usr/bin/dump_xsettings"].every(existsSync);
test("xsettingsd publishes each density on a real display", { skip: !tools && "needs Xtigervnc and xsettingsd" }, async t => {
  // X socket paths are short; the repository may live in a deep directory.
  const directory = mkdtempSync(join(tmpdir(), "cgd-"));
  const display = `:${180 + process.pid % 400}`;
  const server = spawn("/usr/bin/Xtigervnc", [display, "-geometry", "640x480", "-depth", "24", "-rfbport", "-1", "-rfbunixpath", join(directory, "v"), "-nolisten", "tcp", "-SecurityTypes", "None", "-ac"], { stdio: "ignore" });
  const env = { ...process.env, DISPLAY: display };
  delete env.XAUTHORITY;
  let settings;
  t.after(() => { settings?.close(); server.kill(); rmSync(directory, { recursive: true, force: true }); });
  const published = async dpi => {
    for (let attempt = 0; attempt < 100; attempt++) {
      try { if (execFileSync("/usr/bin/dump_xsettings", { env, stdio: ["ignore", "pipe", "ignore"] }).toString().includes(`Xft/DPI ${dpi}\n`)) return true; } catch { /* Not owned yet. */ }
      await pause(50);
    }
    return false;
  };
  const file = join(directory, "xsettings.conf");
  settings = createDisplaySettings({ file, initial: 2, available: true, start: () => spawn("/usr/bin/xsettingsd", ["--config=" + file], { env, stdio: "ignore" }) });
  assert.equal(await published(196608), true);
  settings.set(1.25);
  assert.equal(await published(122880), true);
});

test("a display without a 3D device gets WebGL on the software driver, compositing stays in software", () => {
  // gpu-display's listing decides for its outputs.
  assert.equal(displayHasGPU('{"accelerated":true,"heads":[]}', ""), true);
  assert.equal(displayHasGPU('{"accelerated":false,"heads":[]}', "ExecStart=x -rendernode /dev/dri/renderD128 -geometry"), false);
  // A VNC display has one only when started with a render node.
  assert.equal(displayHasGPU("", "ExecStart=/usr/local/libexec/display-server :77 -geometry 2880x1800"), false);
  assert.equal(displayHasGPU("", "ExecStart=/usr/local/libexec/display-server :77 -rendernode /dev/dri/renderD128 -geometry 2880x1800"), true);
  assert.equal(displayHasGPU(undefined, undefined), false);
  assert.deepEqual(softwareGLFlags, ["--ignore-gpu-blocklist", "--disable-gpu-compositing", "--disable-gpu-rasterization"]);
  assert.deepEqual(webGLFlags(["--no-first-run"], false), softwareGLFlags);
  assert.deepEqual(webGLFlags(["--no-first-run"], true), []);
  // A renderer or WebGL setting from the environment profile is kept.
  for (const chosen of [["--use-gl=angle", "--use-angle=swiftshader"], ["--use-gl=angle", "--enable-zero-copy"], ["--disable-3d-apis", "--disable-webgl"]])
    assert.deepEqual(webGLFlags(["--no-first-run", ...chosen], false), []);
});
