import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

// A remote host's plugin sync and shared local plugins: the backend words its
// errors in Chinese, and the English interface shows them translated.
const lost = "与远程主机的插件通道已断开，正在自动重连";
const refused = "请先在插件的「设置」中填写：Token";
const { page, browser } = await createWorkbench({
  clientContext: { mode: "remote", connection_id: "r1", host_id: "h1", instance_id: "i1", client_platform: "windows", server_platform: "linux",
    connection: { state: "connected", host_id: "h1", name: "devbox" } },
  beforeNavigate(page, state) {
    state.status.local_vm_storage = true;
    state.language = { language: "en", active: "en", system: "en" };
    return Promise.all([
      page.route("**/api/host-tools**", route => route.fulfill({ json: { directory: "/tmp/plugins", enabled: true, available: true, folders: [], plugins: [], catalog: [], entries: [], drafts: [] } })),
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
  console.log("Shared plugins report their problems in the interface's language.");
} finally {
  await browser.close();
}
