import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { barNetwork, createTray, environmentState, gateState, setupState, trayNetwork } from "./tray-state.mjs";

const nothing = { environment: "unknown", status: "", network: "", outage: false, workbench: false };
function fixture() {
  const sent = [], queue = [];
  const tray = createTray((state) => sent.push(state), (run) => queue.push(run));
  return { tray, sent, flush: () => { while (queue.length) queue.shift()(); } };
}

test("a page that goes takes its tray state back", () => {
  const { tray, sent, flush } = fixture();
  const leave = tray.hold({ environment: "running", status: "运行中", network: "外网已放行", workbench: true });
  flush();
  leave();
  flush();
  assert.deepEqual(sent, [{ ...nothing, environment: "running", status: "运行中", network: "外网已放行", workbench: true }, nothing]);
});

test("one page following another is one report, with nothing left of the first", () => {
  const { tray, sent, flush } = fixture();
  const leave = tray.hold({ environment: "running", network: "外网已放行", workbench: true });
  flush();
  leave();
  const leaveLock = tray.hold({ status: "已锁定" });
  flush();
  assert.deepEqual(sent.at(-1), { ...nothing, status: "已锁定" });
  assert.equal(sent.length, 2);
  // The order does not matter: the page that came last speaks.
  tray.hold({ environment: "stopped", workbench: true });
  leaveLock();
  leaveLock();
  flush();
  assert.deepEqual(sent.at(-1), { ...nothing, environment: "stopped", workbench: true });
  assert.equal(sent.length, 3);
});

test("the tray is told a state once, and again when the window asks", () => {
  const { tray, sent, flush } = fixture();
  tray.repeat();
  flush();
  assert.deepEqual(sent, [nothing], "asked before any page is up, nothing is known");
  const leave = tray.hold({ environment: "stopped" });
  flush();
  leave();
  tray.hold({ environment: "stopped" });
  flush();
  assert.equal(sent.length, 2);
  tray.repeat();
  flush();
  assert.deepEqual(sent.slice(1), [{ ...nothing, environment: "stopped" }, { ...nothing, environment: "stopped" }]);
});

test("the pages tell every shell that has a tray, and no other", () => {
  const page = readFileSync(new URL("./tray-page.js", import.meta.url), "utf8");
  const [, asked] = page.match(/if \(\((.+?)\) && nativeAvailable\(\)\) native\("trayState", state\)/);
  const told = asked.split(" || ").map((name) => ({ isWindows: "windows", isMac: "macos", isLinux: "linux" })[name]);
  const { unsupported } = JSON.parse(readFileSync(new URL("../../desktop/native-actions.json", import.meta.url), "utf8"));
  assert.deepEqual(told.sort(), ["linux", "macos", "windows"].filter((platform) => !unsupported.trayState[platform]));
});

const state = (value, options) => environmentState(value, options);
const running = (kind) => ({ running: true, kind });

test("a stopped environment is only named when its status was read", () => {
  assert.deepEqual(state(null), { environment: "unknown", status: "" });
  assert.deepEqual(state({ vm_running: false, job: { running: false } }), { environment: "stopped", status: "已停止" });
  assert.deepEqual(state({ vm_running: false }, { disconnected: true }), { environment: "error", status: "连接中断" });
  assert.deepEqual(state({ vm_running: true, ready: true }, { disconnected: true }), { environment: "error", status: "连接中断" });
  assert.deepEqual(state(null, { disconnected: true }), { environment: "error", status: "连接中断" });
});

test("only a job that starts the environment is shown as starting it", () => {
  for (const kind of ["start", "restart", "rebuild", "setup", "guest-install", "restore", "resources"])
    assert.deepEqual(state({ vm_running: false, job: running(kind) }), { environment: "starting", status: "启动中" }, kind);
  for (const kind of ["restore", "resources"]) {
    assert.deepEqual(state({ vm_running: true, ready: true, job: running(kind) }), { environment: "busy", status: "应用中" }, kind + " before it stops the environment");
    assert.deepEqual(state({ vm_running: false, job: { ...running(kind), running: false, error: "失败" } }), { environment: "stopped", status: "已停止" }, kind + " failed");
  }
  for (const kind of ["proxy", "proxy-update", "proxy-network", "storage", "storage-recovery", "settings", "project", "device-reset", "account-delete", ""])
    assert.deepEqual(state({ vm_running: false, job: running(kind) }), { environment: "busy", status: "应用中" }, kind);
  assert.deepEqual(state({ vm_running: false, job: running("safety") }), { environment: "busy", status: "检查中" });
  assert.deepEqual(state({ vm_running: true, job: running("start") }), { environment: "busy", status: "应用中" });
  assert.deepEqual(state({ vm_running: true, job: running("start") }, { networkMode: "checking" }), { environment: "busy", status: "检查中" });
  assert.deepEqual(state({ vm_running: true, ready: true, job: running("stop") }, { networkMode: "checking" }), { environment: "stopping", status: "停止中" });
  assert.deepEqual(state({ vm_running: false, job: { running: false, kind: "start", error: "失败" } }), { environment: "stopped", status: "已停止" });
});

test("a Claude Desktop install, update or opening leaves the environment as it is", () => {
  for (const kind of ["claude-desktop-install", "claude-desktop-update", "claude-desktop-start"]) {
    assert.deepEqual(state({ vm_running: true, ready: true, job: running(kind) }, { networkMode: "open" }), { environment: "running", status: "运行中" }, kind);
    assert.deepEqual(state({ vm_running: true, job: running(kind) }), { environment: "running", status: "浏览器待恢复" }, kind);
  }
  assert.deepEqual(state({ vm_running: true, ready: true, job: running("claude-desktop-stop") }, { networkMode: "open" }), { environment: "busy", status: "应用中" });
});

test("a running environment is named as the sidebar names it", () => {
  const up = { vm_running: true, ready: true };
  assert.deepEqual(state(up, { networkMode: "open" }), { environment: "running", status: "运行中" });
  assert.deepEqual(state(up, { networkMode: "closed" }), { environment: "running", status: "离线可用" });
  assert.deepEqual(state(up, { networkMode: "paused" }), { environment: "running", status: "外网已暂停" });
  // Resumed: 检查中 before its job shows, as while the job runs.
  assert.deepEqual(state(up, { networkMode: "checking" }), { environment: "busy", status: "检查中" });
  assert.deepEqual(state({ ...up, job: running("safety") }, { networkMode: "checking" }), { environment: "busy", status: "检查中" });
  // Another operation while the network is paused has its own name.
  assert.deepEqual(state({ ...up, job: running("proxy-update") }, { networkMode: "paused" }), { environment: "busy", status: "应用中" });
  assert.deepEqual(state({ ...up, job: running("stop") }, { networkMode: "paused" }), { environment: "stopping", status: "停止中" });
  assert.deepEqual(state({ vm_running: true }, { networkMode: "paused" }), { environment: "running", status: "浏览器待恢复" });
  assert.deepEqual(state({ vm_running: true }), { environment: "running", status: "浏览器待恢复" });
  assert.deepEqual(state({ vm_running: true, environment_update_required: true }), { environment: "running", status: "环境待更新" });
  assert.deepEqual(state({ vm_running: false, vm_orphaned: true }), { environment: "running", status: "未完全停止" });
});

test("the tray says the network after the environment, and one name once", () => {
  const network = (label) => ({ label });
  const running = { environment: "running", status: "运行中" };
  assert.equal(trayNetwork(running, network("外网已放行"), true), "外网已放行");
  assert.equal(trayNetwork({ environment: "running", status: "离线可用" }, network("外网已关闭"), true), "外网已关闭");
  assert.equal(trayNetwork({ environment: "running", status: "外网已暂停" }, network("外网已暂停"), true), "");
  assert.equal(trayNetwork(running, network("外网已暂停"), false), "");
  assert.equal(trayNetwork({ environment: "stopped", status: "已停止" }, network("环境已停止"), false), "");
  assert.equal(trayNetwork({ environment: "unknown", status: "" }, network("环境已停止"), undefined), "");
});

test("an outage of the network is the state of a running environment, also while it is checked again", () => {
  const closed = { environment: "running", status: "外网已关闭", outage: true };
  assert.deepEqual(state({ vm_running: true, ready: true }, { networkMode: "closed", outage: true }), closed);
  for (const kind of ["network-recovery", "safety"])
    assert.deepEqual(state({ vm_running: true, ready: true, job: running(kind) }, { networkMode: "checking", outage: true }), closed, kind);
  assert.equal(trayNetwork(closed, { label: "外网已关闭" }, true), "");
  // Without the browser, or the connection, that is said first.
  assert.deepEqual(state({ vm_running: true }, { networkMode: "closed", outage: true }), { environment: "running", status: "浏览器待恢复" });
  assert.deepEqual(state({ vm_running: true, ready: true }, { disconnected: true, outage: true }), { environment: "error", status: "连接中断" });
});

test("the status bar names the network, or the environment that does not run", () => {
  const network = { mode: "stopped", label: "环境已停止" };
  const named = (status, net = network) => barNetwork(status, net, state(status));
  assert.deepEqual(named({ vm_running: true }, { mode: "open", label: "外网已放行" }), { label: "外网已放行", stopped: false });
  assert.deepEqual(named({ vm_running: false }), { label: "环境已停止", stopped: true });
  assert.deepEqual(named({ vm_running: false, job: { kind: "start", running: false, error: "失败" } }), { label: "环境已停止", stopped: true });
  // On the way to a running one, as before; any other job leaves it stopped.
  for (const kind of ["start", "restart", "guest-install", "restore"])
    assert.deepEqual(named({ vm_running: false, job: running(kind) }), { label: "网络检查", stopped: false }, kind);
  for (const kind of ["stop", "proxy", "proxy-update"])
    assert.deepEqual(named({ vm_running: false, job: running(kind) }), { label: "环境已停止", stopped: true }, kind);
  assert.deepEqual(named({ vm_running: false, vm_orphaned: true }), { label: "未完全停止", stopped: true });
  // Out of reach nothing is known of either.
  assert.deepEqual(named({ vm_running: false }, { mode: "unknown", label: "外网状态待确认" }), { label: "外网状态待确认", stopped: false });
});

test("the lock screen and first run name themselves", () => {
  const account = { exists: true, unlocked: true };
  assert.equal(gateState({ account }), null);
  assert.equal(gateState({ account, disconnected: true }), null, "the workbench names its own connection");
  assert.deepEqual(gateState({ account: { exists: true } }), { status: "已锁定" });
  assert.deepEqual(gateState({ account: { exists: false } }), { status: "首次设置" });
  assert.deepEqual(gateState({ account, ferrySetup: true }), { status: "首次设置" });
  assert.deepEqual(gateState({ account, recoveryKey: true }), { status: "" });
  assert.deepEqual(gateState({ account: null }), { status: "" });
  assert.deepEqual(gateState({ account: null, disconnected: true }), { environment: "error", status: "连接失败" });
  assert.deepEqual(gateState({ account: { exists: true }, disconnected: true }), { environment: "error", status: "连接中断" });
});

test("first run names a lost connection as the icon shows it", () => {
  assert.deepEqual(setupState(), { environment: "unknown", status: "首次设置" });
  assert.deepEqual(setupState({ busy: true }), { environment: "busy", status: "首次设置" });
  for (const busy of [false, true])
    assert.deepEqual(setupState({ disconnected: true, busy }), { environment: "error", status: "连接中断" });
  // Nothing else names the state of that page.
  const page = readFileSync(new URL("./initialization.jsx", import.meta.url), "utf8");
  assert.match(page, /useTrayState\(setupState\(\{ disconnected: Boolean\(connectionError\), busy \}\)\);/);
});

test("every state a page gives the tray has an English name", () => {
  const english = JSON.parse(readFileSync(new URL("./locales/en.json", import.meta.url), "utf8"));
  const names = new Set();
  for (const file of ["tray-state.mjs", "main.jsx", "initialization.jsx", "remote-hosts.jsx", "diagnostics.jsx"]) {
    const source = readFileSync(new URL(`./${file}`, import.meta.url), "utf8");
    const part = file === "tray-state.mjs" ? source : [...source.matchAll(/(?:useTrayState\(|<TrayPage )[\s\S]*?(?:\);|\/>)/g)].map(([text]) => text).join("\n");
    for (const [, name] of part.matchAll(/"([^"\n]*\p{Script=Han}[^"\n]*)"/gu)) names.add(name);
  }
  assert.ok(names.has("已锁定") && names.has("界面异常") && names.has("未连接") && names.has("首次设置"), [...names].join());
  assert.deepEqual([...names].filter((name) => !english[name]), []);
});
