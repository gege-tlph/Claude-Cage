import assert from "node:assert/strict";
import os from "node:os";
import path from "node:path";
import { createWorkbench, openSettings } from "./workbench-fixture.mjs";
import { FERRY_SERVER, LINK_A, LINK_B, ferryBackend, routeCalls } from "./ferry-fixture.mjs";

// The 「从 Ferry 导入」 card of 网络与代理 (ferry-import.jsx, inline
// ferry-setup.jsx) against ferry-fixture.mjs (audit 12-12, UI H1, H2, M1, M2,
// M4, R1). Nothing here reaches a running Cage or a Ferry server.
const { browser, page, state, errors } = await createWorkbench({ viewport: { width: 1280, height: 900 } });
const timeout = 20_000;
// CAGE_FERRY_CASE runs one case by its name (wrong-password, unreachable,
// silent, relay-change, english, leave, sign-out, put-back-fails,
// relay-is-ferry, account-relay, report, sign-in-again, dead-relay, held-relay,
// relay-update, stop-using, moved-exit, moved-sign-in, exits, unreachable-out, first-sign-in,
// no-route, untried, own-relay).
const only = process.env.CAGE_FERRY_CASE || "";
const ran = [];
const wanted = (name) => (!only || only === name) && Boolean(ran.push(name));

// A computer signed in before whose session ended (the password was reset):
// the relay subscription, the Ferry exits and route as given.
const setup = async ({ route = ["a2", "fj"], own = false, signedIn = false, maxDevices = 0, lang = "zh-CN", out = "", exits = 1, never = false, prepare = () => {} } = {}) => {
  // Each setup's routes are registered after the last ones, so they win.
  const { m, install } = ferryBackend(page, state);
  if (exits > 1) {
    m.ferryNodes.push({ id: "fs", name: "🇸🇬 SG", type: "vless" });
    m.ferryExits = [{ name: "🇯🇵 JP", region: "JP" }, { name: "🇸🇬 SG", region: "SG" }];
  }
  m.sources.push({ id: "relayA", name: "前置订阅", remote: true, host: "airport-a.example", interval_hours: 24, nodes: m.links[LINK_A].map((n) => ({ ...n })) });
  m.sources.push({ id: "ferry", name: "Ferry", remote: true, host: "ferry.example", interval_hours: 12, nodes: m.ferryNodes.map((n) => ({ ...n })) });
  if (own) m.sources.push({ id: "own", name: "自建", remote: false, nodes: [{ id: "own1", name: "🇺🇸 自建 VPS", type: "ss" }] });
  m.route = route;
  m.running = true;
  Object.assign(m.ferry, { server: FERRY_SERVER, user: "张三", source: "ferry", relay_source: "relayA", exits: m.ferryExits || [{ name: "🇯🇵 JP", region: "JP" }],
    signed_in: signedIn, session_ended: !signedIn && !out && !never, max_devices: maxDevices });
  // out: signed out, here ("own") or from another computer.
  if (out) Object.assign(m.ferry, { revoked: true, revoked_own: out === "own", cleanup: true, exits: [] });
  // never: not on Ferry, the proxy is the user's own.
  if (never) {
    m.sources = m.sources.filter(({ id }) => id !== "ferry");
    Object.assign(m.ferry, { server: "", user: "", source: "", exits: [] });
  }
  prepare(m);
  await install();
  await page.route("**/api/client/language", (r) => r.fulfill({ json: { language: lang, active: lang === "zh-CN" ? "zh-CN" : lang } }));
  state.status = { ...state.status, ready: true, vm_running: false, job: { running: false } };
  await page.reload();
  const en = lang === "en";
  await openSettings(page, { lang });
  await page.getByRole("button", { name: en ? "Network and proxy" : "网络与代理", exact: true }).click();
  // On Ferry the card is all there is of the proxy: no nodes, no tabs.
  const card = page.locator(".ferry-import").first();
  if (never) await page.getByRole("tab", { name: "外部导入", exact: true }).click();
  await card.waitFor({ timeout });
  if (!never) assert.equal(await page.getByRole("tab").count(), 0, "the proxy settings show on Ferry");
  return { m, card };
};
const signIn = async (card, password) => {
  await card.getByRole("button", { name: /^(登录 Ferry|Sign in to Ferry)$/ }).click();
  const form = page.locator(".ferry-setup");
  await form.locator("input[type=password]").fill(password);
  return form;
};
const submit = (form) => form.locator("button.account-submit");

try {
  // The organisation's report: the card says it is on, and its records show
  // what went out, under the privacy mask too. Off, the card says nothing of
  // it; the sign-in page names it either way.
  if (wanted("report")) {
    const { m, card } = await setup({ signedIn: true });
    assert.equal(await card.getByText(/企业上报/).count(), 0, "named while off");
    m.ferry.telemetry = true;
    const now = Math.floor(Date.now() / 1000);
    const events = [
      { t: now - 50, k: "unofficial", role: "proxy", tool: "helper", sure: true, severe: true, evidence: ["connected", "listening", "serves_api", "subscription_token"], port: 8317 },
      { t: now - 60, k: "host_login", app: "claude_code", email: "work@a.com", plan: "team", waiting: true },
      { t: now - 120, k: "job", job: "start", result: "failed", secs: 92, stage: "启动虚拟机", lead: "启动环境失败", reason: "原因未识别" },
      { t: now - 150, k: "refusal", app: "claude_code", email: "work@a.com", model: "claude-opus-5-6", category: "cyber", title: "检查服务器的开放端口" },
      { t: now - 3600, k: "exit_ip", ip: "203.0.113.7", to: now - 90 },
      { t: now - 3700, k: "system", version: "0.3.6", os: "windows", build: "26300", gpu: "NVIDIA GeForce RTX 4070", memory_gb: 31, display: "zink" },
    ];
    await page.route("**/api/ferry/telemetry", (route) => route.fulfill({ json: { on: true, domains: ["a.com"], accounts: ["bought@gmail.com"], titles: true, unlisted: 1, events } }));
    await page.reload();
    await openSettings(page, {});
    await page.getByRole("button", { name: "网络与代理", exact: true }).click();
    await card.getByText(/企业上报 · 已开启/).waitFor({ timeout });
    await card.getByRole("button", { name: "查看记录", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "企业上报" });
    const rows = dialog.getByRole("listitem");
    await rows.first().waitFor({ timeout });
    assert.equal(await rows.count(), 6);
    assert.match(await rows.nth(0).innerText(), /反代程序\s*helper · 连接 Claude 服务器 · 开放端口 · 提供兼容接口 · 保存订阅令牌 · 端口 8317/);
    assert.match(await rows.nth(3).innerText(), /被 Claude 安全机制拦截\s*work@a\.com · 网络安全 · claude-opus-5-6 · 「检查服务器的开放端口」/);
    assert.match(await rows.nth(1).innerText(), /在这台电脑上登录\s*待上报\s*Claude Code · work@a\.com/);
    assert.match(await rows.nth(2).innerText(), /启动环境\s*失败 · 启动虚拟机 · 原因未识别/);
    assert.match(await dialog.locator("dl").innerText(), /ferry\.example:8443[\s\S]*@a\.com、bought@gmail\.com[\s\S]*只报个数 · 1/);
    if (process.env.CAGE_SHOT_DIR) {
      await page.waitForTimeout(600); // The dialog has settled.
      await page.screenshot({ path: path.join(process.env.CAGE_SHOT_DIR, "ferry-report.png") });
    }
    await page.evaluate(() => { for (const key of Object.keys(localStorage)) if (key.includes("privacy-mask")) localStorage.removeItem(key); });
    await dialog.getByRole("button", { name: "关闭", exact: true }).click();
    await dialog.waitFor({ state: "detached", timeout });
    console.log("PASS report: the card, the records and their order");
  }

  // A wrong password through the route in use: nothing is applied before
  // Ferry checked the password, and the route stays (H2).
  if (wanted("wrong-password")) {
    const { m, card } = await setup();
    m.login = () => ({ status: 422, body: "Ferry 用户名或密码错误" });
    const form = await signIn(card, "wrong-password");
    await form.getByText(/已导入前置订阅/).waitFor({ timeout });
    await submit(form).click();
    await form.getByRole("alert").filter({ hasText: "Ferry 用户名或密码错误" }).waitFor({ timeout });
    assert.deepEqual(routeCalls(m), [], "the route changed before the password was checked");
    assert.deepEqual(m.route, ["a2", "fj"]);
    assert.equal(await form.locator("input[type=password]").getAttribute("aria-invalid"), "true");
  }
  // The address is above the user name here, as last used. One that is not
  // Ferry's is marked where it is.
  if (wanted("wrong-address")) {
    const { m, card } = await setup();
    m.login = () => ({ status: 502, body: "无法登录 Ferry：这个地址会跳转到别的网址", recovery: "ferry-address" });
    const form = await signIn(card, "wrong-password");
    const address = form.getByLabel("Ferry 配置或地址", { exact: true });
    assert.equal(await address.inputValue(), FERRY_SERVER);
    await address.fill("https://elsewhere.example/sub/token?f=cage");
    await submit(form).click();
    await form.getByRole("alert").filter({ hasText: "会跳转到别的网址" }).waitFor({ timeout });
    assert.equal(m.calls.findLast((call) => call.path === "/ferry/login").body.server, "https://elsewhere.example");
    assert.equal(await address.getAttribute("aria-invalid"), "true");
    assert.equal(await address.evaluate((input) => input === document.activeElement), true, "the wrong address has the focus");
    assert.equal(await form.locator("input[type=password]").getAttribute("aria-invalid"), "false");
    assert.deepEqual(m.route, ["a2", "fj"]);
  }
  // Ferry not reached through the best relay: once more through the next, the
  // route in use as it is.
  if (wanted("unreachable")) {
    const { m, card } = await setup({ route: ["own1"], own: true });
    let tries = 0;
    m.login = () => (++tries === 1
      ? { status: 502, body: "无法连接 Ferry：经前置连不上 Ferry 服务器", recovery: "ferry-unreachable" }
      : { status: 422, body: "Ferry 用户名或密码错误" });
    const form = await signIn(card, "wrong-password");
    await submit(form).click();
    await form.getByRole("alert").filter({ hasText: "Ferry 用户名或密码错误" }).waitFor({ timeout });
    assert.deepEqual(routeCalls(m), [], "the route in use changed for the sign-in");
    assert.deepEqual(m.route, ["own1"]);
    assert.deepEqual(m.calls.filter((call) => call.path === "/ferry/login").map(({ body }) => body.relay_node), ["a1", "a2"]);
  }
  // No silent buttons: a short password and an http:// link disable the
  // button and say why (M4).
  if (wanted("silent")) {
    const { card } = await setup();
    const form = await signIn(card, "short");
    assert.equal(await submit(form).isDisabled(), true);
    await form.getByText("密码至少 8 个字符").waitFor({ timeout });
    await form.getByRole("button", { name: "更换", exact: true }).click();
    await form.getByLabel("前置", { exact: true }).fill("http://airport-b.example/sub/b");
    await form.getByText("需要 HTTPS 订阅链接").waitFor({ timeout });
    assert.equal(await submit(form).isDisabled(), true);
    assert.equal(await form.getByLabel("前置", { exact: true }).getAttribute("aria-invalid"), "true");
  }
  // A new relay link while the route goes through the old relay: imported as
  // its own source, the chain moves to it, then the old one goes (H1).
  if (wanted("relay-change")) {
    const { m, card } = await setup();
    const form = await signIn(card, "correct-horse");
    await form.getByRole("button", { name: "更换", exact: true }).click();
    await form.getByLabel("前置", { exact: true }).fill(LINK_B);
    // The password was typed before: one click goes on through the sign-in.
    await submit(form).click();
    await page.getByText("代理链已就绪").waitFor({ timeout });
    assert.equal(m.calls.some((call) => ["/proxy/edit", "/proxy/refresh"].includes(call.path) && call.body.id === "relayA"), false, "the old relay was updated in place");
    assert.deepEqual(m.route, ["b1", "fj"]);
    assert.deepEqual(m.sources.map((source) => source.id).sort(), ["ferry", "src-3"], "the replaced relay stayed");
    assert.equal(m.calls.find((call) => call.path === "/proxy/import")?.body.url, LINK_B);
  }
  // A 前置 kept from before stays the one in use unless another is taken: a
  // setup code's own on the sign-in page, one picked and left with 返回, and
  // one that failed and was emptied again (审查 12-31).
  if (wanted("kept-relay")) {
    const spare = { id: "l1", client: "FlClash", name: "备用", current: true, refreshable: false, list: [{ id: "d1", name: "🇯🇵 日本 D1", type: "ss" }] };
    const code = `ferry1_${Buffer.from(JSON.stringify({ s: FERRY_SERVER, u: "张三", p: "correct-horse", r: LINK_B })).toString("base64url")}`;
    for (const way of ["code", "back", "emptied", "emptied-back"]) {
      const { m, card } = await setup();
      m.locals = [spare];
      if (way.startsWith("emptied")) m.deadRelays = new Set(["d1"]);
      const form = await signIn(card, "correct-horse");
      const relay = form.getByLabel("前置", { exact: true });
      if (way === "code") {
        await form.getByLabel("Ferry 配置或地址", { exact: true }).evaluate((input, value) => {
          const clipboardData = new DataTransfer();
          clipboardData.setData("text", value);
          input.dispatchEvent(new ClipboardEvent("paste", { clipboardData, bubbles: true, cancelable: true }));
        }, code);
      } else {
        await form.getByRole("button", { name: "更换", exact: true }).click();
        await relay.click();
        await page.getByRole("option", { name: /FlClash/ }).click();
        if (way.startsWith("emptied")) {
          await submit(form).click();
          await form.getByRole("alert").waitFor({ timeout });
        }
        if (way === "emptied") {
          await relay.click();
          await page.getByRole("option", { name: "自定义" }).click();
          await submit(form).click();
        } else await form.getByRole("button", { name: "返回", exact: true }).click();
      }
      if (way !== "emptied") {
        await form.getByText(/airport-a\.example/).waitFor({ timeout });
        await submit(form).click();
      }
      await page.getByText("代理链已就绪").waitFor({ timeout });
      assert.ok(m.sources.some(({ id }) => id === "relayA"), `${way}: the kept 前置 was deleted`);
      assert.match(m.route[0], /^a/, `${way}: another 前置 was used`);
      assert.equal(m.calls.some(({ path }) => path === "/proxy/import"), false, `${way}: the link was imported`);
    }
  }
  // With the environment, and so the core, stopped: a sign-in Ferry refuses
  // leaves the saved chain and its 前置, whatever was tried; tries given up
  // leave nothing once a chain is in; and 返回 after the sign-in goes to the
  // steps, not to a second password.
  if (wanted("given-up")) {
    const spare = { id: "l1", file: "f1", client: "FlClash", name: "备用", current: true, refreshable: false, list: [{ id: "d1", name: "🇯🇵 日本 D1", type: "ss" }] };
    const { m, card } = await setup();
    m.running = false;
    m.locals = [spare, { ...spare, id: "l2", file: "f2", name: "另一个", list: [{ id: "g1", name: "G1", type: "ss" }] }];
    m.login = () => ({ status: 422, body: "Ferry 用户名或密码错误" });
    for (const pick of [/备用/, /另一个/, /备用/]) {
      const form = await signIn(card, "wrong-password");
      await form.getByRole("button", { name: "更换", exact: true }).click();
      await form.getByLabel("前置", { exact: true }).click();
      await page.getByRole("option", { name: pick }).click();
      await submit(form).click();
      await form.getByRole("alert").filter({ hasText: "用户名或密码错误" }).waitFor({ timeout });
      await form.getByRole("button", { name: "关闭", exact: true }).click();
      assert.deepEqual(m.route, ["a2", "fj"], "the saved chain is gone");
      assert.ok(m.sources.some(({ id }) => id === "relayA"), "the kept 前置 was deleted");
      m.running = false;
    }
    assert.equal(m.sources.filter(({ id }) => id === "relay-l1").length, 1, "each try added a copy");
    m.login = () => undefined;
    m.pairWorks = () => false;
    const form = await signIn(card, "correct-horse");
    await form.getByText(/airport-a\.example/).waitFor({ timeout });
    await submit(form).click();
    await form.getByRole("button", { name: "修改" }).click({ timeout });
    await form.getByRole("button", { name: "返回", exact: true }).click();
    assert.equal(await form.locator("input[type=password]").count(), 0, "asked for the password again");
    m.pairWorks = () => true;
    await form.getByRole("button", { name: "重试" }).click();
    await page.getByText("代理链已就绪").waitFor({ timeout });
    assert.deepEqual(m.sources.map(({ id }) => id).sort(), ["ferry", "relayA"], "tries given up left their 前置");
  }
  // English page: Ferry refuses the relay as its own link. The page knows by
  // the code, not the Chinese text, and goes back to the relay link (M1).
  if (wanted("english")) {
    const { m, card } = await setup({ lang: "en" });
    m.login = () => ({ status: 409, body: "前置订阅不能用 Ferry 的订阅链接", recovery: "ferry-relay-is-ferry" });
    const form = await signIn(card, "correct-horse");
    await submit(form).click();
    await form.getByLabel("Relay", { exact: true }).waitFor({ timeout });
    assert.equal(await form.locator("input[type=password]").count(), 0, "the sign-in page stayed");
    await form.getByText(/can't be the Ferry subscription link/).first().waitFor({ timeout });
  }
  // Leaving the card while the chain is tried: no further pair is applied,
  // and the route in use before goes back (M2).
  if (wanted("leave")) {
    const { m, card } = await setup({ route: ["own1"], own: true });
    m.routeHold = 1500;
    m.pairWorks = (relay) => relay !== "a2";
    const form = await signIn(card, "correct-horse");
    await submit(form).click();
    for (const deadline = Date.now() + timeout; !routeCalls(m).includes("a2>fj"); await page.waitForTimeout(50)) {
      assert.ok(Date.now() < deadline, "the chain was not tried");
    }
    await page.getByRole("button", { name: "通用", exact: true }).click();
    await page.waitForTimeout(5000);
    assert.deepEqual(routeCalls(m), ["a2>fj", "own1"], "a pair was applied after the card was left");
    assert.deepEqual(m.route, ["own1"]);
  }
  // 退出 Ferry on a limited account asks in one sentence (R1).
  if (wanted("sign-out")) {
    for (const [lang, button, cancel] of [["zh-CN", "退出 Ferry", "取消"], ["en", "Sign out of Ferry", "Cancel"]]) {
      const { card } = await setup({ signedIn: true, maxDevices: 2, lang });
      await card.getByRole("button", { name: button, exact: true }).click();
      const dialog = page.getByRole("dialog");
      if (lang === "zh-CN") await dialog.getByText("退出后外网将暂停，重新登录 Ferry 后恢复。").waitFor({ timeout });
      const before = page.viewportSize();
      // The scrim lies over the status bar too, which is no part of the page.
      const under = await page.evaluate(() => {
        const bar = document.querySelector(".status-bar").getBoundingClientRect();
        return document.elementFromPoint(bar.left + bar.width / 2, bar.top + bar.height / 2)?.className;
      });
      assert.match(String(under), /modal-scrim/, "the status bar stays above the dialog");
      // The text keeps the title's distance from the border, however narrow
      // the window: 820 by 558 is the app's smallest, 420 a browser page.
      for (const [width, height] of [[1280, 900], [820, 558], [420, 640]]) {
        await page.setViewportSize({ width, height });
        await page.waitForTimeout(300);
        const inset = await dialog.evaluate((modal) => {
          const box = modal.getBoundingClientRect(), title = modal.querySelector("h2").getBoundingClientRect();
          const head = modal.querySelector(".modal-head").getBoundingClientRect(), foot = modal.querySelector(".modal-footer").getBoundingClientRect();
          const rects = [...modal.querySelectorAll("p")].flatMap((text) => {
            const range = document.createRange();
            range.selectNodeContents(text);
            return [...range.getClientRects()];
          });
          return { left: Math.min(...rects.map((r) => r.left)) - box.left, title: title.left - box.left, right: box.right - Math.max(...rects.map((r) => r.right)),
            top: Math.min(...rects.map((r) => r.top)) - head.bottom, bottom: foot.top - Math.max(...rects.map((r) => r.bottom)) };
        });
        const at = `${lang} ${width}: ${JSON.stringify(inset)}`;
        assert.ok(Math.abs(inset.left - inset.title) <= 1 && inset.right >= 22 && inset.top >= 12 && inset.bottom >= 10, `the text is too near the border, ${at}`);
        console.log(`sign-out dialog, ${at}`);
        if (process.env.CAGE_SHOT_DIR) await page.screenshot({ path: `${process.env.CAGE_SHOT_DIR}/sign-out-${lang}-${width}.png` });
      }
      await page.setViewportSize(before);
      await dialog.getByRole("button", { name: cancel, exact: true }).click();
      // 公司 leaves the settings with the sign-in, on whichever page they are.
      const company = page.locator(".settings-sidebar").getByRole("button", { name: lang === "en" ? "Company" : "公司", exact: true });
      await company.waitFor({ timeout });
      await card.getByRole("button", { name: button, exact: true }).click();
      await dialog.getByRole("button", { name: lang === "en" ? "Sign out" : "退出", exact: true }).click();
      await company.waitFor({ state: "detached", timeout });
    }
  }
  // The route to put back is gone (its node removed meanwhile) when no pair
  // works: the first pair stays, never a relay as the exit.
  if (wanted("put-back-fails")) {
    const { m, card } = await setup({ route: ["own1"], own: true });
    m.pairWorks = () => false;
    m.failSelect.add("own1");
    const form = await signIn(card, "correct-horse");
    await submit(form).click();
    await form.getByRole("alert").filter({ hasText: "前置节点都连不上 Ferry 出口" }).waitFor({ timeout });
    assert.deepEqual(routeCalls(m).slice(-2), ["own1", "a2>fj"], "no pair stayed after the put-back failed");
    assert.deepEqual(m.route, ["a2", "fj"]);
  }
  // Ferry refuses the relay as its own link; the corrected link is imported
  // once, the sign-in goes through it, and the wrong one goes (review 12-12
  // #3: it looped, importing a copy each time).
  if (wanted("relay-is-ferry")) {
    const { m, card } = await setup();
    m.login = (body) => (body.relay_source === "relayA"
      ? { status: 409, body: "前置订阅不能用 Ferry 的订阅链接", recovery: "ferry-relay-is-ferry" } : undefined);
    const form = await signIn(card, "correct-horse");
    await submit(form).click();
    await form.getByLabel("前置", { exact: true }).waitFor({ timeout });
    await form.getByLabel("前置", { exact: true }).fill(LINK_B);
    // The password was typed before: one click goes on through the sign-in.
    await submit(form).click();
    await page.getByText("代理链已就绪").waitFor({ timeout });
    assert.equal(m.calls.filter((call) => call.path === "/proxy/import").length, 1, "the corrected link was imported more than once");
    assert.deepEqual(m.route, ["b1", "fj"]);
    assert.equal(m.sources.some((source) => source.id === "relayA"), false, "the wrong relay stayed");
  }
  // A Claude account goes through the old relay: it stays (review 12-12 #11).
  if (wanted("account-relay")) {
    const { m, card } = await setup();
    await page.route("**/api/claude-accounts*", (r) => (r.request().method() === "GET"
      ? r.fulfill({ json: { accounts: [{ id: "a".repeat(24), proxy_node_id: "fj", proxy_via_id: "a1" }] } }) : r.fallback()));
    const form = await signIn(card, "correct-horse");
    await form.getByRole("button", { name: "更换", exact: true }).click();
    await form.getByLabel("前置", { exact: true }).fill(LINK_B);
    // The password was typed before: one click goes on through the sign-in.
    await submit(form).click();
    await page.getByText("代理链已就绪").waitFor({ timeout });
    assert.deepEqual(m.route, ["b1", "fj"]);
    assert.equal(m.sources.some((source) => source.id === "relayA"), true, "the relay an account uses was removed");
  }
  // Signed out and in again: the chain of before stays as it is, whoever signed
  // the computer out, and with the core stopped too.
  if (wanted("sign-in-again")) {
    for (const [out, says, running] of [["own", "已退出 Ferry · 外网已暂停", true], ["elsewhere", "这台电脑已被注销 · 外网已暂停", false]]) {
      const { m, card } = await setup({ out, prepare: (m) => { m.running = running; } });
      await card.getByText(says).waitFor({ timeout });
      assert.equal(await card.getByRole("button", { name: "退出 Ferry", exact: true }).count(), 0);
      const form = await signIn(card, "correct-horse");
      await submit(form).click();
      await page.getByText("代理链已就绪").waitFor({ timeout });
      assert.deepEqual(routeCalls(m), [], `${out}: the route changed`);
      assert.deepEqual(m.route, ["a2", "fj"]);
      assert.equal(m.calls.filter((call) => call.path === "/proxy/restart").length, running ? 0 : 1);
      await page.getByRole("button", { name: "完成", exact: true }).click();
      await card.getByRole("button", { name: "退出 Ferry", exact: true }).waitFor({ timeout });
    }
  }
  // The first sign-in makes the proxy Ferry's part way: its page stays through
  // the settings' own refresh, to the end.
  if (wanted("first-sign-in")) {
    const { m, card } = await setup({ route: ["own1"], own: true, never: true });
    m.loginHold = 6000;
    const form = await signIn(card, "correct-horse");
    await submit(form).click();
    await page.getByText("代理链已就绪").waitFor({ timeout });
    assert.deepEqual(m.route, ["a2", "fj"]);
    assert.ok(m.sources.some(({ id }) => id === "own"), "the user's own source went");
    await page.getByRole("button", { name: "完成", exact: true }).click();
    await card.getByRole("button", { name: "更换前置", exact: true }).waitFor({ timeout });
    assert.equal(await page.getByRole("tab").count(), 0);
  }
  // No route in use: the 前置 is only connected, and a sign-in that fails
  // leaves no exit nobody chose. When no exit answers, another airport may
  // still carry another of them.
  if (wanted("no-route")) {
    const { m, card } = await setup({ route: [], never: true, exits: 2, prepare: (m) => { m.running = false; } });
    m.login = () => ({ status: 422, body: "Ferry 用户名或密码错误" });
    let form = await signIn(card, "wrong-password");
    await submit(form).click();
    await form.getByRole("alert").filter({ hasText: "用户名或密码错误" }).waitFor({ timeout });
    assert.deepEqual([m.route, m.connecting], [[], "a1"]);
    m.login = () => undefined;
    m.pairWorks = (relay, exit) => relay.startsWith("b") && exit === "fs";
    await form.locator("input[type=password]").fill("correct-horse");
    await submit(form).click();
    await form.getByRole("alert").filter({ hasText: "前置节点都连不上 Ferry 出口" }).waitFor({ timeout });
    await form.getByRole("button", { name: "修改" }).click();
    await form.getByLabel("前置", { exact: true }).fill(LINK_B);
    await submit(form).click();
    await page.getByText("代理链已就绪").waitFor({ timeout });
    assert.equal(m.route[1], "fs", "only the exit put on first was tried");
  }
  // An exit that never answered: 不再使用 Ferry is there without signing out.
  if (wanted("untried")) {
    const { m, card } = await setup({ signedIn: true, prepare: (m) => { m.untried = "fj"; } });
    await card.getByRole("button", { name: "不再使用 Ferry", exact: true }).waitFor({ timeout });
    await card.getByRole("button", { name: "恢复", exact: true }).waitFor({ timeout });
    m.untried = "";
    await card.getByRole("button", { name: "不再使用 Ferry", exact: true }).waitFor({ state: "detached", timeout });
  }
  // A subscription the user added stays when another 前置 takes its place.
  if (wanted("own-relay")) {
    const { m, card } = await setup({ signedIn: true, prepare: (m) => {
      Object.assign(m.sources.find(({ id }) => id === "relayA"), { name: "我的机场" });
    } });
    await card.getByRole("button", { name: "更换前置", exact: true }).click();
    await page.locator('input[name="relay"]').fill(LINK_B);
    await page.getByRole("button", { name: "更换", exact: true }).click();
    await card.getByRole("button", { name: "退出 Ferry", exact: true }).waitFor({ timeout });
    assert.deepEqual(m.route, ["b1", "fj"]);
    assert.ok(m.sources.some(({ id }) => id === "relayA"), "the user's own subscription was deleted");
  }
  // Its 前置 is dead by then: another carries it to the same exit, though Ferry
  // has a second one; with none, the route is as it was.
  if (wanted("dead-relay")) {
    const { m, card } = await setup({ out: "own", exits: 2 });
    m.pairWorks = () => false;
    const form = await signIn(card, "correct-horse");
    await submit(form).click();
    await form.getByRole("alert").filter({ hasText: "前置节点都连不上 Ferry 出口" }).waitFor({ timeout });
    assert.ok(routeCalls(m).every((route) => route.endsWith(">fj")), routeCalls(m).join());
    assert.deepEqual(m.route, ["a2", "fj"]);
    m.pairWorks = (relay) => relay === "a1";
    await form.getByRole("button", { name: "重试" }).click();
    await page.getByText("代理链已就绪").waitFor({ timeout });
    assert.deepEqual(m.route, ["a1", "fj"]);
  }
  // 更换前置 while signed out: the exit answers nobody, the new 前置 only takes
  // the old one's place.
  if (wanted("held-relay")) {
    const { m, card } = await setup({ out: "own" });
    m.pairWorks = () => false;
    await card.getByRole("button", { name: "更换前置", exact: true }).click();
    await page.locator('.ferry-import input[name="relay"], .ferry-setup input[name="relay"]').first().fill(LINK_B);
    await page.getByRole("button", { name: "更换", exact: true }).click();
    await card.getByRole("button", { name: "登录 Ferry", exact: true }).waitFor({ timeout });
    assert.deepEqual(m.route, ["b1", "fj"]);
    assert.deepEqual(m.sources.map(({ id }) => id).sort(), ["ferry", "src-3"], "the replaced 前置 stayed");
  }
  // 更换前置 with nothing filled in: the same subscription downloaded anew. One
  // that fails leaves the old one and takes itself away.
  if (wanted("relay-update")) {
    const { m, card } = await setup({ signedIn: true });
    await card.getByRole("button", { name: "更换前置", exact: true }).click();
    const update = page.getByRole("button", { name: "更新", exact: true });
    m.pairWorks = (relay) => !relay.endsWith("+");
    await update.click();
    await page.getByRole("alert").filter({ hasText: "已保留原来的前置" }).waitFor({ timeout });
    assert.deepEqual(m.route, ["a2", "fj"]);
    for (const deadline = Date.now() + timeout; m.sources.length > 2; await page.waitForTimeout(50)) assert.ok(Date.now() < deadline, "the failed download stayed");
    m.pairWorks = () => true;
    if (process.env.CAGE_SHOT_DIR) await page.screenshot({ path: path.join(process.env.CAGE_SHOT_DIR, "ferry-relay-update.png") });
    await update.click();
    await card.getByRole("button", { name: "退出 Ferry", exact: true }).waitFor({ timeout });
    assert.deepEqual(m.route, ["a2+", "fj"]);
    assert.equal(m.sources.some(({ id }) => id === "relayA"), false, "the replaced 前置 stayed");
    assert.deepEqual(m.calls.filter((call) => call.path === "/proxy/import").map(({ body }) => body.like), ["relayA", "relayA"]);
    // Nor does a new one without a working node stay, tried twice.
    m.deadRelays = new Set(["b1", "b2"]);
    await card.getByRole("button", { name: "更换前置", exact: true }).click();
    await page.locator('.ferry-setup input[name="relay"]').fill(LINK_B);
    for (let times = 1; times < 3; times++) {
      await page.getByRole("button", { name: "更换", exact: true }).click();
      await page.getByRole("alert").filter({ hasText: "已保留原来的前置" }).waitFor({ timeout });
      for (const deadline = Date.now() + timeout; m.sources.length > 2 || m.calls.filter((call) => call.path === "/proxy/import").length < 2 + times; await page.waitForTimeout(50)) assert.ok(Date.now() < deadline, "the 前置 without a working node stayed");
    }
    assert.deepEqual(m.route, ["a2+", "fj"]);
  }
  // 不再使用 Ferry: only once signed out, and the nodes are there again.
  if (wanted("stop-using")) {
    const { m, card } = await setup({ signedIn: true, maxDevices: 2 });
    assert.equal(await card.getByRole("button", { name: "不再使用 Ferry" }).count(), 0);
    await card.getByRole("button", { name: "退出 Ferry", exact: true }).click();
    await page.getByRole("dialog").getByRole("button", { name: "退出", exact: true }).click();
    await card.getByText("已退出 Ferry · 外网已暂停").waitFor({ timeout });
    assert.deepEqual(m.route, ["a2", "fj"], "signing out moved the exit");
    await card.getByRole("button", { name: "不再使用 Ferry", exact: true }).click();
    await page.getByRole("dialog").getByRole("button", { name: "不再使用", exact: true }).click();
    const nodes = page.getByRole("tab", { name: "节点", exact: true });
    await nodes.waitFor({ timeout });
    assert.equal(await nodes.getAttribute("aria-selected"), "true");
    assert.deepEqual(m.sources.map(({ id }) => id), ["relayA"]);
    assert.deepEqual(m.route, []);
  }
  // Ferry out of reach for 退出 Ferry: this computer can still leave it.
  if (wanted("unreachable-out")) {
    const { m, card } = await setup({ signedIn: true, maxDevices: 2 });
    m.logout = () => ({ status: 502, body: "退出 Ferry 失败，原因是无法连接 Ferry。解决建议：稍后重试。" });
    await card.getByRole("button", { name: "退出 Ferry", exact: true }).click();
    await page.getByRole("dialog").getByRole("button", { name: "退出", exact: true }).click();
    await card.getByRole("alert").waitFor({ timeout });
    await card.getByRole("button", { name: "不再使用 Ferry", exact: true }).waitFor({ timeout });
  }
  // The company moved the exit: the country is named, and nothing happens
  // before the person takes it.
  if (wanted("moved-exit")) {
    for (const lang of ["zh-CN", "en"]) {
      const { m, card } = await setup({ signedIn: true, lang, prepare: (m) => { m.ferry.exit_moved = { from: "US", to: "JP" }; } });
      const row = card.locator(".ferry-exit-moved");
      await row.getByText(lang === "en" ? /Exit moved from (the )?(US|United States) to Japan/ : /出口已从美国换到日本/).waitFor({ timeout });
      if (process.env.CAGE_SHOT_DIR) await page.screenshot({ path: path.join(process.env.CAGE_SHOT_DIR, `ferry-moved-${lang}.png`) });
      await row.getByRole("button").click();
      const dialog = page.getByRole("dialog");
      if (process.env.CAGE_SHOT_DIR) { await page.waitForTimeout(500); await page.screenshot({ path: path.join(process.env.CAGE_SHOT_DIR, `ferry-moved-ask-${lang}.png`) }); }
      assert.equal(m.calls.some((call) => call.path === "/ferry/exit"), false, "taken without asking");
      await dialog.locator(".ferry-confirm-ok").click();
      await row.waitFor({ state: "detached", timeout });
      assert.deepEqual(m.calls.find((call) => call.path === "/ferry/exit").body, { country: "JP" });
    }
  }
  // Moved while this computer was signed out: the sign-in goes through, and the
  // card asks. The check fails with each pair until then.
  if (wanted("moved-sign-in")) {
    const { m, card } = await setup({ out: "own" });
    // Two relays away from the exit's region are compared, the first the faster.
    m.sources.find(({ id }) => id === "relayA").nodes = [{ id: "a1", name: "🇭🇰 香港 A1", type: "trojan" }, { id: "a2", name: "🇸🇬 新加坡 A2", type: "trojan" }];
    m.checkError = "联网检查未通过，原因是公司的出口从 US 换到了 JP。解决建议：在「网络与代理」确认新出口。";
    m.login = () => { m.ferry.exit_moved = { from: "US", to: "JP" }; };
    const form = await signIn(card, "correct-horse");
    await submit(form).click();
    await card.locator(".ferry-exit-moved").getByText(/出口已从美国换到日本/).waitFor({ timeout });
    assert.equal(await page.locator(".ferry-setup").count(), 0, "the sign-in page stayed");
    const tried = routeCalls(m);
    assert.ok(tried.length === 3 && tried[0] === tried[2] && tried[1] !== tried[0], tried.join());
    assert.equal(m.route.at(-1), "fj");
  }
  // Another of the company's exits: asked first, checked, and the one before
  // comes back when it does not answer.
  if (wanted("exits")) {
    const { m, card } = await setup({ signedIn: true, exits: 2 });
    const take = async () => {
      await card.getByRole("combobox", { name: "Ferry 出口" }).click();
      await page.getByRole("option", { name: "🇸🇬 SG" }).click();
      await page.getByRole("dialog").getByRole("button", { name: "更换", exact: true }).click();
    };
    m.pairWorks = (relay, exit) => exit === "fj";
    await take();
    await card.getByRole("alert").waitFor({ timeout });
    assert.deepEqual(routeCalls(m), ["a2>fs", "a2>fj"]);
    m.pairWorks = () => true;
    await take();
    await page.waitForFunction(() => !document.querySelector(".ferry-import .account-error"), null, { timeout });
    for (const deadline = Date.now() + timeout; m.route[1] !== "fs"; await page.waitForTimeout(50)) assert.ok(Date.now() < deadline, m.route.join());
    assert.deepEqual(m.route, ["a2", "fs"]);
  }
  assert.deepEqual(errors, []);
  console.log(`PASS ferry import (${ran.join(", ")})`);
} catch (error) {
  await page.screenshot({ path: path.join(os.tmpdir(), "ferry-import-smoke-failure.png") }).catch(() => {});
  console.error(await page.locator("body").innerText().catch(() => ""));
  throw error;
} finally {
  await browser.close();
}
