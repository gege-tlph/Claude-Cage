import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

// The display never connects: after 5 s the resting veil names it
// (screen-connection.mjs). 重新连接画面 retries at once: while the attempt
// waits for its credentials only the button's icon spins, and the title and
// the button keep their place; a failure brings the button back as it was.
let held;
const pending = [];
const { page, browser, errors } = await createWorkbench({
  beforeNavigate(page, state) {
    state.status.ready = state.status.vm_running = true;
    return page.route("**/api/vnc-credentials", route => {
      if (held) return pending.push(route);
      return route.fulfill({ status: 503, body: "display offline" });
    });
  },
});

try {
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  const heading = page.getByRole("heading", { name: "画面连接已断开", exact: true });
  const reconnect = page.getByRole("button", { name: "重新连接画面", exact: true });
  await heading.waitFor({ timeout: 10000 });
  const original = await heading.boundingBox(), button = await reconnect.boundingBox();
  held = true;
  await reconnect.click();
  while (!pending.length) await page.waitForTimeout(50);
  await reconnect.locator("svg.spin").waitFor();
  assert.equal(await reconnect.innerText(), "重新连接画面");
  assert.deepEqual(await heading.boundingBox(), original);
  assert.deepEqual(await reconnect.boundingBox(), button);
  held = false;
  await pending.shift().fulfill({ status: 503, body: "display offline" });
  await page.waitForFunction(() => !document.querySelector(".screen-veil button svg.spin"));
  assert.ok(await heading.isVisible());
  assert.deepEqual(await reconnect.boundingBox(), button);
  assert.deepEqual(errors, []);
  console.log("Display retry preserves its heading and reconnect button while credentials are pending.");
} finally {
  await browser.close();
}
