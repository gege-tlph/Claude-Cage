import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { formatMessage } from "./message-catalog.mjs";
import { checkedNetwork, checkNamed, checkRequest, followCheck, pausedTime, promptPage, promptState, promptTools, untilTomorrow, workingLabel } from "./network-pause.mjs";
import { networkState } from "./safety-state.mjs";

const en = JSON.parse(readFileSync(new URL("./locales/en.json", import.meta.url), "utf8"));
const chinese = (source, ...values) => formatMessage(source, ...values);
const english = (source, ...values) => {
  assert.ok(Object.hasOwn(en, source), source);
  return formatMessage(en[source], ...values);
};
// This computer's clock: December 23, 2026, 16:00.
const now = new Date(2026, 11, 23, 16, 0).getTime();
const at = (...parts) => new Date(...parts).toISOString();
// Intl puts a narrow no-break space before AM and PM.
const said = (text) => text.replace(/\s/g, " ");
const zh = (value, options) => said(pausedTime(value, { now, tr: chinese, ...options }));
const us = (value, options) => said(pausedTime(value, { now, tr: english, language: "en", ...options }));

test("the time of a pause: today, yesterday, a date before that", () => {
  assert.equal(zh(at(2026, 11, 23, 15, 20)), "15:20");
  assert.equal(zh(at(2026, 11, 23, 0, 0)), "00:00");
  assert.equal(zh(at(2026, 11, 22, 23, 59, 59)), "昨天 23:59");
  assert.equal(zh(at(2026, 11, 22, 0, 0)), "昨天 00:00");
  assert.equal(zh(at(2026, 11, 21, 15, 20)), "12月21日 15:20");
  assert.equal(us(at(2026, 11, 23, 15, 20)), "15:20");
  assert.equal(us(at(2026, 11, 22, 15, 20)), "yesterday 15:20");
  assert.equal(us(at(2026, 11, 21, 15, 20)), "Dec 21 15:20");
  // Minutes after midnight, the evening before is yesterday, over a new year too.
  assert.equal(pausedTime(at(2026, 11, 31, 23, 50), { now: new Date(2027, 0, 1, 0, 5).getTime(), tr: chinese }), "昨天 23:50");
  assert.equal(pausedTime(at(2026, 11, 30, 23, 50), { now: new Date(2027, 0, 1, 0, 5).getTime(), tr: chinese }), "12月30日 23:50");
});

test("the time follows the 12-hour setting as the status bar's clock does", () => {
  assert.equal(zh(at(2026, 11, 23, 15, 20), { clock12Hour: true }), "03:20 PM");
  assert.equal(zh(at(2026, 11, 23, 0, 5), { clock12Hour: true }), "12:05 AM");
  assert.equal(zh(at(2026, 11, 22, 12, 0), { clock12Hour: true }), "昨天 12:00 PM");
  assert.equal(us(at(2026, 11, 21, 9, 5), { clock12Hour: true }), "Dec 21 09:05 AM");
});

test("a time that is missing, unreadable or still to come is not said", () => {
  for (const value of [undefined, null, "", "yesterday", "2026-13-40T99:00:00Z", {}, "0001-01-01T00:00:00Z"]) assert.equal(zh(value), "", String(value));
  assert.equal(zh(at(2026, 11, 23, 18, 0)), "");
  assert.equal(zh(at(2027, 0, 5, 9, 0)), "");
  // A host clock a little ahead, across midnight too.
  assert.equal(zh(at(2026, 11, 23, 16, 1)), "16:01");
  assert.equal(pausedTime(at(2026, 11, 24, 0, 1), { now: new Date(2026, 11, 23, 23, 59).getTime(), tr: chinese }), "00:01");
});

test("the text is due again at the day's end", () => {
  assert.equal(untilTomorrow(new Date(2026, 11, 23, 23, 59, 0).getTime()), 60000);
  assert.equal(untilTomorrow(new Date(2026, 11, 31, 23, 0).getTime()), 3600000);
  assert.ok(untilTomorrow(new Date(2026, 11, 23, 23, 59, 59, 999).getTime()) >= 1000);
});

test("a check runs in place, or restarts a running environment after a question", () => {
  const gate = { mode: "closed" };
  assert.deepEqual(checkRequest({ ready: true, vm_running: true, safety: { gate } }), { path: "/safety/check", confirm: null });
  const unready = checkRequest({ ready: false, vm_running: true, safety: { gate } });
  assert.equal(unready.path, "/start");
  assert.equal(unready.confirm.title, "重启并检查");
  assert.equal(checkRequest({ ready: true, vm_running: true, safety: {} }).confirm.title, "重启环境并加载检测组件？");
  assert.deepEqual(checkRequest({ ready: false, vm_running: false }), { path: "/start", confirm: null });
});

const later = new Date(Date.now() + 60000).toISOString();
const live = (mode, change = {}) => ({ vm_running: true, ready: true, job: { id: "", running: false }, safety: { gate: { mode, until: later } }, ...change });
const safety = (running, change = {}) => ({ id: "s-1", kind: "safety", running, ...change });
const follow = (state, status) => followCheck({ active: false, seen: false, id: "", paused: false, ...state }, status, networkState(status));

test("a sent check is followed from the first status that has it to its end", () => {
  const sent = { active: true, paused: true, id: "s-1" };
  // Statuses read before the backend took it say nothing, whatever ran last.
  assert.equal(follow(sent, live("closed", { network_paused: true })), "");
  assert.equal(follow(sent, live("closed", { network_paused: true, job: safety(false, { id: "s-0" }) })), "");
  assert.equal(follow(sent, live("closed", { job: safety(true) })), "seen");
  assert.equal(follow(sent, live("checking", { job: safety(true) })), "seen");
  const seen = { ...sent, seen: true };
  assert.equal(follow(seen, live("open", { job: safety(false) })), "passed");
  assert.equal(follow(seen, live("closed", { job: safety(false, { error: "超时" }) })), "ended");
  assert.equal(follow(seen, live("closed", { network_paused: true, job: safety(false, { canceled: true }) })), "ended");
  // Over before any status had it running, or replaced by another job.
  assert.equal(follow(sent, live("open", { job: safety(false) })), "passed");
  assert.equal(follow(seen, live("open", { job: { id: "p-1", kind: "proxy-update", running: true } })), "passed");
  // A stop, a backend that came back without its jobs, a start in its place.
  assert.equal(follow(seen, { vm_running: false, job: { id: "x", kind: "stop", running: false } }), "ended");
  assert.equal(follow(seen, live("closed", { job: { id: "", running: false } })), "ended");
  assert.equal(follow({ ...sent, id: "b-1" }, live("closed", { job: { id: "b-1", kind: "start", running: true } })), "ended");
});

test("a check sent elsewhere is followed only when it ends a pause", () => {
  assert.equal(follow({ paused: true }, live("closed", { job: safety(true) })), "begin");
  assert.equal(follow({ paused: false }, live("closed", { job: safety(true) })), "");
  assert.equal(follow({ paused: true }, live("closed", { network_paused: true, job: safety(true) })), "");
  assert.equal(follow({ paused: true }, live("closed", { job: { id: "p", kind: "proxy", running: true } })), "");
  assert.equal(follow({ paused: true }, live("open")), "");
});

test("the resumed network reads as checking until it is open", () => {
  const pause = networkState(live("closed", { network_paused: true }));
  assert.deepEqual(checkedNetwork(pause, true), { mode: "checking", label: "正在检查" });
  assert.deepEqual(checkedNetwork({ mode: "closed", label: "外网已关闭" }, true), { mode: "checking", label: "正在检查" });
  for (const network of [{ mode: "open", label: "外网已放行" }, { mode: "unknown", label: "外网状态待确认" }, { mode: "stopped", label: "环境已停止" }])
    assert.equal(checkedNetwork(network, true), network);
  assert.equal(checkedNetwork(pause, false), pause);
});

test("an address waits for the check, the job and the reload, and opens only on an open network", () => {
  const state = (status, checking) => promptState({ status, network: networkState(status), checking });
  assert.equal(state(live("closed", { network_paused: true })), "paused");
  assert.equal(state(live("closed", { network_paused: true, job: { id: "u", kind: "proxy-update", running: true } })), "paused");
  assert.equal(state(live("closed", { network_paused: true }), true), "checking");
  assert.equal(state(live("closed", { job: safety(true) })), "checking");
  assert.equal(state(live("open", { job: safety(true) })), "checking");
  assert.equal(state(live("open", { browser_reloading: true })), "checking");
  assert.equal(state(live("open")), "passed");
  assert.equal(state(live("open", { job: { id: "d", kind: "claude-desktop-install", running: true } })), "passed");
  assert.equal(state(live("closed", { job: safety(false, { error: "超时" }) })), "failed");
  assert.equal(state(live("closed")), "closed");
  assert.equal(state(live("closed", { job: { id: "d", kind: "claude-desktop-start", running: false, error: "x" } })), "closed");
  assert.equal(promptState({ status: live("open"), network: { mode: "unknown" } }), "closed");
});

test("a repair is work to its end: its jobs, the time between them and its check", () => {
  const state = (status, repairing = true) => promptState({ status, network: networkState(status), repairing });
  const failed = live("closed", { job: safety(false, { error: "代理隧道验证失败" }) });
  // Its button on the failure card works until the first job is in the status.
  assert.equal(state(failed), "failed");
  assert.equal(state(live("closed", { job: { id: "p-1", kind: "proxy", running: true } })), "working");
  assert.equal(state(live("checking", { job: { id: "p-1", kind: "proxy", running: true } })), "checking");
  // 设置已应用, and the check not yet there.
  assert.equal(state(live("closed", { job: { id: "e-1", kind: "settings", running: false } })), "checking");
  assert.equal(state(live("closed", { job: { id: "e-1", kind: "settings", running: false } }), false), "closed");
  assert.equal(state(live("open", { job: { id: "p-1", kind: "proxy", running: false } })), "passed");
  assert.equal(state(live("closed", { job: { id: "p-1", kind: "proxy", running: false, error: "超时" } })), "failed");
  // A job of another window is work as well, a page's own is not.
  assert.equal(state(live("closed", { job: { id: "u", kind: "proxy-update", running: true } }), false), "working");
  assert.equal(state(live("closed", { job: { id: "d", kind: "claude-desktop-install", running: true } }), false), "closed");
  for (const kind of ["proxy", "settings", "proxy-update", "proxy-network", "stop", "resources"])
    assert.ok(Object.hasOwn(en, workingLabel({ kind })), kind);
});

test("the prompt's card keeps the suggested tool first and always offers the check", () => {
  assert.deepEqual(promptTools(["reapply", "checklist", "diagnostics"]), ["reapply", "recheck", "checklist", "diagnostics"]);
  assert.deepEqual(promptTools(["settings:dns", "recheck"]), ["settings:dns", "recheck"]);
  assert.deepEqual(promptTools(["recheck", "settings:network"]), ["recheck", "settings:network"]);
  assert.deepEqual(promptTools(), ["recheck"]);
});

test("an address stays with its page, also when a restart gave that a new id", () => {
  const prompt = { id: "a", known: ["a", "b"] };
  const page = (change = {}) => promptPage(prompt, { here: true, tabs: ["a", "b"], shown: ["a"], read: true, status: live("closed"), ...change });
  assert.equal(page(), "a");
  assert.equal(page({ shown: ["b", "a"] }), "a");
  assert.equal(page({ shown: ["b"] }), "", "another tab");
  assert.equal(page({ here: false }), "", "another page");
  assert.equal(page({ tabs: ["b"], shown: ["b"] }), "", "closed");
  // Down and up again: the old list says nothing until the new one is read.
  const starting = { vm_running: false, ready: false, job: { id: "s-1", kind: "start", running: true } };
  assert.equal(page({ read: false, status: starting }), "a");
  assert.equal(page({ read: false, status: live("open") }), "a");
  assert.equal(page({ tabs: ["n1", "n2"], shown: ["n1"] }), "n1");
  assert.equal(page({ tabs: [], shown: [] }), "a");
  // Stopped, or not started again; between the two jobs of a restart it waits.
  const stopped = { vm_running: false, ready: false, job: { id: "x", kind: "stop", running: false } };
  const stopping = { ...live("closed"), job: { id: "x", kind: "stop", running: true } };
  for (const status of [stopped, stopping, { ...stopped, job: { id: "s-1", kind: "start", running: false, error: "超时" } }]) {
    assert.equal(page({ read: false, status }), "");
    assert.equal(page({ read: false, status, waits: true }), "a");
  }
});

test("a refused check reads as the button that asked for it", () => {
  const ready = { ready: true, vm_running: true, safety: { gate: { mode: "closed" } } };
  for (const [status, network, name] of [
    [ready, { mode: "closed", paused: true }, "恢复外网"],
    // Also where the environment restarts for it.
    [{ ...ready, ready: false }, { mode: "closed", paused: true }, "恢复外网"],
    [ready, { mode: "open" }, "暂停外网并重检"],
    [ready, { mode: "closed" }, "重新检测"],
    [{ ...ready, ready: false }, { mode: "closed" }, "重启并检查"],
    [{ ...ready, safety: {} }, { mode: "unknown" }, "重启并检查"],
    [{ vm_running: false }, { mode: "closed" }, "启动并检查"],
    [null, { mode: "unknown" }, "启动并检查"],
  ]) assert.deepEqual(checkNamed(status, network), { name, failed: `${name}失败，原因是{0}` });
});
