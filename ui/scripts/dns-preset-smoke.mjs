// Encrypted DNS presets and 检查加密 DNS (upstream 9920f8b8) in 设置 · 网络与代理
// and on the first run's 网络代理 step, against isolated API fixtures.
// CAGE_SHOTS=<folder> also saves light and dark screenshots there.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { createWorkbench, chooseInline, openSettings } from "./workbench-fixture.mjs";

const shots = process.env.CAGE_SHOTS;
if (shots) await fs.mkdir(shots, { recursive: true });

// A screenshot of the block and, when open, the list floating under it.
async function shoot(page, block, path) {
  await block.scrollIntoViewIfNeeded();
  await page.evaluate(() => Promise.all(document.getAnimations().filter((animation) => animation.effect?.getTiming().iterations !== Infinity).map((animation) => animation.finished.catch(() => {}))));
  const boxes = [await block.boundingBox()];
  if (await page.getByRole("listbox").count()) boxes.push(await page.getByRole("listbox").boundingBox());
  const x = Math.max(0, Math.min(...boxes.map((b) => b.x)) - 8), y = Math.max(0, Math.min(...boxes.map((b) => b.y)) - 8);
  const right = Math.max(...boxes.map((b) => b.x + b.width)) + 8, bottom = Math.max(...boxes.map((b) => b.y + b.height)) + 8;
  await page.screenshot({ path, clip: { x, y, width: right - x, height: bottom - y } });
}
const cut = (endpoint) => ({ endpoint, result: "connection", tls: "interrupted", detail: "remote error: EOF" });
const QUAD9 = "https://9.9.9.9/dns-query", QUAD9_ALT = "https://149.112.112.112/dns-query";

// Answers the check: every handshake cut off until Quad9 is the endpoint.
async function routeCheck(page, checks, nodeFailure = null) {
  await page.route("**/api/settings/dns-check", (route) => {
    const draft = route.request().postDataJSON();
    checks.push(draft);
    const endpoints = [draft.dns_url, ...(draft.dns_fallback_urls || []).filter(Boolean), ...(draft.dns_public_fallback ? ["https://8.8.8.8/dns-query"] : [])];
    const quad9 = draft.dns_url === QUAD9;
    return route.fulfill({ json: {
      host: "deb.debian.org",
      endpoints: endpoints.map((endpoint) => quad9 && endpoint !== "https://8.8.8.8/dns-query" ? { endpoint, result: "ok", address: "151.101.2.132" } : cut(endpoint)),
      ...(nodeFailure ? { node_failure: nodeFailure } : {}),
    } });
  });
}

// The preset sits right of the field's name and its list floats under it.
async function checkPreset(page, scope, name, picker) {
  const label = scope.locator(".dns-field-name").filter({ hasText: new RegExp(`^${name}$`) });
  // Room below, as a list near the window's bottom opens upward (select-popup.jsx).
  await picker.evaluate((element) => element.scrollIntoView({ block: "center" }));
  const [nameBox, pickerBox] = [await label.boundingBox(), await picker.boundingBox()];
  assert.ok(pickerBox.x > nameBox.x + nameBox.width, `${name}: 预设 is right of the name`);
  assert.ok(Math.abs((pickerBox.y + pickerBox.height / 2) - (nameBox.y + nameBox.height / 2)) < 6, `${name}: 预设 is on the name's line`);
  await picker.click();
  const list = page.getByRole("listbox");
  await list.waitFor();
  await list.evaluate((element) => Promise.all(element.getAnimations({ subtree: true }).map((animation) => animation.finished)));
  const listBox = await list.boundingBox();
  assert.ok(listBox.y >= pickerBox.y + pickerBox.height - 1, `${name}: the list floats under 预设 ${JSON.stringify([pickerBox, listBox, page.viewportSize()])}`);
  assert.deepEqual(await list.getByRole("option").allInnerTexts(), [
    "Cloudflare · 1.1.1.1", "Quad9 · 9.9.9.9", "Quad9 · 149.112.112.112", "AdGuard DNS · dns.adguard-dns.com", "OpenDNS · doh.opendns.com",
  ]);
  await page.keyboard.press("Escape");
  await list.waitFor({ state: "hidden" });
}

// The shared part: presets fill the draft only, the check offers Quad9.
async function exercise(page, scope, { saved, checks, shot }) {
  const primary = scope.getByLabel("加密 DNS", { exact: true });
  const fallback = scope.getByLabel("备用加密 DNS", { exact: true });
  const primaryPreset = scope.getByRole("combobox", { name: "加密 DNS 预设", exact: true });
  const fallbackPreset = scope.getByRole("combobox", { name: "备用加密 DNS 预设", exact: true });
  assert.equal(await primaryPreset.innerText(), "预设");
  assert.equal(await fallbackPreset.innerText(), "添加预设");
  await checkPreset(page, scope, "加密 DNS", primaryPreset);
  await checkPreset(page, scope, "备用加密 DNS", fallbackPreset);
  if (shot) {
    await primaryPreset.click();
    await page.getByRole("listbox").waitFor();
    await shot("menu");
    await page.keyboard.press("Escape");
  }
  // One list at a time.
  await primaryPreset.click();
  await fallbackPreset.click();
  assert.equal(await page.getByRole("listbox").count(), 1);
  await page.keyboard.press("Escape");

  await chooseInline(primaryPreset, QUAD9);
  assert.equal(await primary.inputValue(), QUAD9);
  await fallback.fill("https://custom.example/dns-query");
  await fallbackPreset.click();
  // The endpoint and what is already listed cannot be added again.
  assert.equal(await page.locator(`[role="option"][data-value="${QUAD9}"]`).getAttribute("aria-disabled"), "true");
  await page.locator(`[role="option"][data-value="${QUAD9_ALT}"]`).click();
  assert.equal(await fallback.inputValue(), `https://custom.example/dns-query\n${QUAD9_ALT}`);
  assert.equal(saved().dns_url, "https://1.1.1.1/dns-query", "a preset is not saved before 保存");
  await chooseInline(primaryPreset, "https://1.1.1.1/dns-query");
  await fallback.fill("");
  // Back to what is saved: an emptied line is not a change, nothing to apply.
  if (await page.locator(".settings-submit").count()) {
    assert.equal(await page.locator(".settings-submit.open").count(), 0, "an emptied fallback line is not pending");
  }

  // Every handshake cut off: a failure in three parts, its tool 改用 Quad9.
  await scope.getByRole("button", { name: "检查加密 DNS", exact: true }).click();
  const failure = scope.getByRole("alert").filter({ hasText: "检查加密 DNS 失败" });
  await failure.waitFor();
  assert.equal((await failure.locator(".failure-card-lead").innerText()).replace(/\s+/g, " "), "检查加密 DNS 失败，原因是 1.1.1.1、8.8.8.8 的 TLS 握手都被中断（2/2）");
  assert.equal(await failure.locator(".failure-card-next").innerText(), "解决建议：改用 Quad9 后重新检查");
  const results = scope.getByRole("list", { name: "解析 deb.debian.org", exact: true });
  assert.deepEqual(await results.locator("strong").allInnerTexts(), ["TLS 握手失败", "TLS 握手失败"]);
  if (shot) await shot("check");
  await failure.getByRole("button", { name: "改用 Quad9", exact: true }).click();
  await failure.waitFor({ state: "detached" });
  // The old results go at once, the new ones come with the answer.
  await results.locator("strong").first().waitFor();
  assert.equal(await primary.inputValue(), QUAD9);
  assert.equal(await fallback.inputValue(), QUAD9_ALT);
  assert.deepEqual([checks.at(-1).dns_url, checks.at(-1).dns_fallback_urls], [QUAD9, [QUAD9_ALT]]);
  assert.deepEqual(await results.locator("strong").allInnerTexts(), ["可用 · 151.101.2.132", "可用 · 151.101.2.132", "TLS 握手失败"]);
  if (shot) await shot("quad9");
  assert.equal(saved().dns_url, "https://1.1.1.1/dns-query", "改用 Quad9 only fills in the draft");
  // A result belongs to what was checked.
  await primary.fill("https://dns.example/dns-query");
  assert.equal(await results.count(), 0);
}

const pass = [];
// 设置 · 网络与代理 · 高级 · 加密 DNS.
for (const theme of ["light", "dark"]) {
  const checks = [];
  const f = await createWorkbench({
    beforeNavigate: async (page, state) => {
      state.settings.dns_url = "https://1.1.1.1/dns-query"; // internal/cage config.go
      state.settings.dns_public_fallback = true;
      state.settings.dns_fallback_urls = [];
      await routeCheck(page, checks);
    },
  });
  try {
    const { page, state } = f;
    await page.emulateMedia({ colorScheme: theme });
    await openSettings(page);
    await page.getByRole("navigation", { name: "设置分组" }).getByRole("button", { name: "网络与代理", exact: true }).click();
    const settings = page.getByRole("region", { name: "设置", exact: true });
    await settings.locator("summary").filter({ hasText: "高级" }).click();
    await settings.locator("summary").filter({ hasText: /^加密 DNS/ }).click();
    const card = settings.locator("details.settings-disclosure-card:not(.settings-advanced)").filter({ has: page.locator("summary", { hasText: /^加密 DNS/ }) });
    const shot = shots && (async (name) => shoot(page, card, `${shots}/4-settings-${name}-${theme}.png`));
    await exercise(page, settings, { saved: () => state.settings, checks, shot });
    assert.deepEqual(f.errors, []);
    pass.push(`settings (${theme})`);
  } finally { await f.browser.close(); }
}

// The first run's 网络代理 step.
for (const theme of ["light", "dark"]) {
  const checks = [];
  const f = await createWorkbench({
    initialization: { required: true, tracked: true, started: false },
    beforeNavigate: async (page, state) => {
      await page.addInitScript(() => localStorage.setItem("cage.audio", JSON.stringify({ muted: true })));
      state.settings.dns_url = "https://1.1.1.1/dns-query"; // internal/cage config.go
      state.settings.dns_public_fallback = true;
      state.settings.dns_fallback_urls = [];
      state.status.local_vm_storage = true;
      await page.route("**/api/host-tools", (route) => route.fulfill({ json: { plugins: [], catalog: [] } }));
      await page.route("**/api/host/debian-mirrors", (route) => route.fulfill({ json: { decided: true } }));
      await page.route("**/api/environment/storage", (route) => route.fulfill({ json: { directory: "/preview/cage-state", has_environment: false } }));
      await page.route("**/api/environment/guest-systems", (route) => route.fulfill({ json: { fresh: true, available: false } }));
      await routeCheck(page, checks);
      await page.route("**/api/network/interfaces", (route) => route.fulfill({ json: { current: "以太网", interfaces: [
        { name: "以太网", up: true, ipv4: "192.168.1.20", default_route: true },
        { name: "WLAN", up: true, ipv4: "192.168.1.31" },
        { name: "蓝牙网络连接", up: false },
      ] } }));
    },
  });
  try {
    const { page, state } = f;
    await page.emulateMedia({ colorScheme: theme });
    await page.getByRole("button", { name: "下一步：配置代理" }).click();
    await page.getByRole("heading", { name: "网络代理", exact: true }).waitFor();
    // The step slides in (initialization-enter); measure once it stands still.
    await page.locator(".initialization-content").evaluate((element) => Promise.all(element.getAnimations({ subtree: true }).map((animation) => animation.finished)));
    const block = page.locator("details.initialization-dns");
    await block.locator("summary").click();
    const shot = shots && (async (name) => shoot(page, block, `${shots}/4-first-run-${name}-${theme}.png`));
    await exercise(page, block, { saved: () => state.settings, checks, shot });
    // 出口网卡 heads the block: the same floating menu as in 设置 › 高级;
    // the check runs on the chosen adapter and 保存 stores it.
    const nic = block.locator(".outbound-interface-row");
    assert.equal(await nic.locator(".dns-field-name").innerText(), "出口网卡当前 以太网");
    assert.ok((await nic.boundingBox()).y < (await block.getByRole("textbox", { name: "加密 DNS", exact: true }).boundingBox()).y);
    await nic.getByRole("button", { name: "自动" }).click();
    const nicMenu = page.getByRole("menu", { name: "出口网卡" });
    await nicMenu.waitFor();
    assert.equal(await nicMenu.getByRole("menuitemradio", { name: /蓝牙网络连接/ }).isDisabled(), true);
    await nicMenu.getByRole("menuitemradio", { name: /^WLAN/ }).click();
    await nicMenu.waitFor({ state: "detached" });
    const checked = checks.length;
    await block.getByRole("button", { name: "检查加密 DNS", exact: true }).click();
    await page.waitForFunction(() => !document.querySelector("details.initialization-dns .spin"));
    assert.equal(checks.length, checked + 1);
    assert.equal(checks.at(-1).outbound_interface, "WLAN");
    assert.equal(state.settings.outbound_interface ?? "", "", "the adapter is not saved before 保存");
    // The install reads the saved settings: 下一步 waits for 保存, and 上一步
    // asks before the changes are dropped.
    const next = page.getByRole("button", { name: "下一步：安装", exact: true });
    assert.equal(await next.isDisabled(), true, "下一步：安装 with changes not saved");
    await page.getByRole("button", { name: "上一步", exact: true }).click();
    await page.getByRole("dialog", { name: "放弃尚未保存的修改？" }).getByRole("button", { name: "取消", exact: true }).click();
    assert.equal(await nic.getByRole("button", { name: "WLAN" }).count(), 1, "取消 keeps the changes");
    const savedSettings = page.waitForRequest((request) => request.url().endsWith("/api/settings") && request.method() === "POST");
    await block.getByRole("button", { name: "保存", exact: true }).click();
    assert.equal((await savedSettings).postDataJSON().outbound_interface, "WLAN");
    await page.locator(".initialization-actions .primary:enabled").waitFor();
    assert.deepEqual(f.errors, []);
    pass.push(`first run (${theme})`);
  } finally { await f.browser.close(); }
}

// The node itself could not be reached: its failure, and no Quad9.
{
  const checks = [];
  const f = await createWorkbench({
    beforeNavigate: async (page) => routeCheck(page, checks, { level: "error", lead: "检查加密 DNS 失败", reason: "原因是代理核心连不上所选节点" }),
  });
  try {
    const { page } = f;
    await openSettings(page);
    await page.getByRole("navigation", { name: "设置分组" }).getByRole("button", { name: "网络与代理", exact: true }).click();
    const settings = page.getByRole("region", { name: "设置", exact: true });
    await settings.locator("summary").filter({ hasText: "高级" }).click();
    await settings.locator("summary").filter({ hasText: /^加密 DNS/ }).click();
    await settings.getByRole("button", { name: "检查加密 DNS", exact: true }).click();
    await settings.getByRole("alert").filter({ hasText: "代理核心连不上所选节点" }).waitFor();
    assert.equal(await settings.getByRole("button", { name: "改用 Quad9", exact: true }).count(), 0);
    assert.deepEqual(f.errors, []);
    pass.push("node failure offers no Quad9");
  } finally { await f.browser.close(); }
}
console.log("PASS: " + pass.join("; "));
