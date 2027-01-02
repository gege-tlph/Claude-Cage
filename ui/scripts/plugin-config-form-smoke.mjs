// A plugin with settings shows its settings form only on the 设置 tab; on
// 工具 and 授权与权限 the form is hidden. A draft survives polling and tab
// switches, and untouched fields follow the server value. Another plugin's page
// or another page in between keeps it as well, in memory only, until it is
// saved or the plugin is uninstalled.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

let serverValue = "server-1";
let polls = 0;
let endpoint = "", keySet = false, installed = true;
const posts = [];
const view = () => ({
  available: true, enabled: true, directory: "/plugins", folders: [],
  plugins: [...(installed ? [{
    name: "demo", display_name: "Demo 插件", supported: true, loaded: true, kind: "host", enabled: true, source: "local",
    tools: [{ name: "demo_tool", description: "tool" }], permissions: [],
    settings: [{ id: "endpoint", title: "Endpoint", type: "text", value: endpoint || serverValue },
      { id: "other", title: "Other", type: "text", value: serverValue },
      { id: "key", title: "API Key", type: "secret", set: keySet }],
  }] : []), { name: "notes", display_name: "笔记", supported: true, loaded: true, kind: "host", enabled: true, source: "local", tools: [], permissions: [] }],
  catalog: [], entries: [],
});
const { browser, page, errors } = await createWorkbench({
  beforeNavigate: async (page, state) => {
    state.status.ready = state.status.vm_running = true;
    state.status.local_vm_storage = "C:\\CageData";
    await page.route("**/api/host-tools**", async route => {
      const name = new URL(route.request().url()).pathname;
      if (name.endsWith("/host-tools")) {
        polls++;
        const body = route.request().method() === "POST" ? route.request().postDataJSON() : {};
        if (body.settings) { posts.push(body.settings); endpoint = body.settings.endpoint; keySet = true; await new Promise(done => setTimeout(done, 800)); }
        if (body.remove) installed = false;
        return route.fulfill({ json: view() });
      }
      if (name.endsWith("/market")) return route.fulfill({ json: { items: [], loaded: true } });
      if (name.endsWith("/drafts")) return route.fulfill({ json: { items: [], ready: true } });
      return route.fulfill({ json: {} });
    });
  },
});
try {
  await page.getByRole("button", { name: "插件" }).first().click();
  await page.getByText("Demo 插件").first().click();
  const form = page.locator("form.plugin-config-form");
  // One page: the form, what the plugin may do, and its tools.
  await form.waitFor();
  await page.getByText("demo_tool").first().waitFor();
  for (const part of ["设置", "权限", "工具", "信息"]) await page.locator(".plugin-part").getByRole("heading", { name: part }).waitFor();
  const input = page.getByLabel("Endpoint");
  await input.fill("my-draft");
  serverValue = "server-2";
  const before = polls;
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  const other = page.getByLabel("Other");
  for (let waited = 0; waited < 15000 && (await other.inputValue()) !== "server-2"; waited += 250) await page.waitForTimeout(250);
  assert.ok(polls > before, "no poll while waiting");
  assert.equal(await input.inputValue(), "my-draft", "poll replaced the draft");
  assert.equal(await page.getByLabel("Other").inputValue(), "server-2", "untouched field kept the old server value");

  const row = name => page.locator(".plugin-row-main", { hasText: name });
  const key = page.getByLabel("API Key");
  const back = async () => { await row("Demo 插件").click(); await form.waitFor(); return [await input.inputValue(), await other.inputValue(), await key.inputValue()]; };
  await key.fill("sk-typed");
  await row("笔记").click();
  await page.locator(".plugin-hero h2", { hasText: "笔记" }).waitFor();
  serverValue = "server-3";
  assert.deepEqual((await back()).filter((_, index) => index !== 1), ["my-draft", "sk-typed"], "another plugin's page dropped the draft");
  for (let waited = 0; waited < 15000 && (await other.inputValue()) !== "server-3"; waited += 250) await page.waitForTimeout(250);
  assert.equal(await other.inputValue(), "server-3", "an untouched field came back with the old server value");
  await page.locator("#plugin-sidebar").getByRole("button", { name: "返回", exact: true }).click();
  await form.waitFor({ state: "detached" });
  await page.getByRole("button", { name: "插件" }).first().click();
  assert.deepEqual(await back(), ["my-draft", "server-3", "sk-typed"], "another page dropped the draft");
  assert.equal(await page.evaluate(() => JSON.stringify([{ ...localStorage }, { ...sessionStorage }]).includes("sk-typed")), false, "the key is stored in the page");

  // Saved, the page left meanwhile: nothing of it comes back.
  const saved = page.waitForResponse(response => response.request().method() === "POST" && response.url().includes("/api/host-tools"));
  await form.getByRole("button", { name: "保存", exact: true }).click();
  await row("笔记").click();
  await saved;
  await page.waitForTimeout(300);
  assert.deepEqual(posts, [{ endpoint: "my-draft", other: "server-3", key: "sk-typed" }]);
  assert.deepEqual(await back(), ["my-draft", "server-3", ""], "a saved draft came back");
  // Back on the page before the save ends: the same.
  await key.fill("sk-again");
  const again = page.waitForResponse(response => response.request().method() === "POST" && response.url().includes("/api/host-tools"));
  await form.getByRole("button", { name: "保存", exact: true }).click();
  await row("笔记").click();
  assert.equal((await back())[2], "sk-again", "the save ended too early for this check");
  await again;
  await page.waitForTimeout(300);
  assert.deepEqual([await input.inputValue(), await key.inputValue()], ["my-draft", ""], "a key saved meanwhile shows as unsaved");
  assert.ok(await form.getByRole("button", { name: "保存", exact: true }).isDisabled());
  posts.length = 1;

  // Uninstalled: installed again, it starts with nothing typed.
  await key.fill("sk-second");
  await page.getByRole("button", { name: "更多", exact: true }).click();
  await page.getByRole("menuitem", { name: "卸载", exact: true }).click();
  await page.getByRole("dialog").getByRole("button", { name: "卸载", exact: true }).click();
  await row("Demo 插件").waitFor({ state: "detached" });
  installed = true;
  await row("Demo 插件").waitFor();
  assert.deepEqual(await back(), ["my-draft", "server-3", ""], "an uninstalled plugin's draft came back");
  assert.deepEqual(errors, []);
  console.log("plugin config form smoke passed");
} finally {
  await browser.close();
}
