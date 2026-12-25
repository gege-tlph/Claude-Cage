// 继续会话 and 新建终端 in a split (src/terminal-succession.mjs): the new
// terminal has the ended one's pane, same place, same width, and the terminal
// or page beside it stays.
import assert from "node:assert/strict";
import { SESSION, arrangements, early, lane, listRead, panes, plain, run, runCases, wait, watchPanes } from "./environment-run-fixture.mjs";

const claude = { id: "t1", title: "整理发布说明", kind: "claude", cli_session_id: SESSION };

// Two terminals side by side, 30 to 70, the first one ended.
const beside = async (page, env, openTab) => {
  await openTab("t1");
  await lane(page).locator(".xterm-rows").getByText("npm test").waitFor();
  await lane(page).getByRole("button", { name: "向右拆分", exact: true }).click();
  await plain(page).click();
  await page.locator('[data-terminal-pane="terminal:term-new-1"]:not([hidden])').waitFor();
  const divider = await page.locator(".terminal-divider").boundingBox(), space = await page.locator(".workspace").boundingBox();
  await page.mouse.move(divider.x + divider.width / 2, divider.y + 200);
  await page.mouse.down();
  await page.mouse.move(space.x + space.width * 0.3, divider.y + 200, { steps: 4 });
  await page.mouse.up();
  env.leave("t1");
  await page.locator('[data-terminal-pane="terminal:t1"] .terminal-note button').waitFor();
};
for (const [name, first, opens, next] of [["继续会话", claude, early(), "term-again-1"], ["新建终端", { ...claude, title: "终端", kind: "shell", cli_session_id: undefined }, undefined, "term-new-2"]])
  run(`${name} in a split takes the ended terminal's pane, same place, same width`, { running: true, terminals: [first], opens }, async ({ page, env, openTab, shot }) => {
    await beside(page, env, openTab);
    const before = await panes(page);
    assert.match(before.join(", "), /^t1 (29|30|31), term-new-1 \d+\*$/, "30 to 70");
    await watchPanes(page);
    await page.locator('[data-terminal-pane="terminal:t1"] .terminal-note button').click();
    await page.locator(`[data-terminal-pane="terminal:${next}"]:not([hidden])`).waitFor();
    await listRead(env);
    assert.deepEqual(await panes(page), [before[0].replace("t1", next) + "*", before[1].replace("*", "")], "the new one in its pane, with the keyboard");
    assert.deepEqual(await arrangements(page), [["t1", "term-new-1"], [next, "term-new-1"]].map((at) => at.sort().join(" ")), "the split never came apart");
    await shot(`split-${next}`);
    // The arrangement is kept for the next start of Cage lite as well.
    await page.reload();
    await openTab(next);
    await page.locator(`[data-terminal-pane="terminal:${next}"]:not([hidden])`).waitFor();
    assert.deepEqual((await panes(page)).map((pane) => pane.replace("*", "")), [before[0].replace("t1", next), before[1].replace("*", "")], "after a reload");
  });

run("in a split, the user who went to the other pane keeps the keyboard there", { running: true, terminals: [claude], opens: early() }, async ({ page, env, openTab }) => {
  await beside(page, env, openTab);
  await page.locator('[data-terminal-pane="terminal:t1"] .terminal-note button').click();
  await wait(500);
  await page.locator('[data-terminal-pane="terminal:term-new-1"] .xterm-screen').click();
  await page.locator('[data-terminal-pane="terminal:term-again-1"]:not([hidden])').waitFor();
  await wait(600);
  assert.match((await panes(page)).join(", "), /^term-again-1 (29|30|31), term-new-1 \d+\*$/);
  assert.ok(await page.evaluate(() => Boolean(document.activeElement?.closest('[data-terminal-pane="terminal:term-new-1"]'))), "the keyboard moved");
});

// The terminal of the row, in the left half beside the browser's page.
const besidePage = async (page, openBrowser) => {
  await openBrowser();
  await page.locator(".browser-lane:not([hidden])").waitFor();
  const space = await page.locator(".workspace").boundingBox(), row = await page.locator('.workspace-sidebar [data-tab-id="terminal:t1"]').boundingBox();
  await page.mouse.move(row.x + 40, row.y + row.height / 2);
  await page.mouse.down();
  await page.mouse.move(row.x + 70, row.y + row.height / 2 + 10, { steps: 4 });
  await page.mouse.move(space.x + space.width * 0.2, space.y + space.height / 2, { steps: 6 });
  await wait(200);
  await page.mouse.up();
  await lane(page).locator(".xterm-rows").getByText("npm test").waitFor();
  assert.deepEqual(await panes(page), ["t1 50*"]);
  return space;
};

for (const [name, first] of [["继续会话", claude], ["新建终端", { ...claude, title: "终端", kind: "shell", cli_session_id: undefined }]])
  run(`${name} beside a page: who types in the page's address keeps the keyboard`, { running: true, terminals: [first], opens: () => wait(1500), creates: () => wait(1500) }, async ({ page, env, openBrowser }) => {
    await besidePage(page, openBrowser);
    env.leave("t1");
    const button = lane(page).getByRole("button", { name, exact: true }), bar = page.locator(".browser-lane input").first();
    await button.waitFor();
    // The page's half is the active one already.
    await bar.click();
    await button.click();
    await wait(300);
    await bar.click();
    await bar.press("Control+A");
    await page.keyboard.type("exam");
    await page.locator('[data-terminal-pane^="terminal:term-"]:not([hidden])').waitFor();
    // A Claude terminal takes the keyboard only once its start is over.
    for (const part of ["ple", ".", "com"]) { await wait(name === "继续会话" ? 3000 : 400); await page.keyboard.type(part); }
    assert.equal(await bar.inputValue(), "example.com", "the terminal took the keyboard");
  });

const OTHER = "87654321-1234-4321-aaaa-123456789002";
run("two ended sessions side by side: 继续会话 on one does not take back the other's", { running: true, terminals: [claude], prepare: async (page, env) => {
  // One after the other, as mobileConnectMu has them (mobile_cli_http.go); a
  // request that was taken back makes no terminal.
  let line = Promise.resolve();
  const cancelled = new Set();
  page.on("requestfailed", (request) => cancelled.add(request));
  await page.route("**/api/cli/sessions/*/open", async (route) => {
    const id = route.request().url().split("/").at(-2), before = line;
    let release;
    line = new Promise((done) => { release = done; });
    await before;
    await wait(1200);
    if (!cancelled.has(route.request())) {
      const old = env.state.terminals.find((item) => item.cli_session_id === id), terminal = { ...old, id: "again-" + old.id, closed: false };
      env.state.terminals = [...env.state.terminals.filter((item) => item.cli_session_id !== id), terminal];
      await route.fulfill({ json: { id, desktop_terminal_id: terminal.id } });
    }
    release();
  });
} }, async ({ page, env, openTab }) => {
  await beside(page, env, openTab);
  Object.assign(env.state.terminals.find((item) => item.id === "term-new-1"), { kind: "claude", cli_session_id: OTHER, title: "第二个会话" });
  await listRead(env);
  env.leave("term-new-1");
  const resume = (id) => page.locator(`[data-terminal-pane="terminal:${id}"] .terminal-note`).getByRole("button", { name: "继续会话" });
  await resume("term-new-1").waitFor();
  await listRead(env);
  await resume("t1").click();
  await wait(500);
  await resume("term-new-1").click();
  for (const id of ["again-t1", "again-term-new-1"]) await page.locator(`[data-terminal-pane="terminal:${id}"]:not([hidden])`).waitFor();
});

for (const goes of [false, true]) run(`beside a page of the browser, the new terminal has the same half${goes ? ", also for a user who went to the page" : ""}`, { running: true, terminals: [claude], opens: early() }, async ({ page, env, openTab, openBrowser }) => {
  const space = await besidePage(page, openBrowser);
  env.leave("t1");
  await lane(page).getByRole("button", { name: "继续会话", exact: true }).click();
  if (goes) await page.locator('.browser-lane [data-tab-id="page-1"]').first().click();
  await page.locator('[data-terminal-pane="terminal:term-again-1"]:not([hidden])').waitFor();
  await listRead(env);
  assert.deepEqual(await panes(page), ["term-again-1 50" + (goes ? "" : "*")]);
  const half = await page.locator(".browser-lane:not([hidden])").boundingBox();
  assert.ok(half.x > space.x + space.width * 0.45, "the page on the right, still");
});

// 换账号继续 in a terminal's title bar. The backend takes the old terminal off
// the list, checks the other account's sign-in, then makes the new one
// (claude_switch.go); refused: that check fails.
const handover = (refused = "") => async (page, env) => {
  const session = { id: SESSION, account_id: "a", account_label: "账号 A", desktop_terminal_id: "t1" };
  const answer = () => ({ session, supported: true, source_id: "source", switch_policy: "ask", candidates: [{ id: "b", label: "账号 B" }] });
  await page.route(`**/api/cli/sessions/${SESSION}/account`, async (route) => {
    if (route.request().postDataJSON().action !== "switch") return route.fulfill({ json: answer() });
    env.leave("t1");
    env.drop("t1");
    await listRead(env);
    await wait(300);
    env.between = { panes: await panes(page), reopen: await page.getByRole("button", { name: "继续会话", exact: true }).count() };
    if (refused) return route.fulfill({ status: 409, contentType: "text/plain; charset=utf-8", body: refused });
    env.state.terminals = [...env.state.terminals, { ...claude, id: "t-other", workspace: env.state.settings.workspace }];
    session.desktop_terminal_id = "t-other";
    return route.fulfill({ json: answer() });
  });
  await page.route(`**/api/cli/sessions/${SESSION}/open`, (route) => route.fulfill({ json: { id: SESSION, desktop_terminal_id: "t-other" } }));
};
const handOver = async (page) => {
  await page.locator('[data-terminal-pane="terminal:t1"] .session-account-trigger').click();
  await page.getByRole("dialog", { name: "会话账号" }).getByRole("button", { name: "换账号继续", exact: true }).click();
  await page.getByRole("dialog", { name: /把这段对话交给/ }).getByRole("button", { name: "换账号继续", exact: true }).click();
};
const account = { claude_account_id: "a", claude_account_label: "账号 A", claude_account_source: "managed" };
const pair = [{ ...claude, ...account }, { id: "t2", title: "终端 2" }];

run("换账号继续: the terminal keeps the screen until the new one is there", { running: true, terminals: pair, prepare: handover() }, async ({ page, env, openTab }) => {
  await openTab("t1");
  await watchPanes(page);
  await handOver(page);
  await page.locator('[data-terminal-pane="terminal:t-other"]:not([hidden])').waitFor();
  await listRead(env);
  assert.deepEqual(env.between, { panes: ["t1 100*"], reopen: 0 }, "the old terminal waits, with nothing to press");
  assert.deepEqual(await arrangements(page), ["t1", "t-other"]);
  // The new one ends as any other does.
  env.leave("t-other");
  await page.locator('[data-terminal-pane="terminal:t-other"]').getByRole("button", { name: "继续会话", exact: true }).waitFor();
});

run("换账号继续 in a split keeps both panes", { running: true, terminals: pair.slice(0, 1), prepare: handover() }, async ({ page, env, openTab }) => {
  await openTab("t1");
  await lane(page).getByRole("button", { name: "向右拆分", exact: true }).click();
  await plain(page).click();
  await page.locator('[data-terminal-pane="terminal:term-new-1"]:not([hidden])').waitFor();
  await watchPanes(page);
  await handOver(page);
  await page.locator('[data-terminal-pane="terminal:t-other"]:not([hidden])').waitFor();
  await listRead(env);
  assert.deepEqual(await arrangements(page), [["t1", "term-new-1"], ["t-other", "term-new-1"]].map((at) => at.sort().join(" ")), "the split never came apart");
  assert.deepEqual((await panes(page)).map((pane) => pane.split(" ")[0]), ["t-other", "term-new-1"], "the new one in the old one's pane");
});

run("换账号继续 that fails: the ended terminal goes", { running: true, terminals: pair, prepare: handover("目标账号身份无法确认，保留待恢复历史") }, async ({ page, env, openTab }) => {
  await openTab("t1");
  await handOver(page);
  await page.locator('[data-terminal-pane="terminal:t1"]').waitFor({ state: "detached" });
});

await runCases("reopen in a split");
