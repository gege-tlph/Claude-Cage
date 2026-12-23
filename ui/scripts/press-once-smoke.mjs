// One press, one request (src/press-once.mjs): 暂停外网 and its recheck,
// 停止环境, 立即重启, 新建终端 and claude.ai with a backend that takes its
// time. A second press sends nothing, the button turns after 400 ms, the
// status is read as soon as the answer is there, a failure gives the button
// back and says why, and a new terminal takes nobody away from another page.
// CAGE_SHOTS=<folder> saves screenshots there (CAGE_SHOTS_THEME, _LANGUAGE,
// _WIDTH); ONLY=<text> runs the cases whose name holds it.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { createWorkbench } from "./workbench-fixture.mjs";

const shots = process.env.CAGE_SHOTS || "", theme = process.env.CAGE_SHOTS_THEME || "light";
const lang = process.env.CAGE_SHOTS_LANGUAGE || "zh-CN", width = Number(process.env.CAGE_SHOTS_WIDTH) || 1280;
if (shots) await fs.mkdir(shots, { recursive: true });
const words = lang === "zh-CN" ? {} : JSON.parse(await fs.readFile(new URL("../src/locales/en.json", import.meta.url), "utf8"));
const tr = (text) => words[text] || text;
const workspace = "/Users/shihao/.claude-cage-workspace";
const later = () => new Date(Date.now() + 3600000).toISOString();
const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

// The backend as internal/workbench answers: a pause is recorded before the
// gate closes, and stays recorded when it cannot (safety.go revokeNetwork);
// a stop closes the network first and answers with the job that stops
// (server.go stop); a terminal is on the list before its request answers.
function backend(state) {
  const gate = (mode, reason) => { state.status.safety = { ...state.status.safety, gate: { mode, reason, until: mode === "closed" ? new Date().toISOString() : later() } }; };
  const job = (kind, message, stage) => (state.status.job = { id: `${kind}-${++state.sequence}`, kind, running: true, message, stage });
  return {
    async "/safety/close"(took, fails) {
      Object.assign(state.status, { network_paused: true, network_paused_at: new Date().toISOString() });
      await took;
      if (fails) return { status: 400, contentType: "text/plain; charset=utf-8", body: fails };
      gate("closed", "已手动暂停外网；离线终端和文件仍可使用");
      return { json: { paused: true } };
    },
    async "/safety/check"(took) {
      await took;
      gate("checking");
      return { json: job("safety", "正在检查代理出口和环境隔离…", "检查网络") };
    },
    async "/stop"(took) {
      state.status.network_paused = true;
      await took;
      gate("closed", "正在停止环境");
      return { json: job("stop", "正在停止环境…", "停止环境") };
    },
    async "/environment/restart"(took) {
      await took;
      return { json: job("restart", "正在停止环境…", "停止环境") };
    },
    async "/terminals"(took, fails, body) {
      await took;
      if (fails) return { status: 409, contentType: "text/plain; charset=utf-8", body: fails };
      const terminal = { id: `term-${++state.sequence}`, title: `终端 ${state.terminals.length + 1}`, workspace: body.workspace, kind: body.kind };
      state.terminals.push(terminal);
      return { json: terminal };
    },
    async "/browser/new"(took, fails, body) {
      await took;
      const tab = { id: `web-${++state.sequence}`, kind: "web", title: "Claude", url: body.url };
      state.tabs.push(tab);
      state.active = tab.id;
      return { json: tab };
    },
  };
}

const failures = [];
async function run(name, options, scenario) {
  if (process.env.ONLY && !name.includes(process.env.ONLY)) return;
  // delay[path]: how long that request takes. fails[path]: its error, once.
  const delay = {}, fails = {}, answered = {}, reads = [];
  const fixture = await createWorkbench({
    viewport: { width, height: 780 },
    clientContext: { mode: "local", connection_id: "local", client_platform: "windows", server_platform: "windows", connection: { state: "disconnected" } },
    async beforeNavigate(page, state) {
      page.setDefaultTimeout(8000);
      await page.emulateMedia({ colorScheme: theme });
      if (lang !== "zh-CN") state.language = { language: lang, active: lang, system: "zh-CN" };
      Object.assign(state.status, { ready: true, vm_running: true, network_open: true, safety: { exit_ip: "203.0.113.24", gate: { mode: "open", until: later() } } });
      state.terminals = [{ id: "one", title: "终端 1", workspace, kind: "shell" }];
      options.prepare?.(state);
      const answers = backend(state);
      await page.route("**/api/**", async (route) => {
        const request = route.request(), path = new URL(request.url()).pathname.replace("/api", "");
        if (path === "/status") {
          const read = { asked: Date.now() };
          reads.push(read);
          await wait(delay["/status"] || 0);
          read.answered = Date.now();
          return route.fallback();
        }
        if (request.method() !== "POST" || !answers[path]) return route.fallback();
        state.requests.push({ path, method: "POST", body: request.postDataJSON() });
        const failure = fails[path];
        delete fails[path];
        const reply = await answers[path](wait(delay[path] || 0), failure, request.postDataJSON());
        answered[path] = Date.now();
        return route.fulfill(reply);
      });
    },
  });
  const { page, state, browser, errors } = fixture;
  const sent = (path) => state.requests.filter((request) => request.path === path && request.method === "POST").length;
  // Clicks as a hand does it: no waiting for the button to take it.
  const press = (button) => button.evaluate((node) => node.click());
  const ring = (button) => button.locator('.status-icon[data-state="busy"]');
  // What the page shows is no older than the answer: within ms of it, not at
  // the next turn of the status poll (3 s).
  const soon = async (path, seen, ms = 700) => {
    await seen;
    const late = Date.now() - answered[path];
    assert.ok(late < ms, `${path}: on screen ${late} ms after its answer`);
  };
  const shot = (label) => shots && page.screenshot({ path: `${shots}/acts-press-${label}-${lang === "en" ? "en" : "zh"}-${theme}-${width}.png` });
  try {
    await page.locator(".status-network").waitFor();
    await page.locator(".startup-splash").waitFor({ state: "detached" });
    await scenario({ ...fixture, delay, fails, answered, reads, sent, press, ring, soon, shot });
    assert.deepEqual(errors, []);
    console.log("PASS: " + name);
  } catch (error) {
    failures.push(name);
    console.log(`FAIL: ${name}\n  ${error.message.split("\n").slice(0, 6).join("\n  ")}`);
    if (process.env.CAGE_FAIL_SHOTS) await page.screenshot({ path: `${process.env.CAGE_FAIL_SHOTS}/press-${name.replace(/\W+/g, "-").slice(0, 60)}.png` }).catch(() => {});
  } finally { await browser.close(); }
}

const panel = async (page) => {
  await page.locator(".status-network").click();
  await page.locator(".status-network-menu").getByRole("button", { name: tr("网络检查") }).click();
  const dialog = page.getByRole("dialog", { name: tr("网络与隔离检查") });
  await dialog.waitFor();
  return dialog;
};

await run("a status asked for during a read is read right after it", {}, async ({ page, delay, answered, reads, press }) => {
  const dialog = await panel(page);
  delay["/status"] = 600;
  // Into the middle of a read.
  const before = reads.length;
  while (reads.length === before) await wait(10);
  await wait(200);
  const underWay = reads.at(-1), count = reads.length;
  // The check's answer asks for the status that has it.
  await press(dialog.locator("footer .primary"));
  while (reads.length === count && Date.now() - underWay.asked < 2500) await wait(10);
  assert.ok(answered["/safety/check"] < underWay.answered, "it was not asked for during the read");
  assert.ok(reads.length > count, "the read that was asked for was dropped");
  const gap = reads[count].asked - underWay.answered;
  assert.ok(gap < 300, `read again ${gap} ms after the one under way`);
});

await run("暂停外网: one request, its own ring, read at once", {}, async ({ page, delay, fails, sent, press, ring, soon, shot }) => {
  const dialog = await panel(page);
  const button = dialog.locator("footer button", { hasText: tr("暂停外网") }).first(), main = dialog.locator("footer .primary");
  delay["/safety/close"] = 1500;
  for (let n = 0; n < 3; n++) { await press(button); await wait(60); }
  await wait(120);
  assert.equal(await ring(button).count(), 0, "it turned at once");
  await ring(button).waitFor({ timeout: 700 });
  await press(button);
  assert.equal(await main.getAttribute("aria-busy"), null, "the other button waits too");
  await wait(250);
  await shot("pause");
  await soon("/safety/close", dialog.getByRole("heading", { name: tr("外网已暂停") }).waitFor());
  assert.equal(sent("/safety/close"), 1);
  assert.equal(await button.count(), 0);
  // 恢复外网: refused at once it shows nothing, and it can be pressed again.
  delay["/safety/check"] = 900;
  await press(main); await press(main);
  await wait(250);
  assert.equal(await ring(main).count(), 0, "恢复外网 turned at once");
  await main.locator('.status-icon[data-state="busy"]').waitFor({ timeout: 700 });
  await soon("/safety/check", page.locator(".safety-summary p", { hasText: lang === "en" ? "Checking proxy exit" : "正在检查代理出口" }).waitFor());
  assert.equal(sent("/safety/check"), 1);
});

await run("暂停外网并重检: one request", {}, async ({ page, delay, sent, press, ring, soon, shot }) => {
  const dialog = await panel(page), main = dialog.locator("footer .primary");
  delay["/safety/check"] = 1200;
  for (let n = 0; n < 3; n++) { await press(main); await wait(60); }
  assert.equal(await ring(main).count(), 0, "it turned at once");
  await ring(main).waitFor({ timeout: 700 });
  await wait(250);
  await shot("recheck");
  await soon("/safety/check", dialog.getByRole("heading", { name: tr("正在检查"), exact: true }).waitFor());
  await press(main);
  assert.equal(sent("/safety/check"), 1);
});

await run("暂停外网 that fails says why there, and can be pressed again", {}, async ({ page, delay, fails, sent, press, ring, shot }) => {
  const dialog = await panel(page), button = dialog.locator("footer button", { hasText: tr("暂停外网") }).first();
  delay["/safety/close"] = 1200;
  fails["/safety/close"] = "无法保存网络暂停状态，请解决配置写入问题后重试：Access is denied.";
  await press(button);
  await ring(button).waitFor();
  await dialog.locator(".error-message", { hasText: lang === "en" ? /^Couldn't pause internet access: / : /^暂停外网失败，原因是无法保存网络暂停状态/ }).waitFor();
  assert.equal(await page.locator(".notice").count(), 0, "said twice");
  await ring(button).waitFor({ state: "detached", timeout: 1000 });
  await shot("pause-failed");
  // Closed meanwhile, the reason follows the user.
  fails["/safety/close"] = "无法保存网络暂停状态，请解决配置写入问题后重试：Access is denied.";
  await press(button);
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "detached" });
  await page.locator('.notice[data-state="fail"]', { hasText: lang === "en" ? "Couldn't pause internet access: " : "暂停外网失败，原因是" }).waitFor();
  assert.equal(sent("/safety/close"), 2);
});

await run("停止环境: one question, one request, read at once", {}, async ({ page, state, delay, sent, press, ring, soon, shot }) => {
  const button = page.locator(".status-bar button", { hasText: tr("停止环境") }).last();
  delay["/stop"] = 1300;
  await press(button);
  await page.getByRole("dialog").getByRole("button", { name: tr("停止环境"), exact: true }).click();
  await wait(150);
  assert.equal(await ring(button).count(), 0, "it turned at once");
  await press(button);
  await ring(button).waitFor({ timeout: 700 });
  await press(button);
  await wait(200);
  assert.equal(await page.getByRole("dialog").count(), 0, "it asked again");
  await shot("stop");
  await soon("/stop", page.waitForFunction(() => [...document.querySelectorAll(".status-bar button")].at(-1).disabled));
  assert.equal(sent("/stop"), 1);
  Object.assign(state.status, { vm_running: false, ready: false, job: { ...state.status.job, running: false } });
  await page.getByRole("button", { name: tr("启动环境"), exact: true }).waitFor();
  assert.equal(await ring(button).count(), 0);
});

await run("立即重启: its icon turns, and nothing is sent twice", { prepare: (state) => { state.status.restart_pending = ["memory"]; } }, async ({ page, delay, sent, press, ring, soon, shot }) => {
  const button = page.locator(".status-restart-pending");
  const ask = async () => { await press(button); await page.locator(".status-restart-menu button").first().click(); };
  delay["/environment/restart"] = 1200;
  await ask();
  await page.getByRole("dialog").locator("footer .primary").click();
  await ring(button).waitFor({ timeout: 900 });
  await shot("restart");
  await ask();
  await wait(150);
  assert.equal(await page.getByRole("dialog").count(), 0, "it asked again");
  await page.keyboard.press("Escape");
  await soon("/environment/restart", page.waitForFunction(() => document.querySelector(".status-restart-pending")?.disabled !== false));
  assert.equal(sent("/environment/restart"), 1);
});

const project = (page) => page.getByRole("button", { name: /^(在 .* 新建终端|New terminal in .*)$/ }).first();
const plain = (page) => page.getByRole("menuitem", { name: tr("普通终端"), exact: true });
await run("新建终端: the button turns, and one is made", {}, async ({ page, delay, sent, press, ring, soon, shot }) => {
  delay["/terminals"] = 1300;
  const button = page.locator('[data-terminal-location="start"]');
  await press(button);
  await plain(page).click();
  await wait(150);
  assert.equal(await ring(button).count(), 0, "it turned at once");
  await press(button);
  assert.equal(await plain(page).count(), 0, "its menu opened again");
  await ring(button).waitFor({ timeout: 700 });
  assert.equal(await ring(project(page)).count(), 0, "another button turns");
  await press(project(page));
  assert.equal(await plain(page).count(), 0, "another menu opened for a second one");
  await shot("terminal");
  // Still here: it shows, and has the keyboard.
  await soon("/terminals", page.locator(".terminal-lane:not([hidden]) .current-title", { hasText: "终端 2" }).waitFor());
  assert.equal(sent("/terminals"), 1);
  delay["/terminals"] = 0;
  await press(project(page));
  await plain(page).click();
  await page.locator(".terminal-lane:not([hidden]) .current-title", { hasText: "终端 3" }).waitFor();
  assert.equal(await page.locator(".press-icon").count(), 0, "it turned for an answer that came at once");
});

await run("新建终端: gone elsewhere, it waits in the sidebar", {}, async ({ page, state, delay, press, ring, shot }) => {
  state.tabs = [{ id: "page-1", kind: "web", url: "https://docs.example.com/guide", title: "Guide" }];
  delay["/terminals"] = 1800;
  await press(project(page));
  await plain(page).click();
  await ring(project(page)).waitFor();
  await page.locator(".workspace-sidebar").getByText("终端 1", { exact: true }).click();
  const shown = page.locator(".terminal-lane:not([hidden]) .current-title", { hasText: "终端 1" });
  await shown.waitFor();
  await page.locator('[data-terminal-pane="terminal:one"] .xterm-helper-textarea').focus();
  await page.locator(".workspace-sidebar").getByText("终端 2", { exact: true }).waitFor();
  await wait(400);
  assert.equal(await shown.count(), 1, "it took the user away from the other terminal");
  assert.equal(await page.evaluate(() => Boolean(document.activeElement?.closest('[data-terminal-pane="terminal:one"]'))), true, "it took the keyboard");
  assert.equal(await page.locator(".notice").count(), 0);
  await shot("terminal-left");
});

await run("新建终端 that fails gives the button back and says why", {}, async ({ page, delay, fails, sent, press, ring }) => {
  delay["/terminals"] = 1200;
  fails["/terminals"] = "另一个操作仍在进行，请稍候";
  const button = page.locator('[data-terminal-location="start"]');
  await press(button);
  await plain(page).click();
  await ring(button).waitFor();
  await page.locator('.notice[data-state="fail"]', { hasText: lang === "en" ? "Couldn't create the terminal: " : "新建终端失败，原因是另一个操作仍在进行" }).waitFor();
  await ring(button).waitFor({ state: "detached", timeout: 1000 });
  await press(button);
  await plain(page).click();
  await page.locator(".terminal-lane:not([hidden]) .current-title", { hasText: "终端 2" }).waitFor();
  assert.equal(sent("/terminals"), 2);
});

await run("claude.ai: three clicks, one page", {}, async ({ page, state, delay, sent, press, ring, shot }) => {
  const button = page.locator(".sidebar-claude-shortcut");
  delay["/browser/new"] = 1200;
  for (let n = 0; n < 3; n++) { await press(button); await wait(60); }
  assert.equal(await ring(button).count(), 0, "it turned at once");
  await ring(button).waitFor({ timeout: 700 });
  assert.equal(await button.locator("img").count(), 0);
  await press(button);
  await shot("claude-ai");
  await page.locator(".browser-lane:not([hidden])").waitFor();
  await wait(500);
  assert.equal(sent("/browser/new"), 1);
  assert.equal(state.tabs.length, 1);
  assert.equal(await button.locator("img").count(), 1);
});

if (failures.length) throw new Error(`${failures.length} failed: ${failures.join("; ")}`);
console.log("press once smoke passed");
