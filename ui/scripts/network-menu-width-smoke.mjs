// The network popup keeps its width and place while the speed changes, and
// its longest values fit, in both languages, against isolated API fixtures.
// CAGE_SHOTS=<folder> also saves screenshots there.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { createWorkbench } from "./workbench-fixture.mjs";

const shots = process.env.CAGE_SHOTS;
if (shots) await fs.mkdir(shots, { recursive: true });
const EXIT = { ip: "255.255.255.255", country: "Philippines", city: "Manila", timezone: "Asia/Manila", checked_at: new Date().toISOString() };
// Shortest to widest (speedLabel in network-speed.jsx).
const SPEEDS = ["0 B/s / 0 B/s", "1.3 KiB/s / 62 B/s", "12.4 MiB/s / 356.7 KiB/s", "1023.9 KiB/s / 1023.9 KiB/s"];

for (const language of ["zh-CN", "en"]) {
  let up = 0, down = 0;
  const f = await createWorkbench({
    deviceScaleFactor: 1.5,
    beforeNavigate: async (page, state) => {
      Object.assign(state.status, {
        ready: true, vm_running: true, location: EXIT,
        safety: { exit_ip: EXIT.ip, gate: { mode: "open", until: new Date(Date.now() + 3600000).toISOString() }, anthropic: { state: "unreachable", reason: "cut" } },
      });
      state.language = { language, active: language, system: "zh-CN" };
      await page.route("**/proxy/connections", (route) => route.fulfill({ json: { uploadTotal: up += 1300, downloadTotal: down += 62 } }));
    },
  });
  try {
    const { page } = f;
    await page.locator(".status-network").click();
    const menu = page.locator(".status-network-menu");
    const speed = menu.locator(".status-network-speed:not(.is-empty)");
    await speed.waitFor();
    const before = await menu.boundingBox();
    for (const text of SPEEDS) {
      const [a, b] = text.split(" / ");
      const value = await speed.evaluate((node, [a, b]) => {
        // Held still: the sampler's next reading writes the real rate again.
        const copy = node.cloneNode(true);
        const spans = copy.querySelectorAll("[title]");
        spans[0].textContent = a; spans[1].textContent = b;
        node.replaceWith(copy);
        const cell = copy.closest(".status-menu-value"), popup = copy.closest(".popup-menu"), box = popup.getBoundingClientRect();
        const result = { needed: cell.scrollWidth, width: cell.clientWidth, popup: box.width, x: box.x };
        copy.replaceWith(node);
        return result;
      }, [a, b]);
      assert.equal(value.popup, before.width, `${language} ${text}: the popup changed its width`);
      assert.equal(value.x, before.x, `${language} ${text}: the popup moved`);
      assert.ok(value.needed <= value.width, `${language} ${text}: cut off`);
    }
    assert.ok(await menu.locator(".is-unreachable").evaluate((node) => node.scrollWidth <= node.clientWidth), `${language}: the reason is cut off`);
    if (shots) await page.screenshot({ path: `${shots}/menu-${language}.png`, clip: { x: 0, y: before.y - 8, width: Math.max(before.x + before.width + 40, 560), height: page.viewportSize().height - before.y + 8 } });
    assert.deepEqual(f.errors, []);
  } finally { await f.browser.close(); }
}
console.log("network menu width: ok");
