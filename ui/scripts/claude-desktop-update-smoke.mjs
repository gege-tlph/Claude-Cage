import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

let releaseStatus;
const waitingForStatus = new Promise(resolve => { releaseStatus = resolve; });
const { browser, page, state, errors } = await createWorkbench({
  waitForReady: false,
  beforeNavigate: page => page.route("**/api/status", async route => {
    await waitingForStatus;
    await route.fallback();
  }),
});
const desktop = { installed: true, running: true, version: "4.4212.0", failed: false };
const actions = [];
let failUpdate = true;
await page.route("**/api/claude-desktop**", async route => {
  const path = new URL(route.request().url()).pathname;
  if (path.endsWith("/vnc-credentials")) return route.fulfill({ json: { password: "fixture-only" } });
  if (route.request().method() === "GET") return route.fulfill({ json: desktop });
  if (path.endsWith("/resize")) return route.fulfill({ json: { ok: true } });
  const action = path.split("/").at(-1);
  actions.push(action);
  const job = { id: `desktop-${actions.length}`, kind: `claude-desktop-${action}`, running: false, message: "已完成" };
  // A closed Desktop's 更新 is the Desktop page's install (audit C3): it
  // leaves the app closed, as the backend's update reopens only one that ran.
  if (action === "install" && !failUpdate) desktop.version = "4.4213.0";
  if (action === "update") {
    desktop.running = false;
    if (failUpdate) job.error = "测试：下载失败，登录资料和已安装版本保留";
    else {
      desktop.version = "4.4213.0";
      desktop.running = true;
    }
  }
  state.status.job = job;
  return route.fulfill({ json: job });
});
try {
  state.status.vm_running = state.status.ready = true;
  state.status.guest_system = "debian-13";
  await page.route("**/api/environment/versions", route => route.fulfill({ json: {
    vm_running: true, controller: { version: "0.2.0" }, components: { status: "current", update_required: false },
    tools: { claude: { current: "1.0.0", required: "1.0.0" } }, tools_update_allowed: true,
  } }));
  await page.getByText("正在连接工作区…", { exact: true }).waitFor();
  releaseStatus();
  await page.getByRole("button", { name: /^设置/ }).click();
  await page.getByRole("button", { name: "关于", exact: true }).click();
  const versions = page.getByRole("region", { name: "环境组件" });
  await versions.getByText("v4.4212.0", { exact: true }).waitFor();
  await versions.getByRole("button", { name: "更新 Claude Desktop", exact: true }).click();
  // The update keeps its own confirmation, without the install's sentence
  // (user 12-12).
  const updateDialog = page.getByRole("dialog");
  assert.equal(await updateDialog.getAttribute("aria-label"), "更新 Claude Desktop？");
  assert.equal((await updateDialog.innerText()).includes("安装过程中部分功能将暂时不可用"), false, "no install notice before an update");
  await updateDialog.getByRole("button", { name: "取消", exact: true }).click();
  assert.deepEqual(actions, [], "cancelling must preserve the running application");
  assert.equal(desktop.running, true);
  await versions.getByRole("button", { name: "更新 Claude Desktop", exact: true }).click();
  await page.getByRole("dialog").getByRole("button", { name: "更新应用", exact: true }).click();
  await versions.getByRole("alert").filter({ hasText: "下载失败" }).waitFor();
  assert.deepEqual(actions, ["update"], "failed update must not start a partial installation");
  assert.equal(desktop.version, "4.4212.0");
  failUpdate = false;
  await versions.getByRole("button", { name: "更新 Claude Desktop", exact: true }).click();
  await versions.getByText("v4.4213.0", { exact: true }).waitFor();
  assert.equal(await page.getByRole("dialog").count(), 0, "a closed Desktop updates without a dialog");
  assert.deepEqual(actions, ["update", "install"], "a closed Desktop updates by the Desktop page's install");
  assert.equal(desktop.installed, true);
  assert.equal(desktop.running, false, "a closed Desktop stays closed");
  assert.deepEqual(errors, []);
  console.log("PASS: settings version entry, Linux update confirmation/cancel, failure preservation, a closed Desktop updated by install");
} finally {
  await browser.close();
}
