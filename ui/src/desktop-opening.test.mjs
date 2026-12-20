import assert from "node:assert/strict";
import test from "node:test";
import {
  anyOpening, beginOpening, catalogWindow, catalogWithOpenings, endOpening, failOpening, isAccountBrowser, isProvisional,
  keepsPane, moveOpening, openingAttempt, panesAfterClose, provisionalID, windowState,
} from "./desktop-opening.mjs";
import { reconcileAccountDesktopPanes } from "./account-desktop-state.mjs";

const id = "a".repeat(24), other = "b".repeat(24);
const stopped = { id, number: 1, label: "工作", browser_profile: true, browser_standalone: true, running: false };
const browsing = { ...stopped, running: true, browser_only: true };
const desktop = { id: other, number: 2, label: "实验室", running: false };
const failure = { lead: "打开账号浏览器失败", reason: "原因未识别", next: "重新打开" };
const open = (kind, account, rest = {}) => beginOpening({}, account.id, { kind, account, ...rest });

test("a window waits under the veil, then shows its picture or its failure there", () => {
  const opening = open("browser", stopped);
  assert.deepEqual(windowState(stopped, opening[id]), { show: "waiting", card: false, browser: true });
  assert.deepEqual(windowState(browsing, opening[id]), { show: "screen", card: false, browser: true });
  const failed = failOpening(opening, id, failure);
  assert.deepEqual(windowState(stopped, failed[id]), { show: "failed", card: false, browser: true });
  // The picture still runs: the card stays off it.
  assert.deepEqual(windowState(browsing, failed[id]), { show: "screen", card: true, browser: true });
  // 重新打开 puts the card away and waits again.
  const again = beginOpening(failed, id, { kind: "browser", account: stopped });
  assert.deepEqual(windowState(stopped, again[id]), { show: "waiting", card: false, browser: true });
  assert.equal(again[id].failure, null);
  // 关闭 leaves 未启动, of the browser where the display has no Desktop.
  assert.deepEqual(windowState(stopped, undefined), { show: "stopped", card: false, browser: true });
  assert.deepEqual(windowState(desktop, undefined), { show: "stopped", card: false, browser: false });
  // Without the environment nothing runs, whatever the catalog last said.
  assert.equal(windowState(browsing, undefined, false).show, "stopped");
});

test("a Desktop started on a display that runs the browser takes its place at once", () => {
  const opening = open("desktop", browsing);
  assert.deepEqual(windowState(browsing, opening[id]), { show: "waiting", card: false, browser: false });
  assert.equal(isAccountBrowser(browsing, opening[id]), false);
  // It did not start: the browser still runs, with the card at the top.
  const failed = failOpening(opening, id, failure);
  assert.deepEqual(windowState(browsing, failed[id]), { show: "screen", card: true, browser: false });
  assert.equal(isAccountBrowser(browsing, failed[id]), true);
  assert.deepEqual(windowState(stopped, failed[id]), { show: "failed", card: false, browser: false });
});

test("a row is the browser's while it opens, runs or did not open", () => {
  assert.equal(isAccountBrowser(stopped), false);
  assert.equal(isAccountBrowser(browsing), true);
  assert.equal(isAccountBrowser({ ...desktop, running: true }), false);
  assert.equal(isAccountBrowser({ ...desktop, running: true, browser_only: true }), true);
  const opening = open("browser", stopped);
  assert.equal(isAccountBrowser(stopped, opening[id]), true);
  assert.equal(isAccountBrowser(stopped, failOpening(opening, id, failure)[id]), true);
  // Its Desktop runs, so the browser was refused: the row stays the Desktop's.
  assert.equal(isAccountBrowser({ ...desktop, running: true }, { kind: "browser", phase: "failed" }), false);
  assert.equal(isAccountBrowser({ id: "default", running: true }, { kind: "browser", phase: "opening" }), false);
});

test("what ends late changes nothing", () => {
  let openings = open("browser", stopped);
  const first = openingAttempt(openings, id);
  openings = beginOpening(openings, id, { kind: "browser", account: stopped });
  const second = openingAttempt(openings, id);
  assert.notEqual(first, second);
  assert.equal(failOpening(openings, id, failure, first), openings);
  assert.equal(endOpening(openings, id, first), openings);
  assert.deepEqual(endOpening(openings, id, second), {});
  // The environment stopped meanwhile.
  assert.deepEqual(failOpening({}, id, failure, second), {});
  assert.equal(anyOpening(openings), true);
  assert.equal(anyOpening(failOpening(openings, id, failure)), false);
  assert.equal(anyOpening({}), false);
});

test("a window keeps the page it came from through every new try", () => {
  const back = { home: false, desktopOpen: false, managementPage: "claude-accounts", panes: [] };
  let openings = failOpening(open("browser", stopped, { back }), id, failure);
  openings = beginOpening(openings, id, { kind: "browser", account: stopped, back: { home: false, desktopOpen: true, managementPage: "", panes: [stopped] } });
  assert.equal(openings[id].back, back);
});

test("关闭 puts back what the page had; a window that is not shown changes no page", () => {
  const split = [{ id: "default" }, desktop];
  assert.deepEqual(panesAfterClose([stopped], id, { panes: split }), split);
  assert.deepEqual(panesAfterClose([stopped], id, { panes: [] }), []);
  assert.deepEqual(panesAfterClose([stopped], id, null), []);
  assert.equal(panesAfterClose(split, id, { panes: [] }), split);
  // A window without a display that is gone is no page to go back to.
  const gone = { id: provisionalID(7) };
  assert.deepEqual(panesAfterClose([stopped], id, { panes: [gone] }), []);
  assert.deepEqual(panesAfterClose([stopped], id, { panes: [gone] }, { [gone.id]: {} }), [gone]);
});

test("a window without a display has its row and page until the controller names it", () => {
  const first = provisionalID(1);
  assert.equal(isProvisional(first), true);
  assert.equal(isProvisional(id), false);
  const account = { id: first, number: 3, label: "新" };
  let openings = beginOpening({}, first, { kind: "desktop", account });
  const catalog = { supported: true, instances: [{ id: "default" }, stopped] };
  assert.equal(catalogWithOpenings(catalog, {}), catalog);
  assert.deepEqual(catalogWithOpenings(catalog, openings).instances.at(-1), { ...account, running: false, browser_standalone: false });
  // A refresh in between keeps its pane.
  assert.deepEqual(reconcileAccountDesktopPanes([account], catalog, true, keepsPane(openings)), [account]);
  assert.deepEqual(reconcileAccountDesktopPanes([account], catalog, true), []);
  openings = moveOpening(openings, first, desktop);
  assert.deepEqual(Object.keys(openings), [other]);
  assert.equal(openings[other].account, desktop);
  assert.equal(openings[other].phase, "opening");
  // The Desktop of a display that had a browser only has a Desktop's row.
  const shown = catalogWithOpenings(catalog, open("desktop", stopped)).instances.find((item) => item.id === id);
  assert.equal(shown.browser_standalone, false);
  const running = { ...catalog, instances: [browsing] };
  assert.equal(catalogWithOpenings(running, failOpening(open("desktop", browsing), id, failure)).instances[0].browser_standalone, true);
});

test("a failure is shown on the window of the account it names", () => {
  const plain = { id: "f".repeat(24), label: "普通终端", terminal_browser: true, browser_profile: true, browser_standalone: true };
  const catalog = { instances: [{ id: "default", number: 2 }, stopped, desktop, plain] };
  assert.equal(catalogWindow(catalog, { number: 1, label: "工作" }), stopped);
  assert.equal(catalogWindow(catalog, { label: "普通终端" }), plain);
  assert.equal(catalogWindow(catalog, { number: 2, label: "实验室" }), undefined);
  assert.equal(catalogWindow(catalog, undefined), undefined);
  // The 普通终端 account's two browsers: its own exit's is the one named by number.
  const own = { ...stopped, id: "d".repeat(24), number: 4 };
  assert.equal(catalogWindow({ instances: [{ ...plain, number: 4 }, own] }, { number: 4 }), own);
  assert.equal(catalogWindow({ instances: [{ ...plain, number: 4 }] }, { number: 4 })?.id, plain.id);
});
