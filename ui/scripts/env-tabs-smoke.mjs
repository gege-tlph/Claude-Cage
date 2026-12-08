// 设置 › 环境与恢复 (user 12-08): four tabs 资源 / 清理 / 换机 / 恢复, 查看恢复选项 on
// the home page opens 恢复 directly, 受保护资料 floats behind a 「?」 beside
// its heading, and 网络与代理 / 已归档会话 carry the page title as the others do.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const { browser, page, state, errors } = await createWorkbench();
state.status.job = { running: false, message: "应用设置失败", error: "环境未能按新设置启动" };
await page.route("**/api/environment/device-reset**", (route) => route.request().method() !== "GET" ? route.fulfill({ json: {} }) : route.fulfill({ json: {
  supported: true, runtime_kind: "qemu", host_os: "linux", container: false, vm_running: false, ready: false, legacy_profile: false,
  current: { hostname: "DESKTOP-7Q4N8K2", mac_suffix: "..:e2:15", uuid_prefix: "9c41d0e7", machine_id_prefix: "9c41d0e7", username: "jordan18", browser_username: "casey64", audio_description: "Yamaha AG03MK2", display_size: "2560x1440", browser_size: "1440x900", runtime_kind: "qemu", smbios_supported: true },
  targets: [], protected: ["代理订阅、节点配置与出口规则", "密码库、收藏与 Cage lite 应用通用设置"], archives: [], recovery_batches: [], audio_models: [],
} }));
const tab = (name) => page.getByRole("tab", { name, exact: true });
try {
  // 查看恢复选项 → 设置 › 环境与恢复 › 恢复.
  await page.getByRole("button", { name: "查看恢复选项", exact: true }).click();
  await page.getByRole("heading", { name: "环境与恢复", exact: true }).waitFor();
  assert.equal(await tab("恢复").getAttribute("aria-selected"), "true", "查看恢复选项 opens 恢复");
  await page.getByRole("tabpanel", { name: "恢复" }).getByRole("button", { name: "恢复并重启", exact: true }).waitFor();
  assert.deepEqual(await page.getByRole("tab").allInnerTexts(), ["资源", "清理", "换机", "恢复"]);
  // Only the chosen tab shows; 资源 holds 计算资源.
  await tab("资源").click();
  await page.getByRole("region", { name: "计算资源" }).waitFor();
  assert.equal(await page.getByRole("button", { name: "恢复并重启", exact: true }).isVisible(), false, "only the chosen tab shows");
  // Moved to 关于: no versions, log level or diagnostics here.
  for (const name of ["环境版本", "操作日志", "诊断包"]) assert.equal(await page.getByRole("region", { name, exact: true }).count(), 0, `${name} left 环境`);
  // 换机: 受保护资料 behind the 「?」 only.
  await tab("换机").click();
  const reset = page.getByRole("region", { name: "一键换机与指纹重置" });
  await reset.getByText("DESKTOP-7Q4N8K2").first().waitFor();
  assert.equal(await page.getByText("代理订阅、节点配置与出口规则", { exact: true }).count(), 0, "protected data stays folded");
  const help = reset.getByRole("button", { name: "受保护资料", exact: true });
  await help.click();
  const pop = page.getByRole("dialog", { name: "受保护资料" });
  await pop.getByText("代理订阅、节点配置与出口规则", { exact: true }).waitFor();
  assert.equal(await help.getAttribute("aria-expanded"), "true");
  await page.keyboard.press("Escape");
  await pop.waitFor({ state: "detached" });
  // Page titles.
  for (const name of ["网络与代理", "已归档会话"]) {
    await page.getByRole("navigation", { name: "设置分组" }).getByRole("button", { name, exact: true }).click();
    await page.getByRole("heading", { level: 3, name, exact: true }).waitFor();
  }
  assert.deepEqual(errors, []);
  console.log(`环境 tabs, 恢复 link, protected-data popover and page titles passed`);
} finally {
  await browser.close();
}
