import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chooseInline, createWorkbench, openSettings } from "./workbench-fixture.mjs";

const output = new URL("../../docs/test-reports/2026-11-01-manual-region/", import.meta.url);
await fs.mkdir(output, { recursive: true });
const { browser, page, state, errors } = await createWorkbench();
try {
  state.settings.auto_language = true;
  // 现在检测 probes through the running environment (canProbeExit, 7be0997d).
  Object.assign(state.status, { ready: true, vm_running: true });
  await page.reload();
  // The backend answers a failed lookup the way requestError does: plain text
  // (internal/exitpolicy/location.go), without a failure header.
  await page.route("**/api/settings/probe", (route) => route.fulfill({
    status: 400,
    contentType: "text/plain; charset=utf-8",
    body: "已测得出口 IP，但位置查询均失败（ipinfo.io：超时）；请重试或切换节点。未使用直连回退\n",
  }));
  const policy = structuredClone(state.settings.exit_policy);
  await openSettings(page);
  await page.getByRole("button", { name: "时区与语言", exact: true }).click();
  await page.getByRole("button", { name: "现在检测", exact: true }).first().click();
  // The status icon fits the small button's slot instead of being cut off.
  const fits = await page.locator(".settings-switch-row .action-button").first().evaluate((button) => {
    const slot = button.querySelector(".action-button-slot").getBoundingClientRect();
    const icon = button.querySelector(".status-icon").getBoundingClientRect();
    return icon.width <= slot.width + 0.5;
  });
  assert.ok(fits, "the busy icon fits its slot");
  await page.getByRole("alert").filter({ hasText: "位置查询均失败" }).waitFor();
  await page.getByRole("button", { name: "手动设置时区和语言", exact: true }).click();
  assert.equal(await page.getByRole("switch").nth(0).isChecked(), false);
  assert.equal(await page.getByRole("switch").nth(1).isChecked(), false);
  await page.getByLabel("系统时区", { exact: true }).fill("Asia/Tokyo");
  // Close the time zone list, which covers the fields below it.
  await page.getByLabel("系统时区", { exact: true }).press("Escape");
  await chooseInline(page.getByRole("combobox", { name: "系统语言", exact: true }), "ja_JP.UTF-8");
  await chooseInline(page.getByRole("combobox", { name: "网页首选语言", exact: true }), "ja-JP");
  await page.screenshot({ path: fileURLToPath(new URL("manual-settings.png", output)) });
  // With the environment running the time zone and languages apply with a restart, asked first.
  await page.locator(".settings-submit-bar").getByRole("button", { name: "应用并重启", exact: true }).click();
  await page.getByRole("dialog", { name: "应用设置并重启环境？", exact: true }).getByRole("button", { name: "保存并重启", exact: true }).click();
  await page.locator(".settings-submit.open").waitFor({ state: "detached" });
  assert.equal(state.settings.auto_timezone, false);
  assert.equal(state.settings.auto_language, false);
  assert.equal(state.settings.timezone, "Asia/Tokyo");
  assert.equal(state.settings.locale, "ja_JP.UTF-8");
  assert.equal(state.settings.browser_language, "ja-JP");
  assert.deepEqual(state.settings.exit_policy, policy);
  await page.reload();
  await openSettings(page);
  await page.getByRole("button", { name: "时区与语言", exact: true }).click();
  assert.equal(await page.getByLabel("系统时区", { exact: true }).inputValue(), "Asia/Tokyo");
  assert.equal(await page.getByRole("combobox", { name: "系统语言", exact: true }).getAttribute("value"), "ja_JP.UTF-8");
  assert.equal(await page.getByRole("combobox", { name: "网页首选语言", exact: true }).getAttribute("value"), "ja-JP");
  assert.equal(await page.getByRole("switch").nth(0).isChecked(), false);
  assert.equal(await page.getByRole("switch").nth(1).isChecked(), false);
  assert.deepEqual(errors, []);
  console.log(JSON.stringify({ passed: true, checks: ["failed lookup recovery", "manual fields editable", "manual values saved and reloaded", "exit policy preserved"] }));
} finally {
  await browser.close();
}
