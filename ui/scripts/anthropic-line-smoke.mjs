// The environment's line to Anthropic in the status bar, its network popup
// and the network check page, against isolated API fixtures: a line that
// fails takes the place's place in the bar, one that works changes nothing
// there, and a closed network says nothing about it.
// CAGE_SHOTS=<folder> also saves light and dark screenshots there.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { createWorkbench } from "./workbench-fixture.mjs";

const shots = process.env.CAGE_SHOTS;
if (shots) await fs.mkdir(shots, { recursive: true });
const EXIT = { ip: "203.0.113.9", country: "Philippines", city: "Manila", timezone: "Asia/Manila", checked_at: new Date().toISOString() };
const CUT = { state: "unreachable", reason: "cut" };

for (const theme of ["light", "dark"]) {
  for (const [name, mode, anthropic, bar, row] of [
    ["reached", "open", { state: "reached" }, "外网已放行· Philippines · Manila", "已连通"],
    ["checking", "open", { state: "checking" }, "外网已放行· Philippines · Manila", "检测中"],
    ["cut", "open", CUT, "外网已放行· Anthropic 未连通", "未连通 · 连接建立后被断开"],
    ["closed", "closed", CUT, "外网已关闭· Philippines · Manila", ""],
    ["earlier server", "open", undefined, "外网已放行· Philippines · Manila", ""],
  ]) {
    const f = await createWorkbench({
      deviceScaleFactor: 1.5,
      beforeNavigate: (page, state) => Object.assign(state.status, {
        ready: true, vm_running: true, location: EXIT,
        safety: { exit_ip: EXIT.ip, gate: { mode, until: new Date(Date.now() + 3600000).toISOString() }, anthropic },
      }),
    });
    try {
      const { page } = f;
      await page.emulateMedia({ colorScheme: theme });
      const chip = page.locator(".status-network");
      await chip.waitFor();
      assert.equal(await chip.innerText().then((text) => text.replace(/\s*\n\s*/g, "")), bar, name);
      assert.equal(await page.locator(".status-network-anthropic").count(), row.startsWith("未连通") ? 1 : 0, name);
      await chip.click();
      const menu = page.getByRole("dialog", { name: "网络", exact: true });
      await menu.getByText(EXIT.ip, { exact: true }).waitFor();
      const key = menu.getByText("Anthropic", { exact: true });
      assert.equal(await key.count(), row ? 1 : 0, name);
      if (row) {
        const value = menu.getByText(row, { exact: true });
        assert.equal(await value.count(), 1, name);
        assert.ok(await value.evaluate((node) => node.scrollWidth <= node.clientWidth), `${name}: cut off in the popup`);
      }
      const visible = await chip.evaluate((node) => node.scrollWidth <= node.clientWidth);
      assert.ok(visible, `${name}: cut off in the bar`);
      if (shots) {
        await page.evaluate(() => Promise.all(document.getAnimations().filter((a) => a.effect?.getTiming().iterations !== Infinity).map((a) => a.finished.catch(() => {}))));
        const box = await menu.boundingBox(), size = page.viewportSize();
        await page.screenshot({ path: `${shots}/bar-${name.replace(" ", "-")}-${theme}.png`, clip: { x: 0, y: box.y - 8, width: Math.max(box.x + box.width + 40, 620), height: size.height - box.y + 8 } });
      }
      await menu.getByRole("button", { name: "网络检查" }).click();
      const line = page.locator(".safety-advisories p", { hasText: "Anthropic 连接" });
      assert.equal(await line.count(), anthropic ? 1 : 0, name);
      if (row) assert.equal((await line.innerText()).replace(/\s*\n\s*/g, ""), `Anthropic 连接：${row}`, name);
      if (shots && name === "cut") { await line.scrollIntoViewIfNeeded(); await page.screenshot({ path: `${shots}/page-${name}-${theme}.png` }); }
      assert.deepEqual(f.errors, []);
    } finally { await f.browser.close(); }
  }
}
console.log("anthropic line: ok");
