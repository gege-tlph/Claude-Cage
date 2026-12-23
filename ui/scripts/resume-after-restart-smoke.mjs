// After a start the page the start was asked from stays: never the terminal
// that ended with the environment, nor a browser page. An ended terminal
// says so, with the one thing to do next to it: 继续会话 for a Claude Code
// session, 新建终端 for a plain one; pressed once it takes no second press, and
// says why there when it did not work.
import assert from "node:assert/strict";
import { SESSION, run, runCases, workspace } from "./environment-run-fixture.mjs";

const claude = { id: "t1", title: "整理发布说明", kind: "claude", cli_session_id: SESSION };
const shell = { id: "t2", title: "终端" };
const lane = (page) => page.locator(".terminal-lane:not([hidden])");
const note = (page) => lane(page).locator(".terminal-note");
const spins = (page) => note(page).locator(".status-icon[data-state=busy], .spin").count();
// Which page shows, watched all the while: home, a terminal, the browser.
const watch = (page) => page.evaluate(() => {
  window.pages = [];
  window.watching = setInterval(() => {
    const at = document.querySelector(".welcome") ? "home" : document.querySelector(".terminal-lane:not([hidden])") ? "terminal"
      : document.querySelector(".browser-lane:not([hidden])") ? "browser" : "";
    if (at && window.pages.at(-1) !== at) window.pages.push(at);
  }, 30);
});
// Claude Code left in the terminal on screen: its row in the sidebar turns
// into the session's, the terminal stays with its output.
const ends = async (page, env, openTab) => {
  await openTab("t1");
  await lane(page).locator(".xterm-rows").getByText("npm test").waitFor();
  env.leave("t1");
};
const seen = (page) => page.evaluate(() => { clearInterval(window.watching); return window.pages; });

run("stopped in a terminal and started from home: home stays", { running: true, terminals: [claude, shell] }, async ({ page, env, home, shows, openTab, shot }) => {
  await openTab("t1");
  env.begin("stop", "停止环境"); env.stopping();
  await page.waitForTimeout(1300);
  env.disconnect(); env.down(); env.end();
  await shows(home, "home once stopped");
  await watch(page);
  await page.getByRole("button", { name: "启动环境", exact: true }).click();
  await env.whole(page);
  await shows(home.locator(".environment-status-line").getByText("外网已放行"), "the environment back");
  await page.waitForTimeout(3500);
  assert.deepEqual(await seen(page), ["home"], "no other page came up on the way");
  await shot("home-after-start");
});

run("restarted from a terminal: home, not the terminal that ended", { running: true, terminals: [claude] }, async ({ page, env, home, shows, openTab }) => {
  await openTab("t1");
  env.begin("restart", "重启环境"); env.stopping();
  await page.waitForTimeout(1300);
  env.disconnect(); env.down();
  await shows(home, "home while it is down");
  await watch(page);
  await env.whole(page, "restart");
  await shows(home.locator(".environment-status-line").getByText("外网已放行"), "the environment back");
  await page.waitForTimeout(3500);
  assert.deepEqual(await seen(page), ["home"]);
});

run("继续会话 opens the session once and shows it", { running: true, terminals: [claude, { ...shell, closed: true }],
  opens: () => new Promise((resolve) => setTimeout(resolve, 1500)) }, async ({ page, env, shows, openTab, shot }) => {
  await ends(page, env, openTab);
  await shows(note(page).getByText("会话已结束", { exact: true }), "the end");
  assert.equal(await page.getByText("可点击项目右侧的终端图标").count(), 0);
  await shot("ended-session");
  const button = note(page).getByRole("button", { name: "继续会话", exact: true });
  await button.click();
  await button.click();
  await page.waitForTimeout(150);
  assert.equal(await spins(page), 0, "no spinner for what may be quick");
  await page.waitForTimeout(600);
  assert.equal(await spins(page), 1, "the wait shows");
  assert.equal(await page.locator(".workspace-sidebar .session-activity").count(), 0, "in one place");
  await shot("resuming");
  await shows(page.locator('[data-terminal-pane="terminal:term-again-1"]:not([hidden])'), "the session's new terminal");
  assert.equal(env.opened, 1, "opened once");
  assert.equal(await note(page).count(), 0);
  assert.equal(await page.locator('[data-terminal-pane="terminal:t1"]').count(), 0, "the ended one is gone");
});

run("继续会话 that fails says why beside it and can be pressed again", { running: true, terminals: [claude],
  opens: (count) => count === 1 ? "原会话仍在电脑终端运行，请先退出其中的 Claude Code，再接续同一段历史" : "" }, async ({ page, env, shows, openTab, shot }) => {
  await ends(page, env, openTab);
  await note(page).getByRole("button", { name: "继续会话", exact: true }).click();
  await shows(note(page).getByRole("alert").getByText("原会话仍在电脑终端运行"), "the reason");
  await page.waitForTimeout(300);
  assert.equal(await page.locator(".notice, .sidebar-session-open-error").count(), 0, "in one place");
  await shot("resume-failed");
  await note(page).getByRole("button", { name: "继续会话", exact: true }).click();
  await shows(page.locator('[data-terminal-pane="terminal:term-again-2"]:not([hidden])'), "the session's new terminal");
  assert.equal(env.opened, 2);
});

run("继续会话 answered after the user left does not pull them back", { running: true, terminals: [claude],
  opens: () => new Promise((resolve) => setTimeout(resolve, 1500)) }, async ({ page, env, home, shows, openTab }) => {
  await ends(page, env, openTab);
  await note(page).getByRole("button", { name: "继续会话", exact: true }).click();
  await page.waitForTimeout(300);
  await page.getByRole("button", { name: "首页", exact: true }).click();
  await shows(home, "home");
  await page.waitForTimeout(3000);
  assert.equal(env.opened, 1);
  assert.equal(await home.count(), 1, "home stays");
  await shows(page.locator('.workspace-sidebar [data-tab-id="terminal:term-again-1"]'), "the session's terminal in the sidebar");
});

run("新建终端 on an ended plain terminal", { running: true, terminals: [{ ...shell, closed: true }] }, async ({ page, env, shows, openTab, shot }) => {
  await openTab("t2");
  await shows(note(page).getByText("终端已结束", { exact: true }), "the end");
  await shot("ended-shell");
  await note(page).getByRole("button", { name: "新建终端", exact: true }).dblclick();
  await shows(page.locator('[data-terminal-pane="terminal:term-new-1"]:not([hidden])'), "the new terminal");
  await page.waitForTimeout(500);
  assert.deepEqual(env.created, [{ workspace, kind: "shell" }], "one, in the same project");
});

run("新建终端 that fails says why beside it", { running: true, terminals: [{ ...shell, closed: true }], prepare: (page, env) => page.route("**/api/terminals", (route) => {
  if (route.request().method() !== "POST" || env.created) return route.fallback();
  env.created = [];
  return route.fulfill({ status: 409, contentType: "text/plain; charset=utf-8", body: "另一个操作仍在进行，请稍候" });
}) }, async ({ page, shows, openTab }) => {
  await openTab("t2");
  await note(page).getByRole("button", { name: "新建终端", exact: true }).click();
  await shows(note(page).getByRole("alert").getByText("另一个操作仍在进行，请稍候"), "the reason");
  assert.equal(await page.locator(".notice").count(), 0, "in one place");
  await note(page).getByRole("button", { name: "新建终端", exact: true }).click();
  await shows(page.locator('[data-terminal-pane="terminal:term-new-1"]:not([hidden])'), "the new terminal");
});

run("a shell left with exit says so at once", { running: true, terminals: [shell] }, async ({ page, env, shows, openTab }) => {
  await openTab("t2");
  await shows(lane(page).locator(".xterm-rows").getByText("npm test"), "the terminal");
  // The list says so only at its next reading, up to three seconds later.
  await page.waitForResponse("**/api/terminals");
  env.leave("t2");
  await note(page).waitFor({ timeout: 1500 });
  assert.match(await note(page).innerText(), /^终端已结束\s*新建终端$/);
});

await runCases("resume after a restart");
