// The first run's one page: the administrator's setup code in one field, the
// 前置 in the other. That one lists what the employee's own proxy software
// has, takes a subscription or node links, and one click goes on to the end.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";
import { ferryBackend } from "./ferry-fixture.mjs";

const timeout = 15000;
// As Ferry's console made it (its own sample).
const CODE = "ferry1_eyJzIjoiaHR0cHM6Ly9mZXJyeS5leGFtcGxlOjg0NDMiLCJ1Ijoi5byg5LiJIOagt-S-iyIsInAiOiI2YzlqdjJ3dmoydTNjeSJ9";
const encode = (value) => `ferry1_${Buffer.from(JSON.stringify(value)).toString("base64url")}`;
const OWN = { id: "l1", file: "f1", client: "Clash Verge Rev", name: "机场", current: true, refreshable: true, list: [{ id: "c1", name: "🇭🇰 香港 C1", type: "trojan" }, { id: "c2", name: "🇯🇵 日本 C2", type: "trojan" }] };
const SPARE = { id: "l2", file: "f2", client: "FlClash", name: "备用", current: false, refreshable: false, list: [{ id: "d1", name: "🇯🇵 日本 D1", type: "ss" }] };

// CAGE_RELAY_CASE runs the ones whose name has it.
const scenario = async (name, locals, run) => {
  if (!name.includes(process.env.CAGE_RELAY_CASE || "")) return;
  const { browser, page, state } = await createWorkbench({ viewport: { width: 1000, height: 800 } });
  try {
    const { m, install } = ferryBackend(page, state);
    m.locals = locals;
    m.ferry.last_server = m.ferry.last_user = "";
    await install();
    Object.assign(state.account, { exists: false, unlocked: false, username: "", devices: {}, require_authentication: false });
    await page.reload();
    await page.getByRole("button", { name: "从 Ferry 配置" }).click();
    const card = page.locator(".ferry-card");
    const paste = (field, text) => card.getByLabel(field, { exact: true }).evaluate((input, value) => {
      const clipboardData = new DataTransfer();
      clipboardData.setData("text", value);
      input.dispatchEvent(new ClipboardEvent("paste", { clipboardData, bubbles: true, cancelable: true }));
    }, text);
    const relay = card.getByLabel("前置", { exact: true });
    await relay.waitFor({ timeout });
    await run({ m, page, state, card, paste, relay, next: card.locator("button.account-submit") });
    console.log("PASS", name);
  } catch (error) {
    console.error("FAIL", name, "\n", await page.locator(".account-entry").first().innerText({ timeout: 1000 }).catch(() => ""));
    throw error;
  } finally {
    await browser.close();
  }
};
const ready = (page) => page.getByText("代理链已就绪").waitFor({ timeout });
// Every proxy change of these pages leaves a pause made by hand alone.
const called = (m, path) => m.calls.filter((call) => call.path === path).map(({ body: { keep_pause, ...body } }) => {
  assert.equal(keep_pause, path.startsWith("/proxy/") ? true : undefined, path);
  return body;
});

await Promise.all([
  scenario("the 前置 from this computer's proxy software", [SPARE, OWN], async ({ m, page, state, card, paste, relay, next }) => {
    await card.getByPlaceholder("填入订阅链接，或下拉导入").waitFor({ timeout });
    assert.equal(await relay.inputValue(), "", "nothing is filled in by itself");
    await paste("Ferry 配置或地址", CODE);
    await card.getByText("还缺前置", { exact: true }).waitFor({ timeout });
    assert.equal(await next.isDisabled(), true);
    assert.equal(await relay.evaluate((input) => input === document.activeElement), true, "on to the 前置");
    await relay.click();
    const options = page.getByRole("option");
    assert.deepEqual(await options.allInnerTexts(), ["Clash Verge Rev · 机场 · 2 个节点", "FlClash · 备用 · 1 个节点", "自定义"]);
    await options.first().click();
    assert.equal(await relay.inputValue(), "Clash Verge Rev · 机场 · 2 个节点");
    // 自定义 empties the field for a link; the list is whole again on a click.
    await relay.click();
    await options.last().click();
    assert.equal(await relay.inputValue(), "");
    await relay.fill("airport.example/x");
    await relay.click();
    assert.equal(await options.count(), 3, "a typed link hides the list");
    await options.first().click();
    assert.match(await card.locator(".ferry-taken").innerText(), /张三 样例[\s\S]*ferry\.example:8443/);
    // Its software rewrites the configuration: another ID, the same name.
    m.locals = [SPARE, { ...OWN, id: "l1-new" }];
    await next.click();
    await ready(page);
    assert.deepEqual(called(m, "/proxy/import-local"), [{ id: "l1-new", relay: true }]);
    assert.deepEqual(called(m, "/proxy/import"), []);
    assert.deepEqual(called(m, "/ferry/login").map((body) => [body.server, body.username, body.password, body.relay_source]), [["https://ferry.example:8443", "张三 样例", "6c9jv2wvj2u3cy", m.sources.find((source) => source.relay).id]]);
    assert.equal(state.account.exists, true);
  }),
  scenario("its software updated it after a failure; the user's own import stays", [OWN], async ({ m, page, card, paste, relay, next }) => {
    const mine = { id: "local-Clash Verge Rev", name: "Clash Verge Rev · 机场", remote: true, relay: false, host: "airport-l.example", interval_hours: 6, nodes: [{ id: "m1", name: "自己导入的", type: "ss" }] };
    m.sources.push(mine);
    m.deadRelays = new Set(["c1", "c2"]);
    await paste("Ferry 配置或地址", CODE);
    await relay.click();
    await page.getByRole("option", { name: /Clash Verge Rev/ }).click();
    await next.click();
    await card.getByRole("alert").waitFor({ timeout });
    m.locals = [{ ...OWN, id: "l1-new", list: [{ id: "e1", name: "🇯🇵 日本 E1", type: "trojan" }] }];
    m.checkFails = true;
    await next.click();
    await ready(page);
    assert.deepEqual(called(m, "/proxy/import-local").map(({ id }) => id), ["l1", "l1-new"], "read again, and saved although the old route's check failed");
    assert.equal(m.route[0], "e1");
    assert.deepEqual(m.sources.find(({ id }) => id === mine.id), mine);
    assert.equal(called(m, "/proxy/delete").some(({ id }) => id === mine.id), false, "the user's own import was deleted");
    assert.equal(m.sources.filter((source) => source.relay).length, 1, "the replaced 前置 stayed");
  }),
  scenario("two of one name, and the language changed", [{ ...OWN, list: [{ id: "c1", name: "x", type: "ss" }] }, { ...OWN, id: "l3", file: "f3", current: false }], async ({ m, page, card, paste, relay, next }) => {
    m.deadRelays = new Set(["c1"]);
    await paste("Ferry 配置或地址", CODE);
    await relay.click();
    await page.getByRole("option", { name: /1 个节点/ }).click();
    await next.click();
    await card.getByRole("alert").waitFor({ timeout });
    m.deadRelays = new Set();
    await relay.click();
    await page.getByRole("option", { name: /2 个节点/ }).click();
    await page.getByRole("combobox", { name: "界面语言" }).click();
    await page.getByRole("option", { name: "English" }).click();
    await page.waitForFunction(() => /2 nodes$/.test(document.querySelector(".ferry-relay input").value));
    await next.click();
    await page.getByRole("heading", { name: "Chain ready" }).waitFor({ timeout });
    assert.deepEqual(called(m, "/proxy/import-local").map(({ id }) => id), ["l1", "l3"]);
  }),
  scenario("two of one name, the second updated", [OWN, { ...OWN, id: "l3", file: "f3" }], async ({ m, page, card, paste, relay, next }) => {
    m.deadRelays = new Set(["c1", "c2"]);
    await paste("Ferry 配置或地址", CODE);
    await relay.click();
    await page.getByRole("option", { name: /\(2\)$/ }).click();
    await next.click();
    await card.getByRole("alert").waitFor({ timeout });
    m.locals = [{ ...OWN, id: "l1-new", list: [{ id: "x1", name: "别的机场", type: "ss" }] }, { ...OWN, id: "l3-new", file: "f3", list: [{ id: "y1", name: "选的机场", type: "ss" }] }];
    await next.click();
    await ready(page);
    assert.deepEqual(called(m, "/proxy/import-local").map(({ id }) => id), ["l3", "l3-new"]);
  }),
  scenario("reopened after a wrong password: the one that worked", [OWN], async ({ m, page, card, paste, relay, next }) => {
    m.deadRelays = new Set(["c1", "c2"]);
    m.login = () => ({ status: 422, body: "Ferry 用户名或密码错误" });
    await paste("Ferry 配置或地址", CODE);
    await relay.click();
    await page.getByRole("option", { name: /Clash Verge Rev/ }).click();
    await next.click();
    await card.getByRole("alert").waitFor({ timeout });
    m.locals = [{ ...OWN, id: "l1-new", list: [{ id: "e1", name: "🇯🇵 日本 E1", type: "trojan" }, { id: "e2", name: "E2", type: "ss" }, { id: "e3", name: "E3", type: "ss" }] }];
    await next.click();
    await card.getByRole("alert").filter({ hasText: "用户名或密码错误" }).waitFor({ timeout });
    m.login = () => undefined;
    m.ferry.last_server = "https://ferry.example:8443"; // The backend keeps it.
    await page.reload();
    await page.getByRole("button", { name: "从 Ferry 配置" }).click();
    await card.getByText(/3 个节点/).waitFor({ timeout });
    await card.getByLabel("用户名", { exact: true }).fill("张三");
    await card.locator("input[type=password]").fill("correct-horse");
    await next.click();
    await ready(page);
    assert.deepEqual(m.sources.filter((source) => source.relay).map(({ id }) => id), ["relay-l1-new"], "the one that never worked stayed");
  }),
  scenario("the chain failed, then its software updated it", [OWN], async ({ m, page, card, paste, relay, next }) => {
    m.pairWorks = (node) => node === "e1";
    await paste("Ferry 配置或地址", CODE);
    await relay.click();
    await page.getByRole("option", { name: /Clash Verge Rev/ }).click();
    await next.click();
    await card.getByRole("button", { name: "修改" }).click({ timeout });
    m.locals = [{ ...OWN, id: "l1-new", list: [{ id: "e1", name: "🇯🇵 日本 E1", type: "trojan" }] }];
    await next.click();
    await ready(page);
    assert.equal(m.route[0], "e1");
  }),
  scenario("返回 after a failed 修改 goes on with the one connected", [], async ({ m, page, card, paste, relay, next }) => {
    m.pairWorks = () => false;
    await paste("Ferry 配置或地址", CODE);
    await relay.fill("https://airport-a.example/sub/a");
    await next.click();
    await card.getByRole("button", { name: "修改" }).click({ timeout });
    await relay.fill("https://typo.example/sub");
    await next.click();
    await card.getByRole("alert").filter({ hasText: "404" }).waitFor({ timeout });
    await card.getByRole("button", { name: "返回", exact: true }).click();
    m.pairWorks = () => true;
    await card.getByRole("button", { name: "重试" }).click();
    await ready(page);
    assert.deepEqual(called(m, "/proxy/import").map(({ url }) => url), ["https://airport-a.example/sub/a", "https://typo.example/sub"]);
    assert.equal(called(m, "/ferry/login").length, 1);
  }),
  scenario("another configuration, and one that is gone", [OWN, SPARE], async ({ m, page, card, paste, relay, next }) => {
    await paste("Ferry 配置或地址", CODE);
    await relay.click();
    await page.getByRole("option", { name: /FlClash/ }).click();
    assert.equal(await relay.inputValue(), "FlClash · 备用 · 1 个节点");
    m.locals = [OWN];
    await next.click();
    await card.getByRole("alert").filter({ hasText: "这份配置已不在 FlClash 中" }).waitFor({ timeout });
    assert.deepEqual(called(m, "/proxy/import-local"), []);
    assert.equal(await relay.inputValue(), "", "what is gone stayed in the field");
    await relay.fill("Clash Verge Rev · 机场");
    await card.getByText("需要 HTTPS 订阅链接").waitFor({ timeout });
    assert.equal(await next.isDisabled(), true, "words were taken for a link");
    await relay.click();
    await page.getByRole("option", { name: /Clash Verge Rev/ }).click();
    await next.click();
    await ready(page);
    assert.deepEqual(called(m, "/proxy/import-local"), [{ id: "l1", relay: true }]);
  }),
  scenario("no proxy software: node links, a line each", [], async ({ m, page, card, paste, relay, next }) => {
    await card.getByPlaceholder("填入订阅链接", { exact: true }).waitFor({ timeout });
    await paste("Ferry 配置或地址", CODE);
    await card.getByText("还缺前置", { exact: true }).waitFor({ timeout });
    assert.equal(await next.isDisabled(), true);
    await paste("前置", "ss://YQ@a.example:1#HK 01\r\nss://YQ@b.example:1#JP");
    assert.equal(await card.getByText("还缺前置", { exact: true }).count(), 0);
    await next.click();
    await ready(page);
    assert.deepEqual(called(m, "/proxy/import"), [{ name: "前置订阅", content: "ss://YQ@a.example:1#HK 01\nss://YQ@b.example:1#JP", relay: true }]);
  }),
  scenario("a code without the address, and with a 前置", [OWN], async ({ m, page, card, paste, relay, next }) => {
    await paste("Ferry 配置或地址", encode({ u: "张三", p: "correct-horse", r: "https://airport-a.example/sub/a" }));
    assert.equal(await relay.inputValue(), "https://airport-a.example/sub/a", "the code's own 前置 goes first");
    assert.equal(await next.isDisabled(), true, "no address yet");
    await card.getByLabel("Ferry 配置或地址", { exact: true }).fill("ferry.example:8443");
    assert.equal(await next.innerText(), "登录");
    await next.click();
    await ready(page);
    assert.deepEqual(called(m, "/proxy/import").map(({ url }) => url), ["https://airport-a.example/sub/a"]);
    assert.deepEqual(called(m, "/ferry/login").map((body) => [body.server, body.username]), [["https://ferry.example:8443", "张三"]]);
  }),
]);
