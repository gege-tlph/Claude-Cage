// The settings page in the states that refuse it (button audit batch 2,
// cage-ec 12-13, notes/button-audit-settings-1213.md; action-availability.mjs
// canChangeSettings, canProbeExit): a lost connection holds every section,
// the ones outside the page's fieldset too (A10, A11); 检测出口 and 现在检测
// wait while the environment is stopped (A3); a save another job replaced
// lets the page go (A2); 查看并更新 on the environment-update banner opens 关于
// (A4); 查看密码 takes the system's sign-in for a trusted-local account (A7,
// D3 12-13). A
// stand-in for the backend; nothing here reaches a running Cage.
import assert from "node:assert/strict";
import { createWorkbench, openSettings } from "./workbench-fixture.mjs";

// Up to ten seconds: the connection counts as lost after five.
const waitUntil = async (page, check, what) => {
  for (let i = 0; i < 200 && !(await check()); i++) await page.waitForTimeout(50);
  assert.ok(await check(), what);
};

let statusDown = false;
// GET /agent/jobs/{id}: the backend keeps the job before the current one.
const agentJobs = {};
const vault = { entries: [{ id: "v1", origin: "https://example.test", username: "lin", updated_at: new Date().toISOString() }], blocked: [] };
let replaceSave = false;
const { browser, page, state, errors } = await createWorkbench({
  beforeNavigate: async (page, fixture) => {
    Object.assign(fixture.status, { vm_running: true, ready: true, restart_pending: [] });
    Object.assign(fixture.settings, { balanced_display: false, project_file_cache: true });
    await page.route("**/api/status", (route) => (statusDown ? route.abort() : route.fallback()));
    await page.route("**/api/vault", (route) => route.fulfill({ json: vault }));
    await page.route("**/api/agent/jobs/**", (route) => {
      const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-1));
      return agentJobs[id] ? route.fulfill({ json: agentJobs[id] }) : route.fulfill({ status: 410, body: "Original job no longer available" });
    });
    await page.route("**/api/settings", (route) => {
      if (!replaceSave || route.request().method() !== "POST") return route.fallback();
      state.status.job = { id: "save-1", kind: "settings", running: true, stage: "settings", message: "正在应用设置" };
      return route.fulfill({ json: { id: "save-1" } });
    });
  },
});
const nav = (name) => page.getByRole("navigation").getByRole("button", { name, exact: true });
const held = (selector) => page.locator(selector).evaluateAll((all) => all.length > 0 && all.every((element) => element.disabled));
try {
  await openSettings(page);

  // A lost connection: every section waits, 外观 and 密码保险箱 (outside the
  // page's fieldset) too; the connection back gives them back (A10, A11).
  await nav("外观").click();
  await page.locator("fieldset.settings-reach").waitFor({ state: "attached" });
  assert.equal(await held("fieldset.settings-reach"), false, "外观 held while the backend answers");
  statusDown = true;
  await waitUntil(page, () => held("fieldset.settings-reach"), "外观 waits while the connection is lost");
  await nav("网络与代理").click();
  await waitUntil(page, () => held("fieldset.settings-fields"), "网络与代理 waits while the connection is lost");
  await nav("密码保险箱").click();
  await waitUntil(page, () => held("fieldset.settings-reach"), "密码保险箱 waits while the connection is lost");
  // 通知 saves through /api/client/notifications: it waits for the connection too.
  await nav("通知").click();
  await waitUntil(page, () => held("fieldset.settings-reach"), "通知 waits while the connection is lost");
  await nav("密码保险箱").click();
  statusDown = false;
  await waitUntil(page, async () => !(await held("fieldset.settings-reach")), "密码保险箱 back with the connection");

  // A trusted-local account without a password: 查看密码 and 复制密码 take
  // the system's sign-in in this computer's window (D3; was A7);
  // from elsewhere they say 仅限在本机操作 (password-vault-smoke).
  const reveal = page.getByRole("button", { name: "查看密码", exact: true });
  await reveal.waitFor();
  assert.ok(await reveal.isEnabled(), "查看密码 with a password");
  state.account.trusted_local = true;
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await nav("账户").click();
  await nav("密码保险箱").click();
  await reveal.waitFor();
  assert.ok(await reveal.isEnabled(), "查看密码 for a trusted-local account in this computer's window");
  assert.ok(await page.getByRole("button", { name: "复制密码", exact: true }).isEnabled(), "复制密码 too");
  assert.equal(await reveal.getAttribute("title"), null);
  state.account.trusted_local = false;

  // The environment stopped: 检测出口 has no core to probe through (A3).
  await nav("网络与代理").click();
  const probe = page.getByRole("button", { name: "检测出口", exact: true });
  await probe.waitFor();
  assert.ok(await probe.isEnabled(), "检测出口 while the environment runs");
  Object.assign(state.status, { vm_running: false, ready: false });
  await waitUntil(page, () => probe.isDisabled(), "检测出口 waits while the environment is stopped");
  Object.assign(state.status, { vm_running: true, ready: true });
  await waitUntil(page, () => probe.isEnabled(), "检测出口 back with the environment");

  // A save a stop replaced: the page reads it by its id and lets go (A2).
  await nav("通用").click();
  const row = page.locator(".settings-row").filter({ hasText: "优先流畅" });
  await row.waitFor();
  replaceSave = true;
  await row.getByRole("switch").click();
  await page.locator(".settings-submit-bar").getByRole("button", { name: "下次启动生效", exact: true }).click();
  await waitUntil(page, () => held("fieldset.settings-fields"), "the fields wait for the page's save");
  agentJobs["save-1"] = { id: "save-1", kind: "settings", running: false, canceled: true, message: "已取消" };
  state.status.job = { id: "stop-1", kind: "stop", running: false, message: "已停止" };
  await waitUntil(page, async () => !(await held("fieldset.settings-fields")), "the page let go of the save the stop replaced");
  await page.getByText("已取消").first().waitFor();
  replaceSave = false;
  await page.locator(".settings-submit-bar").getByRole("button", { name: "放弃修改", exact: true }).click();

  // 查看并更新 opens 关于, where 更新环境组件 is (A4).
  await page.keyboard.press("Escape");
  await page.locator(".settings-page").waitFor({ state: "detached" }).catch(() => {});
  if (await page.locator(".settings-page").count()) await page.getByRole("button", { name: /返回|‹/ }).first().click().catch(() => {});
  state.status.environment_update_required = true;
  const banner = page.locator(".environment-update-banner");
  await banner.waitFor();
  await banner.getByRole("button", { name: "查看并更新", exact: true }).click();
  await page.locator(".settings-page").getByRole("heading", { name: "关于", exact: true }).waitFor();
  assert.equal(await nav("关于").getAttribute("aria-current"), "page", "查看并更新 opens 关于");

  assert.deepEqual(errors, []);
  console.log("PASS: settings wait while the connection is lost (外观, 密码保险箱, 网络与代理); 查看密码 takes the system sign-in for a trusted-local account; 检测出口 waits while stopped; a replaced save lets the page go; 查看并更新 opens 关于.");
} finally {
  await browser.close();
}
