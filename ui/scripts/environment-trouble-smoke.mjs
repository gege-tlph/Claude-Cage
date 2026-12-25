// Why the environment is not there, said on the page the user is on: a start
// that failed, as the same card on the home, browser and Desktop pages; the
// virtual machine ending by itself while the window looked on, once. Where
// the card shows, the status bar does not say it again. A stop the user asked
// for says 正在停止环境 in the terminal, with nothing to reconnect.
import assert from "node:assert/strict";
import { LOST_FAILURE, SESSION, START_FAILURE, run, runCases } from "./environment-run-fixture.mjs";
import { openSettings } from "./workbench-fixture.mjs";

const CRASH = { kind: "crash", code: 0xC0000005 };
const buttons = (card) => card.locator("button").allInnerTexts();
const quip = (page) => page.locator(".home-greeting-sub .typed");
const fails = async ({ env, page }, failure = START_FAILURE) => {
  env.verifying(); await page.waitForTimeout(300);
  env.booting(); await page.waitForTimeout(1300);
  if (failure === LOST_FAILURE) env.connecting();
  else env.down();
  env.fail(failure);
};

for (const [page, open, scope] of [["browser", "openBrowser", ".environment-veil"], ["Desktop", "openDesktop", ".desktop-veil"]]) {
  run(`a start that fails on the ${page} page is explained there`, {}, async (it) => {
    const { page, env, card, bar, shows, gone, shot, crab } = it;
    await it[open]();
    const veil = page.locator(scope);
    await veil.getByRole("button", { name: "启动环境", exact: true }).click();
    await fails(it);
    await shows(veil.locator(".failure-card").getByText("启动环境失败"), "the card on the veil");
    assert.match(await card.innerText(), /卡在启动虚拟机/);
    assert.deepEqual(await buttons(card), ["启动环境", "操作日志", "导出诊断包", "关闭"]);
    assert.equal(await crab(scope), "alarm");
    assert.equal(await page.locator(".status-message.is-fail").count(), 0, "not again in the status bar");
    await shows(page.locator(".status-log-dot"), "the log's dot");
    await shot("failed-" + (open === "openBrowser" ? "browser" : "desktop"));
    // Settings cover the card: there the status bar says it.
    await openSettings(page);
    await shows(page.locator(".status-message.is-fail").getByText("启动环境失败", { exact: true }), "the failure in the status bar over settings");
    await page.keyboard.press("Escape");
    await gone(page.locator(".status-message.is-fail"), "the status bar's failure next to the card");
    // Put away, it does not come back on another page.
    await card.getByRole("button", { name: "关闭", exact: true }).click();
    await shows(veil.getByRole("heading", { name: "环境已停止", exact: true }), "the stopped state");
    await shows(bar.getByText("启动环境失败", { exact: true }), "the failure in the status bar");
    await page.getByRole("button", { name: "首页", exact: true }).click();
    await shows(it.home, "home");
    assert.equal(await card.count(), 0, "the card stays away");
    assert.equal(env.starts, 1);
  });
  run(`a start whose browser never answers is explained on the ${page} page`, {}, async (it) => {
    const { page, card, shows, shot } = it;
    await it[open]();
    await page.locator(scope).getByRole("button", { name: "启动环境", exact: true }).click();
    await fails(it, LOST_FAILURE);
    await shows(page.locator(scope).locator(".failure-card").getByText("浏览器连接未就绪"), "the card on the veil");
    assert.equal(await page.locator(".status-message.is-fail").count(), 0, "not again in the status bar");
    await shot("lost-" + (open === "openBrowser" ? "browser" : "desktop"));
    // Its button starts again, and the card gives way to the step.
    await card.getByRole("button", { name: "启动环境", exact: true }).click();
    await shows(page.locator(scope).getByRole("heading", { name: "正在启动环境", exact: true }), "the start");
    assert.equal(it.env.starts, 2);
  });
}

run("a start that fails on home: the card, no quip, a startled crab", {}, async (it) => {
  const { page, home, card, shows, shot, crab } = it;
  await shows(quip(page), "the quip at rest");
  await page.getByRole("button", { name: "启动环境", exact: true }).click();
  await fails(it);
  await shows(home.locator(".failure-card").getByText("启动环境失败"), "the card on home");
  assert.equal(await quip(page).count(), 0, "no quip over a failure");
  assert.equal(await crab(), "alarm");
  assert.equal(await page.locator(".status-message.is-fail").count(), 0, "not again in the status bar");
  assert.equal(await card.count(), 1);
  await shot("failed-home");
  const rows = await card.locator("button").evaluateAll((all) => new Set(all.map((node) => Math.round(node.getBoundingClientRect().top))).size);
  assert.equal(rows, 1, "the card's buttons on one line");
});

const looking = { running: true, terminals: [{ id: "t1", title: "整理发布说明", kind: "claude", cli_session_id: SESSION }] };
run("the virtual machine crashes while the window is open: said once", looking, async (it) => {
  const { page, env, home, card, bar, shows, gone, shot, crab } = it;
  await it.openTab("t1");
  await page.waitForTimeout(500);
  env.crash(CRASH);
  await shows(home.locator(".failure-card").getByText("环境意外停止"), "the card");
  assert.match((await card.innerText()).replace(/\s+/g, " "), /环境意外停止，原因是虚拟机进程崩溃（0xC0000005） 解决建议：启动环境/);
  assert.deepEqual(await buttons(card), ["启动环境", "导出诊断包", "关闭"]);
  assert.equal(await crab(), "alarm");
  assert.equal(await quip(page).count(), 0, "no quip over it");
  assert.equal(await home.locator(".environment-status-line").innerText(), "环境已停止", "the reason is in the card");
  assert.equal(await bar.count(), 0);
  await shot("crash-home");
  // The browser page says the same.
  await it.openBrowser();
  await shows(page.locator(".environment-veil .failure-card").getByText("环境意外停止"), "the card on the browser page");
  await shot("crash-browser");
  await page.getByRole("button", { name: "首页", exact: true }).click();
  await card.getByRole("button", { name: "关闭", exact: true }).click();
  await gone(card, "the card");
  await shows(quip(page), "the quip");
  assert.equal(await crab(), "sleep");
  assert.equal(await home.locator(".environment-status-line").innerText(), "环境已停止 · 虚拟机进程崩溃（0xC0000005）");
  await page.waitForTimeout(3500);
  assert.equal(await card.count(), 0, "not again for the same end");
  // Another crash of the same kind is another end.
  await page.getByRole("button", { name: "启动环境", exact: true }).click();
  await env.whole(page);
  await shows(home.locator(".environment-status-line").getByText("外网已放行"), "the environment back");
  env.crash(CRASH);
  await shows(home.locator(".failure-card").getByText("环境意外停止"), "the next crash");
  await card.getByRole("button", { name: "启动环境", exact: true }).click();
  await gone(card, "the card once the start is asked for");
  assert.equal(env.starts, 2);
});

run("a window opened on an environment that ended earlier stays calm", { prepare: (page, env) => { env.state.status.vm_end = { ...CRASH, time: new Date(Date.now() - 36e5).toISOString() }; } }, async (it) => {
  const { page, home, card, shows, crab } = it;
  await shows(home.locator(".environment-status-line").getByText("虚拟机进程崩溃（0xC0000005）"), "the reason in the card");
  await page.waitForTimeout(3500);
  assert.equal(await card.count(), 0, "no card for what the window did not see");
  assert.equal(await crab(), "sleep");
});

for (const [name, end, small] of [
  ["Windows signing out or shutting down", { kind: "host", code: 0x40010004 }, "环境已停止"],
  ["a power off inside", { kind: "poweroff", code: 0 }, "环境已停止 · 环境内部关机"],
  ["a reboot inside, before Cage starts it again", { kind: "reboot", code: 0 }, "环境已停止 · 环境内部重启"],
]) run("no failure card: " + name, { running: true }, async ({ page, env, home, card, crab }) => {
  await page.waitForTimeout(300);
  env.crash(end);
  await page.waitForFunction((text) => document.querySelector(".environment-status-line")?.innerText === text, small);
  await page.waitForTimeout(3300);
  assert.equal(await card.count(), 0);
  assert.equal(await crab(), "sleep");
  assert.equal(await home.count(), 1);
});

run("a guest that keeps rebooting and is left stopped says so", { running: true }, async ({ page, env, home, card, shows, shot }) => {
  env.crash({ kind: "reboot", code: 0 });
  await page.waitForTimeout(3300);
  assert.equal(await card.count(), 0);
  env.state.status.vm_end = { ...env.state.status.vm_end, reboots: 4 };
  await shows(home.locator(".failure-card").getByText("环境内部反复重启（10 分钟内 4 次）"), "why it is not started again");
  assert.deepEqual(await buttons(card), ["启动环境", "导出诊断包", "关闭"]);
  await shot("reboots");
  await card.getByRole("button", { name: "关闭", exact: true }).click();
  assert.equal(await home.locator(".environment-status-line").innerText(), "环境已停止 · 环境内部重启（10 分钟内 4 次）");
});

run("a job that fails with the crash leaves one card", { running: true }, async ({ page, env, home, card, shows }) => {
  env.begin("safety", "检查网络");
  await page.waitForTimeout(1500);
  env.crash(CRASH);
  env.fail({ ...START_FAILURE, lead: "联网检查未通过", reason: "原因是环境已停止" });
  await shows(home.locator(".failure-card").getByText("环境意外停止"), "the cause");
  assert.equal(await card.count(), 1, "one card");
});

run("the terminal says 正在停止环境 while the user's stop runs", looking, async ({ page, env, home, shows, shot, openTab }) => {
  await openTab("t1");
  const lane = page.locator(".terminal-lane:not([hidden])");
  await shows(lane.locator(".xterm-rows").getByText("npm test"), "the terminal");
  await page.locator(".status-bar button", { hasText: "停止环境" }).last().click();
  await page.getByRole("dialog").getByRole("button", { name: "停止环境", exact: true }).click();
  // The streams end before the window has read that a stop runs: whatever it
  // says in between counts.
  await page.evaluate(() => { window.notes = []; new MutationObserver(() => {
    const text = document.querySelector(".terminal-lane:not([hidden]) .terminal-note")?.innerText;
    if (text && window.notes.at(-1) !== text) window.notes.push(text);
  }).observe(document.body, { subtree: true, childList: true, characterData: true }); });
  env.disconnect();
  await shows(lane.locator(".terminal-note"), "the note");
  await page.waitForTimeout(3500);
  assert.deepEqual(await page.evaluate(() => window.notes), ["正在停止环境"]);
  assert.equal(await lane.locator(".terminal-note button").count(), 0, "nothing to reconnect or open");
  await shot("stopping");
  env.down(); env.end();
  await shows(home, "home");
  await page.waitForTimeout(1500);
  assert.equal(await page.locator(".failure-card").count(), 0, "a stop asked for is no failure");
});

await runCases("environment trouble");
