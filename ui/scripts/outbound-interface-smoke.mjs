// 出口网卡 (D31) in 设置 · 网络与代理 · 高级, against isolated API fixtures:
// the row says what is in use, its list floats under the button with one
// radio dot per adapter, a choice waits for 保存, an adapter that is not
// connected cannot be picked, and a chosen adapter that cannot be used says so.
// CAGE_SHOTS=<folder> also saves light and dark screenshots there.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { createWorkbench } from "./workbench-fixture.mjs";

const shots = process.env.CAGE_SHOTS;
if (shots) await fs.mkdir(shots, { recursive: true });

const ADAPTERS = {
  current: "Wi-Fi 2",
  interfaces: [
    { name: "Ethernet", ipv4: "192.168.1.20", default_route: true, up: true },
    { name: "Wi-Fi 2", ipv4: "10.0.0.8", default_route: true, up: true },
    { name: "以太网 2", ipv4: "", default_route: false, up: false },
    { name: "Wi-Fi 3", ipv4: "", default_route: false, up: true },
  ],
};

async function openRow(page) {
  await page.getByRole("button", { name: "设置", exact: true }).click();
  await page.getByRole("navigation", { name: "设置分组" }).getByRole("button", { name: "网络与代理", exact: true }).click();
  const settings = page.getByRole("region", { name: "设置", exact: true });
  await settings.locator("summary").filter({ hasText: "高级" }).click();
  await settings.locator("summary").filter({ hasText: /^加密 DNS/ }).click();
  const row = settings.locator(".outbound-interface-row");
  await row.waitFor();
  await row.scrollIntoViewIfNeeded();
  return { settings, row };
}

async function settle(page) {
  await page.evaluate(() => Promise.all(document.getAnimations().filter((a) => a.effect?.getTiming().iterations !== Infinity).map((a) => a.finished.catch(() => {}))));
}

const pass = [];
for (const theme of ["light", "dark"]) {
  const f = await createWorkbench({
    beforeNavigate: async (page) => {
      await page.route("**/api/network/interfaces", (route) => route.fulfill({ json: ADAPTERS }));
    },
  });
  try {
    const { page, state } = f;
    await page.emulateMedia({ colorScheme: theme });
    await page.waitForFunction((t) => document.documentElement.dataset.theme === t, theme);
    const { row } = await openRow(page);
    // It sits right above 网卡绑定兼容模式.
    const next = await row.evaluate((element) => element.nextElementSibling?.textContent ?? "");
    assert.match(next, /网卡绑定兼容模式/);
    assert.equal(await row.locator("strong").innerText(), "出口网卡");
    await row.locator("small").filter({ hasText: "当前 Wi-Fi 2" }).waitFor();
    const button = row.getByRole("button");
    assert.equal((await button.innerText()).trim(), "自动");
    if (shots) { await settle(page); await page.screenshot({ path: `${shots}/1-row-${theme}.png`, clip: await row.boundingBox() }); }

    await button.click();
    const menu = page.getByRole("menu", { name: "出口网卡" });
    await menu.waitFor();
    await settle(page);
    const [buttonBox, menuBox] = [await button.boundingBox(), await menu.boundingBox()];
    assert.ok(menuBox.y >= buttonBox.y + buttonBox.height - 1, "the list floats under the button");
    const items = menu.getByRole("menuitemradio");
    assert.equal(await items.count(), 5);
    assert.equal(await items.nth(0).getAttribute("aria-checked"), "true");
    assert.match(await items.nth(1).innerText(), /Ethernet\s+192\.168\.1\.20 · 默认路由/);
    assert.match(await items.nth(3).innerText(), /以太网 2\s+未连接/);
    assert.equal(await items.nth(3).isDisabled(), true, "an adapter that is not connected cannot be picked");
    assert.match(await items.nth(4).innerText(), /Wi-Fi 3\s+没有 IPv4 地址/);
    assert.equal(await items.nth(4).isDisabled(), true, "an adapter without IPv4 cannot be picked");
    if (shots) {
      const box = await row.boundingBox();
      const clip = { x: Math.min(box.x, menuBox.x) - 8, y: box.y - 8, width: Math.max(box.x + box.width, menuBox.x + menuBox.width) - Math.min(box.x, menuBox.x) + 16, height: menuBox.y + menuBox.height - box.y + 16 };
      await page.screenshot({ path: `${shots}/2-menu-${theme}.png`, clip });
    }

    // A choice is a draft until 保存.
    await items.nth(1).click();
    await menu.waitFor({ state: "detached" });
    assert.equal((await button.innerText()).trim(), "Ethernet");
    assert.equal(state.settings.outbound_interface ?? "", "", "not saved before 保存");
    await page.locator(".settings-submit").filter({ hasText: "出口网卡" }).waitFor();
    // Back to 自动: the draft holds "", the saved settings leave the key out
    // (omitempty). Nothing is pending (12-09).
    await button.click();
    await menu.waitFor();
    await menu.getByRole("menuitemradio").nth(0).click();
    await menu.waitFor({ state: "detached" });
    assert.equal((await button.innerText()).trim(), "自动");
    await page.locator(".settings-submit").filter({ hasText: "出口网卡" }).waitFor({ state: "detached" });
    assert.deepEqual(f.errors, []);
    pass.push(`choose (${theme})`);
  } finally { await f.browser.close(); }

  // A chosen adapter that is gone is named with its state, in red.
  const g = await createWorkbench({
    beforeNavigate: async (page, state) => {
      state.settings.outbound_interface = "USB 网卡";
      await page.route("**/api/network/interfaces", (route) => route.fulfill({ json: ADAPTERS }));
    },
  });
  try {
    const { page } = g;
    await page.emulateMedia({ colorScheme: theme });
    await page.waitForFunction((t) => document.documentElement.dataset.theme === t, theme);
    const { row } = await openRow(page);
    const state = row.locator("small.outbound-interface-problem");
    assert.equal(await state.innerText(), "USB 网卡 · 找不到");
    assert.equal((await row.getByRole("button").innerText()).trim(), "USB 网卡");
    if (shots) { await settle(page); await page.screenshot({ path: `${shots}/3-missing-${theme}.png`, clip: await row.boundingBox() }); }
    assert.deepEqual(g.errors, []);
    pass.push(`missing (${theme})`);
  } finally { await g.browser.close(); }
}
console.log(`outbound interface: ${pass.join(", ")}`);
