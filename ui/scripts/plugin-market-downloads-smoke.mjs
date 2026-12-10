// Upstream #1483: the market shows each plugin's download count, read apart
// from the list. The list shows first; the counts follow from
// /host-tools/market/stats; a plugin with none shows nothing.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const entry = (name, title, extra = {}) => ({
  name, display_name: title, version: "1.0.0", description: `${title} 说明`, permissions: [],
  categories: ["dev"], supported: true, bytes: 1024, installed_version: "", ...extra,
});
let releaseStats;
const statsReady = new Promise(resolve => { releaseStats = resolve; });
const { browser, page, errors } = await createWorkbench({
  beforeNavigate: async (page, state) => {
    state.status.ready = state.status.vm_running = true;
    state.status.local_vm_storage = "C:\\CageData";
    await page.route("**/api/host-tools**", async route => {
      const name = new URL(route.request().url()).pathname;
      if (name.endsWith("/host-tools")) return route.fulfill({ json: { available: true, enabled: true, directory: "/plugins", plugins: [], catalog: [] } });
      if (name.endsWith("/market/stats")) {
        await statsReady;
        return route.fulfill({ json: { downloads: { counted: 12345 } } });
      }
      if (name.endsWith("/market")) {
        return route.fulfill({ json: { source: "", fetched: "2026-12-11T00:00:00Z", categories: ["dev"],
          entries: [entry("counted", "计数插件"), entry("quiet", "安静插件")] } });
      }
      if (name.endsWith("/drafts")) return route.fulfill({ json: { items: [], ready: true } });
      return route.fulfill({ json: {} });
    });
  },
});
try {
  await page.getByRole("button", { name: "插件" }).first().click();
  await page.getByText("插件市场").first().click();
  const counted = page.locator(".plugin-card-item").filter({ hasText: "计数插件" });
  const quiet = page.locator(".plugin-card-item").filter({ hasText: "安静插件" });
  await counted.waitFor();
  // The list does not wait for the counts.
  assert.equal(await page.locator(".plugin-downloads").count(), 0, "a count showed before the stats answered");
  releaseStats();
  const count = counted.locator(".plugin-downloads");
  await count.waitFor();
  assert.equal(await count.getAttribute("title"), "下载次数 12,345");
  assert.match((await count.textContent()).trim(), /^1\.2万$/);
  assert.equal(await quiet.locator(".plugin-downloads").count(), 0, "a plugin without a count shows one");
  if (process.env.CAGE_TEST_CAPTURE) await page.screenshot({ path: `${process.env.CAGE_TEST_CAPTURE}/market-downloads.png` });
  // The detail page lists it among the facts.
  await counted.locator(".plugin-card-main").click();
  const facts = page.locator("dt", { hasText: "下载次数" });
  await facts.waitFor();
  assert.equal((await facts.locator("xpath=following-sibling::dd[1]").textContent()).trim(), "12,345");
  if (process.env.CAGE_TEST_CAPTURE) await page.screenshot({ path: `${process.env.CAGE_TEST_CAPTURE}/market-downloads-detail.png` });
  assert.deepEqual(errors, []);
  console.log("plugin market downloads: list first, counts after, none for a plugin without, detail fact");
} finally {
  await browser.close();
}
