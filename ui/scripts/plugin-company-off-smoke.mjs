// A plugin the organisation turned off says 公司已停用, on the market and on
// its own page, and can be neither installed nor turned on.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const plugin = (name, title, extra = {}) => ({
  name, display_name: title, version: "1.0.0", description: `${title} 说明`, permissions: [],
  categories: ["dev"], supported: true, ...extra,
});
const { browser, page, errors } = await createWorkbench({
  beforeNavigate: async (page, state) => {
    state.status.ready = state.status.vm_running = true;
    state.status.local_vm_storage = "C:\\CageData";
    await page.route("**/api/host-tools**", async route => {
      const name = new URL(route.request().url()).pathname;
      if (name.endsWith("/host-tools")) return route.fulfill({ json: { available: true, enabled: true, running: true, directory: "/plugins", catalog: [],
        plugins: [plugin("own", "自己的插件", { kind: "host", enabled: false, company_off: true }), plugin("usual", "常用插件", { kind: "host", enabled: true, loaded: true })] } });
      if (name.endsWith("/market/stats")) return route.fulfill({ json: { downloads: {} } });
      if (name.endsWith("/market")) return route.fulfill({ json: { source: "", fetched: "2026-12-14T00:00:00Z", categories: ["dev"],
        entries: [plugin("ready", "可用插件", { bytes: 1024, installed_version: "" }), plugin("mesh", "停用插件", { bytes: 1024, installed_version: "", company_off: true })] } });
      if (name.endsWith("/drafts")) return route.fulfill({ json: { items: [], ready: true } });
      return route.fulfill({ json: {} });
    });
  },
});
const shot = async name => { if (process.env.CAGE_SHOT_DIR) await page.screenshot({ path: `${process.env.CAGE_SHOT_DIR}/${name}.png` }); };
try {
  await page.getByRole("button", { name: "插件" }).first().click();
  await page.getByText("插件市场").first().click();
  const card = page.locator(".plugin-card-item").filter({ hasText: "停用插件" });
  await card.waitFor();
  assert.match(await card.textContent(), /公司已停用/);
  assert.equal(await card.getByRole("button", { name: "安装", exact: true }).count(), 0, "offered on the market");
  await page.getByText("1 个可安装").first().waitFor();
  assert.deepEqual((await page.locator(".plugin-market-section h3").allTextContents()).filter(text => /停用|不支持/.test(text)), ["公司已停用1"]);
  await shot("company-off-market");
  await card.locator(".plugin-card-main").click();
  const install = page.locator(".plugin-hero-actions button.primary");
  assert.equal((await install.textContent()).trim(), "公司已停用");
  assert.equal(await install.isDisabled(), true);

  const row = page.locator(".plugin-row").filter({ hasText: "自己的插件" });
  assert.match(await row.textContent(), /公司已停用/);
  await row.locator(".plugin-row-main").click();
  const toggle = page.getByRole("switch", { name: "启用 自己的插件" });
  await toggle.waitFor();
  assert.equal(await toggle.isDisabled(), true);
  await page.locator(".plugin-banner", { hasText: "公司已停用" }).waitFor();
  await shot("company-off-installed");
  await page.locator(".plugin-row").filter({ hasText: "常用插件" }).locator(".plugin-row-main").click();
  assert.equal(await page.getByRole("switch", { name: "启用 常用插件" }).isDisabled(), false);
  assert.deepEqual(errors, []);
  console.log("plugin company off: named on the market and its page, not to be installed or turned on");
} finally {
  await browser.close();
}
