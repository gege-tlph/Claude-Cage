// 选节点引导 (user 12-08) in 设置 · 网络与代理, against isolated API fixtures:
// 单节点 has an 出口 slot like a chain's rows; choosing a mode or a slot names
// what to pick in the 节点 heading (选择出口 / 选择前置) and flashes it once;
// picking a node in the list fills the slot and the heading reads 节点 again.
// CAGE_SHOTS=<folder> also saves light and dark screenshots there.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { createWorkbench } from "./workbench-fixture.mjs";

const shots = process.env.CAGE_SHOTS;
if (shots) await fs.mkdir(shots, { recursive: true });
const pass = [];
for (const theme of ["light", "dark"]) {
  const f = await createWorkbench({});
  try {
    const { page } = f;
    await page.emulateMedia({ colorScheme: theme });
    await page.waitForFunction((t) => document.documentElement.dataset.theme === t, theme);
    await page.getByRole("button", { name: "设置", exact: true }).click();
    await page.getByRole("navigation", { name: "设置分组" }).getByRole("button", { name: "网络与代理", exact: true }).click();
    const settings = page.getByRole("region", { name: "设置", exact: true });
    const modes = settings.getByRole("group", { name: "连接方式" });
    await modes.waitFor();
    const heading = settings.locator(".proxy-node-heading h4");
    assert.equal(await heading.innerText(), "节点");
    // 单节点: its one slot, the node applied.
    const single = settings.getByRole("list", { name: "单节点" });
    await single.waitFor();
    assert.match(await single.innerText(), /出口\s+测试节点/);

    // 链式代理 opens a 前置 slot: the heading asks for it.
    await modes.getByRole("button", { name: "链式代理", exact: true }).click();
    await page.waitForFunction(() => document.querySelector(".proxy-node-heading h4")?.textContent === "选择前置");
    assert.equal(await settings.locator(".proxy-node-heading.is-picking").count(), 1);

    // Back to 单节点: the 出口 slot is the one being chosen.
    await modes.getByRole("button", { name: "单节点", exact: true }).click();
    await page.waitForFunction(() => document.querySelector(".proxy-node-heading h4")?.textContent === "选择出口");
    assert.equal(await single.getByRole("button").getAttribute("aria-pressed"), "true");
    if (shots) {
      await page.waitForTimeout(150);
      const top = await settings.locator(".proxy-route").boundingBox(), bottom = await settings.locator(".proxy-node-heading").boundingBox();
      await page.screenshot({ path: `${shots}/pick-single-${theme}.png`, clip: { x: top.x - 8, y: top.y - 8, width: top.width + 16, height: bottom.y + bottom.height - top.y + 16 } });
    }

    // Picking the node fills the slot; the heading reads 节点 again.
    await settings.getByRole("button", { name: "选择节点 测试节点", exact: true }).click();
    await page.waitForFunction(() => document.querySelector(".proxy-node-heading h4")?.textContent === "节点");
    assert.equal(await settings.locator(".proxy-node-heading.is-picking").count(), 0);
    assert.equal(await single.getByRole("button").getAttribute("aria-pressed"), "false");
    assert.deepEqual(f.errors, []);
    pass.push(theme);
  } finally { await f.browser.close(); }
}
console.log(`proxy pick guide: ${pass.join(", ")}`);
