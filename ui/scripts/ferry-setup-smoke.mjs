import assert from "node:assert/strict";
import os from "node:os";
import path from "node:path";
import { createWorkbench } from "./workbench-fixture.mjs";
import { LINK_A, LINK_B, ferryBackend, routeCalls } from "./ferry-fixture.mjs";

// 「从 Ferry 配置」, the first run (ferry-setup.jsx), against
// ferry-fixture.mjs: the relay link, the sign-in and the account, a chain
// that fails on the first airport, 修改 to a second airport's link, and the
// chain on it (audit 12-12 UI H1, R3). Nothing here reaches a running Cage
// or a Ferry server.
const { browser, page, state, errors } = await createWorkbench({ viewport: { width: 1280, height: 900 } });
const timeout = 30_000;

try {
  const { m, install } = ferryBackend(page, state);
  // The first airport's nodes do not carry the Ferry exit; the second's do.
  m.pairWorks = (relay) => relay.startsWith("b");
  await install();
  Object.assign(state.account, { exists: false, unlocked: false, username: "", devices: {}, require_authentication: false });
  // A new computer: no address is filled in, and the first page asks for it.
  Object.assign(m.ferry, { last_server: "", last_user: "" });
  let elsewhere = true;
  m.login = (body) => (elsewhere ? { status: 502, body: "无法登录 Ferry：这个地址不是 Ferry（HTTP 404）", recovery: "ferry-address" } : undefined);
  await page.reload();
  const setUp = page.getByRole("button", { name: "从 Ferry 配置" });
  // Left after the relay was imported, before any sign-in: 返回 leaves the
  // first page, not to a sign-in page without an address.
  m.sources.push({ id: "relayA", name: "前置订阅", remote: true, host: "airport-a.example", interval_hours: 24, nodes: m.links[LINK_A] });
  await page.reload();
  await setUp.click();
  await page.locator(".ferry-card").getByText("Ferry 配置或地址", { exact: true }).waitFor({ timeout });
  await page.waitForTimeout(300);
  await page.getByRole("button", { name: "返回", exact: true }).click();
  await setUp.waitFor({ timeout });
  // Left after an address that could not be reached: the sign-in page shows
  // it and leads back to it, also after the next failure.
  m.ferry.last_server = "https://gone.example";
  m.login = () => ({ status: 502, body: "无法连接 Ferry：经前置解析不了 Ferry 的域名", recovery: "ferry-unreachable" });
  await page.reload();
  await setUp.click();
  await page.getByText("gone.example", { exact: true }).waitFor({ timeout });
  await page.getByLabel("用户名", { exact: true }).fill("张三");
  await page.locator(".ferry-card input[type=password]").fill("correct-horse");
  await page.locator(".ferry-card button.account-submit").click();
  await page.getByRole("alert").filter({ hasText: "解析不了 Ferry 的域名" }).waitFor({ timeout });
  await page.getByRole("button", { name: "更换", exact: true }).click();
  assert.equal(await page.getByLabel("Ferry 配置或地址", { exact: true }).inputValue(), "https://gone.example");
  assert.equal(await page.getByText("Ferry 平台地址请向公司管理员索取").count(), 0, "an address used before needs no hint");
  assert.equal(await page.getByRole("alert").count(), 0, "the old failure stayed");
  // Afresh.
  m.sources.length = m.route.length = m.calls.length = 0;
  m.running = false;
  m.connecting = "";
  m.ferry.last_server = "";
  m.login = (body) => (elsewhere ? { status: 502, body: "无法登录 Ferry：这个地址不是 Ferry（HTTP 404）", recovery: "ferry-address" } : undefined);
  await page.reload();
  await setUp.click();
  const card = page.locator(".ferry-card");
  const next = card.locator("button.account-submit");
  const address = card.getByLabel("Ferry 配置或地址", { exact: true });
  assert.equal(await address.inputValue(), "");
  assert.equal(await address.evaluate((input) => input === document.activeElement), true, "the address is asked for first");
  await card.getByText("Ferry 平台地址请向公司管理员索取").waitFor({ timeout });
  // Within the card, which may still be coming in.
  const place = () => card.getByLabel("前置", { exact: true }).evaluate((input) => input.offsetTop);
  const before = await place();
  await address.fill("http://ferry.example");
  await card.getByText("需要 HTTPS 地址").waitFor({ timeout });
  assert.equal(await place(), before, "the relay link moved when the address was wrong");
  // Ferry's own subscription link does: its address stays.
  await address.fill("wrong.example/sub/token?f=cage");
  // An http:// link does not go silently: the button is off and says why.
  // The field is plain text (inputMode url): no bubble of the browser's own.
  const link = card.getByLabel("前置", { exact: true });
  assert.equal(await link.getAttribute("type"), "text");
  assert.equal(await next.isDisabled(), true, "下一步 with no link");
  await link.fill("http://airport-a.example/sub/a");
  await card.getByText("需要 HTTPS 订阅链接").waitFor({ timeout });
  assert.equal(await next.isDisabled(), true);
  // A link without its scheme goes as HTTPS (UI scan 12-14).
  await link.fill(LINK_A.replace("https://", ""));
  await next.click();
  // The core was stopped: a relay node is connected to measure them, no exit.
  await card.locator("input[type=password]").waitFor({ timeout });
  assert.deepEqual(routeCalls(m), ["a1"]);
  assert.deepEqual([m.route, m.connecting], [[], "a1"]);
  assert.ok(m.calls.some((call) => call.path === "/proxy/import" && call.body.url === LINK_A), "the bare link was imported as HTTPS");
  assert.equal(await next.isDisabled(), true, "登录 with no password");
  await card.getByLabel("用户名", { exact: true }).fill("张三");
  await card.locator("input[type=password]").fill("correct-horse");
  await next.click();
  // Something else answered there: back to the address, which says so. The
  // rest is kept.
  await card.getByRole("alert").filter({ hasText: "这个地址不是 Ferry（HTTP 404）" }).waitFor({ timeout });
  assert.equal(await address.inputValue(), "https://wrong.example");
  assert.equal(await address.getAttribute("aria-invalid"), "true");
  assert.equal(await address.evaluate((input) => input === document.activeElement), true, "the wrong address has the focus");
  assert.equal(state.account.exists, false, "an account was made without Ferry");
  elsewhere = false;
  // The administrator's setup code, pasted into any field, fills every one of
  // them; one click then goes on through the sign-in.
  const paste = (text) => address.evaluate((input, text) => {
    const clipboardData = new DataTransfer();
    clipboardData.setData("text", text);
    input.dispatchEvent(new ClipboardEvent("paste", { clipboardData, bubbles: true, cancelable: true }));
  }, text);
  const code = `ferry1_${Buffer.from(JSON.stringify({ s: "https://ferry.example:8443", u: "张三", p: "correct-horse" })).toString("base64url")}`;
  await paste(code.slice(0, -5));
  await card.getByText("配置不完整，请重新复制").waitFor({ timeout });
  assert.equal(await address.inputValue(), "https://wrong.example", "a code cut short changed a field");
  await paste(code);
  const taken = card.locator(".ferry-taken");
  await taken.waitFor({ timeout });
  assert.match(await taken.innerText(), /张三[\s\S]*ferry\.example:8443/);
  assert.equal(await next.innerText(), "登录");
  const logins = m.calls.filter((call) => call.path === "/ferry/login").length;
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route("**/api/ferry/login", async (route) => { await held; await route.fallback(); });
  await next.click();
  // The page says where the password goes, and fits without a scroll bar.
  await card.getByText("ferry.example:8443", { exact: true }).waitFor({ timeout });
  assert.equal(await card.locator(".ferry-card-body").evaluate((body) => body.scrollHeight - body.clientHeight), 0, "the sign-in page does not fit");
  assert.equal(await card.locator("input[type=password]").inputValue(), "correct-horse");
  release();
  // No pair of the first airport reaches the exit: it says which was last
  // and why, and the first pair stays, never a relay as the exit.
  const failure = card.getByRole("alert");
  await failure.filter({ hasText: "前置节点都连不上 Ferry 出口" }).waitFor({ timeout });
  assert.match(await failure.innerText(), /最后一次 .+ → 🇯🇵 JP：测速失败：连接节点或前置失败/);
  assert.equal(state.account.exists, true, "the account was not made");
  const sent = m.calls.filter((call) => call.path === "/ferry/login").slice(logins);
  assert.deepEqual(sent.map(({ body }) => [body.server, body.username, body.password]), [["https://ferry.example:8443", "张三", "correct-horse"]]);
  assert.equal(m.route.length, 2);
  assert.equal(m.route[1], "fj");
  // 修改: the second airport's link. It is imported as a source of its own
  // (an update in place was refused: the route is on the first airport's
  // node), the route moves to it, and the first airport goes.
  await card.getByRole("button", { name: "修改", exact: true }).click();
  await link.fill(LINK_B);
  await next.click();
  await card.getByText("代理链已就绪").waitFor({ timeout });
  assert.equal(m.calls.some((call) => ["/proxy/edit", "/proxy/refresh"].includes(call.path) && call.body.id === "src-1"), false, "the first airport was updated in place");
  assert.deepEqual(m.route, ["b1", "fj"]);
  assert.deepEqual(m.sources.map((source) => source.id).sort(), ["ferry", "src-3"], "the first airport stayed");
  assert.deepEqual(errors, []);
  console.log("PASS ferry setup: relay link, sign-in, account, failed chain names its last pair, 修改 to another airport, chain on it, first airport removed");
} catch (error) {
  await page.screenshot({ path: path.join(os.tmpdir(), "ferry-setup-smoke-failure.png") }).catch(() => {});
  console.error(await page.locator("body").innerText().catch(() => ""));
  throw error;
} finally {
  await browser.close();
}
