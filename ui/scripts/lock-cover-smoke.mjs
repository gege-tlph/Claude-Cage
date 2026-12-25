// 锁定 covers the workbench from the press on (src/account.jsx): the cover
// says 正在锁定 when the backend takes longer than a moment, the lock takes
// its place once it has locked, and a lock that failed or was not answered
// shows the workbench again and says why. CAGE_SHOTS=<folder> saves
// screenshots there (CAGE_SHOTS_THEME, _LANGUAGE, _WIDTH); ONLY=<text> runs
// the cases whose name holds it.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { chooseAccountMenuItem, createWorkbench } from "./workbench-fixture.mjs";

const shots = process.env.CAGE_SHOTS || "", theme = process.env.CAGE_SHOTS_THEME || "light";
const lang = process.env.CAGE_SHOTS_LANGUAGE || "zh-CN", width = Number(process.env.CAGE_SHOTS_WIDTH) || 1280;
if (shots) await fs.mkdir(shots, { recursive: true });
const words = lang === "zh-CN" ? {} : JSON.parse(await fs.readFile(new URL("../src/locales/en.json", import.meta.url), "utf8"));
const tr = (text) => words[text] || text;
const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const workspace = "/Users/shihao/.claude-cage-workspace";
const failures = [];

// lock: how the backend answers 锁定. It gives { locks, answers }: after how
// many ms the account is locked, and after how many the request is answered
// (account.go locks first, then takes up to a second for the browser's
// passwords); { fails, after } for one that is refused; {} for no answer.
async function run(name, lock, scenario) {
  if (process.env.ONLY && !name.includes(process.env.ONLY)) return;
  const reads = [], sent = [];
  const fixture = await createWorkbench({
    viewport: { width, height: 780 },
    clientContext: { mode: "local", connection_id: "local", client_platform: "windows", server_platform: "windows", connection: { state: "disconnected" } },
    async beforeNavigate(page, state) {
      page.setDefaultTimeout(8000);
      await page.emulateMedia({ colorScheme: theme });
      if (lang !== "zh-CN") state.language = { language: lang, active: lang, system: "zh-CN" };
      Object.assign(state.status, { ready: true, vm_running: true });
      state.account.recovery_ready = true;
      state.terminals = [{ id: "one", title: "终端 1", workspace, kind: "shell" }];
      await page.route("**/api/account", async (route) => {
        reads.push({ at: Date.now(), unlocked: state.account.unlocked });
        return route.fallback();
      });
      await page.route("**/api/account/lock", async (route) => {
        sent.push(Date.now());
        const { locks, answers, fails, after = 0, breaks } = lock(state);
        if (breaks) return route.abort("connectionreset");
        if (fails) {
          await wait(after);
          return route.fulfill({ status: 400, contentType: "text/plain; charset=utf-8", body: fails });
        }
        if (locks === undefined) return undefined;
        await wait(locks);
        Object.assign(state.account, { unlocked: false, require_authentication: true });
        if (answers === undefined) return undefined;
        await wait(answers - locks);
        return route.fulfill({ json: { ...state.account, background_running: true } }).catch(() => {});
      });
    },
  });
  const { page, state, browser, errors } = fixture;
  const veil = page.locator(".account-veil:not(.lifting)"), said = veil.locator(".account-lock-wait"), field = veil.locator('input[type="password"]');
  // Every frame: whether the workbench can be seen and used, and what is on it.
  const watch = () => page.evaluate(() => {
    window.__frames = [];
    const started = performance.now();
    const look = () => {
      const veil = document.querySelector(".account-veil:not(.lifting)");
      window.__frames.push({ at: Math.round(performance.now() - started), covered: Boolean(veil), inert: Boolean(document.querySelector(".account-workbench[inert]")),
        words: Boolean(veil?.querySelector(".account-lock-wait .status-icon")), lock: Boolean(veil?.querySelector('input[type="password"]')) });
      requestAnimationFrame(look);
    };
    requestAnimationFrame(look);
  });
  const frames = () => page.evaluate(() => window.__frames);
  // From the first frame it is covered to the last, it is covered.
  const once = (list, end = list.length) => {
    const first = list.findIndex((frame) => frame.covered);
    assert.ok(first >= 0, "never covered");
    assert.deepEqual(list.slice(first, end).filter((frame) => !frame.covered || !frame.inert), [], "the workbench showed again");
    return list.slice(first, end);
  };
  const press = () => chooseAccountMenuItem(page, tr("锁定 Cage lite"), { lang });
  const shot = (label) => shots && page.screenshot({ path: `${shots}/acts-lock-${label}-${lang === "en" ? "en" : "zh"}-${theme}-${width}.png` });
  try {
    await page.locator(".startup-splash").waitFor({ state: "detached" });
    await page.locator(".workspace-sidebar").getByText("终端 1", { exact: true }).click();
    await page.locator(".terminal-lane:not([hidden])").waitFor();
    await watch();
    await scenario({ ...fixture, veil, said, field, reads, sent, frames, once, press, shot });
    assert.deepEqual(errors, []);
    console.log("PASS: " + name);
  } catch (error) {
    failures.push(name);
    console.log(`FAIL: ${name}\n  ${error.message.split("\n").slice(0, 6).join("\n  ")}`);
    if (process.env.CAGE_FAIL_SHOTS) await page.screenshot({ path: `${process.env.CAGE_FAIL_SHOTS}/lock-${name.replace(/\W+/g, "-").slice(0, 60)}.png` }).catch(() => {});
  } finally { await browser.close(); }
}

await run("covered at once, 正在锁定, then the lock", () => ({ locks: 3200, answers: 3200 }), async ({ page, veil, said, field, reads, sent, frames, once, press, shot }) => {
  await press();
  await veil.waitFor();
  assert.ok(Date.now() - sent[0] < 400, "not covered at once");
  assert.equal(await said.locator(".status-icon").count(), 0, "it says 正在锁定 at once");
  await page.keyboard.type("ls");
  await said.getByText(tr("正在锁定"), { exact: true }).waitFor({ timeout: 900 });
  await wait(300);
  await shot("cover");
  await field.waitFor();
  await wait(300);
  assert.equal(await page.evaluate(() => document.activeElement?.getAttribute("type")), "password");
  await shot("locked");
  assert.ok(reads.filter((read) => read.at > sent[0] && read.at < sent[0] + 3200 && read.unlocked).length, "no read of the account said unlocked meanwhile");
  const list = once(await frames());
  assert.ok(list.some((frame) => frame.words) && list.at(-1).lock);
  assert.equal(list.filter((frame, at) => frame.lock && list[at + 1] && !list[at + 1].lock).length, 0, "the lock came and went");
  // The same workbench under it.
  await field.fill("fixture-password");
  await page.keyboard.press("Enter");
  await veil.waitFor({ state: "detached" });
  await page.locator(".terminal-lane:not([hidden])").waitFor();
  assert.equal(sent.length, 1);
});

await run("a lock that comes at once says nothing", () => ({ locks: 30, answers: 60 }), async ({ field, frames, once, press }) => {
  await press();
  await field.waitFor();
  await wait(700);
  assert.equal(once(await frames()).some((frame) => frame.words), false, "正在锁定 came and went");
});

await run("words that came stay for a moment", () => ({ locks: 450, answers: 450 }), async ({ field, frames, once, press }) => {
  await press();
  await field.waitFor();
  const shown = once(await frames()).filter((frame) => frame.words);
  assert.ok(shown.length && shown.at(-1).at - shown[0].at > 330, `正在锁定 stood ${shown.length ? shown.at(-1).at - shown[0].at : 0} ms`);
});

await run("locked but not answered yet: the first read that says so brings the lock", () => ({ locks: 200 }), async ({ page, veil, field, frames, once, press }) => {
  await press();
  await field.waitFor({ timeout: 6000 });
  once(await frames());
  // Unlocked again before that answer: it stays unlocked.
  await field.fill("fixture-password");
  await page.keyboard.press("Enter");
  await veil.waitFor({ state: "detached" });
  await wait(3000);
  assert.equal(await veil.count(), 0, "covered again after unlocking");
});

await run("a lock that failed shows the workbench again and says why", () => ({ fails: "无法保存账户锁定状态，请重试", after: 700 }), async ({ page, veil, sent, press, shot }) => {
  await press();
  await veil.waitFor();
  const card = page.locator('.notice[data-state="fail"]', { hasText: lang === "en" ? "Couldn't lock: " : "锁定失败，原因是无法保存账户锁定状态" });
  await card.waitFor();
  await page.locator(".account-veil").waitFor({ state: "detached", timeout: 1500 });
  await shot("failed");
  assert.equal(await page.locator(".account-workbench[inert]").count(), 0);
  // Its requests go on, and it can be asked for again.
  await page.locator(".workspace-sidebar button", { hasText: tr("首页") }).or(page.locator(".sidebar-brand")).first().click();
  await press();
  await veil.waitFor();
  assert.equal(sent.length, 2);
});

await run("a connection that broke says so", () => ({ breaks: true }), async ({ page, veil, press }) => {
  await press();
  await page.locator('.notice[data-state="fail"]', { hasText: lang === "en" ? "Lock failed" : "锁定失败" }).waitFor();
  await veil.waitFor({ state: "detached", timeout: 1500 });
});

await run("no answer: nobody stays behind the cover", () => ({}), async ({ page, veil, said, frames, once, press }) => {
  await press();
  await said.getByText(tr("正在锁定"), { exact: true }).waitFor();
  await page.waitForTimeout(8000);
  once(await frames());
  await veil.waitFor({ state: "detached", timeout: 3500 });
  await page.locator('.notice[data-state="fail"]', { hasText: "10" }).waitFor();
  assert.equal(await page.locator(".account-workbench[inert]").count(), 0);
});

if (failures.length) throw new Error(`${failures.length} failed: ${failures.join("; ")}`);
console.log("lock cover smoke passed");
