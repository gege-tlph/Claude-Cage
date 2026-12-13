import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chooseInline, createWorkbench, openSettings } from "./workbench-fixture.mjs";

const output = new URL("../../docs/test-reports/2026-11-07-user-feedback/", import.meta.url);
await fs.mkdir(output, { recursive: true });
const { browser, page, state, errors } = await createWorkbench();
try {
  state.settings.exit_policy = { mode: "dynamic", scope: "city", country_code: "JP", region: "Kanagawa", city: "Yokohama" };
  // 检测出口 probes through the running environment (canProbeExit, 7be0997d).
  Object.assign(state.status, { ready: true, vm_running: true });
  await page.reload();
  await page.route("**/api/settings/probe", route => route.fulfill({ json: {
    ip: "192.0.2.10", country: "Japan", country_code: "JP", region: "Kanagawa", city: "Kawasaki",
    timezone: "Asia/Tokyo", checked_at: new Date().toISOString(),
  } }));
  const openExitRules = async () => {
    await openSettings(page);
    await page.getByRole("button", { name: "网络与代理", exact: true }).click();
    // The IP change rules sit in 网络与代理's 高级 card.
    const advanced = page.locator("details.settings-advanced");
    if (!(await advanced.evaluate((element) => element.open))) await advanced.locator(":scope > summary").click();
  };
  await openExitRules();
  const picker = page.getByRole("combobox", { name: "动态 IP 的允许范围", exact: true });
  await picker.waitFor();
  const layoutTop = locator => locator.evaluate(element => {
    let top = element.getBoundingClientRect().top;
    for (let parent = element.parentElement; parent; parent = parent.parentElement) top += parent.scrollTop;
    return top;
  });
  const country = page.getByLabel("允许的国家／地区代码", { exact: true });
  await country.click();
  assert.equal(await page.getByRole("option", { name: "中国", exact: true }).count(), 0, "mainland must not be offered as an allowed exit country");
  await country.press("Escape");
  const before = await layoutTop(country);
  await picker.click();
  const options = page.getByRole("listbox");
  await options.waitFor();
  const expanded = await layoutTop(country);
  const list = await options.boundingBox();
  assert.ok(Math.abs(expanded - before) < 1, "floating options must not move the following fields");
  assert.ok(list.height > 0, "options must remain visible");
  await picker.press("ArrowDown");
  await picker.press("Enter");
  await page.getByLabel("允许的城市", { exact: true }).waitFor({ state: "hidden" });
  assert.equal(await picker.getAttribute("value"), "region");
  assert.equal(await page.getByLabel("所属州／省", { exact: true }).inputValue(), "Kanagawa");
  await page.getByRole("button", { name: "检测出口", exact: true }).click();
  await page.getByText("Japan · Kanagawa · Kawasaki", { exact: true }).waitFor();
  await page.getByRole("button", { name: "用检测结果填写", exact: true }).click();
  await page.screenshot({ path: fileURLToPath(new URL("region-settings.png", output)), fullPage: true });
  // With the environment running the exit rules apply with a restart, asked first.
  await page.locator(".settings-submit-bar").getByRole("button", { name: "应用并重启", exact: true }).click();
  await page.getByRole("dialog", { name: "应用设置并重启环境？", exact: true }).getByRole("button", { name: "保存并重启", exact: true }).click();
  await page.locator(".settings-submit.open").waitFor({ state: "detached" });
  assert.equal(state.settings.exit_policy.scope, "region");
  assert.equal(state.settings.exit_policy.region, "Kanagawa");
  assert.equal(state.settings.exit_policy.country_code, "JP");
  assert.equal(state.settings.exit_policy.city, "Yokohama", "relaxing the scope must preserve the previously saved city");
  await page.reload();
  await openExitRules();
  assert.equal(await picker.getAttribute("value"), "region");
  assert.equal(await page.getByLabel("所属州／省", { exact: true }).inputValue(), "Kanagawa");
  await chooseInline(picker, "city");
  assert.equal(await page.getByLabel("允许的城市", { exact: true }).inputValue(), "Yokohama");
  await picker.click();
  await picker.press("Escape");
  assert.equal(await picker.getAttribute("aria-expanded"), "false");
  await chooseInline(picker, "any");
  assert.match(await picker.textContent(), /中国大陆除外/);
  assert.deepEqual(errors, []);
  console.log("PASS: inline mouse/keyboard expansion, region binding, city preservation, save and reload");
} finally { await browser.close(); }
