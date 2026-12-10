// 设置 › 关于 › 环境组件 and 诊断, against fixture data: what each state
// shows, which buttons a running job holds, and that 诊断 never waits.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const versions = ({ running, componentsCurrent }) => ({
  vm_running: running, controller: { version: "0.2.9" },
  components: !running ? { status: "stopped", update_required: false }
    : componentsCurrent ? { status: "current", update_required: false } : { status: "update_required", update_required: true },
  tools: {
    chromium: { current: running ? "Chromium 143.0.7499.40 built on Debian GNU/Linux 13 (trixie)" : "", required: "Debian security repository" },
    code_server: { current: running ? "4.106.2 3c0b449c with Code 1.106.2" : "", required: "4.106.3" },
    claude: { current: running ? "2.0.61 (Claude Code)" : "", required: "官方最新版（下载时解析）" },
    mise: { current: running ? "2025.11.8 linux-x64 (2025-11-20)" : "", required: "2025.11.8" },
    git: { current: running ? "git version 2.47.3" : "", required: "" },
    gh: { current: running ? "gh version 2.83.1 (2025-11-13)" : "", required: "2.83.1" },
    proxy: { current: "v1.19.33", required: "v1.19.34" },
  },
  tools_update_allowed: running && Boolean(componentsCurrent),
});

async function open({ running = true, componentsCurrent = false, remote = false, job = null } = {}) {
  const context = remote
    ? { mode: "remote", connection_id: "ssh:dev-box", client_platform: "windows", server_platform: "linux", connection: { state: "connected" } }
    : { mode: "local", connection_id: "local", client_platform: "windows", server_platform: "windows", connection: { state: "disconnected" } };
  const calls = { update: 0, tools: 0, exports: 0 };
  const fixture = await createWorkbench({
    clientContext: context,
    clientRequest: async (route, path) => path === "/client/context" ? route.fulfill({ json: context }) : route.fulfill({ json: {} }),
    beforeNavigate: async (page, state) => {
      Object.assign(state.status, { ready: running, vm_running: running, guest_system: "debian-13", ...(job ? { job } : {}) });
      await page.route("**/api/environment/versions", (route) => route.fulfill({ json: versions({ running, componentsCurrent }) }));
      await page.route("**/api/environment/update", (route) => { calls.update++; return route.fulfill({ json: { ok: true } }); });
      await page.route("**/api/environment/tools", (route) => { calls.tools++; return route.fulfill({ json: { ok: true } }); });
      await page.route("**/api/claude-desktop", (route) => route.fulfill({ json: { installed: true, running: false, version: "4.4212.0" } }));
      await page.route("**/api/diagnostics", (route) => route.fulfill({ json: { bytes: 2 * 2 ** 20, files: 3 } }));
      await page.route("**/api/diagnostics/export**", (route) => { calls.exports++; return route.fulfill({ status: 200, headers: { "content-type": "application/zip", "content-disposition": "attachment; filename=cage-diagnostics.zip" }, body: "PK" }); });
    },
  });
  const { page } = fixture;
  await page.getByRole("button", { name: /^设置/ }).click();
  await page.getByRole("navigation", { name: "设置分组" }).getByRole("button", { name: "关于", exact: true }).click();
  const environment = page.getByRole("region", { name: "环境组件", exact: true });
  const diagnostics = page.getByRole("region", { name: "诊断", exact: true });
  await environment.waitFor();
  await diagnostics.waitFor();
  return { ...fixture, environment, diagnostics, calls };
}

{
  const { browser, page, environment, errors, calls } = await open();
  try {
    await environment.getByRole("status").filter({ hasText: "需要更新" }).waitFor();
    const table = environment.getByRole("table", { name: "环境工具" });
    await environment.getByText("2 项可更新", { exact: true }).waitFor();
    assert.equal(await table.getByText(/^→ /).count(), 2);
    await table.getByRole("row").filter({ hasText: "文件编辑器" }).getByText("4.106.2", { exact: true }).waitFor();
    await table.getByText("→ 4.106.3", { exact: true }).waitFor();
    await table.getByText("→ 1.19.34", { exact: true }).waitFor();
    assert.equal(await table.getByText("浏览器", { exact: true }).count(), 0, "current rows start folded");
    // 详情 › beside 环境工具 opens the rest (user 12-11).
    await environment.getByRole("button", { name: "详情", exact: true }).click();
    await table.getByText("浏览器", { exact: true }).waitFor();
    await table.getByText("Debian 安全更新", { exact: true }).waitFor();
    await table.getByText("官方最新版", { exact: true }).waitFor();
    assert.equal(await table.getByText("最新", { exact: true }).count(), 2, "only version-numbered tools say 最新");
    assert.equal(await environment.getByRole("button", { name: "更新环境工具", exact: true }).count(), 0, "one next step: tools wait for components");
    await environment.getByText("v4.4212.0", { exact: true }).waitFor();
    assert.equal(await environment.getByText("服务器", { exact: true }).count(), 0, "no server row on this computer");
    await environment.getByRole("button", { name: "更新环境组件", exact: true }).click();
    await page.getByRole("dialog", { name: "更新环境组件？" }).getByRole("button", { name: "更新组件", exact: true }).click();
    await page.waitForTimeout(100);
    assert.equal(calls.update, 1);
    assert.deepEqual(errors, []);
    console.log("PASS: components need an update: its button, 2 updatable tools, the rest folded, tools wait");
  } finally { await browser.close(); }
}

{
  const { browser, environment, errors } = await open({ componentsCurrent: true });
  try {
    await environment.getByRole("status").filter({ hasText: "已同步" }).waitFor();
    assert.equal(await environment.getByRole("button", { name: "更新环境组件", exact: true }).count(), 0, "in sync: status only");
    assert.equal(await environment.getByRole("button", { name: "更新环境工具", exact: true }).isDisabled(), false);
    assert.deepEqual(errors, []);
    console.log("PASS: components in sync show only their state; tools can update");
  } finally { await browser.close(); }
}

{
  const { browser, environment, errors } = await open({ running: false });
  try {
    await environment.getByRole("status").filter({ hasText: "环境未运行" }).waitFor();
    assert.equal(await environment.getByRole("table", { name: "环境工具" }).count(), 0, "all tools folded");
    await environment.getByRole("button", { name: "详情", exact: true }).click();
    const table = environment.getByRole("table", { name: "环境工具" });
    await table.getByText("浏览器", { exact: true }).waitFor();
    assert.equal(await table.getByText(/^→ /).count(), 0);
    assert.equal(await table.getByText("最新", { exact: true }).count(), 0, "a stopped environment confirms nothing");
    assert.equal(await environment.getByRole("button", { name: "更新环境工具", exact: true }).isDisabled(), true);
    assert.deepEqual(errors, []);
    console.log("PASS: stopped: 环境未运行, nothing marked, all tools folded");
  } finally { await browser.close(); }
}

{
  const { browser, environment, diagnostics, errors } = await open({ remote: true, componentsCurrent: true });
  try {
    await environment.getByText("服务器", { exact: true }).waitFor();
    await environment.getByText("0.2.9", { exact: true }).waitFor();
    await diagnostics.getByRole("button", { name: "导出服务器诊断包", exact: true }).waitFor();
    assert.deepEqual(errors, []);
    console.log("PASS: remote: 服务器 · version row, server diagnostics");
  } finally { await browser.close(); }
}

{
  const job = { id: "update-1", kind: "environment-update", running: true, message: "正在更新环境组件" };
  const { browser, page, environment, diagnostics, errors } = await open({ job });
  try {
    await environment.getByRole("status").filter({ hasText: "需要更新" }).waitFor();
    assert.equal(await environment.getByRole("button", { name: "更新环境组件", exact: true }).isDisabled(), true);
    assert.equal(await environment.getByRole("button", { name: "更新 Claude Desktop", exact: true }).isDisabled(), true);
    const levels = diagnostics.getByRole("group", { name: "日志等级" });
    assert.equal(await levels.getByRole("button").count(), 4);
    await levels.getByRole("button", { name: "调试", exact: true }).click();
    assert.equal(await levels.getByRole("button", { name: "调试", exact: true }).getAttribute("aria-pressed"), "true");
    assert.equal(await page.evaluate(() => localStorage.getItem("cage-log-level")), "debug");
    await diagnostics.getByText(/本机日志 2\.0 MiB · 3 个文件/).waitFor();
    assert.equal(await diagnostics.getByRole("button", { name: "导出诊断包", exact: true }).isDisabled(), false, "diagnostics never wait for a job");
    assert.deepEqual(errors, []);
    console.log("PASS: a running job holds the environment's buttons; log level and export stay usable");
  } finally { await browser.close(); }
}
