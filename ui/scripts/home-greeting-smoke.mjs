import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

// The greeting is for a computer that already has an environment. 0.3.0
// tested account.guest_system, which the backend never sends, so every local
// environment showed the 1-2-3 steps instead (12-09). The account here has
// no guest_system, as in the real app; only the install record decides.
for (const [name, record, greeting] of [
  ["installed", { fresh: false, available: false }, true],
  ["new", { fresh: true, available: false }, false],
  ["unfinished", { fresh: false, available: true, pending: { id: "11111111-1111-4111-8111-111111111111", system: "debian-13" } }, false],
]) {
  const fixture = await createWorkbench({
    clientContext: { mode: "local", connection_id: "local", client_platform: "windows", server_platform: "windows" },
    async beforeNavigate(page, state) {
      state.status.local_vm_storage = true;
      Object.assign(state.status, { vm_running: false, ready: false });
      delete state.account.guest_system;
      await page.route("**/api/environment/guest-systems", route => route.fulfill({ json: record }));
    },
  });
  const { browser, page, errors } = fixture;
  try {
    await page.locator('.welcome[data-environment="stopped"]').waitFor();
    if (greeting) {
      await page.locator(".home-greeting h1").waitFor();
      assert.equal(await page.locator(".onboarding-steps").count(), 0, name);
      // Starting keeps the greeting; the line under it names the state.
      let release;
      const gate = new Promise(resolve => { release = resolve; });
      await page.route("**/api/start", async route => { await gate; await route.fulfill({ json: { id: "held-start" } }); });
      await page.getByRole("button", { name: "启动环境", exact: true }).click();
      await page.locator('.welcome[data-environment="busy"] .home-greeting-state', { hasText: "正在准备环境" }).waitFor();
      release();
    } else {
      await page.locator(".onboarding-steps").waitFor();
      assert.equal(await page.locator(".home-greeting").count(), 0, name);
    }
    assert.deepEqual(errors, [], name);
  } finally {
    await browser.close();
  }
}
console.log("home greeting smoke passed");
