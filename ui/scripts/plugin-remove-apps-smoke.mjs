// 卸载 of a plugin with desktop applications: they go first, with the data
// ticked, and the plugin once their job has ended.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";
const plugin = {
  name: "codex-app", display_name: "Codex", kind: "guest", supported: true, enabled: true, permissions: [], version: "0.1.1", source: "market",
  contributes: { views: [], uri_handlers: [], mcp_servers: [], desktop_apps: [{ id: "codex", title: "Codex", icon: false, source: "apt", schemes: ["codex"] }] },
};
const calls = [];
let st;
const { page, browser } = await createWorkbench({
  beforeNavigate(page, state) {
    st = state;
    Object.assign(state.status, { local_vm_storage: true, vm_running: true, ready: true, account_desktops_supported: true });
    page.route("**/api/host-tools**", route => {
      const body = route.request().method() === "POST" ? route.request().postDataJSON() : null;
      if (body?.remove) calls.push(["plugin-remove", body.remove, Boolean(st.status.job?.running)]);
      return route.fulfill({ json: { directory: "/tmp/plugins", enabled: true, available: true, plugins: [plugin], catalog: [], entries: [], drafts: [], grants: [] } });
    });
    return page.route("**/api/desktop-apps/**", async (route) => {
      const path = new URL(route.request().url()).pathname;
      if (path === "/api/desktop-apps/running") return route.fulfill({ json: {} });
      if (path.endsWith("/data")) return route.fulfill({ json: { data_bytes: 2040109466, records_bytes: 218103808 } });
      if (path.endsWith("/remove")) {
        calls.push(["app-remove", route.request().postDataJSON()]);
        st.status.job = { id: "j1", kind: "desktop-app-remove", target: "codex-app/codex", running: true, message: "" };
        setTimeout(() => { st.status.job = { ...st.status.job, running: false }; }, 2500);
        return route.fulfill({ json: { id: "j1" } });
      }
      return route.fulfill({ json: { id: "x", installed: false, running: false } });
    });
  },
});
await page.getByRole("button", { name: "插件", exact: true }).first().click();
await page.getByRole("complementary", { name: "插件", exact: true }).getByRole("button", { name: /Codex/ }).first().click();
await page.locator(".plugin-hero").getByRole("button", { name: "更多", exact: true }).click();
await page.getByRole("menuitem", { name: "卸载", exact: true }).click();
const dialog = page.getByRole("dialog");
await dialog.getByRole("checkbox", { name: "删除应用数据" }).check();
// Unticking the application holds the data checks unticked.
await dialog.getByRole("checkbox", { name: /同时卸载/ }).uncheck();
assert.equal(await dialog.getByRole("checkbox", { name: "删除应用数据" }).isChecked(), false);
assert.equal(await dialog.getByRole("checkbox", { name: "删除应用数据" }).isDisabled(), true);
await dialog.getByRole("checkbox", { name: /同时卸载/ }).check();
assert.equal(await dialog.getByRole("checkbox", { name: "删除应用数据" }).isChecked(), true, "the choice comes back");
await dialog.getByRole("button", { name: "卸载", exact: true }).click();
for (let i = 0; i < 60 && !calls.some(c => c[0] === "plugin-remove"); i++) await page.waitForTimeout(200);

assert.deepEqual(calls, [["app-remove", { data: true, records: false }], ["plugin-remove", "codex-app", false]]);
await browser.close();
console.log("ok");
