import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

// A plugin desktop application's page (plugin-desktop-app.jsx): its entry in
// the sidebar, 下载并安装 behind one sentence, the wait under its job, the
// failure card with the application's own tools, and 未启动 with 打开,
// 更新应用 and 卸载. Opening the page starts nothing.
const plugin = {
  name: "codex-app", display_name: "Codex", kind: "guest", supported: true, enabled: true, permissions: [],
  contributes: { views: [], uri_handlers: [], mcp_servers: [], desktop_apps: [{ id: "codex", title: "Codex", icon: false, source: "apt", schemes: ["codex"] }] },
};
const app = { id: "0123456789abcdef01234567", installed: false, running: false, failed: false };
const actions = [];
let failNext = true;
const { page, browser, state, errors } = await createWorkbench({
  beforeNavigate(page, state) {
    Object.assign(state.status, { local_vm_storage: true, vm_running: true, ready: true, account_desktops_supported: true });
    page.route("**/api/host-tools**", route => route.fulfill({ json: { directory: "/tmp/plugins", enabled: true, available: true,
      plugins: [plugin], catalog: [], entries: [], drafts: [], grants: [] } }));
    return page.route("**/api/desktop-apps/**", async (route) => {
      const path = new URL(route.request().url()).pathname;
      assert.ok(path.startsWith("/api/desktop-apps/codex-app/codex/"), path);
      const action = path.split("/").at(-1);
      if (route.request().method() === "GET") return route.fulfill({ json: app });
      actions.push(action);
      const job = { id: "app-" + actions.length, kind: "desktop-app-" + action, target: "codex-app/codex", running: false, message: "" };
      if (action === "install" && failNext) {
        failNext = false;
        job.error = "安装 Codex 失败，原因是厂商签名密钥与插件声明的指纹不一致。解决建议：在插件市场更新这个插件后重试。";
        job.failure = { level: "error", lead: "安装 Codex 失败", reason: "原因是厂商签名密钥与插件声明的指纹不一致", next: "在插件市场更新这个插件后重试", tools: ["install-app", "log"] };
      } else if (action === "install") app.installed = true;
      else if (action === "start") app.running = true;
      state.status.job = job;
      return route.fulfill({ json: job });
    });
  },
});
try {
  await page.getByRole("button", { name: "打开 Codex", exact: true }).click();
  await page.getByRole("button", { name: "下载并安装", exact: true }).waitFor();
  assert.deepEqual(actions, [], "opening the page sends nothing");
  // One sentence, then the install.
  const dialog = page.getByRole("dialog", { name: "安装 Codex？", exact: true });
  await page.getByRole("button", { name: "下载并安装", exact: true }).click();
  assert.equal((await dialog.locator(".modal-body").innerText()).trim(), "安装过程中部分功能将暂时不可用。");
  await dialog.getByRole("button", { name: "下载并安装", exact: true }).click();
  await dialog.waitFor({ state: "detached" });
  // The failure is the page's own, with the application's tools.
  const card = page.locator(".desktop-failure");
  await card.waitFor();
  assert.match(await card.innerText(), /安装 Codex 失败/);
  assert.match(await card.innerText(), /解决建议/);
  await card.getByRole("button", { name: "安装 Codex", exact: true }).waitFor();
  assert.deepEqual(actions, ["install"]);
  // The tool installs and opens: install, then start.
  await card.getByRole("button", { name: "安装 Codex", exact: true }).click();
  const again = page.getByRole("dialog", { name: "安装 Codex？", exact: true });
  await again.getByRole("button", { name: "下载并安装", exact: true }).click();
  await page.waitForFunction(() => true);
  for (let i = 0; i < 40 && actions.length < 3; i++) await page.waitForTimeout(100);
  assert.deepEqual(actions, ["install", "install", "start"]);
  // Installed, not running: 未启动 with 打开, 更新应用 and 卸载.
  app.running = false;
  state.status.job = { id: "app-idle", kind: "desktop-app-stop", target: "codex-app/codex", running: false };
  await page.reload();
  await page.getByRole("button", { name: "打开 Codex", exact: true }).click();
  await page.getByText("Codex 未启动", { exact: true }).waitFor();
  for (const name of ["更新应用", "卸载"]) await page.getByRole("button", { name, exact: true }).waitFor();
  const removeDialog = page.getByRole("dialog", { name: "卸载 Codex？", exact: true });
  await page.getByRole("button", { name: "卸载", exact: true }).click();
  assert.equal((await removeDialog.locator(".modal-body").innerText()).trim(), "Codex 将卸载，登录与设置保留在环境中。");
  await removeDialog.getByRole("button", { name: "取消", exact: true }).click();
  assert.equal(actions.includes("remove"), false, "取消 sends nothing");
  assert.deepEqual(errors, []);
  console.log("plugin desktop app smoke passed");
} finally {
  await browser.close();
}
