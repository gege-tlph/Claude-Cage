// The sidebar's terminals menu (项目 › 终端): 清除已结束的终端 and 停止全部终端
// with their counts, the one-sentence confirmation, 本机 Claude 退出后关闭标签,
// and the 本机控制 mark on a terminal a host terminal types into.
//
// Alone it runs against a fake terminals API. Given {origin, cookie,
// workspace} on stdin (TestTerminalOverviewInBrowser), the terminals API goes
// to that real workbench; everything else stays in the fixture.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

let live = null;
if (!process.stdin.isTTY && process.env.CAGE_TERMINAL_SMOKE_STDIN !== "0") {
  let data = "";
  for await (const chunk of process.stdin) data += chunk;
  if (data.trim()) live = JSON.parse(data);
}

// The fake host: the same terminals TestTerminalOverviewInBrowser starts.
const fake = [
  { id: "host", title: "整理发布说明", kind: "claude", host_input: true, host_started: true, claude_running: true, generation: 1 },
  { id: "shell", title: "终端 2", kind: "shell", generation: 2 },
  { id: "login", title: "Claude 账号登录", kind: "claude-login", login_pending: true, generation: 3 },
  { id: "pending", title: "Claude 账号登录", kind: "claude-login", closed: true, login_pending: true, generation: 4 },
  { id: "ended", title: "修复上传弹窗", kind: "shell", closed: true, generation: 5 },
];
let failNext = [];
function fakeAPI(path, body) {
  const find = ({ id, generation }) => fake.find(item => item.id === id && item.generation === generation);
  if (path === "/terminals/dismiss-ended") {
    const dismissed = [], kept = [];
    for (const target of body.terminals) {
      const item = find(target);
      if (!fake.some(other => other.id === target.id)) dismissed.push(target.id);
      else if (!item || !item.closed || item.login_pending) kept.push(target.id);
      else { fake.splice(fake.indexOf(item), 1); dismissed.push(target.id); }
    }
    return { dismissed, kept };
  }
  if (path === "/terminals/stop-running") {
    const stopped = [], skipped = [], failed = [];
    for (const target of body.terminals) {
      const item = find(target);
      if (!item || item.closed || item.stopping) skipped.push(target.id);
      else if (failNext.includes(item.id)) { item.stopping = true; failed.push(item.id); }
      else { Object.assign(item, { closed: true, host_input: false, login_pending: false, claude_running: false }); stopped.push(item.id); }
    }
    failNext = [];
    return { stopped, skipped, failed, wait_seconds: 10 };
  }
  return null;
}

let stops = 0;
let release;
const hold = new Promise(resolve => { release = resolve; });
const workspace = live?.workspace;
const { browser, page, errors, state } = await createWorkbench({
  url: process.env.CAGE_UI_URL || live?.origin || "http://127.0.0.1:5221",
  beforeNavigate: async (page, state) => {
    const project = workspace || state.settings.workspace;
    state.settings.workspace = project;
    Object.assign(state.status, { ready: true, vm_running: true, projects: [project], environment_directory: project });
    await page.route(/\/api\/terminals(?:\/.*)?$/, async route => {
      const request = route.request();
      const { pathname } = new URL(request.url());
      const path = pathname.replace(/^\/api/, "");
      const body = request.postData() ? JSON.parse(request.postData()) : undefined;
      state.requests.push({ path, method: request.method(), body });
      if (path === "/terminals/stop-running") {
        stops++;
        if (stops === 1) return route.fulfill({ status: 503, contentType: "text/plain; charset=utf-8", body: "终端暂时不可用，请重试" });
        if (stops === 2) await hold;
      }
      if (path === "/terminals/auto-dismiss" && !live) {
        state.settings.auto_dismiss_host_terminals = body.on;
        return route.fulfill({ json: { auto_dismiss_host_terminals: body.on } });
      }
      if (!live) {
        if (path === "/terminals" && request.method() === "GET")
          return route.fulfill({ json: fake.map(item => ({ workspace: project, ...item })) });
        const result = fakeAPI(path, body);
        return result ? route.fulfill({ json: result }) : route.fallback();
      }
      const response = await fetch(live.origin + pathname, {
        method: request.method(),
        headers: { Origin: live.origin, Cookie: live.cookie, "Content-Type": "application/json" },
        body: request.postData() || undefined,
      });
      const text = await response.text();
      // The fixture serves the settings: it follows what the real host saved.
      if (path === "/terminals/auto-dismiss" && response.ok) state.settings.auto_dismiss_host_terminals = JSON.parse(text).auto_dismiss_host_terminals;
      await route.fulfill({ status: response.status, contentType: response.headers.get("Content-Type"), body: text });
    });
  },
});

try {
  page.setDefaultTimeout(8000);
  const sidebar = page.locator(".workspace-sidebar");
  const button = sidebar.locator(".sidebar-section-heading").getByRole("button", { name: "终端", exact: true });
  const menu = page.getByRole("menu", { name: "终端" });
  const clear = menu.getByRole("menuitem", { name: /^清除已结束的终端/ });
  const stop = menu.getByRole("menuitem", { name: /^停止全部终端/ });
  const toggle = menu.getByRole("switch", { name: "本机 Claude 退出后关闭标签" });
  const count = item => item.locator(".popup-menu-hint").textContent({ timeout: 1000 }).catch(() => "");
  const open = async () => { if (!(await menu.isVisible())) await button.click(); await menu.waitFor(); };
  const rows = () => sidebar.locator('.sidebar-tab[data-tab-id^="terminal:"]');
  const hostMark = sidebar.getByRole("img", { name: "本机控制" });

  await rows().nth(4).waitFor();
  assert.equal(await hostMark.count(), 1, "the host-controlled terminal carries 本机控制");
  assert.equal(await sidebar.getByText("已结束", { exact: true }).count(), 0, "an ended row stays greyed, without a label");
  assert.equal(await page.locator(".terminal-overview").count(), 0, "no counts stay on the sidebar");

  // The menu floats under the button, one at a time, and a second click closes it.
  await button.click();
  await menu.waitFor();
  assert.equal(await button.getAttribute("aria-expanded"), "true");
  const [anchor, popup] = [await button.boundingBox(), await menu.boundingBox()];
  assert.ok(popup.y >= anchor.y + anchor.height - 1 && Math.abs(popup.x - anchor.x) < 2, `menu under the button: ${JSON.stringify({ anchor, popup })}`);
  assert.equal(await count(clear), "1");
  assert.equal(await count(stop), "3");
  assert.equal(await toggle.isChecked(), false);
  await button.click();
  await menu.waitFor({ state: "hidden" });

  // 清除已结束的终端 removes the ended shell; the login waiting for its terminal stays.
  await open();
  await clear.click();
  await menu.waitFor({ state: "hidden" });
  await rows().nth(3).waitFor();
  assert.equal(await rows().count(), 4);
  await open();
  assert.equal(await clear.isDisabled(), true, "a login waiting for authorization stays protected");
  assert.equal(await count(clear), "");

  // 停止全部终端 asks once, in one sentence; cancelling sends nothing.
  const dialog = page.getByRole("dialog", { name: "停止全部终端？" });
  await stop.click();
  await dialog.waitFor();
  assert.deepEqual(await dialog.locator(".modal-body p").allTextContents(),
    ["3 个终端里正在运行的命令和 Claude Code 会话将结束运行，请确认你的工作已保存。"]);
  await dialog.getByRole("button", { name: "取消" }).click();
  await dialog.waitFor({ state: "hidden" });
  assert.equal(stops, 0, "cancelling must not send a stop request");

  // A refused request stays in the dialog; the retry holds it until it ends.
  await open();
  await stop.click();
  const confirm = dialog.getByRole("button", { name: "停止全部终端", exact: true });
  await confirm.click();
  await dialog.getByRole("alert").filter({ hasText: "终端暂时不可用，请重试" }).waitFor();
  await confirm.click();
  const pending = dialog.getByRole("button", { name: "正在停止…" });
  await pending.waitFor();
  assert.equal(await pending.isDisabled(), true);
  await page.keyboard.press("Enter");
  await page.keyboard.press("Escape");
  assert.equal(await dialog.isVisible(), true);
  const accountRefresh = page.waitForResponse(response => new URL(response.url()).pathname === "/api/claude-accounts");
  release();
  await dialog.waitFor({ state: "hidden" });
  await sidebar.locator(".sidebar-tab.ended").nth(3).waitFor();
  await accountRefresh;
  assert.equal(stops, 2, "one failed request and one confirmed retry");
  assert.equal(await hostMark.count(), 0, "a stopped terminal is no longer host-controlled");
  assert.equal(await rows().count(), 4, "stopped terminals stay listed with their output");

  // Clearing the ended logins does not read the accounts again.
  const accountReads = () => state.requests.filter(request => request.path === "/claude-accounts").length;
  const readsAfterStop = accountReads();
  await open();
  assert.equal(await count(clear), "3");
  assert.equal(await stop.isDisabled(), true);
  await clear.click();
  await rows().nth(1).waitFor({ state: "detached" });
  assert.equal(await rows().count(), 1, "only the login waiting for its terminal stays");
  assert.equal(accountReads(), readsAfterStop, "removing ended logins must not refresh the remaining login again");

  // After a reload both actions have nothing to do.
  await page.waitForLoadState("networkidle");
  await page.reload();
  await rows().first().waitFor();
  await open();
  assert.equal(await stop.isDisabled(), true);
  assert.equal(await clear.isDisabled(), true);

  // The switch saves on its own route and is read back from the settings.
  await toggle.click();
  await page.waitForFunction(() => document.querySelector('.sidebar-terminals-menu input[role="switch"]')?.checked);
  assert.deepEqual(state.requests.filter(request => request.path === "/terminals/auto-dismiss").map(request => request.body), [{ on: true }]);
  assert.equal(state.saves.length, 0, "the switch does not go through 保存设置");
  await page.waitForLoadState("networkidle");
  await page.reload();
  await rows().first().waitFor();
  await open();
  assert.equal(await toggle.isChecked(), true);

  if (!live) {
    // A terminal still closing at the deadline is named, with what was kept.
    fake.push({ id: "slow", title: "长时间构建", kind: "shell", generation: 6 }, { id: "quick", title: "终端 7", kind: "shell", generation: 7 });
    failNext = ["slow"];
    await page.keyboard.press("Escape");
    await rows().nth(2).waitFor();
    await open();
    assert.equal(await count(stop), "2");
    await stop.click();
    await confirm.click();
    await dialog.waitFor({ state: "hidden" });
    await page.locator(".notice").filter({ hasText: "停止全部终端失败，原因是「长时间构建」在 10 秒内没有结束，其余 1 个已停止，标签和输出都已保留。解决建议：稍等它们结束；一直不结束时停止环境。" }).waitFor();
    const slow = page.locator('[data-tab-id="terminal:slow"]');
    assert.equal(await slow.evaluate(node => node.classList.contains("ended")), false, "a terminal still closing is not shown as ended");
    await slow.locator(".session-paused-label", { hasText: "正在结束" }).waitFor();
    // It is not offered to 停止全部终端 again.
    await open();
    assert.equal(await stop.isDisabled(), true);
    assert.equal(await count(stop), "");
  }
  assert.deepEqual(errors, []);
  console.log("Terminals menu: counts, clear, confirmed stop, pending guard, exit switch and 本机控制 passed.");
} finally {
  release();
  await browser.close();
}
