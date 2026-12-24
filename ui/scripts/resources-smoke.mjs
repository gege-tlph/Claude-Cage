import assert from "node:assert/strict";
import { createWorkbench, openSettings } from "./workbench-fixture.mjs";

const { browser, page, errors } = await createWorkbench();
const windowsRuntime = process.env.CAGE_RESOURCE_RUNTIME === "hyperv";
let allocation = { automatic: true, memory_gib: 12, cpus: 5 };
let rejectSave = false;
const saves = [];
await page.route("**/api/environment/resources", async (route) => {
  if (route.request().method() === "POST") {
    if (rejectSave) return route.fulfill({ status: 400, contentType: "text/plain; charset=utf-8", body: "资源配置保存失败" });
    const body = route.request().postDataJSON();
    saves.push(body);
    if (body.allocation) allocation = body.allocation.automatic ? { automatic: true, memory_gib: 12, cpus: 5 } : body.allocation;
    return route.fulfill({ json: { ok: true } });
  }
  return route.fulfill({ json: { ...allocation, ...(windowsRuntime ? { runtime: "hyperv", min_memory_gib: 4, min_cpus: 2 } : {}), running: false, recommended_memory_bytes: 12 * 2 ** 30, recommended_cpus: 5, max_memory_gib: 12, max_cpus: 5, disk_gib: allocation.disk_gib ?? 24, min_disk_gib: 16, max_disk_gib: 256 } });
});
// The page's one submit bar commits resources (2026-12-07); the environment
// is stopped here, so its button is 保存.
const bar = page.locator(".settings-submit-bar");
const saveButton = bar.getByRole("button", { name: "保存", exact: true });
const barOpen = () => page.locator(".settings-submit.open").count();
async function saved(count) {
  for (let i = 0; i < 50 && saves.length < count; i++) await page.waitForTimeout(100);
  assert.equal(saves.length, count, "the submit bar saved the resources");
}
async function open() {
  await openSettings(page);
  await page.getByRole("navigation", { name: "设置分组" }).getByRole("button", { name: "环境与恢复", exact: true }).click();
  await page.getByLabel("内存上限（GiB）", { exact: true }).waitFor();
}
try {
  await open();
  assert.equal(await barOpen(), 0, "nothing to apply yet");
  assert.equal(await page.getByRole("button", { name: "恢复默认", exact: true }).isDisabled(), true);
  if (windowsRuntime) {
    assert.equal(await page.getByLabel("内存上限（GiB）", { exact: true }).getAttribute("min"), "4");
    assert.equal(await page.getByLabel("CPU 逻辑核心数", { exact: true }).getAttribute("min"), "2");
    await page.getByLabel("内存上限（GiB）", { exact: true }).fill("3");
    assert.equal(await saveButton.isDisabled(), true, "保存 with the memory under its range");
    assert.equal(saves.length, 0);

  }
  await page.getByLabel("内存上限（GiB）", { exact: true }).fill("4");
  await page.getByLabel("CPU 逻辑核心数", { exact: true }).fill("2");
  assert.equal(await page.getByText("没有未保存的修改", { exact: true }).count(), 0);
  // ← stays while changes wait; the submit bar names them and flashes.
  await bar.getByText("CPU 上限 · 内存上限", { exact: true }).waitFor();
  await page.getByRole("button", { name: "返回", exact: true }).click();
  await page.waitForTimeout(300);
  assert.equal(await page.getByRole("dialog").count(), 0, "no dialog while changes wait");
  assert.equal(await page.getByLabel("内存上限（GiB）", { exact: true }).inputValue(), "4");
  // Another section asks before they are dropped: 取消 keeps them here.
  const general = page.getByRole("navigation", { name: "设置分组" }).getByRole("button", { name: "通用", exact: true });
  const drop = page.getByRole("dialog", { name: "放弃尚未保存的修改？" });
  await general.click();
  await drop.getByRole("button", { name: "取消", exact: true }).click();
  assert.equal(await page.getByLabel("内存上限（GiB）", { exact: true }).inputValue(), "4");
  await bar.getByText("CPU 上限 · 内存上限", { exact: true }).waitFor();
  await page.screenshot({ path: "/tmp/cage-resource-settings.png", fullPage: true });
  await saveButton.click();
  await saved(1);
  assert.deepEqual(allocation, { automatic: false, memory_gib: 4, cpus: 2, disk_gib: 24 });
  assert.equal(await page.getByRole("switch", { name: "启动时分配全部内存" }).count(), 0, "offered only where it applies");
  await page.reload();
  await open();
  assert.equal(await page.getByLabel("内存上限（GiB）", { exact: true }).inputValue(), "4");
  assert.equal(await page.getByLabel("CPU 逻辑核心数", { exact: true }).inputValue(), "2");
  const count = saves.length;
  // Out of range or empty: the field says so and the bar's 保存 waits, its
  // tooltip naming the state, with no bubble of the browser's own (UI scan 12-14).
  const memory = page.getByLabel("内存上限（GiB）", { exact: true });
  await memory.fill("13");
  assert.equal(await memory.getAttribute("aria-invalid"), "true");
  assert.equal(await saveButton.isDisabled(), true, "保存 with the memory over its range");
  assert.equal(await saveButton.getAttribute("title"), "计算资源超出可调范围");
  // Red on the field too, focused or not: the settings' input rules outrank
  // style.css input[aria-invalid] (live test B-A5-1, 12-14).
  const danger = await page.evaluate(() => { const probe = document.createElement("i"); probe.style.color = "var(--danger)"; document.body.append(probe); const color = getComputedStyle(probe).color; probe.remove(); return color; });
  // The border eases to its colour: wait for it to settle.
  const redBorder = state => memory.evaluate((input, color) => new Promise(resolve => {
    const started = performance.now();
    const check = () => getComputedStyle(input).borderTopColor === color || performance.now() - started > 2000 ? resolve(getComputedStyle(input).borderTopColor) : requestAnimationFrame(check);
    check();
  }), danger).then(color => assert.equal(color, danger, `out-of-range field border ${state}`));
  await redBorder("while focused");
  await memory.blur();
  await redBorder("after leaving it");
  await memory.focus();
  await memory.press("Enter");
  await memory.fill("");
  assert.equal(await saveButton.isDisabled(), true, "保存 with an empty field");
  assert.equal(saves.length, count);
  await memory.fill("6");
  assert.equal(await memory.getAttribute("aria-invalid"), null);
  rejectSave = true;
  await saveButton.click();
  await page.getByRole("alert").filter({ hasText: "资源配置保存失败" }).waitFor();
  await page.waitForResponse(response => response.url().endsWith("/api/environment/resources") && response.request().method() === "GET" && response.ok());

  assert.equal(await page.getByRole("alert").filter({ hasText: "资源配置保存失败" }).isVisible(), true);
  assert.equal(await page.getByLabel("内存上限（GiB）", { exact: true }).inputValue(), "6");
  rejectSave = false;
  await page.getByRole("button", { name: "恢复默认", exact: true }).click();
  assert.equal(await page.getByLabel("内存上限（GiB）", { exact: true }).inputValue(), "12");
  assert.equal(await page.getByLabel("CPU 逻辑核心数", { exact: true }).inputValue(), "5");
  assert.equal(allocation.automatic, false, "reset stays a draft until saved");
  await saveButton.click();
  await saved(count + 1);
  assert.equal(allocation.automatic, true);
  await page.reload();
  await open();
  assert.equal(await page.getByRole("button", { name: "恢复默认", exact: true }).isDisabled(), true);
  assert.equal(await page.getByLabel("内存上限（GiB）", { exact: true }).inputValue(), "12");
  assert.equal(await page.getByRole("alert").filter({ hasText: "资源配置保存失败" }).count(), 0);
  assert.deepEqual(errors, []);
  console.log("Resource settings: manual save, reload, bounds, failure retention, defaults, editing, reset and persistence passed.");
} finally { await browser.close(); }
