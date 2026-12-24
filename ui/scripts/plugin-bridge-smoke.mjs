import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

// A remote host's plugin sync and shared local plugins: the backend words its
// errors in Chinese, and the English interface shows them translated. So does
// it for why a plugin does not load or cannot be updated.
const lost = "与远程主机的插件通道已断开，正在自动重连";
const refused = "请先在插件的「设置」中填写：Token";
const noProject = "请先打开一个项目文件夹以使用此插件", old = "需要更新 Cage lite 才能使用这个插件";
const plugin = { name: "github", display_name: "GitHub", supported: true, enabled: true, loaded: false, kind: "host", source: "local", tools: [], permissions: [], problem: noProject };
const offer = { name: "github", display_name: "GitHub", version: "2.0.0", update: true, supported: false, permissions: [], problem: old };
const { page, browser } = await createWorkbench({
  clientContext: { mode: "remote", connection_id: "r1", host_id: "h1", instance_id: "i1", client_platform: "windows", server_platform: "linux",
    connection: { state: "connected", host_id: "h1", name: "devbox" } },
  beforeNavigate(page, state) {
    state.status.local_vm_storage = true;
    state.language = { language: "en", active: "en", system: "en" };
    return Promise.all([
      page.route("**/api/host-tools**", route => route.fulfill({ json: { directory: "/tmp/plugins", enabled: true, available: true, folders: [], plugins: [plugin], catalog: [], problems: [`github：${noProject}`, "broken"], entries: [offer], drafts: [] } })),
      page.route("**/api/client/plugins/**", route => {
        const path = new URL(route.request().url()).pathname;
        if (path.endsWith("/bridge")) return route.fulfill({ json: { supported: true, connected: false, error: lost, plugins: [
          { name: "notes", display_name: "Notes", description: "Local notes", shared: true, running: false, problem: refused, skipped: [{ name: "a" }, { name: "b" }] },
        ] } });
        return route.fulfill({ json: path.endsWith("/grants") ? { grants: [] } : { state: "error", synced: [], skipped: [], failed: [], error: "无法读取本机插件目录" } });
      }),
    ]);
  },
});

try {
  await page.getByRole("button", { name: "Plugins", exact: true }).click();
  await page.getByRole("complementary", { name: "Plugins", exact: true }).getByRole("button", { name: /^Plugin settings/ }).click();
  const card = page.locator(".plugin-card", { has: page.locator(".plugin-bridge-row") });
  await card.waitFor();
  const text = await card.innerText();
  assert.match(text, /Reconnecting automatically/);
  assert.doesNotMatch(text, /\p{Script=Han}|、/u);
  const sync = page.locator(".plugin-card", { has: page.locator(".plugin-sync-summary") });
  assert.doesNotMatch(await sync.innerText(), /\p{Script=Han}/u);
  const failed = page.locator(".plugin-banner", { hasText: "github" });
  assert.deepEqual(await failed.locator("p").allInnerTexts(), ["github: Open a project folder first to use this plugin", "broken"]);
  const row = page.locator(".plugin-row-main", { hasText: "GitHub" });
  assert.equal(await row.locator(".plugin-row-description").innerText(), "Open a project folder first to use this plugin");
  await row.click();
  await page.locator(".plugin-page .plugin-banner.problem").nth(1).waitFor();
  assert.deepEqual(await page.locator(".plugin-page .plugin-banner.problem p").allInnerTexts(), ["Open a project folder first to use this plugin", "Update Cage lite to use this plugin"]);
  console.log("Shared plugins report their problems in the interface's language.");
} finally {
  await browser.close();
}
