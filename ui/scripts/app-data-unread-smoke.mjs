// 管理 of an application that is not installed, on a plugin desktop
// application's page and on Claude Desktop's: 数据管理 is off with 暂无数据
// only once the sizes were read and are zero. While they are read, or could
// not be, it opens its own window, which reads them again and says so.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const plugin = {
  name: "codex-app", display_name: "Codex", kind: "guest", supported: true, enabled: true, permissions: [],
  contributes: { views: [], uri_handlers: [], mcp_servers: [], desktop_apps: [{ id: "codex", title: "Codex", icon: false, source: "apt", schemes: ["codex"] }] },
};
// How /data answers: null waits for the test.
let sizes = null, waiting = [];
const answer = (route) => sizes === null ? new Promise((done) => waiting.push(done)).then(() => answer(route))
  : sizes === "failed" ? route.fulfill({ status: 502, contentType: "text/plain", body: "读取失败" }) : route.fulfill({ json: sizes });
const read = (value) => { sizes = value; const all = waiting; waiting = []; for (const done of all) done(); };
const { page, browser, errors } = await createWorkbench({
  async beforeNavigate(page, state) {
    Object.assign(state.status, { local_vm_storage: true, vm_running: true, ready: true, account_desktops_supported: true });
    await page.route("**/api/host-tools**", (route) => route.fulfill({ json: { directory: "/tmp/plugins", enabled: true, available: true,
      plugins: [plugin], catalog: [], entries: [], drafts: [], grants: [] } }));
    for (const path of ["**/api/desktop-apps/**", "**/api/claude-desktop**"]) await page.route(path, (route) => {
      const { pathname } = new URL(route.request().url());
      if (pathname.endsWith("/data")) return answer(route);
      if (pathname === "/api/desktop-apps/running") return route.fulfill({ json: {} });
      return route.fulfill({ json: { id: "0123456789abcdef01234567", installed: false, running: false } });
    });
  },
});
page.setDefaultTimeout(10_000);
try {
  for (const [title, entry, view] of [["Codex", "打开 Codex", ".plugin-desktop-app"], ["Claude Desktop", "Claude Desktop", ".claude-desktop-view:not(.plugin-desktop-app)"]]) {
    const show = async (value) => {
      await page.getByRole("button", { name: "首页", exact: true }).first().click();
      read(null);
      await page.locator(".workspace-sidebar").getByRole("button", { name: entry, exact: true }).click();
      if (value) read(value);
      await page.locator(view).getByRole("button", { name: "管理", exact: true }).click();
    };
    const item = page.getByRole("menu", { name: `${title} 管理`, exact: true }).getByRole("menuitem", { name: /^数据管理/ });
    const text = async () => (await item.innerText()).trim().split("\n");
    await show();
    assert.deepEqual([await text(), await item.isDisabled()], [["数据管理"], false], `${title}: no data is claimed before the sizes are read`);
    read({ data_bytes: 0, records_bytes: 0 });
    await item.getByText("暂无数据", { exact: true }).waitFor();
    assert.equal(await item.isDisabled(), true);
    await page.keyboard.press("Escape");
    await show("failed"); await page.waitForTimeout(300);
    assert.deepEqual([await text(), await item.isDisabled()], [["数据管理"], false], `${title}: no data is claimed although the sizes could not be read`);
    await item.click();
    await page.getByRole("dialog", { name: `${title} 数据管理`, exact: true }).waitFor();
    await page.keyboard.press("Escape");
  }
  assert.deepEqual(errors, []);
  console.log("app data unread smoke passed");
} finally {
  await browser.close();
}
