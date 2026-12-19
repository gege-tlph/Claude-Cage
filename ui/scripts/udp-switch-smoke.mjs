// 为支持的出口节点启用 UDP in 设置 · 网络与代理 · 高级 and the safety page's
// UDP line, against isolated API fixtures: on by default, the state beside it
// follows the status, turning it off waits for 保存, and no state is a fault.
// CAGE_SHOTS=<folder> also saves light and dark screenshots there.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { createWorkbench, openSettings } from "./workbench-fixture.mjs";

const shots = process.env.CAGE_SHOTS;
if (shots) await fs.mkdir(shots, { recursive: true });
const NAME = "为支持的出口节点启用 UDP";
const STATES = [
  [{ state: "open" }, "已启用", ""],
  [{ state: "checking" }, "检测中", ""],
  [{ state: "tcp_only", reason: "no_reply" }, "当前只使用 TCP", "UDP 检测包没有回复"],
  [{ state: "tcp_only", reason: "other_exit" }, "当前只使用 TCP", "无法确认 UDP 由出口节点发出"],
  [{ state: "restart" }, "重启环境后生效", ""],
  [undefined, "", ""],
];

async function settle(page) {
  await page.evaluate(() => Promise.all(document.getAnimations().filter((a) => a.effect?.getTiming().iterations !== Infinity).map((a) => a.finished.catch(() => {}))));
}

for (const theme of ["light", "dark"]) {
  for (const [index, [udp, label, reason]] of STATES.entries()) {
    const f = await createWorkbench({});
    try {
      const { page, state } = f;
      await page.emulateMedia({ colorScheme: theme });
      state.status.ready = state.status.vm_running = true;
      state.status.safety = { gate: { mode: "open", until: new Date(Date.now() + 3600000).toISOString() }, udp };
      await openSettings(page);
      await page.getByRole("navigation", { name: "设置分组" }).getByRole("button", { name: "网络与代理", exact: true }).click();
      const settings = page.getByRole("region", { name: "设置", exact: true });
      await settings.locator("summary").filter({ hasText: "高级" }).click();
      const row = settings.locator("label").filter({ hasText: NAME });
      await row.waitFor();
      const toggle = row.getByRole("switch");
      assert.equal(await toggle.isChecked(), true, "on by default");
      if (label) await row.locator("small").filter({ hasText: label }).waitFor();
      else assert.equal(await row.locator("small").count(), 0);
      assert.equal((await row.getAttribute("title")).includes(reason), true);
      // The same height and switch column as the switch row above it.
      const other = settings.locator("label").filter({ hasText: "经所选节点下载订阅" });
      const [a, b] = [await row.boundingBox(), await other.boundingBox()];
      const [x, y] = [await toggle.boundingBox(), await other.getByRole("switch").boundingBox()];
      assert.equal(Math.round(a.height), Math.round(b.height));
      assert.equal(Math.round(x.x), Math.round(y.x));
      await row.scrollIntoViewIfNeeded();
      await settle(page);
      if (shots) await page.screenshot({ path: `${shots}/settings-${index}-${theme}.png` });
      await toggle.click();
      assert.equal(await row.locator("small").count(), 0, "no state for a switch turned off");
      await settings.getByText(NAME, { exact: false }).nth(1).waitFor(); // 待应用
      await toggle.click();
      assert.equal(await settings.getByText("待应用", { exact: false }).count(), 0, "back on is no change");
      assert.deepEqual(f.errors, []);
    } finally { await f.browser.close(); }
  }
}

// The network popup: a U in a box right of the exit's address while UDP is
// open, masked address or not, and nothing on TCP alone or a closed network.
const EXIT = { ip: "203.0.113.9", country: "Philippines", city: "Manila", timezone: "Asia/Manila", checked_at: new Date().toISOString() };
for (const theme of ["light", "dark"]) {
  for (const [name, mode, udp, shown] of [
    ["open", "open", { state: "open" }, true],
    ["tcp", "open", { state: "tcp_only", reason: "no_reply" }, false],
    ["closed", "closed", { state: "open" }, false],
  ]) {
    const f = await createWorkbench({
      deviceScaleFactor: 1.5,
      beforeNavigate: (page, state) => Object.assign(state.status, {
        ready: true, vm_running: true, location: EXIT,
        safety: { exit_ip: EXIT.ip, gate: { mode, until: new Date(Date.now() + 3600000).toISOString() }, udp },
      }),
    });
    try {
      const { page } = f;
      await page.emulateMedia({ colorScheme: theme });
      await page.locator(".status-network").click();
      const menu = page.getByRole("dialog", { name: "网络", exact: true });
      await menu.getByText(EXIT.ip, { exact: true }).waitFor();
      const mark = menu.getByRole("img", { name: "UDP 已启用" });
      assert.equal(await mark.count(), shown ? 1 : 0, name);
      await settle(page);
      if (shown) {
        const [ip, box] = [await menu.getByText(EXIT.ip, { exact: true }).boundingBox(), await mark.boundingBox()];
        assert.ok(box.x >= ip.x + ip.width && box.x - ip.x - ip.width < 12, "right of the address");
        // The size and line of the address's digits: one cap height, on the baseline.
        const digits = await menu.locator(".status-exit-address").evaluate(row => {
          const probe = row.appendChild(Object.assign(document.createElement("i"), { style: "display:inline-block;width:1px;height:1cap" }));
          const { top, height } = probe.getBoundingClientRect(); probe.remove(); return { top, height };
        });
        assert.ok(digits.height > 6 && Math.abs(box.height - digits.height) < 0.1 && Math.abs(box.width - digits.height) < 0.1
          && Math.abs(box.y - digits.top) < 0.1, `as tall as the digits: ${JSON.stringify({ digits, box })}`);
      }
      if (shots) await page.screenshot({ path: `${shots}/mark-${name}-${theme}.png`, clip: await menu.boundingBox() });
      assert.deepEqual(f.errors, []);
    } finally { await f.browser.close(); }
  }
}
console.log("udp switch: ok");
