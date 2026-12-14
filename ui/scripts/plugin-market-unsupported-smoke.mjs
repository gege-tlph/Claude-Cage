// A market plugin that contributes something the app does not read is marked
// 暂不支持, cannot be installed and is not counted as installable.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const entry = (name, title, extra = {}) => ({
  name, display_name: title, version: "1.0.0", description: `${title} 说明`, permissions: [],
  categories: ["dev"], supported: true, bytes: 1024, installed_version: "", ...extra,
});
const { browser, page, errors } = await createWorkbench({
  beforeNavigate: async (page, state) => {
    state.status.ready = state.status.vm_running = true;
    state.status.local_vm_storage = "C:\\CageData";
    await page.route("**/api/host-tools**", async route => {
      const name = new URL(route.request().url()).pathname;
      if (name.endsWith("/host-tools")) return route.fulfill({ json: { available: true, enabled: true, directory: "/plugins", plugins: [], catalog: [] } });
      if (name.endsWith("/market/stats")) return route.fulfill({ json: { downloads: {} } });
      if (name.endsWith("/market")) {
        return route.fulfill({ json: { source: "", fetched: "2026-12-14T00:00:00Z", categories: ["dev"],
          entries: [entry("ready", "可用插件"),
            entry("desk", "桌面应用插件", { supported: false, needs_feature: true, problem: "Cage lite 暂不支持这个插件用到的功能" })] } });
      }
      if (name.endsWith("/drafts")) return route.fulfill({ json: { items: [], ready: true } });
      return route.fulfill({ json: {} });
    });
  },
});
try {
  await page.getByRole("button", { name: "插件" }).first().click();
  await page.getByText("插件市场").first().click();
  const desk = page.locator(".plugin-card-item").filter({ hasText: "桌面应用插件" });
  await desk.waitFor();
  assert.match(await desk.textContent(), /暂不支持/);
  assert.doesNotMatch(await desk.textContent(), /需要更新 Cage lite|不支持此系统/);
  await page.getByText("1 个可安装").first().waitFor();
  const heading = name => page.locator(".plugin-market-section h3", { hasText: name });
  assert.equal((await heading("可安装").locator("em").textContent()).trim(), "1");
  assert.equal((await heading("暂不支持").locator("em").textContent()).trim(), "1");
  assert.equal(await page.locator(".plugin-market-section").filter({ has: page.locator("h3", { hasText: "暂不支持" }) }).locator(".plugin-card-item", { hasText: "桌面应用插件" }).count(), 1);
  if (process.env.CAGE_TEST_CAPTURE) await page.screenshot({ path: `${process.env.CAGE_TEST_CAPTURE}/market-unsupported.png` });
  await desk.locator(".plugin-card-main").click();
  const banner = page.locator(".plugin-banner.problem", { hasText: "Cage lite 暂不支持这个插件用到的功能" });
  await banner.waitFor();
  assert.equal(await page.getByRole("button", { name: "安装", exact: true }).count(), 0, "an unsupported plugin offers 安装");
  if (process.env.CAGE_TEST_CAPTURE) await page.screenshot({ path: `${process.env.CAGE_TEST_CAPTURE}/market-unsupported-detail.png` });
  assert.deepEqual(errors, []);
  console.log("plugin market unsupported: 暂不支持 label, not installable, problem shown on detail");
} finally {
  await browser.close();
}
