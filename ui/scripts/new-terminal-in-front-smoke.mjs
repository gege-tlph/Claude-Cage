// 新建终端 while the terminal in front leaves the list: the new one still comes
// to the front, since no reading of the list is the user going elsewhere
// (src/terminal-succession.mjs, main.jsx standing).
import assert from "node:assert/strict";
import { SESSION, arrangements, lane, listRead, plain, run, runCases, wait, watchPanes } from "./environment-run-fixture.mjs";

const claude = { id: "t1", title: "整理发布说明", kind: "claude", cli_session_id: SESSION };
const shell = { id: "t2", title: "终端" };
const project = (page) => page.getByRole("button", { name: /^在 .* 新建终端$/ }).first();
for (const [how, leaves, shown] of [
  // Its program left, and 本机 Claude 退出后关闭标签 took it off the list.
  ["left", (env) => env.drop("t1"), ["t1", "term-new-1"]],
  // A phone opened its session again.
  ["was replaced", (env) => { env.drop("t1"); env.state.terminals.push({ ...claude, id: "phone", workspace: env.state.settings.workspace }); }, ["t1", "phone", "term-new-1"]],
]) run(`新建终端 shows though the terminal in front ${how} meanwhile`, { running: true, terminals: [claude, shell], creates: async (count, env) => { await wait(400); await listRead(env); } }, async ({ page, env, shows, openTab }) => {
  await openTab("t1");
  await shows(lane(page).locator(".xterm-rows").getByText("npm test"), "the terminal");
  await watchPanes(page);
  await project(page).click();
  await plain(page).click();
  await wait(300);
  env.leave("t1");
  leaves(env);
  await shows(page.locator('[data-terminal-pane="terminal:term-new-1"]:not([hidden])'), "the new terminal");
  await listRead(env);
  assert.deepEqual(await arrangements(page), shown, "no other page came up");
  assert.equal(await page.locator('[data-terminal-pane="terminal:t1"]').count(), 0, "the one that left is gone");
});

run("新建终端 that fails lets go of the terminal that left", { running: true, terminals: [claude, shell], creates: async (count, env) => { await wait(400); await listRead(env); return "另一个操作仍在进行，请稍候"; } }, async ({ page, env, shows, gone, openTab }) => {
  await openTab("t1");
  await shows(lane(page).locator(".xterm-rows").getByText("npm test"), "the terminal");
  await project(page).click();
  await plain(page).click();
  env.leave("t1"); env.drop("t1");
  await shows(page.locator('.notice[data-state="fail"]').getByText("另一个操作仍在进行"), "the reason");
  await gone(page.locator('[data-terminal-pane="terminal:t1"]'), "the terminal that left");
});

// The same for a session opened from its row.
run("a session opened from the sidebar shows though the terminal in front left meanwhile", { running: true, terminals: [shell], opens: async (count, env) => { await wait(400); await listRead(env); } }, async ({ page, env, shows, gone, openTab }) => {
  await openTab("t2");
  await shows(lane(page).locator(".xterm-rows").getByText("npm test"), "the terminal");
  await watchPanes(page);
  await page.locator(".workspace-sidebar").getByText("整理发布说明").first().click();
  await wait(300);
  env.leave("t2"); env.drop("t2");
  await shows(page.locator('[data-terminal-pane="terminal:term-again-1"]:not([hidden])'), "the session's terminal");
  await listRead(env);
  assert.deepEqual(await arrangements(page), ["t2", "term-again-1"], "no other page came up");
  await gone(page.locator('[data-terminal-pane="terminal:t2"]'), "the terminal that left");
});

await runCases("new terminal in front");
