import assert from "node:assert/strict";
import os from "node:os";
import path from "node:path";
import { createWorkbench } from "./workbench-fixture.mjs";
import { FERRY_SERVER, LINK_A, ferryBackend } from "./ferry-fixture.mjs";

// A Claude account on a Ferry exit after this computer was signed out of a
// limited Ferry account: the account keeps its exit, its
// card names the state, 「Ferry 出口已停用」, and 「登录 Ferry」 opens the Ferry
// sign-in in 网络与代理, once. Nothing here reaches a running Cage or Ferry.
const { browser, page, state, errors } = await createWorkbench({ viewport: { width: 1280, height: 900 } });
const timeout = 20_000;

try {
  const { m, install } = ferryBackend(page, state);
  // The cleanup removed the Ferry source and moved the route to the relay.
  m.sources.push({ id: "relayA", name: "前置订阅", remote: true, host: "airport-a.example", interval_hours: 24, nodes: m.links[LINK_A].map((n) => ({ ...n })) });
  m.route = ["a1"];
  m.running = true;
  Object.assign(m.ferry, { server: FERRY_SERVER, user: "张三", relay_source: "relayA", revoked: true, fallback: "🇭🇰 香港 A1", max_devices: 2 });
  await install();
  const account = { id: "a".repeat(24), number: 1, source: "managed", email: "work@example.test", status: "ready", enabled: true, proxy_node_id: "f".repeat(24), ferry_exit_off: true };
  await page.route("**/api/claude-accounts*", (route) => (route.request().method() === "GET"
    ? route.fulfill({ json: { accounts: [account], detection_status: "signed_out", scheduling: { mode: "balanced", switch_policy: "ask" } } })
    : route.fallback()));
  state.status = { ...state.status, ready: true, vm_running: true, account_desktops_supported: true, job: { running: false } };
  await page.reload();
  await page.getByRole("button", { name: "Claude 账号管理", exact: true }).click();
  const card = page.getByRole("article", { name: /work@example\.test/ });
  await card.waitFor({ timeout });
  await card.getByText("Ferry 出口已停用").first().waitFor({ timeout });
  await card.getByRole("button", { name: /设置|配置/ }).first().click();
  assert.match(await card.getByRole("combobox", { name: /的代理节点$/ }).innerText(), /Ferry 出口已停用/);
  await card.getByRole("button", { name: "登录 Ferry", exact: true }).click();
  // 网络与代理 › 外部导入, the Ferry sign-in open with the relay kept.
  const form = page.locator(".ferry-setup");
  await form.locator("input[type=password]").waitFor({ timeout });
  await form.getByText(/已导入前置订阅/).waitFor({ timeout });
  assert.equal(await page.getByRole("tab", { name: "外部导入", exact: true }).getAttribute("aria-selected"), "true");
  // Once: back in 网络与代理 from another section, the sign-in stays closed
  // (review 12-12).
  await form.locator("button[aria-label=关闭]").first().click();
  await page.getByRole("button", { name: "通用", exact: true }).click();
  await page.getByRole("button", { name: "网络与代理", exact: true }).click();
  await page.getByRole("tab", { name: "节点", exact: true }).waitFor({ timeout });
  await page.waitForTimeout(1500);
  assert.equal(await page.locator(".ferry-setup input[type=password]").count(), 0, "the Ferry sign-in opened again");
  assert.equal(await page.getByRole("tab", { name: "节点", exact: true }).getAttribute("aria-selected"), "true");
  // Signed out now, the exit still Ferry's: the account keeps its own, which
  // names the state too, and may be put on Ferry's exits only.
  const again = ferryBackend(page, state);
  again.m.sources.push({ id: "relayA", name: "前置订阅", remote: true, host: "airport-a.example", interval_hours: 24, nodes: again.m.links[LINK_A].map((n) => ({ ...n })) },
    { id: "ferry", name: "Ferry", ferry: true, remote: true, host: "ferry.example", interval_hours: 12, nodes: again.m.ferryNodes.map((n) => ({ ...n })) });
  again.m.route = ["a1", "fj"];
  again.m.running = true;
  Object.assign(again.m.ferry, { server: FERRY_SERVER, user: "张三", source: "ferry", relay_source: "relayA", revoked: true, revoked_own: true, cleanup: true });
  account.proxy_node_id = "fj";
  await again.install();
  await page.reload();
  await page.getByRole("button", { name: "Claude 账号管理", exact: true }).click();
  await card.getByText("Ferry 出口已停用").first().waitFor({ timeout });
  await card.getByRole("button", { name: /设置|配置/ }).first().click();
  await card.getByRole("combobox", { name: /的代理节点$/ }).click();
  const names = await page.getByRole("option").allInnerTexts();
  assert.ok(names.some((name) => /JP/.test(name)) && !names.some((name) => /香港|日本/.test(name)), names.join());
  await page.keyboard.press("Escape");
  await card.getByRole("button", { name: "登录 Ferry", exact: true }).click();
  await form.locator("input[type=password]").waitFor({ timeout });
  assert.deepEqual(errors, []);
  console.log("PASS ferry account: a stopped Ferry exit is named on the account card, and 登录 Ferry opens the Ferry sign-in; on Ferry only its exits are offered");
} catch (error) {
  await page.screenshot({ path: path.join(os.tmpdir(), "ferry-account-smoke-failure.png") }).catch(() => {});
  console.error(await page.locator("body").innerText().catch(() => ""));
  throw error;
} finally {
  await browser.close();
}
