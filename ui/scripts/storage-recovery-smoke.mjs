import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

let exports = 0;
const { browser, page, state, errors } = await createWorkbench({
  viewport: { width: Number(process.env.CAGE_STORAGE_WIDTH || 1280), height: 850 },
  clientContext: { mode: "local", connection_id: "local", client_platform: "windows", server_platform: "windows", connection: { state: "disconnected" } },
  nativeRequest: async ({ action }) => {
    if (action === "exportDiagnostics") { exports++; return { saved: true }; }
    return null;
  },
});
try {
  const attempts = [];
  let location = null;
  state.account.guest_system = "windows-11";
  state.account.unlocked = false;
  state.account.require_authentication = true;
  Object.assign(state.status, {
    local_vm_storage: true, guest_system: "windows-11", ready: false, vm_running: false,
    storage_recovery: { required: true, error: "系统管理服务尚未完成旧磁盘恢复", repair_allowed: true },
  });
  await page.route("**/api/environment/storage", route => {
    assert.equal(route.request().method(), "GET", "pending recovery admitted a migration");
    return route.fulfill({ json: location || { recovery: state.status.storage_recovery } });
  });
  await page.route("**/api/environment/storage/recover", route => {
    attempts.push(route.request().postDataJSON());
    state.status.job = {
      id: `storage-recovery-${attempts.length}`, kind: "storage-recovery", running: true,
      message: attempts.at(-1).repair ? "正在修复 Windows 系统助手，请完成系统授权…" : "正在恢复环境存储并检查数据位置…",
    };
    return route.fulfill({ json: state.status.job });
  });
  await page.route("**/api/diagnostics", route => route.fulfill({ json: { bytes: 2048, files: 2 } }));
  await page.reload();
  await page.getByRole("region", { name: "解锁 Cage lite", exact: true }).waitFor();
  await page.getByLabel("账户密码", { exact: true }).fill("fixture-password");
  await page.getByRole("button", { name: "解锁 Cage lite", exact: true }).click();
  await page.getByRole("heading", { name: "环境存储需要恢复", exact: true }).waitFor();
  assert.equal(await page.getByRole("button", { name: "启动环境", exact: true }).count(), 0);
  await page.getByRole("button", { name: "恢复环境存储", exact: true }).click();
  const panel = page.getByRole("region", { name: "本机环境存储", exact: true });
  const retry = panel.getByRole("button", { name: "重试恢复", exact: true });
  const repair = panel.getByRole("button", { name: "修复系统助手并恢复", exact: true });
  await retry.waitFor();
  await panel.getByText(state.status.storage_recovery.error, { exact: true }).waitFor();
  assert.equal(await panel.getByLabel("新存储位置").count(), 0);
  assert.equal(await page.getByRole("region", { name: "环境组件", exact: true }).count(), 0);

  await retry.click();
  await panel.getByRole("status").waitFor();
  assert.deepEqual(attempts, [{ repair: false }]);
  assert.equal(await retry.isDisabled(), true);
  assert.equal(await repair.isDisabled(), true);
  await retry.evaluate(button => { button.click(); button.click(); });
  assert.equal(attempts.length, 1, "disabled recovery button submitted the same operation twice");
  // The diagnostics package lives in 关于 (12-08); it still exports while
  // the storage waits for recovery, and 环境与恢复 comes back on 恢复.
  const groups = page.getByRole("navigation", { name: "设置分组" });
  await groups.getByRole("button", { name: "关于", exact: true }).click();
  await page.getByRole("button", { name: "导出诊断包", exact: true }).click();
  await page.getByText("诊断包已保存。分享前请检查其中内容。", { exact: true }).waitFor();
  assert.equal(exports, 1, "recovery blocked diagnostic export");
  await groups.getByRole("button", { name: "环境与恢复", exact: true }).click();
  await retry.waitFor();

  state.status.storage_recovery.error = "系统管理服务协议需要更新，旧磁盘仍待恢复";
  state.status.job = { ...state.status.job, running: false, error: state.status.storage_recovery.error };
  await panel.getByText(state.status.storage_recovery.error, { exact: true }).waitFor();
  await page.waitForFunction(() => [...document.querySelectorAll(".environment-storage button")].every(button => !button.disabled));
  await repair.click();
  await panel.getByRole("status").waitFor();
  assert.deepEqual(attempts, [{ repair: false }, { repair: true }]);
  assert.equal(await retry.isDisabled(), true);
  assert.equal(await repair.isDisabled(), true);
  const geometry = await panel.evaluate(element => {
    const actions = element.querySelector(".storage-actions").getBoundingClientRect();
    const progress = element.querySelector('[role="status"]').getBoundingClientRect();
    return { actionsBottom: actions.bottom, progressTop: progress.top };
  });
  // The repair instruction under the buttons was removed in ddd72925 (names and states only).
  assert.ok(geometry.progressTop >= geometry.actionsBottom + 8, "recovery progress overlaps its controls");
  if (process.env.CAGE_STORAGE_SCREENSHOT) {
    await panel.scrollIntoViewIfNeeded();
    await page.screenshot({ path: process.env.CAGE_STORAGE_SCREENSHOT });
  }
  assert.equal(state.requests.filter(request => request.path === "/start").length, 0);

  location = { directory: "D:\\Cage 环境", has_environment: true, custom: true, backup: "C:\\Users\\demo\\.claude-cage\\state" };
  state.status.storage_recovery = { required: false, repair_allowed: false };
  state.status.job = { ...state.status.job, running: false, error: "", message: "环境存储已恢复，可以启动环境" };
  // The storage recovery lives in 环境 › 恢复 only while one is required; afterwards the
  // storage (with its directory) is back in 资源, whose tab is usable again (ee21bd4c).
  const resources = page.getByRole("tab", { name: "资源", exact: true });
  await page.waitForFunction(() => [...document.querySelectorAll('[role="tab"]')].every(tab => !tab.disabled));
  await resources.click();
  await panel.getByText(location.directory, { exact: true }).waitFor();
  await page.waitForFunction(() => !document.querySelector(".environment-storage input")?.disabled);
  assert.equal(await retry.count(), 0);
  await page.getByRole("button", { name: "返回", exact: true }).first().click();
  await page.getByRole("button", { name: "启动环境", exact: true }).click();
  await page.waitForFunction(() => document.querySelector(".welcome")?.dataset.environment === "ready");
  assert.equal(state.requests.filter(request => request.path === "/start").length, 1);
  assert.deepEqual(errors, []);
  console.log(`Storage recovery login, settings, failure cause, duplicate rejection, diagnostics, repair, preparation and normal start passed (${page.viewportSize().width}px)`);
} finally { await browser.close(); }
