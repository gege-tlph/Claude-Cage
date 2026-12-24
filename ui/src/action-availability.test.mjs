import assert from "node:assert/strict";
import test from "node:test";
import {
  BROWSER_JOBS, browserJob, canAddProject, canCloseTerminal, canDesktopAction, canManageTerminals, canEditSession, canNewTerminal, canOpenBrowserPage,
  canOpenDesktopPage, canShowDesktop, canOpenEditor, canOpenProject, canOpenSession, canReadSessions, canRecoverBrowser, canRefreshProjectFiles, canRenameDesktop,
  canChangeSettings, canCheckNetwork, canProbeExit, canRestartNow, canSaveName, canStart, canTestLatency, canStop, canSwitchSessionAccount, canUseBrowser, homeAction, projectMenuItems, startRoute,
  tabActions,
} from "./action-availability.mjs";

// The states of the button matrix (notes/tools/button-matrix.mjs), in its order.
const job = kind => ({ id: kind, kind, running: true });
const BASE = { running: true, ready: true, job: { id: "idle", kind: "start", running: false }, connectionLost: false,
  storageRecovery: false, setupProxy: false, guestChoiceReady: true, startRequest: false, orphaned: false };
const STATES = [
  ["idle", {}],
  ["stopped", { running: false, ready: false }],
  ["starting", { running: false, ready: false, job: job("start") }],
  ["checking", { ready: false, job: job("start") }],
  ["not-ready", { ready: false }],
  ["stopping", { job: job("stop") }],
  ["desk-install", { job: job("claude-desktop-install") }],
  ["desk-update", { job: job("claude-desktop-update") }],
  ["desk-open", { job: job("claude-desktop-start") }],
  ["desk-close", { job: job("claude-desktop-stop") }],
  ["inst-open", { job: job("desktop-instance-start") }],
  ["settings", { job: job("settings") }],
  ["env-tools", { job: job("environment-tools") }],
  ["project", { job: job("project") }],
  ["failed", { job: { id: "f-1", kind: "settings", running: false, error: "x" } }],
  ["gate-closed", {}],
  ["conn-lost", { connectionLost: true }],
  ["storage", { storageRecovery: true }],
].map(([name, change]) => [name, { ...BASE, ...change }]);

// expected: ✓ offered, · not, one mark per state above.
const row = (rule, expected) => {
  const marks = [...expected];
  assert.equal(marks.length, STATES.length, "one mark per state");
  STATES.forEach(([name, s], index) => assert.equal(rule(s) ? "✓" : "·", marks[index], name));
};

test("a browser request waits only for jobs that stop or restart the browser, and for ready (B1)", () => {
  //                     idle stop strt chk  nrdy stpg inst upd  open cls  inst set  tool proj fail gate lost stor
  row(canUseBrowser,    "✓·····✓✓✓✓✓··✓✓✓··");
});

test("the browser jobs come from the backend's own stops and restarts", () => {
  for (const kind of ["start", "stop", "restart", "restore", "settings", "environment-update", "environment-tools", "safety",
    "proxy", "proxy-update", "proxy-network", "resources", "storage", "storage-recovery", "guest-install", "rebuild", "account-delete", "device-reset", "device-migration"])
    assert.equal(browserJob(job(kind)), true, kind);
  for (const kind of ["project", "network-recovery", "claude-desktop-install", "claude-desktop-update", "claude-desktop-start",
    "claude-desktop-stop", "desktop-instance-start", "desktop-instance-browser", "tailscale-install", ""])
    assert.equal(browserJob(job(kind)), false, kind);
  assert.equal(browserJob({ kind: "start", running: false }), false, "an ended job");
  assert.equal(new Set(BROWSER_JOBS).size, BROWSER_JOBS.length);
});

test("新建终端 needs the environment running and the lock, from every entry point", () => {
  row(canNewTerminal,   "✓···✓·✓·······✓✓··");
});

test("closing a plain terminal needs only the backend; a Claude Code terminal waits for the lock (B3)", () => {
  row(s => canCloseTerminal(s, { kind: "terminal" }),                                   "✓✓✓✓✓✓✓✓✓✓✓✓✓✓✓✓··");
  row(s => canCloseTerminal(s, { kind: "terminal", cli_session_id: "c", closed: true }), "✓✓✓✓✓✓✓✓✓✓✓✓✓✓✓✓··");
  row(s => canCloseTerminal(s, { kind: "terminal", cli_session_id: "c" }),              "✓✓··✓·✓·······✓✓··");
});

test("the terminals menu needs only the backend", () => {
  row(canManageTerminals, "✓✓✓✓✓✓✓✓✓✓✓✓✓✓✓✓··");
});

test("a session's 置顶 and 重命名 run beside the Claude Desktop install (B5)", () => {
  row(canEditSession,   "✓✓··✓·✓·······✓✓··");
});

test("opening a history session needs the running environment and no job (A6)", () => {
  row(canOpenSession,   "✓···✓·········✓✓··");
  row(canSwitchSessionAccount, "✓✓··✓·········✓✓··");
  row(canReadSessions,  "✓···✓·········✓✓··");
});

test("one stop rule for the status bar and the tray", () => {
  row(canStop,          "✓·✓✓✓·✓✓✓✓✓✓✓✓✓✓··");
  const stopped = STATES.find(([name]) => name === "stopped")[1];
  assert.equal(canStop({ ...stopped, orphaned: true }), true, "an orphaned QEMU");
  assert.equal(canStop({ ...BASE, startRequest: true, job: job("start") }), false, "before the start is seen");
});

test("启动环境 routes as home and the tray always did, the veil now too (A3)", () => {
  const stopped = { ...BASE, running: false, ready: false };
  assert.equal(startRoute(stopped), "start");
  assert.equal(startRoute({ ...stopped, setupProxy: true }), "network");
  assert.equal(startRoute({ ...stopped, setupProxy: true, guestChoiceReady: false }), "network");
  assert.equal(startRoute({ ...stopped, storageRecovery: true }), "project");
  assert.equal(startRoute({ ...stopped, guestChoiceReady: false }), "");
  assert.equal(startRoute({ ...stopped, connectionLost: true }), "");
  assert.equal(startRoute({ ...stopped, job: job("guest-install") }), "");
  assert.equal(startRoute({ ...stopped, startRequest: true, job: job("start") }), "");
  assert.equal(startRoute(BASE), "", "running already");
  assert.equal(canStart(stopped), true);
  assert.equal(canStart({ ...stopped, guestChoiceReady: false }), false);
});

test("恢复浏览器 only when the environment runs without its browser and no job runs", () => {
  row(canRecoverBrowser, "····✓·············");
});

test("立即重启 and 放弃修改 wait for any job", () => {
  row(canRestartNow,    "✓···✓·········✓✓··");
  row(canCheckNetwork,  "✓···✓·········✓✓··");
});

test("the project menu opens always: 置顶 and 外观 stay, the rest by their rule (B2)", () => {
  row(s => projectMenuItems(s).pin && projectMenuItems(s).appearance, "✓✓✓✓✓✓✓✓✓✓✓✓✓✓✓✓✓✓");
  row(s => projectMenuItems(s).rename, "✓✓··✓·✓·······✓✓··");
  row(s => projectMenuItems(s).remove, "✓✓··✓·✓·······✓✓··");
  row(s => projectMenuItems(s).edit,   "✓·····✓·······✓✓··");
  row(s => projectMenuItems(s).editor, "✓·····✓·······✓✓··");
  const shared = projectMenuItems(BASE, { clientShare: true });
  assert.deepEqual([shared.rename, shared.edit, shared.remove, shared.pin, shared.editor], [false, false, false, true, true]);
  row(canOpenEditor,    "✓·····✓·······✓✓··");
  row(canAddProject,    "✓✓··✓·✓·······✓✓··");
  row(canOpenProject,   "✓···✓·✓·······✓✓··");
  row(canRefreshProjectFiles, "✓·····✓✓✓·✓···✓✓··");
});

test("Claude Desktop: the page, its actions, and a rename while stopped (B4)", () => {
  row(canOpenDesktopPage, "✓✓✓✓✓✓✓✓✓✓✓✓✓✓✓✓··");
  row(canDesktopAction,   "✓···✓·········✓✓··");
  // A numbered Desktop's row and 向右拆分 only show it.
  row(canShowDesktop,     "✓✓✓✓✓✓✓✓✓✓✓✓✓✓✓✓··");
  row(canRenameDesktop,   "✓✓··✓·········✓✓··");
});

test("the workbench out of reach offers only what stays on this computer (A7)", () => {
  const lost = { ...BASE, connectionLost: true };
  assert.equal(canOpenBrowserPage(lost), false);
  assert.equal(canOpenBrowserPage({ ...BASE, storageRecovery: true }), false, "every browser request is refused");
  assert.equal(canOpenBrowserPage({ ...BASE, running: false, ready: false }), true, "the page under its veil");
  assert.deepEqual(tabActions(lost, { id: "terminal:1", kind: "terminal" }), { select: true, close: false, pin: true, rename: true, account: false });
  assert.deepEqual(tabActions(lost, { id: "web-1", kind: "web" }), { select: false, close: false, pin: true, rename: true, account: false });
  assert.equal(canSaveName(lost, {}), true, "a browser tab's name");
  assert.equal(canSaveName(lost, { session: true }), false);
});

test("tabActions: one answer for the sidebar, the tab bar, its menu, the keys and the search", () => {
  const install = { ...BASE, job: job("claude-desktop-install") };
  const settings = { ...BASE, job: job("settings") };
  const project = { ...BASE, job: job("project") };
  const lost = { ...BASE, ready: false };
  const web = { id: "web-1", kind: "web" };
  const shell = { id: "terminal:1", kind: "terminal" };
  const claude = { id: "terminal:2", kind: "terminal", cli_session_id: "c" };
  const history = { id: "session:c", kind: "terminal", cli_session_id: "c", historySession: { id: "c" } };
  // A browser tab: switching and closing need the browser (A5, B1).
  assert.deepEqual(tabActions(project, web), { select: true, close: true, pin: true, rename: true, account: false });
  assert.deepEqual(tabActions(settings, web), { select: false, close: false, pin: true, rename: true, account: false });
  assert.deepEqual(tabActions(lost, web), { select: false, close: false, pin: true, rename: true, account: false });
  // A plain terminal: switching to it and closing it stay (B3, B4).
  assert.deepEqual(tabActions(settings, shell), { select: true, close: true, pin: true, rename: true, account: false });
  // A Claude Code terminal: its record waits for the lock, not for the install.
  assert.deepEqual(tabActions(settings, claude), { select: true, close: false, pin: false, rename: false, account: false });
  assert.deepEqual(tabActions(install, claude), { select: true, close: true, pin: true, rename: true, account: false });
  // A history session: opening it needs the running environment and no job.
  assert.deepEqual(tabActions(install, history), { select: false, close: true, pin: true, rename: true, account: false });
  assert.deepEqual(tabActions({ ...BASE, running: false, ready: false }, history), { select: false, close: true, pin: true, rename: true, account: true });
  assert.deepEqual(tabActions(BASE, history), { select: true, close: true, pin: true, rename: true, account: true });
});

test("保存名称 follows what it renames", () => {
  const install = { ...BASE, job: job("claude-desktop-install") };
  const stopped = { ...BASE, running: false, ready: false };
  const settings = { ...BASE, job: job("settings") };
  assert.equal(canSaveName(install, { project: true }), true);
  assert.equal(canSaveName(install, { desktop: true }), false, "a Desktop's record takes the lock exclusively");
  assert.equal(canSaveName(stopped, { desktop: true }), true, "the environment need not run");
  assert.equal(canSaveName(install, { session: true }), true);
  assert.equal(canSaveName(install, { shared: true }), true);
  for (const target of [{ project: true }, { desktop: true }, { session: true }, { shared: true }])
    assert.equal(canSaveName(settings, target), false, JSON.stringify(target));
  assert.equal(canSaveName(settings, {}), true, "a browser tab or a plain terminal");
});

test("the home button names one action and asks its rule", () => {
  const stopped = { ...BASE, running: false, ready: false };
  assert.deepEqual(homeAction(stopped), { kind: "start", enabled: true });
  assert.deepEqual(homeAction({ ...stopped, guestChoiceReady: false }), { kind: "start", enabled: false });
  assert.deepEqual(homeAction({ ...stopped, setupProxy: true, guestChoiceReady: false }), { kind: "network", enabled: true });
  assert.deepEqual(homeAction({ ...stopped, job: job("guest-install") }), { kind: "start", enabled: false });
  assert.deepEqual(homeAction({ ...BASE, ready: false }), { kind: "recover", enabled: true });
  assert.deepEqual(homeAction({ ...BASE, ready: false, job: job("claude-desktop-install") }), { kind: "recover", enabled: false });
  assert.deepEqual(homeAction(BASE), { kind: "project", enabled: true });
  assert.deepEqual(homeAction(BASE, { workspace: "/w" }), { kind: "terminal", enabled: true });
  assert.deepEqual(homeAction({ ...BASE, job: job("claude-desktop-install") }, { workspace: "/w" }), { kind: "terminal", enabled: true });
  assert.deepEqual(homeAction({ ...BASE, job: job("settings") }, { workspace: "/w" }), { kind: "terminal", enabled: false });
  assert.deepEqual(homeAction({ ...BASE, connectionLost: true }, { workspace: "/w" }), { kind: "terminal", enabled: false });
});

test("settings: what 设置 sends waits for any job, the Desktop install too, and for the backend", () => {
  // idle stopped starting checking not-ready stopping desk-install desk-update desk-open desk-close
  // inst-open settings env-tools project failed gate-closed conn-lost storage
  row(canChangeSettings, "✓✓··✓·········✓✓··");
  row(canProbeExit, "✓···✓·········✓✓··");
  row((s) => canTestLatency(s, true), "✓✓··✓·········✓✓··");
  row((s) => canTestLatency(s, false), "··················");
});
