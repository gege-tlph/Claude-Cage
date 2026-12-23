// What a question about this computer does outside its dialog. On Windows the
// window is told which questions wait and is never asked to come forward; a
// mark on the taskbar or the tray says so (desktop/windows/WaitingQuestions.cs).
// Every end of a question takes it back at once: an answer, the caller giving
// up, the time running out, the lock. macOS and Linux still bring the window
// forward.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const workspace = "/Users/me/Projects/site";
const terminal = (id, title) => ({ id, kind: "claude", workspace, title });

async function open(platform) {
  const told = [], answers = [];
  const workbench = await createWorkbench({
    viewport: { width: 1280, height: 760 },
    async nativeRequest(body) {
      if (["approvalWaiting", "focusWindow"].includes(body?.action)) { told.push(body); return true; }
      return body?.action === "workbenchReady" ? true : null;
    },
    async beforeNavigate(page, state) {
      Object.assign(state.status, { ready: true, vm_running: true, projects: [workspace], environment_directory: workspace });
      state.settings.workspace = workspace;
      state.terminals = [terminal("one", "整理发布说明"), terminal("two", "修复滚动条")];
      await page.addInitScript((platform) => {
        Object.defineProperty(navigator, "platform", { get: () => platform });
        const streams = [];
        window.__streams = streams;
        window.EventSource = class {
          constructor(url) { this.url = url; this.handlers = {}; streams.push(this); }
          addEventListener(name, handler) { (this.handlers[name] ||= []).push(handler); }
          close() { this.closed = true; }
          emit(name, data) { for (const handler of this.handlers[name] || []) handler({ data: JSON.stringify(data) }); }
        };
      }, platform);
      await page.route("**/api/client/approvals/**", async route => {
        const id = route.request().url().split("/").at(-1), { scope } = route.request().postDataJSON();
        answers.push({ id, scope });
        // As the host: every window hears of the end before the answer returns
        // (uiApprovalBroker.respond). It cannot tell a refusal at zero.
        await resolved(id, "answered");
        return route.fulfill({ json: { ok: true } });
      });
    },
  });
  const { page } = workbench;
  page.setDefaultTimeout(10_000);
  const emit = (path, name, data) => page.evaluate(([path, name, data]) => {
    for (const stream of window.__streams.filter(s => !s.closed && s.url.includes(path))) stream.emit(name, data);
  }, [path, name, data]);
  // tabs: which terminal's session asked, where the host knows it.
  const tabs = {};
  const ask = async (id, { tab, seconds = 110, ...extra } = {}) => {
    tabs[id] = tab;
    await emit("/approvals/events", "request", { id, kind: "command", target: "local", project_name: "site", dir: workspace, shell: "zsh", command: "git status --short",
      permissions: ["commands", "files"], timeout_sec: 120, expires_at: Date.now() + seconds * 1000, ...extra });
  };
  const resolved = (id, reason) => emit("/approvals/events", "resolved", { id, reason, ...(tabs[id] && { tab_id: `terminal:${tabs[id]}` }) });
  const front = focused => page.evaluate(focused => { window.cageWindowFocused = focused; window.dispatchEvent(new Event("cage-window-focus")); if (focused) window.dispatchEvent(new Event("focus")); }, focused);
  await page.getByRole("button", { name: "首页", exact: true }).waitFor();
  await page.waitForFunction(() => window.__streams.some(s => !s.closed && s.url.includes("/approvals/events")));
  return { ...workbench, told, answers, emit, ask, resolved, front, dialog: page.getByRole("dialog") };
}

const windows = await open("Win32");
try {
  const { page, state, told, answers, ask, resolved, front, dialog } = windows;
  const waits = async (ids, message) => {
    const until = Date.now() + 2000;
    while (JSON.stringify(told.at(-1)?.ids) !== JSON.stringify(ids)) { assert.ok(Date.now() < until, `${message}: ${JSON.stringify(told.at(-1))}`); await page.waitForTimeout(10); }
  };
  assert.deepEqual(told, [], "the window was told of questions that do not exist");

  // The user is in another program. The window hears of the question once, also
  // while the count of those behind it changes, and shows it.
  await front(false);
  await ask("first", { tab: "one" });
  await dialog.waitFor();
  await waits(["first"], "the window does not know that a question waits");
  await ask("first", { tab: "one", queued: 2 });
  await dialog.getByText("+2", { exact: true }).waitFor();
  assert.equal(told.length, 1, "the window was told again of the same question");
  assert.equal(told[0].still, false);
  // The window lost what the page had said, and asks for it.
  await page.evaluate(() => window.dispatchEvent(new Event("cage-tray-state")));
  for (let wait = 0; told.length < 2 && wait < 100; wait++) await page.waitForTimeout(10);
  assert.deepEqual(told.map(body => body.ids), [["first"], ["first"]], "the page does not say again what waits");
  // Answered: the mark goes at once.
  await dialog.locator(".modal-footer").getByRole("button", { name: /^拒绝/ }).click();
  await waits([], "the mark outlives the answer");
  assert.deepEqual(answers.at(-1), { id: "first", scope: "deny" });
  // The caller gave up: nothing to come back to.
  await ask("canceled", { tab: "one" }); await waits(["canceled"], "a second question");
  await resolved("canceled", "canceled"); await waits([], "the mark outlives a question taken back");

  // Out of time.
  await ask("late", { tab: "one", seconds: 1 }); await waits(["late"], "a third question");
  await waits([], "the mark outlives the time");
  assert.deepEqual(answers.at(-1), { id: "late", scope: "deny" });

  // Without animations the mark comes without the light.
  await page.emulateMedia({ reducedMotion: "reduce" });
  await ask("still"); await waits(["still"], "a question without animations");
  assert.equal(told.at(-1).still, true);
  await page.emulateMedia({ reducedMotion: null });
  // A lock takes the mark along, also when its word about the question is lost.
  state.account.unlocked = false; state.account.require_authentication = true;
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await page.getByRole("region", { name: "解锁 Cage lite", exact: true }).waitFor({ timeout: 20_000 });
  await waits([], "the mark stays under the lock");
  assert.equal(told.some(body => body.action === "focusWindow"), false, "the window was asked to come forward");
  assert.deepEqual(windows.errors, []);
} finally { await windows.browser.close(); }

const mac = await open("MacIntel");
try {
  const { page, told, ask, resolved, dialog } = mac;
  await ask("mac"); await dialog.waitFor();
  await ask("mac", { queued: 1 });
  await resolved("mac", "answered"); await dialog.waitFor({ state: "hidden" });
  await page.waitForTimeout(100);
  assert.deepEqual(told.map(body => body.action), ["focusWindow"], "the macOS window is not brought forward once");
  assert.deepEqual(mac.errors, []);
} finally { await mac.browser.close(); }
console.log("approval waiting smoke passed");
