// A reading of the terminal list moves nobody who waits for a terminal
// (src/terminal-succession.mjs): with 继续会话 under an ended one, or its
// session's row in the sidebar, the terminal in front and what it says stay,
// though the list has lost it, until the new one is there. Splits:
// reopen-split-smoke.mjs; 新建终端: new-terminal-in-front-smoke.mjs.
import assert from "node:assert/strict";
import { SESSION, arrangements, early, lane, listRead, panes, run, runCases, wait, watchPanes } from "./environment-run-fixture.mjs";

const claude = { id: "t1", title: "整理发布说明", kind: "claude", cli_session_id: SESSION };
const shell = { id: "t2", title: "终端" };
const note = (page) => lane(page).locator(".terminal-note");
const spins = (page) => note(page).locator(".status-icon[data-state=busy], .spin").count();
// Claude Code left in the terminal on screen.
const ends = async (page, env, openTab) => {
  await openTab("t1");
  await lane(page).locator(".xterm-rows").getByText("npm test").waitFor();
  env.leave("t1");
};
run("继续会话: the ended terminal stays, off the list, until the new one is in its place", { running: true, terminals: [claude, { ...shell, closed: true }], opens: early() }, async ({ page, env, shows, openTab }) => {
  await ends(page, env, openTab);
  await watchPanes(page);
  await note(page).getByRole("button", { name: "继续会话", exact: true }).click();
  await listRead(env, 200);
  await shows(note(page).getByText("会话已结束", { exact: true }), "the end, still");
  assert.equal(await spins(page), 1, "and the wait");
  await shows(page.locator('[data-terminal-pane="terminal:term-again-1"]:not([hidden])'), "the session's new terminal");
  await listRead(env);
  assert.deepEqual(await arrangements(page), ["t1", "term-again-1"], "no other page came up");
  assert.equal(await page.locator('[data-terminal-pane="terminal:t1"]').count(), 0, "the ended one is gone");
});

run("继续会话 that fails: the reason and the button stay, off the list too, until closed", { running: true, terminals: [claude, { ...shell, closed: true }],
  opens: early((count) => count < 3 ? "无法连接项目文件夹" : "") }, async ({ page, env, shows, gone, openTab, shot }) => {
  await ends(page, env, openTab);
  await watchPanes(page);
  const button = note(page).getByRole("button", { name: "继续会话", exact: true });
  await button.click();
  await shows(note(page).getByRole("alert").getByText("无法连接项目文件夹"), "the reason");
  await listRead(env);
  await shows(note(page).getByRole("alert").getByText("无法连接项目文件夹"), "the reason, still");
  await shot("resume-failed-off-the-list");
  await button.click();
  await gone(note(page).getByRole("alert"), "the reason of the time before");
  await shows(note(page).getByRole("alert").getByText("无法连接项目文件夹"), "the reason again");
  assert.deepEqual(await arrangements(page), ["t1"], "no other page came up");
  // Closing it asks the backend for a terminal it no longer has.
  await lane(page).locator(".chrome").getByRole("button", { name: "关闭当前标签", exact: true }).click();
  await gone(page.locator('[data-terminal-pane="terminal:t1"]'), "the closed terminal");
  await listRead(env);
  assert.equal(await page.locator('[data-terminal-pane="terminal:t1"]').count(), 0, "it came back");
  // This environment has no sound, which is another notice.
  assert.deepEqual((await page.locator(".notice").allInnerTexts()).filter((text) => !text.includes("声音")), [], "closing it failed");
});

run("the new terminal is on the list before the answer: it takes the place at once", { running: true, terminals: [claude, { ...shell, closed: true }],
  opens: () => wait(300), listed: async (env) => { await listRead(env, 1500); env.answered = true; } }, async ({ page, env, shows, openTab }) => {
  await ends(page, env, openTab);
  await watchPanes(page);
  await note(page).getByRole("button", { name: "继续会话", exact: true }).click();
  await shows(page.locator('[data-terminal-pane="terminal:term-again-1"]:not([hidden])'), "the session's new terminal");
  assert.ok(!env.answered, "only once the request had answered");
  await listRead(env);
  assert.deepEqual(await arrangements(page), ["t1", "term-again-1"], "no other page came up");
  assert.equal(await page.locator(".workspace-sidebar").getByText("整理发布说明").count(), 1, "one row for the session");
});

run("the session's row in the sidebar opens it in place of its ended terminal", { running: true, terminals: [claude, { ...shell, closed: true }],
  opens: early((count) => count === 1 ? "无法连接项目文件夹" : "") }, async ({ page, env, shows, openTab, shot }) => {
  await ends(page, env, openTab);
  await shows(note(page).getByText("会话已结束", { exact: true }), "the end");
  await watchPanes(page);
  const row = page.locator(".workspace-sidebar").getByText("整理发布说明").first();
  await row.click();
  await shows(page.locator(".sidebar-session-open-error").getByText("无法连接项目文件夹"), "the reason in the sidebar");
  await listRead(env);
  await shot("sidebar-open-failed");
  assert.deepEqual(await arrangements(page), ["t1"], "the ended terminal stays");
  await watchPanes(page);
  await row.click();
  await shows(page.locator('[data-terminal-pane="terminal:term-again-2"]:not([hidden])'), "the session's new terminal");
  await listRead(env);
  assert.deepEqual(await arrangements(page), ["t1", "term-again-2"], "no other page came up");
});

run("a user who goes to another terminal meanwhile stays there", { running: true, terminals: [claude, shell], opens: early() }, async ({ page, env, shows, openTab }) => {
  await ends(page, env, openTab);
  await note(page).getByRole("button", { name: "继续会话", exact: true }).click();
  await wait(1200);
  await openTab("t2");
  await shows(page.locator('[data-terminal-pane="terminal:t2"]:not([hidden])'), "the other terminal");
  await shows(page.locator('.workspace-sidebar [data-tab-id="terminal:term-again-1"]'), "the session's terminal in the sidebar");
  await wait(600);
  assert.deepEqual(await panes(page), ["t2 100*"]);
});

run("新建终端 under an ended shell: nothing answers for 60 s, it is said there and the button is given back", { running: true, terminals: [claude, shell],
  prepare: (page) => page.clock.install(), creates: () => new Promise(() => {}) }, async ({ page, env, shows, openTab }) => {
  await openTab("t2");
  env.leave("t2");
  const button = note(page).getByRole("button", { name: "新建终端", exact: true });
  await button.click();
  await page.clock.fastForward(55_000);
  assert.equal(await note(page).getByRole("alert").count(), 0, "said before the 60 s were over");
  await page.clock.fastForward(6000);
  await shows(note(page).getByRole("alert").getByText("新建终端：后台 60 秒没有回答，操作可能仍在进行"), "why nothing came");
  await button.click({ trial: true });
  assert.equal(await button.getAttribute("aria-busy"), null, "the button still waits");
});

await runCases("reopen in place");
