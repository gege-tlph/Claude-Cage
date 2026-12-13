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
  await page.reload();
  await page.getByRole("button", { name: "从 Ferry 配置" }).click();
  const card = page.locator(".ferry-card");
  const next = card.locator("button.account-submit");
  // An http:// link does not go silently: the button is off and says why.
  // The field is plain text (inputMode url): no bubble of the browser's own.
  const link = card.locator("input[inputmode=url]");
  assert.equal(await link.getAttribute("type"), "text");
  assert.equal(await next.isDisabled(), true, "下一步 with no link");
  await link.fill("http://airport-a.example/sub/a");
  await card.getByText("需要 HTTPS 订阅链接").waitFor({ timeout });
  assert.equal(await next.isDisabled(), true);
  // A link without its scheme goes as HTTPS (UI scan 12-14).
  await link.fill(LINK_A.replace("https://", ""));
  await next.click();
  // The core was stopped: a relay node is applied to measure them.
  await card.locator("input[type=password]").waitFor({ timeout });
  assert.deepEqual(routeCalls(m), ["a1"]);
  assert.ok(m.calls.some((call) => call.path === "/proxy/import" && call.body.url === LINK_A), "the bare link was imported as HTTPS");
  assert.equal(await next.isDisabled(), true, "登录 with no password");
  await card.getByLabel("用户名", { exact: true }).fill("张三");
  await card.locator("input[type=password]").fill("correct-horse");
  await next.click();
  // No pair of the first airport reaches the exit: it says which was last
  // and why, and the best relay alone keeps the network.
  const failure = card.getByRole("alert");
  await failure.filter({ hasText: "前置节点都连不上 Ferry 出口" }).waitFor({ timeout });
  assert.match(await failure.innerText(), /最后一次 .+ → 🇯🇵 JP：测速失败：连接节点或前置失败/);
  assert.equal(state.account.exists, true, "the account was not made");
  assert.equal(m.route.length, 1);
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
