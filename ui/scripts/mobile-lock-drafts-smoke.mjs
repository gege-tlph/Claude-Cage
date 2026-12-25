// The phone page while the computer is locked, or quit its window and runs on:
// it shows nothing of the session, and after unlocking the draft, the queue and
// a message whose arrival was not confirmed are there again. A page that lost
// its authorization, or finds another account on the computer, has none of
// them. In the phone app and in a browser. No request reaches a running Cage.
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const { chromium } = createRequire(import.meta.url)(process.env.CAGE_PLAYWRIGHT_MODULE || "playwright");
const base = process.env.CAGE_UI_URL || "http://127.0.0.1:5198";
const shots = process.env.CAGE_SHOTS || "";
const id = "11111111-1111-4111-8111-111111111111";
const browser = await chromium.launch({ headless: true, executablePath: process.env.CAGE_TEST_BROWSER_PATH });

async function open(kind) {
  const context = await browser.newContext({
    viewport: { width: 390, height: 780 }, colorScheme: process.env.CAGE_SHOTS_THEME || "light",
    ...(kind === "app" ? { userAgent: "Mozilla/5.0 (Linux; Android 15) CageMobile/1", isMobile: true, hasTouch: true } : {}),
  });
  const page = await context.newPage();
  page.setDefaultTimeout(8000);
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  // running: a turn is under way, so what is sent waits in the queue.
  const host = { state: "open", account: "a".repeat(32), running: true, revision: 1, lose: false, turns: [], messages: [] };
  const session = () => ({
    id, workspace: "/p/site", title: "首页改版", revision: host.revision, generation: "g", updated_at: new Date().toISOString(), can_send: true, terminal_available: true,
    active: host.running, turns: [{ id: "turn-1", prompt: "把首页改成两栏", text: "已经改好", status: host.running ? "running" : "completed", tools: [] }, ...host.turns],
  });
  await page.route("**/api/**", (route) => {
    const request = route.request(), path = new URL(request.url()).pathname.replace("/api/mobile/cli", "");
    const refuse = (status, body) => route.fulfill({ status, contentType: "text/plain; charset=utf-8", body });
    if (host.state === "locked") return refuse(423, "Cage lite 已锁定，请先登录\n");
    if (host.state === "expired") return refuse(401, "请从 Cage lite 应用重新打开工作台\n");
    if (path === "/projects") return route.fulfill({ json: { host: "DESKTOP-7Q4N8K2", ready: true, shared_sessions: true, account: host.account, projects: [{ path: "/p/site", name: "网站改版", folders: ["/p/site"] }] } });
    if (path === "/sessions") { const { turns: _, ...summary } = session(); return route.fulfill({ json: { sessions: [summary] } }); }
    if (path.endsWith("/account")) return route.fulfill({ json: { session: { id }, supported: false, candidates: [] } });
    if (path.endsWith("/messages")) {
      const message = request.postDataJSON();
      host.messages.push(message);
      if (host.lose) return route.abort();
      host.revision++;
      if (!host.turns.some((turn) => turn.id === message.request_id)) host.turns.push({ id: message.request_id, prompt: message.text, text: "好", status: "completed", tools: [] });
    }
    return route.fulfill({ json: session() });
  });
  await page.goto(new URL("/mobile.html", base).href);
  await page.getByRole("button", { name: "首页改版", exact: true }).first().click();
  const field = page.getByLabel("消息", { exact: true });
  await field.waitFor();
  // In the app the session is chosen in the drawer, which keeps the focus until
  // it is gone.
  await page.locator("dialog[open]").waitFor({ state: "detached" });
  return {
    page, host, field, context, errors,
    queued: page.getByRole("article", { name: "排队待发消息" }),
    shown: (text) => page.evaluate((text) => document.documentElement.outerHTML.includes(text)
      || [...document.querySelectorAll("textarea, input")].some((node) => node.value.includes(text)), text),
    closed: async (state) => { host.state = state; await page.locator("main > .notice").filter({ hasText: state === "locked" ? "已锁定" : "连接授权已失效" }).waitFor(); },
    again: async () => { host.state = "open"; await page.locator("main > .notice").getByRole("button", { name: "重新读取" }).click(); await field.waitFor(); await page.waitForTimeout(300); },
    write: async () => {
      await field.fill("排队的第一条");
      await page.getByRole("button", { name: "加入待发队列" }).click();
      await field.fill("排队的第二条");
      await page.getByRole("button", { name: "加入待发队列" }).click();
      await field.fill("写了一半，还没有发送");
    },
    shot: async (name) => { if (shots) await page.screenshot({ path: `${shots}/lock-phone-${kind}-${name}.png` }); },
  };
}

const drafted = ["排队的第一条", "排队的第二条", "写了一半，还没有发送"];
try {
  for (const kind of ["app", "browser"]) {
    // Locked and unlocked, twice: nothing shows meanwhile, all of it after.
    let phone = await open(kind);
    let { page, host, field, queued } = phone;
    await phone.write();
    await phone.shot("draft");
    for (let round = 0; round < 2; round++) {
      await phone.closed("locked");
      for (const text of [...drafted, "把首页改成两栏", "首页改版"]) assert.equal(await phone.shown(text), false, `${kind}: "${text}" shows while locked`);
      if (!round) await phone.shot("locked");
      await phone.again();
      assert.equal(await field.inputValue(), drafted[2], `${kind}: the draft is gone after the lock`);
      assert.deepEqual((await queued.allInnerTexts()).map((text) => text.split("\n").at(-1)), drafted.slice(0, 2), `${kind}: the queue is gone after the lock`);
    }
    await phone.shot("unlocked");
    assert.deepEqual(host.messages, [], "a queued message went out while the turn ran");
    // The queue goes on, in order and once each.
    host.running = false; host.revision++;
    for (let wait = 0; host.messages.length < 2 && wait < 100; wait++) await page.waitForTimeout(100);
    assert.deepEqual(host.messages.map((message) => message.text), drafted.slice(0, 2));
    assert.equal(await field.inputValue(), drafted[2], "the draft went with the queue");
    assert.deepEqual(phone.errors, []);
    await phone.context.close();

    // The lock comes before a message's arrival is confirmed: after it the
    // message is read for, and sent again under its own number.
    phone = await open(kind);
    ({ page, host, field } = phone);
    host.running = false; host.revision++; host.lose = true;
    await page.getByRole("button", { name: "发送", exact: true }).waitFor();
    await field.fill("没有确认的消息");
    await page.getByRole("button", { name: "发送", exact: true }).click();
    await page.getByText(/确认送达中|送达未确认/).waitFor();
    await phone.closed("locked");
    assert.equal(await phone.shown("没有确认的消息"), false);
    host.lose = false;
    await phone.again();
    assert.equal(await phone.shown("没有确认的消息"), true, `${kind}: the unconfirmed message is gone after the lock`);
    for (let wait = 0; !host.turns.length && wait < 100; wait++) await page.waitForTimeout(100);
    assert.equal(host.turns.length, 1);
    assert.equal(new Set(host.messages.map((message) => message.request_id)).size, 1, "the message was sent as another one");
    await phone.context.close();

    // The authorization is gone: so is everything not sent.
    phone = await open(kind);
    await phone.write();
    await phone.closed("expired");
    await phone.again();
    for (const text of drafted) assert.equal(await phone.shown(text), false, `${kind}: "${text}" outlived the authorization`);
    await phone.context.close();

    // Another account behind the lock, and one met without having seen a lock.
    for (const lockSeen of [true, false]) {
      phone = await open(kind);
      await phone.write();
      if (lockSeen) { await phone.closed("locked"); phone.host.account = "b".repeat(32); await phone.again(); }
      else {
        phone.host.account = "b".repeat(32);
        await phone.page.evaluate(() => window.dispatchEvent(new Event("online")));
        await phone.queued.first().waitFor({ state: "detached" });
      }
      for (const text of drafted) assert.equal(await phone.shown(text), false, `${kind}: "${text}" shows to another account`);
      assert.deepEqual(phone.host.messages, []);
      assert.deepEqual(phone.errors, []);
      await phone.context.close();
    }
    console.log(`PASS: ${kind}`);
  }
} finally { await browser.close(); }
