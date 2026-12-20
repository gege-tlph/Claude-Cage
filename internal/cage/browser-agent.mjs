// Chromium is controlled through inherited pipes, never an exposed CDP port.
import { spawn, execFile, execFileSync } from "node:child_process";
import { promisify } from "node:util";
const runFile = promisify(execFile);
import { readFileSync, writeFileSync, mkdirSync, existsSync, rmSync, constants } from "node:fs";
import { open } from "node:fs/promises";
import http from "node:http";
import { auditBrowser, classifyAuditFailure, waitUntilTabOpenSettles } from "./browser-audit.mjs";
import { saveHomepage } from "./browser-homepage.mjs";
import { BrowserVault } from "./browser-vault.mjs";
import { LoginBrowser, accountKey, accountLink, formatCDPDiagnostic, isAccountLogin, isClaudeSignIn, magicLinkPage, startNavigation, verificationStatus } from "./browser-login.mjs";
import { PrivateBrowser } from "./browser-private.mjs";
import { browserCookies, AccountLoginCookies } from "./browser-cookies.mjs";
import { BrowserExtensions, extensionUploadLimit } from "./browser-extensions.mjs";
import { BrowserHistory, navigationEntry } from "./browser-history.mjs";
import { BrowserClipboard } from "./browser-clipboard.mjs";
import { BrowserVisibility, openedInNewWindow, reloadUnreachableTabs, rememberOpener, targetAfterClose } from "./browser-visibility.mjs";
import { BrowserWheel, createActivitySignal, createPointerProbe } from "./browser-wheel.mjs";
import { LoadingPoll } from "./browser-loading.mjs";
import { nativeInput } from "./native-input.mjs";
import { connectedOutput, createDisplaySettings, displayDensity, displayHasGPU, outputFlags, outputsAccelerated, startBrowserCompositor, webGLFlags } from "./display-density.mjs";
import { DownloadManager } from "./browser-downloads.mjs";
import { UploadManager, uploadLimit } from "./browser-uploads.mjs";
import { createHash, randomUUID, timingSafeEqual } from "node:crypto";

const config = JSON.parse(
  readFileSync("/etc/workbench/browser-control.json", "utf8"),
);
const displayScale = config.display_scale === 1.5 ? 1.5 : 2;
const themeFile = "/home/cage-browser/theme.json";
let browserTheme = "";
try {
  const saved = JSON.parse(readFileSync(themeFile, "utf8")).variant;
  if (saved === "light" || saved === "dark") browserTheme = saved;
} catch {}
// Started before Chromium, which then opens at this density.
const displaySettings = createDisplaySettings({ file: "/home/cage-browser/.cache/display/xsettings.conf", initial: displayScale, initialTheme: browserTheme });
process.on("exit", () => displaySettings.close());
const selectionFile = "/home/cage-browser/workbench-state.json";
const homepageFile = "/home/cage-browser/homepage.json";
let homeURL = "https://www.bing.com/";
try {
  homeURL = checkedURL(JSON.parse(readFileSync(homepageFile, "utf8")).url);
} catch {}
let restoreURL = "";
try {
  restoreURL = JSON.parse(readFileSync(selectionFile, "utf8")).url || "";
} catch {}
function rememberSelection() {
  const tab = targets.get(activeId);
  // A page whose address carries sign-in data is not reopened at the next
  // start (eeda42c2; challenge_redirect: upstream a60228382).
  if (tab && !tab.login && !tab.incognito && !tab.routeScoped && !isAccountLogin(tab.url))
    try {
      writeFileSync(selectionFile, JSON.stringify({ url: tab.url }), {
        mode: 0o600,
      });
    } catch {}
}
const downloadPath = "/home/cage-browser/Downloads";
mkdirSync(downloadPath, { recursive: true });
const browserBinary = "/usr/bin/chromium";
const splitDirectory = "/usr/local/lib/cage-split";
const extensionId = createHash("sha256").update(splitDirectory).digest("hex").slice(0, 32)
  .replace(/./g, c => String.fromCharCode(97 + parseInt(c, 16)));
const splitURL = `chrome-extension://${extensionId}/control.html`;
const settingsURL = `chrome-extension://${extensionId}/settings.html`;
const extensionRepairURL = "chrome://extensions/?cage-browser-controller";
const isSettingsTab = tab => tab.url === settingsURL || tab.url.startsWith(settingsURL + "#");
// An email sign-in link's token never leaves the environment (eeda42c2).
const publicURL = tab => isSettingsTab(tab) ? "cage://settings" + new URL(tab.url).hash : magicLinkPage(tab.url) || tab.url;
let splitView = null, splitSession, splitTarget, splitOpening, resizeTimer;
const favicons = new Map(), faviconRequests = new Map(), documents = new Map();
// The tabs Chromium shows as loading (split-extension readPaneLoading).
let loadingTabs = new Set();
// Tabs newTab made, loading until Chromium's own state covers them: their
// about:blank is complete before the page is asked for. Settled ones leave
// with the answer to the first read of Chromium's state that starts after
// they settle.
const openingTabs = new Set(), settledOpenings = new Set();
// Private tabs, which the split extension does not see: loading from their
// main frame's Page.frameStartedLoading to its frameStoppedLoading.
const privateLoading = new Set();

function isBrowserTab(target) {
  return target.type === "page" && target.url !== splitURL &&
    target.url !== extensionRepairURL &&
    !target.url.startsWith("devtools://") && !auditExclusions.has(target.browserContextId) &&
    !auditExclusions.has(target.targetId) && !auditExclusions.has(target.url);
}

// The display takes connections before this service starts.
let displayAtStart = "";
try {
  displayAtStart = execFileSync("/usr/bin/xrandr", ["--query"], { encoding: "utf8", timeout: 10000 });
} catch {}
let gpuOutputs = "";
try {
  gpuOutputs = readFileSync("/run/gpu-display/heads.json", "utf8");
} catch {}
const flags = [
  `--load-extension=${splitDirectory}`,
  "--user-data-dir=/home/cage-browser/profile",
  "--remote-debugging-pipe",
  // The pipe carries user interaction. Set this before any document is created
  // so normal pages, login popups and private contexts share the native getter.
  "--disable-blink-features=AutomationControlled",
  // Kiosk mode blocks Chromium's DevTools UI, including F12. Ordinary
  // fullscreen keeps the guest browser chrome hidden while allowing inspection.
  "--start-fullscreen",
  "--no-first-run",
  "--restore-last-session",
  "--no-default-browser-check",
  // WebRTC in a tab with a proxy of its own (an account's exit) must not send
  // UDP around it, through the environment's exit. This holds for all tabs;
  // control.js lifts it for those of the regular profile, which have none.
  // Chromium 156 knows the first name only, earlier ones the second, which
  // the extension cannot lift: there regular tabs keep WebRTC off UDP too.
  "--webrtc-ip-handling-policy=disable_non_proxied_udp",
  "--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
  "--disable-session-crashed-bubble",
  // The workbench lists downloads itself. Chromium's download bubble has no
  // toolbar to hang from in fullscreen and showed over the page's top left
  // corner, naming files by the download ids the agent gives them. The
  // policy and preference in guest-services.sh / guest-start.sh cover the
  // versions without this feature switch.
  "--disable-features=DownloadBubble,DownloadBubbleV2",
  "--window-size=1440,900",
  ...(displaySettings.available ? [] : [`--force-device-scale-factor=${displayScale}`]),
  ...outputFlags(displayAtStart, outputsAccelerated(gpuOutputs)),
  // The languages offered to websites come from the profile preferences
  // written before this service starts.
  `--lang=${process.env.BROWSER_LANG || "en-US"}`,
];
let displayServer = "";
try {
  displayServer = readFileSync("/etc/systemd/system/browser-display.service", "utf8");
} catch {}
flags.push(...webGLFlags(flags, displayHasGPU(gpuOutputs, displayServer)));
const freshProfile = !existsSync("/home/cage-browser/profile/Default/Sessions");
if (freshProfile) flags.push("about:blank");
const compositor = startBrowserCompositor(displayAtStart);
if (compositor) process.on("exit", () => compositor.kill());
const chrome = spawn(browserBinary, flags, {
  stdio: ["ignore", "ignore", "inherit", "pipe", "pipe"],
});
let sequence = 0,
  buffer = Buffer.alloc(0),
  activeId = "",
  ready = false;
let shuttingDown = false;
const events = new Set();
let navigation = { id: "", back: false, forward: false }, navigationSequence = 0;
// Context IDs and unique blank-page URLs are registered before target creation.
const auditExclusions = new Set();
const auditCreations = new Set(), deferredTargetInfo = new Map();
let openingTargets = 0;
// With account browsers (a virtual machine environment) every Claude sign-in
// page opens in one; the workbench writes this setting at each start.
const accountBrowsers = config.account_browsers === true;
// Pages held for the workbench to open in an account browser (/open-link).
const accountLinks = new Map();
// Without account browsers a sign-in opens in a login context of this browser,
// which keeps each account's cookies here between sign-ins.
const loginBrowser = new LoginBrowser(cdp, new AccountLoginCookies("/home/cage-browser/LoginProfiles"));
const privateBrowser = new PrivateBrowser(cdp, downloadPath);
const browserExtensions = new BrowserExtensions({ directory: "/home/cage-browser", cdp, control: splitController, protectedID: extensionId });
const browserHistory = new BrowserHistory({ cdp, control: splitController });
const pending = new Map(),
  targets = new Map(),
  sessions = new Map();
const closingTargets = new Map();
// The tab the workbench shows once a closing tab is gone (/close next): the
// browser shows it too, not the first tab for a moment.
const closeSuccessors = new Map();
const homepageRedirects = new Map();
const isNativeNewTab = url => /^chrome:\/\/(newtab|new-tab-page|new-tab-page-third-party)\/?(?:[?#].*)?$/.test(url);
// Developer tools share the window with the page they inspect, or cover it.
const inspectors = new Set();
const pointerProbe = createPointerProbe();
const displayActivity = createActivitySignal({ path: "/home/cage-browser/.cache/display/activity.sock" });
process.on("exit", () => { pointerProbe.close(); displayActivity.close(); });
// A scrolled distance goes to the one page that fills the window. Two panes,
// developer tools and a hidden window keep the wheel steps of the display.
const browserWheel = new BrowserWheel({
  cdp,
  pointer: pointerProbe,
  activity: displayActivity,
  target: async () => {
    if (!ready || !targets.has(activeId) || splitView || inspectors.size || !visibility.visible || signInTab(activeId)) return null;
    return session(activeId).catch(() => null);
  },
});
let browserVNCViewers = false;
function canHideBrowser() {
  // Legacy viewers connect directly to the loopback VNC server. Keep their
  // window visible after the last managed workbench viewer disconnects.
  for (const file of ["/proc/net/tcp", "/proc/net/tcp6"]) {
    const entries = readFileSync(file, "utf8").trim().split("\n").slice(1);
    if (entries.some(line => {
      const fields = line.trim().split(/\s+/);
      return fields[3] === "01" && fields[1].endsWith(":3E1C");
    })) { browserVNCViewers = true; return false; }
  }
  browserVNCViewers = false;
  return true;
}
const visibility = new BrowserVisibility(cdp, () => [...targets.keys()], canHideBrowser, () => activeId);
let checkingBrowserViewers = false;
setInterval(() => {
  if (!ready || visibility.visible || checkingBrowserViewers) return;
  const previous = browserVNCViewers;
  try { canHideBrowser(); } catch { return; }
  if (previous === browserVNCViewers) return;
  checkingBrowserViewers = true;
  void visibility.sync().catch(() => {}).finally(() => { checkingBrowserViewers = false; });
}, 1000).unref();
const browserClipboard = new BrowserClipboard(cdp, ({ id, text, context }) => {
  if (id !== activeId || !targets.has(id)) return;
  const payload = "event: clipboard\ndata: " + JSON.stringify({ id, text, context }) + "\n\n";
  for (const stream of events) stream.write(payload);
}, { source: clipboardSource });
async function clipboardSource() {
  const { browserContextId } = await cdp("Target.createBrowserContext", { disposeOnDetach: true });
  auditExclusions.add(browserContextId);
  try {
    const origin = "http://127.0.0.1:18500";
    await cdp("Browser.grantPermissions", { browserContextId, origin, permissions: ["clipboardReadWrite", "clipboardSanitizedWrite"] });
    const { targetId } = await cdp("Target.createTarget", { browserContextId, url: origin, hidden: true, background: true });
    const { sessionId } = await cdp("Target.attachToTarget", { targetId, flatten: true });
    for (let attempt = 0; attempt < 40; attempt++) {
      const ready = await cdp("Runtime.evaluate", { expression: "!!navigator.clipboard", returnByValue: true }, sessionId);
      if (ready.result?.value) return sessionId;
      await new Promise(resolve => setTimeout(resolve, 50));
    }
    throw new Error("Clipboard source page unavailable");
  } catch (error) {
    await cdp("Target.disposeBrowserContext", { browserContextId }).catch(() => {});
    auditExclusions.delete(browserContextId);
    throw error;
  }
}
const vault = new BrowserVault({ cdp, active: () => activeId, tab: id => targets.get(id) });
const downloads = new DownloadManager({
  directory: "/home/cage-browser",
  changed: () => broadcastState(),
  cancel: id => cdp("Browser.cancelDownload", { guid: id }),
  save: async (id, name) => {
    let output;
    try {
      output = (await runFile("/usr/bin/sudo", ["/usr/local/libexec/save-download", id, name], { maxBuffer: 16384 })).stdout;
    } catch (error) {
      output = error.stdout || '{"ok":false,"error":"下载保存未完成，请检查共享目录后重试。"}';
    }
    return JSON.parse(output);
  },
});
const uploadDirectory = "/home/cage-browser/.uploads";
rmSync(uploadDirectory, { recursive: true, force: true });
rmSync("/home/cage-browser/.cage-uploads", { recursive: true, force: true });
const uploadSessions = new Map();
const uploads = new UploadManager({ directory: uploadDirectory, cdp, changed: () => broadcastState() });
function cdp(method, params = {}, sessionId, timeout = 4500) {
  return new Promise((resolve, reject) => {
    const id = ++sequence;
    const timer = setTimeout(() => {
      pending.delete(id);
      reject(new Error(`Browser command timed out: ${method}`));
    }, timeout);
    pending.set(id, { resolve, reject, timer });
    chrome.stdio[3].write(
      JSON.stringify({
        id,
        method,
        params,
        ...(sessionId ? { sessionId } : {}),
      }) + "\0",
    );
  });
}

function updateTargetInfo(t) {
  if (t.url.startsWith("devtools://")) inspectors.add(t.targetId);
  else inspectors.delete(t.targetId);
  if (!isBrowserTab(t)) return;
  const fresh = !targets.has(t.targetId);
  const previous = targets.get(t.targetId);
  targets.set(t.targetId, privateBrowser.tab(loginBrowser.tab(rememberOpener(t, previous), previous)));
  wakeEditor(t);
  if (isNativeNewTab(t.url)) void restoreHomepage(t.targetId).catch(error => console.error("Could not open homepage:", error.message));
  if (fresh && !openingTargets) void session(t.targetId).catch(() => {});
  if (t.targetId === activeId) rememberSelection();
  broadcastState();
  if (!activeId) activeId = t.targetId;
  if (ready && fresh && t.openerId)
    void activate(t.targetId, true).catch(() => {});
  else if (ready && fresh && !openingTargets)
    void followNewWindow(t.targetId).catch(() => {});
}

async function followNewWindow(id) {
  const active = activeId;
  try {
    if (await openedInNewWindow(cdp, id, active) && targets.has(id) && activeId === active && !openingTargets)
      return await activate(id, true);
  } catch {
    // The window lookup races the target's own creation; sync instead.
  }
  return visibility.sync();
}

function restoreHomepage(id) {
  if (homepageRedirects.has(id)) return homepageRedirects.get(id);
  const pending = mutate(async () => {
    if (!isNativeNewTab(targets.get(id)?.url)) return;
    await cdp("Page.navigate", { url: homeURL }, await session(id));
  }).finally(() => homepageRedirects.delete(id));
  homepageRedirects.set(id, pending);
  return pending;
}

async function auditCDP(method, params, ...args) {
  if (method !== "Target.createTarget" || params.browserContextId)
    return cdp(method, params, ...args);
  // Chromium initially announces a background tab as about:blank, before its
  // diagnostic URL or creation reply. Delay classification until its ID is known.
  let complete;
  const creating = new Promise(resolve => { complete = resolve; });
  auditCreations.add(creating);
  try {
    const result = await cdp(method, params, ...args);
    auditExclusions.add(result.targetId);
    return result;
  } finally {
    auditCreations.delete(creating);
    if (!auditCreations.size) {
      for (const t of deferredTargetInfo.values()) updateTargetInfo(t);
      deferredTargetInfo.clear();
    }
    complete();
  }
}
chrome.stdio[4].on("data", (chunk) => {
  buffer = Buffer.concat([buffer, chunk]);
  let end;
  while ((end = buffer.indexOf(0)) >= 0) {
    const raw = buffer.subarray(0, end);
    buffer = buffer.subarray(end + 1);
    let event;
    try {
      event = JSON.parse(raw);
    } catch {
      continue;
    }
    if (!event || typeof event !== "object") continue;
    if (event.id) {
      const call = pending.get(event.id);
      if (!call) continue;
      pending.delete(event.id);
      clearTimeout(call.timer);
      event.error
        ? call.reject(new Error(event.error.message))
        : call.resolve(event.result);
      continue;
    }
    vault.event(event);
    const p = event.params || {};
    browserClipboard.event(event);
    if (event.sessionId === splitSession && event.method === "Runtime.bindingCalled" &&
        p.name === "paneFaviconChanged") refreshFavicon(p.payload);
    if (event.sessionId === splitSession && event.method === "Runtime.bindingCalled" &&
        p.name === "paneLoadingChanged") refreshLoading();
    if (event.sessionId === splitSession && event.method === "Runtime.bindingCalled" &&
        p.name === "paneActivated" && splitView &&
        [splitView.left, splitView.right].includes(p.payload) && p.payload !== activeId) {
      activeId = p.payload;
      rememberSelection();
      broadcastState(true);
    }
    if (event.sessionId === splitSession && event.method === "Runtime.bindingCalled" &&
        p.name === "paneSeparated" && splitView && [splitView.left, splitView.right].includes(p.payload)) {
      splitView = null;
      broadcastState();
    }
    if (splitView && ["Page.frameResized", "Page.frameNavigated", "Page.navigatedWithinDocument"].includes(event.method))
      scheduleSplitMeasure();
    if (
      event.method === "Target.targetCreated" ||
      event.method === "Target.targetInfoChanged"
    ) {
      const t = p.targetInfo;
      if (auditCreations.size) deferredTargetInfo.set(t.targetId, t);
      else updateTargetInfo(t);
    }
    if (event.method === "Target.targetDestroyed") {
      auditExclusions.delete(p.targetId);
      deferredTargetInfo.delete(p.targetId);
      inspectors.delete(p.targetId);
      void mutate(() => loginBrowser.targetClosed(p.targetId)).catch(() => {});
      if (p.targetId === splitTarget) {
        splitTarget = null; splitSession = null;
        if (!shuttingDown) void mutate(async () => {
          await cdp("Extensions.loadUnpacked", { path: splitDirectory });
          await splitController();
        }).catch(() => {});
      }
      closingTargets.get(p.targetId)?.();
      if (!targets.has(p.targetId)) continue;
      const closed = targets.get(p.targetId);
      const wasPrivate = closed.incognito;
      vault.remove(p.targetId);
      targets.delete(p.targetId);
      browserClipboard.detachTab(p.targetId);
      favicons.delete(p.targetId);
      documents.delete(p.targetId);
      faviconRequests.delete(p.targetId);
      loadingTabs.delete(p.targetId);
      openingTabs.delete(p.targetId);
      settledOpenings.delete(p.targetId);
      privateLoading.delete(p.targetId);
      if (splitView && [splitView.left, splitView.right].includes(p.targetId)) splitView = null;
      uploads.cancelTab(p.targetId);
      for (const [sid, tab] of uploadSessions) if (tab === p.targetId) uploadSessions.delete(sid);
      sessions.get(p.targetId)?.then(sid => browserWheel.forget(sid), () => {});
      sessions.delete(p.targetId);
      if (wasPrivate) void mutate(() => privateBrowser.prune()).catch(() => {});
      const successor = closeSuccessors.get(p.targetId);
      closeSuccessors.delete(p.targetId);
      if (activeId === p.targetId) {
        activeId = successor && targets.has(successor) ? successor : targetAfterClose(targets, closed);
        if (activeId) void activate(activeId).catch(() => {});
      }
      broadcastState();
    }
    if (event.method === "Browser.downloadWillBegin")
      downloads.begin(p.guid, p.suggestedFilename);
    if (event.method === "Browser.downloadProgress") downloads.progress(p);
    const uploadTab = uploadSessions.get(event.sessionId);
    if (uploadTab && event.method === "Page.frameNavigated" && !p.frame?.parentId) {
      documents.set(uploadTab, p.frame.loaderId);
      favicons.delete(uploadTab);
      faviconRequests.delete(uploadTab);
      broadcastState();
    }
    if (uploadTab && event.method === "Page.loadEventFired") refreshFavicon(uploadTab);
    if (uploadTab && p.frameId === uploadTab && targets.get(uploadTab)?.incognito) {
      if (event.method === "Page.frameStartedLoading" && !privateLoading.has(uploadTab)) {
        privateLoading.add(uploadTab);
        broadcastState();
      }
      if (event.method === "Page.frameStoppedLoading" && privateLoading.delete(uploadTab)) {
        broadcastState();
        syncTargetInfo(uploadTab);
      }
    }
    if (uploadTab === activeId && (
      event.method === "Page.loadEventFired" ||
      event.method === "Page.navigatedWithinDocument" ||
      (event.method === "Page.frameNavigated" && !p.frame?.parentId)
    )) void refreshNavigation();
    if (uploadTab && event.method === "Page.fileChooserOpened")
      void uploads.opened(uploadTab, event.sessionId, p).catch(() => {});
    if (uploadTab && event.method === "Page.frameNavigated" && !p.frame?.parentId)
      uploads.cancelTab(uploadTab);
  }
});
// systemd restarts the controller after an unexpected error. Record its kind
// and source line only: error messages can carry page addresses.
const fatal = kind => error => {
  const frame = String(error?.stack || "").split("\n").find(line => line.trimStart().startsWith("at "))?.trim();
  console.error(`Browser controller ${kind}: ${error?.name || typeof error}${error?.code ? ` ${error.code}` : ""}${frame ? ` ${frame}` : ""}`);
  process.exit(1);
};
process.on("uncaughtException", fatal("uncaught exception"));
process.on("unhandledRejection", fatal("unhandled rejection"));
chrome.on("exit", (code, signal) => {
  // Record only how Chromium ended; never page addresses or contents.
  if (!shuttingDown) console.error(`Chromium exited unexpectedly: code=${code} signal=${signal}`);
  ready = false;
  for (const p of pending.values()) {
    clearTimeout(p.timer);
    p.reject(new Error("Browser stopped"));
  }
  pending.clear();
  process.exit(shuttingDown ? 0 : 1);
});
for (const channel of chrome.stdio.slice(3))
  channel.on("error", (error) => {
    if (shuttingDown) return;
    console.error(`Chromium control pipe failed: ${error?.code || error?.name || "unknown"}`);
    process.exit(1);
  });
async function applyTabColorScheme(sessionId) {
  await cdp("Emulation.setEmulatedMedia", {
    features: [{ name: "prefers-color-scheme", value: browserTheme }],
  }, sessionId).catch(() => {});
}
// A sign-in page and its popups: the session only navigates and reads page
// state. No injected observer, no frame auto-attach, no file chooser
// interception, no media emulation, and the wheel stays the display's.
const signInTab = id => Boolean(targets.get(id)?.login) || loginBrowser.signIn(id);
async function session(id, timeout = 12000) {
  if (!targets.has(id)) throw new Error("Tab no longer exists");
  if (!sessions.has(id))
    sessions.set(
      id,
      cdp("Target.attachToTarget", { targetId: id, flatten: true }, undefined, timeout).then(async (r) => {
        uploadSessions.set(r.sessionId, id);
        await cdp("Page.enable", {}, r.sessionId, timeout);
        if (signInTab(id)) return r.sessionId;
        await cdp("Page.setInterceptFileChooserDialog", { enabled: true }, r.sessionId, timeout);
        await browserClipboard.attach(r.sessionId, id).then(result => {
          if (result?.skipped.length) console.warn("Browser copy observer skipped a modified or replaced document; reload the page to enable copy buttons.");
        }).catch(() => console.warn("Browser copy observer unavailable for this page."));
        await vault.attach(id, r.sessionId).catch(() => {});
        if (browserTheme) await applyTabColorScheme(r.sessionId);
        return r.sessionId;
      }).catch(error => { sessions.delete(id); throw error; }),
    );
  return sessions.get(id);
}
function scheduleSplitMeasure() {
  clearTimeout(resizeTimer);
  resizeTimer = setTimeout(async () => {
    const pair = splitView;
    if (!pair) return;
    try {
      const pages = await Promise.all([pair.left, pair.right].map(async id => {
        const sid = await session(id);
        const [metrics, history] = await Promise.all([
          cdp("Page.getLayoutMetrics", {}, sid), cdp("Page.getNavigationHistory", {}, sid),
        ]);
        return { width: metrics.cssLayoutViewport.clientWidth, ...navigationState(history) };
      }));
      if (pair !== splitView) return;
      const fraction = pages[0].width / (pages[0].width + pages[1].width);
      if (fraction > 0 && fraction < 1) pair.fraction = fraction;
      pair.history = Object.fromEntries([pair.left, pair.right].map((id, index) =>
        [id, { back: pages[index].back, forward: pages[index].forward }]));
      broadcastState();
    } catch { /* A closing tab may already have lost its renderer. */ }
  }, 80);
}

async function splitController(repair = false) {
  if (repair) {
    const previous = splitTarget;
    splitTarget = null; splitSession = null;
    if (previous) await cdp("Target.closeTarget", { targetId: previous }).catch(() => {});
  }
  if (splitSession) return splitSession;
  if (splitOpening) return splitOpening;
  splitOpening = (async () => {
    const { extensions } = await cdp("Extensions.getExtensions").catch(() => ({ extensions: [] }));
    if (repair || extensions.some(item => item.id === extensionId && !item.enabled)) {
      const { targetId } = await cdp("Target.createTarget", { url: extensionRepairURL, hidden: true, background: true });
      try {
        const { sessionId } = await cdp("Target.attachToTarget", { targetId, flatten: true });
        await cdp("Runtime.evaluate", { expression: `new Promise(resolve => document.readyState === 'complete' ? resolve() : addEventListener('load', resolve, {once:true}))`, awaitPromise: true }, sessionId);
        const result = await cdp("Runtime.evaluate", { expression: `chrome.management.setEnabled(${JSON.stringify(extensionId)}, true).then(() => true)`, awaitPromise: true, returnByValue: true, userGesture: true }, sessionId);
        if (result.exceptionDetails || result.result?.value !== true) throw new Error("浏览器组件未能恢复，请重启环境");
      } finally { await cdp("Target.closeTarget", { targetId }).catch(() => {}); }
    }
    return openSplitController();
  })().finally(() => { splitOpening = null; });
  return splitOpening;
}

async function openSplitController() {
  const { targetId } = await cdp("Target.createTarget", { url: splitURL, hidden: true, background: true });
  splitTarget = targetId;
  try {
    const { sessionId } = await cdp("Target.attachToTarget", { targetId, flatten: true });
    await cdp("Runtime.enable", {}, sessionId);
    await cdp("Runtime.addBinding", { name: "paneActivated" }, sessionId);
    await cdp("Runtime.addBinding", { name: "paneSeparated" }, sessionId);
    await cdp("Runtime.addBinding", { name: "paneFaviconChanged" }, sessionId);
    await cdp("Runtime.addBinding", { name: "paneLoadingChanged" }, sessionId);
    const loaded = await cdp("Runtime.evaluate", { awaitPromise: true, returnByValue: true,
      expression: `new Promise(resolve => {
        const ready = () => resolve(typeof setSplitPanes === "function");
        document.readyState !== "complete" ? addEventListener("DOMContentLoaded", ready, { once: true }) : ready();
      })` }, sessionId);
    if (!loaded.result.value) throw new Error("Split controller unavailable");
    splitSession = sessionId;
    for (const id of targets.keys()) refreshFavicon(id);
    refreshLoading();
    return sessionId;
  } catch (error) {
    if (splitTarget === targetId) splitTarget = null;
    await cdp("Target.closeTarget", { targetId }).catch(() => {});
    throw error;
  }
}

function refreshFavicon(id) {
  if (!targets.has(id) || !splitSession) return;
  const request = {};
  faviconRequests.set(id, request);
  void cdp("Runtime.evaluate", {
    expression: `readPaneFavicon(${JSON.stringify(id)})`, awaitPromise: true, returnByValue: true,
  }, splitSession).then(({ result }) => {
    if (faviconRequests.get(id) !== request) return;
    const icon = result.value;
    if (!icon || icon.url !== targets.get(id)?.url || typeof icon.favicon !== "string" ||
        icon.favicon.length > 8192 || (icon.favicon && !/^data:image\/png;base64,[A-Za-z0-9+/=]+$/.test(icon.favicon))) return;
    if ((favicons.get(id) || "") === icon.favicon) return;
    favicons.set(id, icon.favicon);
    broadcastState();
  }).catch(() => {}).finally(() => {
    if (faviconRequests.get(id) === request) faviconRequests.delete(id);
  });
}

// Reads every loading tab once (browser-loading.mjs keeps one read out at a
// time). The openings settled when the read starts leave with its answer.
async function readLoading() {
  if (!splitSession) return void releaseOpenings();
  const settled = [...settledOpenings];
  try {
    const { result } = await cdp("Runtime.evaluate", { expression: "readPaneLoading()", awaitPromise: true, returnByValue: true }, splitSession);
    if (!Array.isArray(result.value)) return void releaseOpenings(settled);
    const next = new Set(result.value.filter(id => typeof id === "string" && targets.has(id)));
    const ended = [...loadingTabs].filter(id => !next.has(id));
    const same = next.size === loadingTabs.size && !ended.length;
    loadingTabs = next;
    if (!releaseOpenings(settled) && !same) broadcastState();
    for (const id of ended) syncTargetInfo(id);
  } catch {
    releaseOpenings(settled);
  }
}
// A page that stops loading without committing (a download, an empty or
// cancelled answer) changes no tab status: read again while a tab loads.
const loadingPoll = new LoadingPoll({ read: readLoading, pending: () => loadingTabs.size > 0 || openingTabs.size > 0 });
function refreshLoading() {
  loadingPoll.request();
}
// A new tab's page is asked for: its own loading state takes over.
function settleOpening(id) {
  settledOpenings.add(id);
  refreshLoading();
}
// Drops the given settled openings; true when that was published.
function releaseOpenings(ids = [...settledOpenings]) {
  const released = ids.filter(id => settledOpenings.delete(id));
  if (!released.length) return false;
  for (const id of released) openingTabs.delete(id);
  broadcastState();
  return true;
}
// A navigation that ends without a page keeps the address and title it
// started with in Chromium's last targetInfoChanged, though the old page
// stays: read them again when a tab stops loading.
function syncTargetInfo(id) {
  void cdp("Target.getTargetInfo", { targetId: id }).then(({ targetInfo }) => {
    const tab = targets.get(id);
    if (!tab || tab.url === targetInfo.url && tab.title === targetInfo.title) return;
    if (auditCreations.size) deferredTargetInfo.set(targetInfo.targetId, targetInfo);
    else updateTargetInfo(targetInfo);
  }).catch(() => {});
}

async function setSplit({ left, right, id }) {
  if (left && (!targets.has(left) || !targets.has(right) || left === right ||
      ![left, right].includes(id))) throw new Error("Invalid split tabs");
  if (left && targets.get(left).browserContextId !== targets.get(right).browserContextId)
    throw new Error("不同浏览会话不能分屏");
  if (left && (targets.get(left).incognito || targets.get(right).incognito))
    throw new Error("无痕标签暂不支持双网页分屏");
  if (left && [left, right].some(id => isSettingsTab(targets.get(id))))
    throw new Error("设置页请在单个浏览器窗格内使用");
  const sid = await splitController();
  const result = await cdp("Runtime.evaluate", { awaitPromise: true, returnByValue: true,
    expression: `setSplitPanes(${JSON.stringify(left || "")}, ${JSON.stringify(right || "")})`,
  }, sid);
  splitView = null;
  if (result.exceptionDetails) {
    broadcastState();
    throw new Error("Cannot split these Chromium tabs");
  }
  if (left) {
    splitView = { left, right, fraction: 0.5 };
    scheduleSplitMeasure();
  }
  if (id && targets.has(id)) await activate(id);
  else broadcastState();
  return { split: splitView };
}

async function activate(id, focus = false) {
  if (!targets.has(id)) throw new Error("Tab no longer exists");
  // Restored background tabs may have no live renderer until activated.
  // Page.enable must not block the command that wakes that renderer.
  try {
    await visibility.activate(id);
  } catch (error) {
    if (!focus) throw error;
    // A newly focused tab (such as a login page opened while the browser view
    // is hidden) must still open and navigate even if Openbox lags on window
    // state sync; the subsequent /visibility call re-syncs fullscreen state.
    console.error("Browser visibility sync deferred during focus:", formatCDPDiagnostic(error));
    await cdp("Target.activateTarget", { targetId: id }).catch(() => {});
  }
  // A download popup can close while it is being shown; targetDestroyed
  // has then selected a live tab already.
  if (!targets.has(id)) throw new Error("Tab no longer exists");
  // Chromium shows the tab from here, so the workbench follows at once. A
  // page still waiting for its site (a link's new tab) answers the session's
  // page calls only when its document arrives.
  activeId = id;
  rememberSelection();
  broadcastState(focus);
  await session(id);
  void refreshNavigation();
}
function checkedURL(value) {
  if (value === "about:blank") return value;
  if (/^https?:\/\//i.test(value)) {
    const url = new URL(value);
    if (url.username || url.password) throw new Error("Only HTTP(S) URLs without credentials are accepted");
    return url.href;
  }
  if (value === "chrome://extensions/" || value === "chrome://settings/content" || value === "chrome://settings/clearBrowserData") return value;
  if (/^chrome:\/\/extensions\/\?id=[a-p]{32}$/.test(value)) return value;
  if (value === settingsURL || value.startsWith(settingsURL + "#")) return value;
  throw new Error("Only HTTP(S) URLs and supported browser pages are accepted");
}
async function newTab(url = homeURL, incognito = false) {
  const address = checkedURL(url);
  openingTargets++;
  try {
    if (incognito) {
      let opened;
      try {
        const result = await privateBrowser.open("about:blank", async tab => {
          opened = tab.targetId;
          targets.set(tab.targetId, tab);
          openingTabs.add(tab.targetId);
          await activate(tab.targetId, true);
        });
        await startNavigation(cdp, address, await session(result.id));
        return result;
      } finally {
        if (opened) settleOpening(opened);
      }
    }
    const { targetId } = await cdp("Target.createTarget", {
      url: "about:blank",
      background: false,
    }, undefined, 12000);
    // The response and discovery event may arrive in either order.
    if (!targets.has(targetId))
      targets.set(targetId, { targetId, type: "page", url: "about:blank", title: "" });
    openingTabs.add(targetId);
    try {
      await activate(targetId, true);
      await startNavigation(cdp, address, await session(targetId));
    } finally {
      settleOpening(targetId);
    }
    return { id: targetId };
  } finally {
    openingTargets--;
  }
}
async function browserSettings(section = "general") {
  if (!["general", "appearance", "privacy", "extensions", "about"].includes(section)) throw new Error("设置分类无效");
  const url = settingsURL + "#" + section;
  const existing = [...targets.values()].find(isSettingsTab);
  if (existing) {
    await cdp("Page.navigate", { url }, await session(existing.targetId));
    existing.url = url;
    await activate(existing.targetId, true);
    return { id: existing.targetId, kind: "browser-settings", title: "设置", url: publicURL(existing) };
  }
  const result = await newTab(url);
  const created = targets.get(result.id);
  if (created) created.url = url;
  return { ...result, kind: "browser-settings", title: "设置", url: "cage://settings#" + section };
}
const isEditorTab = (tab) => tab.url.startsWith("http://127.0.0.1:18080/");
// Waits until the editor answers, at most this many ms.
async function editorAnswers(timeout) {
  const deadline = Date.now() + timeout;
  for (;;) {
    try {
      if ((await fetch("http://127.0.0.1:18080/healthz", { signal: AbortSignal.timeout(1000) })).ok) return true;
    } catch {}
    if (Date.now() >= deadline) return false;
    await new Promise(resolve => setTimeout(resolve, 200));
  }
}
// The editor does not start with the environment, only when it is needed.
// Everything that needs it at the same time waits for the same start. After
// that systemd keeps it running.
let editorStart;
let editorStarted = false;
function startEditor() {
  return editorStart ||= (async () => {
    if (!await editorAnswers(0)) {
      await runFile("/usr/bin/sudo", ["/usr/bin/systemctl", "start", "code-editor.service"], { timeout: 5000, maxBuffer: 4096 });
      if (!await editorAnswers(10000)) throw new Error("打开编辑器失败，原因是编辑器没有启动（已等 10 秒）。解决建议：稍后重试；仍失败时重启环境。");
    }
    editorStarted = true;
  })().finally(() => { editorStart = undefined; });
}
// The browser also restores its tabs, or reopens a closed one. An editor
// among them cannot load until the editor runs, and then loads again.
const wokenTabs = new Set();
function wakeEditor(tab) {
  if (editorStarted || !isEditorTab(tab) || wokenTabs.has(tab.targetId)) return;
  wokenTabs.add(tab.targetId);
  void (async () => {
    await startEditor();
    if (targets.has(tab.targetId)) await cdp("Page.reload", {}, await session(tab.targetId));
  })().catch(error => console.error("Could not start the editor for its tab:", error.message))
    .finally(() => wokenTabs.delete(tab.targetId));
}
async function editor(workspace = config.workspace, reload = false) {
  if (typeof workspace !== "string" || !workspace.startsWith("/")) throw new Error("Invalid workspace");
  if (!existsSync("/usr/bin/code-server")) throw new Error("Editor is not installed");
  await startEditor();
  const editorURL = `http://127.0.0.1:18080/?folder=${encodeURIComponent(workspace)}`;
  const existing = [...targets.values()].find((t) =>
    t.url === editorURL,
  );
  if (existing && !reload) {
    await activate(existing.targetId);
    return { id: existing.targetId };
  }
  const response = await fetch("http://127.0.0.1:18080/login", {
    method: "POST",
    redirect: "manual",
    headers: { "Content-Type": "application/x-www-form-urlencoded" },
    body: new URLSearchParams({ password: config.editorPassword }),
    // With the start above, this stays within the workbench's 25 seconds.
    signal: AbortSignal.timeout(8000),
  });
  const cookies = response.headers.getSetCookie().map((raw) => {
    const first = raw.split(";")[0],
      index = first.indexOf("=");
    return {
      name: first.slice(0, index),
      value: first.slice(index + 1),
      domain: "127.0.0.1",
      path: "/",
      httpOnly: true,
      sameSite: "Lax",
    };
  });
  if (!cookies.length) throw new Error("Editor authentication is unavailable");
  await cdp("Storage.setCookies", { cookies });
  if (existing) {
    await activate(existing.targetId);
    await cdp("Page.reload", {}, await session(existing.targetId));
    return { id: existing.targetId };
  }
  return newTab(editorURL);
}
async function restartEditor(workspace) {
  await runFile("/usr/bin/sudo", ["/usr/bin/systemctl", "restart", "code-editor.service"], { timeout: 18000, maxBuffer: 4096 });
  if (await editorAnswers(5000)) return editor(workspace || config.workspace, true);
  throw new Error("编辑器尚未恢复，请稍后重试。");
}
async function tabState() {
  await Promise.allSettled([...auditCreations]);
  const { targetInfos } = await cdp("Target.getTargets");
  for (const tab of targetInfos) {
    if (!isBrowserTab(tab)) continue;
    const previous = targets.get(tab.targetId);
    targets.set(tab.targetId, privateBrowser.tab(loginBrowser.tab(rememberOpener(tab, previous), previous)));
  }
  await refreshNavigation();
  return publicState();
}
function navigationState(history) {
  return { back: !!navigationEntry(history, -1), forward: !!navigationEntry(history, 1) };
}
async function refreshNavigation() {
  const id = activeId, sequence = ++navigationSequence;
  if (!targets.has(id)) return;
  try {
    const history = await cdp("Page.getNavigationHistory", {}, await session(id));
    // A slow response for an earlier navigation must not replace newer state.
    if (id !== activeId || sequence !== navigationSequence || !targets.has(id)) return;
    navigation = { id, ...navigationState(history) };
    broadcastState();
  } catch {
    // Keep the last confirmed state while the browser is temporarily unavailable.
  }
}
function displayTitle(tab) {
  if (isSettingsTab(tab)) return "设置";
  if (tab.login || magicLinkPage(tab.url)) return "账号授权";
  if (tab.url === "about:blank") return "新标签页";
  const title = tab.title;
  if (
    !title ||
    title === tab.url ||
    title === tab.url.replace(/^https?:\/\//, "")
  ) {
    try {
      return new URL(tab.url).hostname;
    } catch {
      return "新标签页";
    }
  }
  return title.slice(0, 160);
}
function publicState() {
  return {
    active: activeId,
    split: splitView,
    back: navigation.id === activeId && targets.has(activeId) && navigation.back,
    forward: navigation.id === activeId && targets.has(activeId) && navigation.forward,
    downloads: downloads.snapshot(),
    uploads: uploads.snapshot(),
    tabs: [...targets.values()].map((t) => ({
      id: t.targetId,
      // The page that opened it, while that tab is open: the tab bar puts the
      // new tab right after it.
      opener: t.openerId && t.openerId !== t.targetId && targets.has(t.openerId) ? t.openerId : undefined,
      incognito: Boolean(t.incognito),
      login: Boolean(t.login),
      emailVerification: t.emailVerification || Boolean(magicLinkPage(t.url)) || undefined,
      resumeAuthorization: t.resumeAuthorization || undefined,
      title: displayTitle(t),
      url: publicURL(t),
      document: documents.get(t.targetId) || "",
      favicon: favicons.get(t.targetId) || "",
      loading: loadingTabs.has(t.targetId) || openingTabs.has(t.targetId) || privateLoading.has(t.targetId),
      kind: isSettingsTab(t) ? "browser-settings" : t.url.startsWith("http://127.0.0.1:18080/") ? "editor" : "web",
      workspace: t.url.startsWith("http://127.0.0.1:18080/") ? new URL(t.url).searchParams.get("folder") || config.workspace : undefined,
    })),
  };
}
function broadcastState(focus = false, desktopFocus = false, appFocus = false) {
  const payload =
    "data: " + JSON.stringify({ ...publicState(), focus, desktopFocus, appFocus }) + "\n\n";
  for (const stream of events) stream.write(payload);
}
setInterval(() => {
  for (const stream of events) stream.write(": heartbeat\n\n");
}, 10000).unref();
let displaySize = "";
// The display's output: VNC-0 on Xtigervnc, XWAYLAND0 on a GPU output.
let displayOutput = connectedOutput(displayAtStart);
// On a GPU output gpu-display switches and keeps the picture: after xrandr's
// switch to another size the output shows an empty screen until each window
// has drawn again.
function switchDisplayMode(name) {
  return displayOutput.startsWith("XWAYLAND")
    ? runFile("/usr/local/libexec/gpu-display", ["mode", displayOutput, name])
    : runFile("/usr/bin/xrandr", ["--output", displayOutput, "--mode", name]);
}
async function resizeDisplay(width, height, density) {
  // A viewer that names no density sized its display for the configured one.
  const scale = density === undefined || !displaySettings.available ? displayScale : displayDensity(density);
  if (
    scale === null ||
    !Number.isInteger(width) ||
    !Number.isInteger(height) ||
    width < 160 * scale ||
    height < 240 * scale ||
    width > 8192 ||
    height > 8192
  )
    throw new Error("Invalid display size");
  const result = { ok: true, ...(displaySettings.available ? { scale: displaySettings.set(scale) } : {}) };
  const name = `mode-${width}x${height}`;
  if (displaySize === name) {
    // A viewer attaching at an unchanged size still restores the full rate.
    // A display that restarted no longer has this mode and is set up again,
    // instead of keeping its default size behind a successful reply.
    try {
      await switchDisplayMode(name);
      return result;
    } catch {
      displaySize = "";
    }
  }
  const { stdout } = await runFile("/usr/bin/xrandr", ["--query"]);
  displayOutput = connectedOutput(stdout);
  if (!stdout.includes(name)) {
    const rate = (((width + 32) * (height + 8) * 60) / 1000000).toFixed(3);
    await runFile("/usr/bin/xrandr", [
      "--newmode",
      name,
      rate,
      String(width),
      String(width + 8),
      String(width + 16),
      String(width + 32),
      String(height),
      String(height + 1),
      String(height + 2),
      String(height + 8),
      "+HSync",
      "-VSync",
    ]);
    await runFile("/usr/bin/xrandr", ["--addmode", displayOutput, name]);
  }
  await switchDisplayMode(name);
  displaySize = name;
  for (const old of stdout.matchAll(/^\s+((?:mode|cage)-\d+x\d+)/gm))
    if (old[1] !== name) {
      await runFile("/usr/bin/xrandr", ["--delmode", displayOutput, old[1]]).catch(
        () => {},
      );
      await runFile("/usr/bin/xrandr", ["--rmmode", old[1]]).catch(() => {});
    }
  return result;
}
let mutations = Promise.resolve();
function mutate(fn) {
  const result = mutations.then(fn);
  mutations = result.catch(() => {});
  return result;
}

function pasteImage(png) {
  if (typeof png !== "string" || png.length > 27962028) throw new Error("Image too large");
  const data = Buffer.from(png, "base64");
  if (!data.subarray(0, 8).equals(Buffer.from([137,80,78,71,13,10,26,10]))) throw new Error("Invalid PNG");
  return new Promise((resolve, reject) => {
    const child = spawn("/usr/local/libexec/image-input", ["paste"], {
      stdio: ["pipe", "ignore", "ignore"], timeout: 15000,
    });
    child.on("error", reject);
    child.stdin.on("error", reject);
    child.on("close", (code) => code === 0 ? resolve() : reject(new Error("Image paste failed")));
    child.stdin.end(data);
  });
}

let phoneBrowser;
const server = http.createServer(async (req, res) => {
  res.setHeader("Cache-Control", "no-store");
  res.setHeader("Content-Type", "application/json");
  const auth = Buffer.from(req.headers.authorization || ""),
    expected = Buffer.from("Bearer " + config.token);
  if (auth.length !== expected.length || !timingSafeEqual(auth, expected)) {
    res.writeHead(401);
    res.end("{}");
    return;
  }
  if (req.headers.origin) {
    res.writeHead(403);
    res.end("{}");
    return;
  }
  try {
    if (!ready) throw new Error("Browser is starting");
    const route = new URL(req.url, "http://localhost");
    if (req.method === "POST" && route.pathname === "/extensions-upload") {
      if (Number(req.headers["content-length"]) > extensionUploadLimit) throw new Error("扩展 ZIP 不能超过 32 MB");
      res.end(JSON.stringify(await mutate(() => browserExtensions.upload(req))));
      return;
    }
    if (req.method === "POST" && route.pathname === "/upload-file") {
      if (Number(req.headers["content-length"]) > uploadLimit) throw new Error("每个文件不能超过 2 GB");
      res.end(JSON.stringify(await uploads.receive(route.searchParams.get("id"), route.searchParams.get("name"), req)));
      return;
    }
    if (req.method === "GET" && route.pathname === "/download-file") {
      const source = downloads.sourceFile(route.searchParams.get("id"));
      const file = await open(source, constants.O_RDONLY | constants.O_NOFOLLOW);
      const stat = await file.stat();
      if (!stat.isFile()) { await file.close(); throw new Error("下载文件不可用"); }
      res.setHeader("Content-Type", "application/octet-stream");
      res.setHeader("Content-Length", stat.size);
      const stream = file.createReadStream();
      res.on("close", () => stream.destroy());
      stream.on("error", () => res.destroy());
      stream.pipe(res);
      return;
    }
    if (req.method === "GET" && req.url === "/health") {
      res.end('{"ready":true}');
      return;
    }
    if (req.method === "GET" && req.url === "/events") {
      res.setHeader("Content-Type", "text/event-stream");
      res.setHeader("Connection", "keep-alive");
      res.flushHeaders();
      events.add(res);
      res.write("data: " + JSON.stringify(publicState()) + "\n\n");
      res.on("close", () => events.delete(res));
      return;
    }
    if (req.method === "GET" && req.url === "/tabs") {
      res.end(JSON.stringify(await tabState()));
      return;
    }
    if (req.method !== "POST") {
      res.writeHead(404);
      res.end("{}");
      return;
    }
    let text = "";
    for await (const chunk of req) {
      text += chunk;
      if (text.length > (req.url === "/paste-image" ? 28 * 1024 * 1024 : req.url === "/paste-text" ? 12 * 1024 * 1024 + 4096 : req.url === "/cookies" ? 1 << 20 : 65536)) throw new Error("Request too large");
    }
    const input = JSON.parse(text || "{}");
    // Ahead of the queue below: a scroll does not wait for a tab operation.
    if (req.url === "/wheel") { res.end(JSON.stringify(await browserWheel.deliver(input))); return; }
    if (["/phone-desktop/open", "/phone-desktop/frame", "/phone-desktop/action", "/phone-desktop/close"].includes(req.url)) {
      const { phoneDesktop } = await import("./browser-phone-desktop.mjs");
      try { res.end(JSON.stringify(await phoneDesktop(req.url.split("/").pop(), input))); }
      catch (error) { res.writeHead(error.status || 503); res.end("{}"); }
      return;
    }
    if (["/phone-browser/open", "/phone-browser/action", "/phone-browser/frame", "/phone-browser/close", "/phone-browser/history"].includes(req.url)) {
      // Load only for a phone operation, keeping desktop startup independent.
      const { PhoneBrowser } = await import("./browser-phone.mjs");
      phoneBrowser ??= new PhoneBrowser({ binary: browserBinary });
      const op = req.url.slice("/phone-browser/".length);
      // An open whose caller went away stops launching and closes what it started.
      const controller = op === "open" ? new AbortController() : null;
      const cancel = () => controller.abort();
      if (controller) {
        if (res.destroyed) return;
        res.once("close", cancel);
      }
      try {
        res.end(JSON.stringify(op === "history" ? await phoneBrowser.history(input) : await phoneBrowser.run(op, input, controller?.signal)));
      } catch (error) {
        res.writeHead([403, 409, 410, 503].includes(error.status) ? error.status : 400);
        res.end(JSON.stringify({ error: error.message }));
      } finally { res.off("close", cancel); }
      return;
    }
    if (req.url === "/desktop-focus") {
      broadcastState(false, true);
      res.end('{"ok":true}');
      return;
    }
    // A plugin desktop application took a sign-in link (guest-open.sh).
    if (req.url === "/app-focus") {
      broadcastState(false, false, true);
      res.end('{"ok":true}');
      return;
    }
    // A page a program opened (guest-open.sh) that belongs in an account
    // browser: every Claude sign-in page, and every page of a program on an
    // account's route. With account browsers it is held here for the
    // workbench, which opens it in the account's browser; only its ID
    // crosses the event stream. Without a workbench to take it, it opens
    // nowhere.
    if (req.url === "/open-link" && accountBrowsers && accountLink(input)) {
      if (!events.size || accountLinks.size >= 32) {
        res.writeHead(409);
        res.end("{}");
        return;
      }
      const id = randomUUID();
      const url = checkedURL(input.url);
      const timer = setTimeout(() => accountLinks.delete(id), 30_000);
      timer.unref();
      accountLinks.set(id, { url, route: accountKey(input.route), account: accountKey(input.account), desktop: input.desktop === true, timer });
      for (const stream of events) stream.write("event: account-link\ndata: " + JSON.stringify({ id }) + "\n\n");
      res.end('{"ok":true}');
      return;
    }
    // The workbench takes a held page once.
    if (req.url === "/take-link") {
      const link = accountLinks.get(input.id);
      if (!link) {
        res.writeHead(404);
        res.end("{}");
        return;
      }
      accountLinks.delete(input.id);
      clearTimeout(link.timer);
      res.end(JSON.stringify({ url: link.url, route: link.route, account: link.account, desktop: link.desktop }));
      return;
    }
    // An account's browser asked to open (desktop-auth-browser.py): only
    // the display's ID crosses the event stream; sign-in links stay in the
    // account's display (b1b9c671).
    if (req.url === "/account-browser") {
      if (!/^[a-f0-9]{24}$/.test(input.account) || !events.size) {
        res.writeHead(409);
        res.end("{}");
        return;
      }
      for (const stream of events) stream.write("event: account-browser\ndata: " + JSON.stringify({ id: input.account }) + "\n\n");
      res.end('{"ok":true}');
      return;
    }
    if (req.url === "/desktop-update") {
      if (events.size === 0) {
        res.writeHead(409);
        res.end('{"error":"no workbench connected"}');
        return;
      }
      const payload = "event: desktop-update\ndata: {}\n\n";
      for (const stream of events) stream.write(payload);
      res.end('{"ok":true}');
      return;
    }
    if (req.url === "/upload-start" || req.url === "/upload-finish") {
      const result = await mutate(async () => {
        const tabId = req.url === "/upload-start" ? input.id : uploads.request(input.id).tabId;
        if (!targets.has(tabId) || activeId !== tabId) throw new Error("文件接收网页已切换，请返回原网页重试");
        return req.url === "/upload-start"
          ? uploads.start(tabId, await session(tabId), input)
          : uploads.finish(input.id);
      });
      res.end(JSON.stringify(result)); return;
    }
    if (req.url === "/upload-cancel") { uploads.cancel(input.id); res.end('{"ok":true}'); return; }
    if (req.url === "/download-retry") {
      res.end(JSON.stringify(downloads.retry(input.id)));
      return;
    }
    if (req.url === "/download-discard") {
      res.end(JSON.stringify(downloads.discard(input.id)));
      return;
    }
    if (req.url === "/audit") {
      // Every failure answers a fixed status, stage and code, never the raw
      // exception (#1580). A settings-only sample first waits for a tab that
      // is still opening: racing it times the sample out and looked like a
      // time zone failure that closed the network (#1571).
      const reply = (failure) => {
        res.writeHead(failure.status);
        res.end(JSON.stringify({ error: failure.error, stage: failure.stage, code: failure.code }));
      };
      if (typeof input?.timezone !== "string" || !input.timezone || input.timezone.length > 128) {
        reply(classifyAuditFailure(new Error("诊断时区无效")));
        return;
      }
      if (input.network !== true && await waitUntilTabOpenSettles(() => openingTargets > 0, ms => new Promise(resolve => setTimeout(resolve, ms)))) {
        reply(classifyAuditFailure({ code: "browser_busy" }));
        return;
      }
      try {
        res.end(JSON.stringify(await auditBrowser(auditCDP, auditExclusions, input.network === true, input.timezone, input.device === true)));
      } catch (error) {
        reply(classifyAuditFailure(error));
      }
      return;
    }
    // The workbench asks for the vault status every 2 s. It changes no tab,
    // so it does not wait in, or hold, the queue every tab click goes through.
    if (req.url === "/vault" && input.action === "status") {
      let status;
      try { status = await vault.request(input); }
      catch (error) { status = { vaultError: error.message }; }
      res.end(JSON.stringify(status));
      return;
    }
    const result = await mutate(async () => {
      if (req.url === "/vault") {
        try { return await vault.request(input); }
        catch (error) { return { vaultError: error.message }; }
      }
      // Without account browsers (a server container) a program's sign-in
      // page, and an account's page, open in a login context here. A page
      // the user opens from the workbench (/new without an account) is an
      // ordinary tab, a sign-in page too.
      const accountHome = input.account && (input.url === "https://claude.ai" || input.url === "https://claude.ai/");
      const program = req.url === "/open-link";
      const loginOpen = req.url === "/login-open" || program && Boolean(input.login);
      if (loginOpen || (req.url === "/new" || program) && (input.route || accountHome) || program && isClaudeSignIn(input.url)) {
        const external = !loginOpen && !isClaudeSignIn(input.url);
        openingTargets++;
        try {
          return await loginBrowser.open(input.login || randomUUID(), input.url, async tab => {
            targets.set(tab.targetId, loginBrowser.tab(tab));
            await activate(tab.targetId, true);
            return session(tab.targetId);
          }, { private: false, route: input.route, account: input.account, external });
        } finally {
          openingTargets--;
        }
      }
      if (req.url === "/login-finish") {
        await loginBrowser.finish(input.login);
        return { ok: true };
      }
      if (req.url === "/homepage") {
        const url = checkedURL(input.url);
        if (url === "about:blank") throw new Error("Homepage must be an HTTP(S) URL");
        saveHomepage(homepageFile, url);
        homeURL = url;
        for (const tab of targets.values()) {
          if (tab.url === "about:blank" || isNativeNewTab(tab.url)) {
            const sid = await session(tab.targetId);
            await cdp("Page.navigate", { url: homeURL }, sid);
          }
        }
        return { ok: true };
      }
      if (req.url === "/split") return setSplit(input);
      // The workbench opened the network (gate grant): tabs that loaded while
      // it was closed leave their error pages. Editor tabs wait for the editor.
      if (req.url === "/reload-unreachable")
        return reloadUnreachableTabs({ tabs: [...targets.values()], cdp, session, skip: isEditorTab });
      if (req.url === "/settings") return browserSettings(input.mode || "general");
      // Read when 返回登录窗口 opens on an email verification page: the HTTP
      // status of its failed check only (eeda42c2).
      if (req.url === "/login-status") {
        const tab = targets.get(input.id);
        if (!tab || !(tab.emailVerification || magicLinkPage(tab.url))) return {};
        return verificationStatus(cdp, await session(input.id));
      }
      if (req.url === "/info") {
        const { product, protocolVersion } = await cdp("Browser.getVersion");
        return { product, protocolVersion };
      }
      if (req.url === "/history") return browserHistory.request(input);
      if (req.url === "/extensions") {
        const result = await browserExtensions.request(input);
        if (input.mode === "options" && result.url) {
          if (!result.url.startsWith(`chrome-extension://${input.id}/`)) throw new Error("扩展设置地址无效");
          const { targetId } = await cdp("Target.createTarget", { url: result.url });
          if (!targets.has(targetId)) targets.set(targetId, { targetId, type: "page", url: result.url });
          await activate(targetId, true);
          return { id: targetId, url: result.url, kind: "web", title: "扩展选项" };
        }
        return result;
      }
      if (req.url === "/internal-page") {
        const destinations = { extensions: "chrome://extensions/", permissions: "chrome://settings/content", clear: "chrome://settings/clearBrowserData" };
        let url = destinations[input.mode];
        if (input.mode === "extensions" && input.id) {
          if (!/^[a-p]{32}$/.test(input.id)) throw new Error("扩展标识无效");
          url += "?id=" + input.id;
        }
        if (!url) throw new Error("内部页面无效");
        return { ...await newTab(url), url, kind: "web", title: "浏览器设置" };
      }
      if (req.url === "/visibility") {
        await visibility.set(input.visible);
        return { ok: true };
      }
      if (req.url === "/theme") {
        const next = input.variant === "light" || input.variant === "dark" ? input.variant : "";
        if (input.variant !== undefined && input.variant !== "" && next === "")
          throw new Error("Invalid browser theme");
        browserTheme = next;
        if (browserTheme) {
          writeFileSync(themeFile, JSON.stringify({ variant: browserTheme }), { mode: 0o600 });
        } else {
          rmSync(themeFile, { force: true });
        }
        displaySettings.setTheme(browserTheme);
        await Promise.allSettled([...sessions].filter(([id]) => !signInTab(id)).map(async ([, pendingSession]) => applyTabColorScheme(await pendingSession)));
        return { ok: true, variant: browserTheme };
      }
      if (req.url === "/resize")
        return resizeDisplay(input.width, input.height, input.scale);
      if (req.url === "/new") return newTab(input.url || undefined, input.incognito === true);
      if (program) return newTab(input.url || undefined);
      if (req.url === "/editor") return editor(input.workspace || config.workspace);
      if (req.url === "/editor-restart") return restartEditor(input.workspace);
      if (req.url === "/ime") {
        if (!["browser", "desktop"].includes(input.target)) throw new Error("Input target is invalid");
        if (input.target === "browser" && input.mode !== "cancel" &&
            (input.id !== activeId || !targets.has(input.id))) throw new Error("Input target changed");
        return nativeInput(input);
      }
      const id = input.id || activeId;
      // A close that waited behind a slow operation can find its tab gone,
      // closed by an earlier click on it: what was asked is done.
      if (req.url === "/close" && input.id && !targets.has(input.id)) return { ok: true };
      if (!targets.has(id)) throw new Error("Tab no longer exists");
      switch (req.url) {
        case "/cookies": return browserCookies(cdp, session, { ...targets.get(id), url: publicURL(targets.get(id)) }, input);
        case "/copy-context": {
          if (!/^[a-f0-9]{32}$/.test(input.context || "") || id !== activeId)
            throw new Error("Copy target changed");
          const ids = splitView ? [splitView.left, splitView.right] : [id];
          for (const tab of ids) {
            await session(tab);
            await browserClipboard.setContext(tab, input.context);
          }
          break;
        }
        case "/paste-image":
          if (input.id !== activeId) throw new Error("Image target changed");
          await pasteImage(input.png);
          break;
        case "/paste-text": {
          if (input.id !== activeId || typeof input.text !== "string" || Buffer.byteLength(input.text) > 2 * 1024 * 1024)
            throw new Error("Input target or text is invalid");
          const field = await nativeInput({ target: "browser", mode: "status" });
          if (!field.available || field.context !== input.context || input.id !== activeId) throw new Error("Input target changed");
          await cdp("Input.insertText", { text: input.text }, await session(id));
          break;
        }
        case "/insert-text":
          if (input.id !== activeId || typeof input.text !== "string" ||
              !input.text || Buffer.byteLength(input.text, "utf8") > 8192)
            throw new Error("Input target or text is invalid");
          await cdp("Input.insertText", { text: input.text }, await session(id));
          break;
        case "/activate":
          await activate(id);
          break;
        case "/close": {
          const wasPrivate = targets.get(id).incognito;
          let timer;
          const closed = new Promise((resolve, reject) => {
            closingTargets.set(id, resolve);
            if (typeof input.next === "string" && input.next !== id && targets.has(input.next)) closeSuccessors.set(id, input.next);
            timer = setTimeout(() => reject(new Error("标签尚未关闭，请重试")), 4500);
          });
          // Keep consecutive close/new commands ordered after target destruction.
          closed.catch(() => {});
          let retry;
          try {
            await cdp("Target.closeTarget", { targetId: id });
            // Chromium can accept a close while a new window's first
            // navigation is starting, then keep the page. Ask again.
            retry = setInterval(() => {
              if (targets.has(id)) void cdp("Target.closeTarget", { targetId: id }).catch(() => {});
            }, 750);
            await closed;
            if (wasPrivate) await privateBrowser.prune();
          } finally { clearTimeout(timer); clearInterval(retry); closingTargets.delete(id); closeSuccessors.delete(id); }
          break;
        }
        case "/navigate":
          await startNavigation(cdp, checkedURL(input.url), await session(id));
          break;
        case "/resume-authorization":
          if (!targets.get(input.id)?.resumeAuthorization) throw new Error("授权页面已关闭");
          await loginBrowser.resumeAuthorization(input.id, session);
          break;
        case "/reload":
          await cdp("Page.reload", {}, await session(id));
          break;
        case "/back":
        case "/forward": {
          const sid = await session(id),
            h = await cdp("Page.getNavigationHistory", {}, sid),
            entry = navigationEntry(h, req.url === "/back" ? -1 : 1);
          if (entry)
            await cdp(
              "Page.navigateToHistoryEntry",
              { entryId: entry.id },
              sid,
            );
          break;
        }
        default:
          throw new Error("Unknown browser action");
      }
      return { ok: true };
    });
    res.end(JSON.stringify(result));
  } catch (error) {
    if (req.url === "/homepage" && error.code === "ENOSPC") {
      res.writeHead(507);
      res.end(JSON.stringify({ code: "disk_full" }));
      return;
    }
    // A browser command that timed out is the browser busy, not a request
    // the browser refused. /audit answers its fixed fields for every
    // failure, a body that did not parse included.
    const timeout = classifyAuditFailure(error);
    if (req.url === "/audit" || timeout.code === "cdp_timeout") {
      res.writeHead(timeout.status);
      res.end(JSON.stringify({ error: timeout.error, stage: timeout.stage, code: timeout.code }));
      return;
    }
    res.writeHead(400);
    res.end(JSON.stringify({ error: error.message }));
  }
});
// The workbench keeps its connections for 30 seconds between requests and
// each new one costs it an SSH session. Node's default of 5 seconds closed
// them first, also in the middle of a request that had just been sent.
server.keepAliveTimeout = 45000;
server.listen(18500, "127.0.0.1");
(async () => {
  // A cold guest can spend several seconds initializing the sandbox and fonts.
  // Keep ordinary commands bounded separately from this initial handshake.
  await cdp("Browser.getVersion", {}, undefined, 30000);
  await cdp("Target.setDiscoverTargets", { discover: true });
  const { targetInfos } = await cdp("Target.getTargets");
  for (const t of targetInfos) {
    if (t.url.startsWith("devtools://")) inspectors.add(t.targetId);
    if (isBrowserTab(t)) targets.set(t.targetId, t);
  }
  await cdp("Browser.setDownloadBehavior", {
    behavior: "allowAndName",
    downloadPath,
    eventsEnabled: true,
  });
  if (!targets.size) await newTab();
  else
    await activate(
      [...targets.values()].find((t) => t.url === restoreURL)?.targetId ||
        [...targets.keys()][0],
    );
  await setSplit({}).catch(() => {});
  await browserExtensions.restore();
  for (const tab of targets.values()) if (isNativeNewTab(tab.url)) await restoreHomepage(tab.targetId);
  for (const tab of targets.values()) wakeEditor(tab);
  if (freshProfile && activeId && targets.get(activeId)?.url === "about:blank")
    await cdp("Page.navigate", { url: homeURL }, await session(activeId));
  ready = true;
})().catch(error => {
  console.error("Browser startup failed:", error.message);
  process.exit(1);
});
process.on("SIGTERM", () => {
  shuttingDown = true;
  server.close();
  void phoneBrowser?.dispose();
  void loginBrowser.shutdown().finally(() => cdp("Browser.close")).catch(() => {});
  setTimeout(() => process.exit(0), 2000).unref();
});
