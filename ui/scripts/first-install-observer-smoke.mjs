import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

let begins = 0;
let releaseStatus;
const held = new Promise(resolve => { releaseStatus = resolve; });
const fixture = await createWorkbench({
  waitForReady: false,
  beforeNavigate: async (page, state) => {
    await page.route("**/api/environment/initialization", async route => {
      if (route.request().method() === "POST") {
        assert.deepEqual(route.request().postDataJSON(), { action: "begin" });
        // The external install was accepted between the window's initial read and begin.
        begins++;
        state.status.job = {
          id: "existing-agent-install", kind: "start", initiator: "agent", running: true,
          setup_progress: { phase: "packages", label: "正在安装 Python" },
        };
        return route.fulfill({ json: { completed: false } });
      }
      return route.fulfill({ json: { required: true, tracked: false, started: begins > 0, prepared: false } });
    });
    await page.route("**/api/status", async route => { await held; await route.fallback(); });
  },
});
try {
  const { page, state, errors } = fixture;
  // Our first run names its steps; the install step is 「安装与检查」 (initialization.jsx).
  const install = page.getByRole("heading", { name: "安装与检查", exact: true });
  const current = page.getByRole("list", { name: "首次设置步骤", exact: true }).locator('[aria-current="step"]');
  await install.waitFor();
  assert.match(await current.innerText(), /安装与检查/);
  assert.equal(begins, 1);
  releaseStatus();
  await page.getByText("正在安装 Python", { exact: true }).first().waitFor();
  state.status.job.setup_progress = { phase: "services", label: "正在配置桌面服务" };
  await page.reload();
  await install.waitFor();
  assert.match(await current.innerText(), /安装与检查/);
  await page.getByText("正在配置桌面服务", { exact: true }).first().waitFor();
  assert.equal(begins, 1);
  assert.ok(!state.requests.some(entry => entry.path === "/start" || entry.path === "/stop"));
  assert.deepEqual(errors, []);
  console.log("First-run workbench follows the Agent's existing installation across begin and reload.");
} finally {
  releaseStatus();
  await fixture.browser.close();
}
