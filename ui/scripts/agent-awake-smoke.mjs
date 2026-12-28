// Agent 工作时保持唤醒 in 设置 · 通用 on a Mac (upstream ccf8ab9c), and the
// phone's choice under it, against isolated API fixtures: off by default,
// saved at once, a failure under its name, the note in 远程连接, and nothing
// at all on another system or a remote host.
import assert from "node:assert/strict";
import { createWorkbench, openSettings } from "./workbench-fixture.mjs";

const NAME = "Agent 工作时保持唤醒", PHONE = "手机配对期间";
let view = { supported: true, enabled: false, pairedMode: "always", paired: true, active: false, reason: "disabled" };
let rejectNext = false, reads = 0;
const writes = [];
const serve = async (page, fixture) => {
  fixture.status.ready = fixture.status.vm_running = fixture.status.local_vm_storage = true;
  await page.route("**/api/agent-awake", (route) => {
    if (route.request().method() !== "POST") { reads++; return route.fulfill({ json: view }); }
    const body = route.request().postDataJSON();
    writes.push(body);
    if (rejectNext) {
      rejectNext = false;
      return route.fulfill({ status: 400, contentType: "text/plain; charset=utf-8", body: "设置保持唤醒失败，原因是设置没能写入配置目录。解决建议：检查磁盘空间后重试。" });
    }
    view = { ...view, ...body, active: body.enabled, reason: body.enabled ? "approval" : "disabled",
      expiresAt: body.enabled ? new Date(Date.now() + 60000).toISOString() : undefined };
    return route.fulfill({ json: view });
  });
  await page.route("**/api/mobile-pair", (route) => route.fulfill({ json: {
    devices: [{ id: "test-phone", device: { model: "Test phone", platform: "ios" } }], official_relay: "43.142.88.90",
    keep_awake_mode: view.pairedMode === "activity" && !view.enabled ? "off" : view.pairedMode, keep_awake: { active: view.pairedMode === "always" },
  } }));
};
const { browser, page, errors } = await createWorkbench({ beforeNavigate: serve });
const nav = page.getByRole("navigation", { name: "设置分组" });
const go = (name) => nav.getByRole("button", { name, exact: true }).click();
const row = page.locator("label").filter({ hasText: NAME }), toggle = row.getByRole("switch");
const phone = page.getByRole("combobox", { name: PHONE });
try {
  await openSettings(page);
  await go("通用");
  await toggle.waitFor();
  assert.equal(await toggle.isChecked(), false, "off by default");
  assert.equal(await row.locator("small").count(), 0, "no state for a switch that is off");

  await toggle.click();
  await row.locator("small").filter({ hasText: /^等待审批 · 主机保持唤醒中$/ }).waitFor();
  assert.deepEqual(writes, [{ enabled: true, pairedMode: "always" }]);

  rejectNext = true;
  await toggle.click();
  await row.getByRole("alert").filter({ hasText: "没能写入配置目录" }).waitFor();
  assert.equal(await toggle.isChecked(), true, "a failed save leaves the switch as it was");
  await toggle.click();
  await row.locator("small").waitFor({ state: "detached" });
  assert.equal(await toggle.isChecked(), false);

  // By keyboard; the focus stays on the choice, which also turns the switch on.
  await phone.press("Enter");
  await phone.press("ArrowDown");
  await phone.press("Enter");
  await row.locator("small").waitFor();
  assert.deepEqual(writes.at(-1), { enabled: true, pairedMode: "activity" });
  assert.equal(await phone.evaluate((el) => el === document.activeElement), true);
  await toggle.click();
  await page.getByText("上面的开关已关闭，Mac 空闲时会休眠", { exact: true }).waitFor();

  await go("远程连接");
  await page.getByText("保持唤醒已关闭，Mac 空闲时会休眠", { exact: true }).waitFor();
  await page.getByRole("button", { name: "更改", exact: true }).click();
  await toggle.waitFor();

  view = { ...view, supported: false };
  await go("外观");
  await go("通用");
  await toggle.waitFor({ state: "detached" });
  assert.deepEqual(errors, []);
} finally {
  await browser.close();
}

for (const clientContext of [
  { mode: "local", connection_id: "local", client_platform: "windows", server_platform: "windows", connection: { state: "disconnected" } },
  { mode: "remote", connection_id: "far", client_platform: "darwin", server_platform: "darwin", connection: { state: "connected" } },
]) {
  view = { ...view, supported: true };
  reads = 0;
  const f = await createWorkbench({ beforeNavigate: serve, clientContext });
  try {
    await openSettings(f.page);
    await f.page.getByRole("navigation", { name: "设置分组" }).getByRole("button", { name: "通用", exact: true }).click();
    await f.page.getByText("允许未支持格式原样传递", { exact: true }).waitFor();
    assert.equal(await f.page.getByText(NAME, { exact: true }).count(), 0);
    assert.equal(reads, 0, `asked on ${clientContext.mode} ${clientContext.server_platform}`);
    assert.deepEqual(f.errors, []);
  } finally { await f.browser.close(); }
}
console.log("Agent awake: default, state, failed save, phone choice by keyboard, the note in 远程连接, and only on a local Mac passed.");
