// 停止安装 on a plugin desktop application's page and on Claude Desktop's,
// when the install does not stop: it had just failed by itself, or the
// request to stop it failed and its card was closed. The install's own
// failure shows as it does without 停止安装. Each page was left and opened
// again meanwhile, so it knows the install by the status alone.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const plugin = {
  name: "codex-app", display_name: "Codex", kind: "guest", supported: true, enabled: true, permissions: [],
  contributes: { views: [], uri_handlers: [], mcp_servers: [], desktop_apps: [{ id: "codex", title: "Codex", icon: false, source: "apt", schemes: ["codex"] }] },
};
let jobs = 0, refuse = "";
const { page, browser, state, errors } = await createWorkbench({
  async beforeNavigate(page, state) {
    Object.assign(state.status, { local_vm_storage: true, vm_running: true, ready: true, account_desktops_supported: true });
    await page.route("**/api/host-tools**", (route) => route.fulfill({ json: { directory: "/tmp/plugins", enabled: true, available: true,
      plugins: [plugin], catalog: [], entries: [], drafts: [], grants: [] } }));
    for (const path of ["**/api/desktop-apps/**", "**/api/claude-desktop**"]) await page.route(path, (route) => {
      const { pathname } = new URL(route.request().url());
      if (pathname.endsWith("/cancel")) {
        if (refuse === "ended") fail();
        return route.fulfill(refuse === "ended" ? { status: 409, contentType: "text/plain", body: "安装已经结束" } : { status: 500, contentType: "text/plain", body: "停止失败" });
      }
      if (pathname.endsWith("/data")) return route.fulfill({ json: { data_bytes: 0, records_bytes: 0 } });
      if (pathname === "/api/desktop-apps/running") return route.fulfill({ json: {} });
      return route.fulfill({ json: { id: "0123456789abcdef01234567", installed: false, running: false } });
    });
  },
});
const fail = () => {
  const lead = state.status.job.kind === "desktop-app-install" ? "安装 Codex 失败" : "安装 Claude Desktop 失败";
  state.status.job = { ...state.status.job, running: false, error: `${lead}，原因是下载中断。解决建议：重试。`,
    failure: { level: "error", lead, reason: "原因是下载中断", next: "重试", tools: ["log"] } };
};
page.setDefaultTimeout(10_000);
try {
  for (const [entry, view, job] of [
    ["打开 Codex", ".plugin-desktop-app", { kind: "desktop-app-install", target: "codex-app/codex" }],
    ["Claude Desktop", ".claude-desktop-view:not(.plugin-desktop-app)", { kind: "claude-desktop-install" }],
  ]) for (refuse of ["ended", "failed"]) {
    await page.getByRole("button", { name: "首页", exact: true }).first().click();
    state.status.job = { ...job, id: `install-${++jobs}`, running: true, message: "" };
    await page.locator(".workspace-sidebar").getByRole("button", { name: entry, exact: true }).click();
    await page.locator(view).getByRole("button", { name: "停止安装", exact: true }).click();
    const card = page.locator(`${view} .failure-card`);
    if (refuse === "failed") {
      await card.getByText(/停止安装/).first().waitFor();
      await card.getByRole("button", { name: "关闭", exact: true }).click();
      await card.waitFor({ state: "detached" });
      fail();
    }
    await card.getByText(/原因是下载中断/).first().waitFor().catch(async () => {
      assert.fail(`${entry}, ${refuse}: the install's failure is not shown: ${(await page.locator(view).innerText()).replace(/\s+/g, " ")}`);
    });
    // Closed, it stays closed.
    await card.getByRole("button", { name: "关闭", exact: true }).click();
    await card.waitFor({ state: "detached" });
    await page.waitForTimeout(1500);
    assert.equal(await card.count(), 0, `${entry}, ${refuse}: the closed card came back`);
  }
  assert.deepEqual(errors, []);
  console.log("stop install smoke passed");
} finally {
  await browser.close();
}
