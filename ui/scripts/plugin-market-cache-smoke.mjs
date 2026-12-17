// The market opens with the host's kept list at once. When the host says a
// newer list is being read (refreshing), 刷新's icon turns and the page asks
// again, only waiting for that read, until the new list is in.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const entry = (name, title, version) => ({
  name, display_name: title, version, description: `${title} 说明`, permissions: [],
  categories: ["dev"], supported: true, bytes: 1024, installed_version: "",
});
let asks = 0;
const queries = [];
const { browser, page, errors } = await createWorkbench({
  beforeNavigate: async (page, state) => {
    state.status.ready = state.status.vm_running = true;
    state.status.local_vm_storage = "C:\\CageData";
    await page.route("**/api/host-tools**", async route => {
      const address = new URL(route.request().url());
      const name = address.pathname;
      if (name.endsWith("/host-tools")) return route.fulfill({ json: { available: true, enabled: true, directory: "/plugins", plugins: [], catalog: [] } });
      if (name.endsWith("/market/stats")) return route.fulfill({ json: { downloads: {} } });
      if (name.endsWith("/market")) {
        asks++;
        queries.push(address.search);
        return route.fulfill({ json: asks < 3
          ? { source: "", fetched: "2026-12-01T00:00:00Z", refreshing: true, categories: ["dev"], entries: [entry("kept", "旧列表插件", "1.0.0")] }
          : { source: "", fetched: "2026-12-17T00:00:00Z", categories: ["dev"], entries: [entry("kept", "旧列表插件", "1.0.0"), entry("fresh", "新列表插件", "1.0.0")] } });
      }
      if (name.endsWith("/drafts")) return route.fulfill({ json: { items: [], ready: true } });
      return route.fulfill({ json: {} });
    });
  },
});
try {
  await page.getByRole("button", { name: "插件" }).first().click();
  await page.getByText("插件市场").first().click();
  await page.locator(".plugin-card-item").filter({ hasText: "旧列表插件" }).waitFor();
  const refresh = page.getByRole("button", { name: "刷新", exact: true });
  assert.equal(await refresh.locator("svg.spin").count(), 1, "刷新 does not turn while the newer list is read");
  assert.equal(await refresh.isEnabled(), true);
  await page.locator(".plugin-card-item").filter({ hasText: "新列表插件" }).waitFor({ timeout: 10000 });
  await refresh.locator("svg.spin").waitFor({ state: "detached" });
  assert.equal(asks, 3);
  assert.deepEqual(queries, ["", "?poll=1", "?poll=1"]);
  assert.deepEqual(errors, []);
  console.log("plugin market cache: kept list at once, newer list follows, 刷新 turns meanwhile");
} finally {
  await browser.close();
}
