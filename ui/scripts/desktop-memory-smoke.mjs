import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { createWorkbench } from "./workbench-fixture.mjs";

const output = new URL("../../docs/test-reports/2026-11-04-desktop-memory/", import.meta.url);
await fs.mkdir(output, { recursive: true });
const { browser, page, state, errors } = await createWorkbench();
let unavailable = true, reads = 0;
// Plain text like the backend's http.Error: only a text/plain reply is shown as it is.
const text = { contentType: "text/plain; charset=utf-8" };
const desktop = { installed: true, running: false, failed: true, failure_reason: "oom-kill", version: "4.4212.0" };
await page.route("**/api/claude-desktop**", async route => {
  if (route.request().method() === "POST") {
    return route.fulfill({ status: 502, ...text, body: "测试：打开操作失败，请重试" });
  }
  reads++;
  if (unavailable) return route.fulfill({ status: 502, ...text, body: "无法读取 Claude Desktop 状态，请重试" });
  return route.fulfill({ json: desktop });
});
try {
  state.status.vm_running = true;
  state.status.ready = true;
  await page.reload();
  await page.getByRole("button", { name: "Claude Desktop", exact: true }).click();
  await page.getByRole("alert").filter({ hasText: "无法读取 Claude Desktop 状态" }).waitFor();
  unavailable = false;
  // The Desktop toolbar and its refresh button are gone (69b6efd2): with no state read yet the
  // page offers 重新读取状态; after that the page's own 5-second poll reads it.
  await page.getByRole("button", { name: "重新读取状态", exact: true }).click();
  await page.getByRole("alert").filter({ hasText: "环境内存不足" }).waitFor();
  assert.equal(await page.getByText("无法读取 Claude Desktop 状态，请重试", { exact: true }).count(), 0);
  await page.screenshot({ path: fileURLToPath(new URL("oom-message.png", output)) });
  desktop.failed = false;
  desktop.failure_reason = "";
  await page.getByRole("alert").waitFor({ state: "hidden" });
  // An installed app that is not running shows 未启动 with 打开 (a4422e5b).
  await page.locator(".desktop-not-started").getByRole("button", { name: "打开", exact: true }).click();
  await page.getByRole("alert").filter({ hasText: "打开操作失败" }).waitFor();
  const before = reads;
  for (let i = 0; i < 80 && reads <= before; i++) await new Promise((resolve) => setTimeout(resolve, 100));
  assert.ok(reads > before, "the Desktop status was not read again");
  await page.waitForTimeout(500);
  await page.getByRole("alert").filter({ hasText: "打开操作失败" }).waitFor();
  assert.deepEqual(errors, []);
  const checks = ["status recovery clears stale read error", "OOM reason displayed", "healthy status clears OOM message", "status polling preserves failed user operation"];
  await fs.writeFile(new URL("ui-checks.json", output), JSON.stringify({ complete: true, checks }, null, 2));
  console.log(JSON.stringify({ complete: true, checks }));
} finally { await browser.close(); }
