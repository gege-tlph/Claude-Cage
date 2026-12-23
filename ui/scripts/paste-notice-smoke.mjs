// What a paste and a copy in a terminal say (src/paste-notice.mjs): text that
// arrived is only read out, 正在粘贴… comes after a second and goes with the
// paste, an attachment says where it went, a failure is told at once. A copy
// by its keys is only read out, one by a program is told. The same for
// 刷新项目文件. CAGE_SHOTS=<folder> saves screenshots there
// (CAGE_SHOTS_THEME, _LANGUAGE, _WIDTH).
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { createWorkbench } from "./workbench-fixture.mjs";

const shots = process.env.CAGE_SHOTS || "", theme = process.env.CAGE_SHOTS_THEME || "light";
const lang = process.env.CAGE_SHOTS_LANGUAGE || "zh-CN", width = Number(process.env.CAGE_SHOTS_WIDTH) || 1280;
if (shots) await fs.mkdir(shots, { recursive: true });
const words = lang === "zh-CN" ? {} : JSON.parse(await fs.readFile(new URL("../src/locales/en.json", import.meta.url), "utf8"));
const tr = (text) => words[text] || text;
const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

let clipboard = { text: "pnpm test" }, took = 0, terminal, inputs = [];
const { browser, page, state, errors } = await createWorkbench({
  viewport: { width, height: 700 },
  mockWebSockets: false,
  clientContext: { mode: "local", connection_id: "local", client_platform: "windows", server_platform: "windows", connection: { state: "disconnected" } },
  async nativeRequest({ action }) {
    if (action !== "clipboardReadContent") return null;
    await wait(took);
    if (clipboard.error) throw new Error(clipboard.error);
    return clipboard;
  },
  async beforeNavigate(page, state) {
    await page.emulateMedia({ colorScheme: theme });
    if (lang !== "zh-CN") state.language = { language: lang, active: lang, system: "zh-CN" };
    Object.assign(state.status, { ready: true, vm_running: true });
    state.settings.project_file_cache = true;
    state.terminals = [{ id: "one", title: "终端 1", workspace: "/Users/shihao/.claude-cage-workspace", kind: "shell" }];
    // As the environment answers: ready for it, then where it was kept.
    await page.route("**/api/input/paste/start", (route) => route.fulfill({ json: { available: true, context: "terminal-one" } }));
    await page.route("**/api/input/image", (route) => route.fulfill({ json: { path: "/home/cage/.cage/paste-1.png" } }));
    await page.routeWebSocket("**/api/**", (socket) => {
      const path = new URL(socket.url()).pathname;
      if (path.endsWith("/api/audio")) { socket.send(JSON.stringify({ format: "s16le", sample_rate: 48000, channels: 2 })); return; }
      if (!path.includes("/terminals/")) return socket.close();
      terminal = socket;
      socket.onMessage((message) => { const { type, data } = JSON.parse(message); if (type === "input") inputs.push(data); });
      socket.send(JSON.stringify({ type: "history" }));
      socket.send(Buffer.from("$ "));
    });
  },
});
const card = page.locator(".notice");
const said = page.locator(".status-announcer");
const heard = (text) => page.waitForFunction((text) => document.querySelector(".status-announcer")?.textContent === text, tr(text), { timeout: 5000 });
const edit = (command) => page.evaluate((command) => window.cageEditAction(command), command);
const osc = (text) => terminal.send(Buffer.from(`\x1b]52;c;${Buffer.from(text).toString("base64")}\x07`));
const shot = (label) => shots && page.screenshot({ path: `${shots}/acts-notice-${label}-${lang === "en" ? "en" : "zh"}-${theme}-${width}.png` });
// Every card that comes, with when it came and went.
const cards = async () => (await page.evaluate(() => window.__cards)).map((one) => ({ ...one, stood: one.to - one.from }));
const forget = () => page.evaluate(() => { window.__cards = []; window.__from = performance.now(); });
try {
  await page.locator(".startup-splash").waitFor({ state: "detached" });
  await page.locator(".workspace-sidebar").getByText("终端 1", { exact: true }).click();
  const field = page.locator('[data-terminal-pane="terminal:one"] .xterm-helper-textarea');
  await field.focus();
  await page.evaluate(() => {
    window.__cards = []; window.__from = 0;
    const look = () => {
      const now = performance.now() - window.__from, element = document.querySelector(".notice:not(.leaving)"), text = element?.querySelector("p")?.textContent, last = window.__cards.at(-1);
      if (text && last?.text === text && last.open) last.to = now;
      else { if (last) last.open = false; if (text) window.__cards.push({ text, state: element.dataset.state, from: now, to: now, open: true }); }
      requestAnimationFrame(look);
    };
    look();
  });

  // Text that arrived.
  await edit("paste");
  await heard("已粘贴");
  assert.match(inputs.join(""), /pnpm test/);
  await wait(300);
  assert.deepEqual(await cards(), [], "text pasted shows a card");

  // It takes a second and more.
  took = 1500;
  await forget();
  await edit("paste");
  await wait(850);
  assert.equal(await card.count(), 0, "it says that it pastes at once");
  await card.getByText(tr("正在粘贴…"), { exact: true }).waitFor({ timeout: 700 });
  await wait(200);
  await shot("pasting");
  await heard("已粘贴");
  await card.waitFor({ state: "detached", timeout: 1500 });
  let seen = await cards();
  assert.deepEqual(seen.map((one) => one.text), [tr("正在粘贴…")]);
  assert.ok(seen[0].from > 950 && seen[0].stood > 350, `正在粘贴… came after ${Math.round(seen[0].from)} ms and stood ${Math.round(seen[0].stood)} ms`);

  // One that takes far longer stays for all of it.
  took = 6500;
  await forget();
  await edit("paste");
  await card.waitFor({ timeout: 2000 });
  await wait(5200);
  assert.equal(await card.count(), 1, "正在粘贴… left before the paste ended");
  await card.waitFor({ state: "detached", timeout: 2500 });

  // A picture: where it was kept.
  took = 0;
  clipboard = { png: "aW1hZ2U=" };
  await forget();
  await edit("paste");
  await card.getByText(tr("附件已保存到 Cage lite，路径已插入终端"), { exact: true }).waitFor();
  assert.equal(await card.getAttribute("data-state"), "done");
  await wait(300);
  await shot("attachment");
  assert.match(inputs.join(""), /paste-1\.png/);

  // A failure, at once; a paste that works after it leaves it there.
  clipboard = { error: "剪贴板被其他程序占用，请稍后重试" };
  await edit("paste");
  await page.locator('.notice[data-state="fail"]').waitFor({ timeout: 800 });
  await wait(300);
  await shot("failed");
  const reason = await card.locator("p").first().innerText();
  clipboard = { text: "again" };
  await edit("paste");
  await heard("已粘贴");
  await wait(200);
  assert.equal(await card.locator("p").first().innerText(), reason, "a paste that worked took the failure's place");
  await card.locator(".icon-button").click();
  assert.equal(await card.count(), 0);
  assert.equal(await page.evaluate(() => Boolean(document.activeElement?.closest(".xterm"))), true, "its X took the keyboard away from the terminal");

  // Copying: by the edit menu's own way, then a program by itself.
  await forget();
  await edit("selectAll");
  await edit("copy");
  await heard("已复制终端选中文本");
  await wait(300);
  assert.deepEqual(await cards(), [], "a copy by its keys shows a card");
  await field.focus();
  osc("by a program");
  await card.getByText(tr("已复制终端选中文本"), { exact: true }).waitFor();
  assert.equal(await card.getAttribute("data-state"), "done");
  await card.locator(".icon-button").click();
  // A program that has the mouse is asked for the copy by the keys: that one
  // is on screen, and without an answer the user is told how to select.
  terminal.send(Buffer.from("\x1b[?1002h\x1b[?1006h"));
  await page.locator(".xterm.enable-mouse-events").waitFor();
  await page.keyboard.press("Escape");
  const answer = async (send) => {
    inputs = [];
    await forget();
    await field.focus();
    await page.locator('[data-terminal-pane="terminal:one"] .xterm-screen').click({ position: { x: 5, y: 60 } });
    await edit("copy");
    for (let tries = 0; tries < 50 && !inputs.join("").includes("\x1b[99;6u"); tries++) await wait(20);
    if (send) osc("asked for");
    await wait(1000);
    return (await cards()).map((one) => one.state);
  };
  assert.deepEqual(await answer(true), [], "a copy asked for by its keys shows a card");
  assert.deepEqual(await answer(false), ["info"]);
  await card.locator(".icon-button").click();

  // 刷新项目文件.
  await forget();
  await page.getByRole("button", { name: tr("刷新项目文件"), exact: true }).click();
  await heard("项目文件已刷新");
  await wait(300);
  assert.deepEqual(await cards(), []);
  state.failRefresh = true;
  await page.getByRole("button", { name: tr("刷新项目文件"), exact: true }).click();
  await page.locator('.notice[data-state="fail"]').waitFor();
  assert.ok(await said.count());
  assert.deepEqual(errors, []);
  console.log("paste notice smoke passed");
} finally { await browser.close(); }
