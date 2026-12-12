import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

// A tab dropped beside another goes beside what the screen shows (12-11):
// dragging the only terminal on screen offers no drop and pulls in no hidden
// browser tab; a terminal still splits beside a terminal or the browser.
// The hint holds in a pane's middle and where two edges meet (12-11).
const { browser, page } = await createWorkbench({ viewport: { width: 1280, height: 760 }, nativeRequest: async () => null,
  beforeNavigate: async (page, state) => {
    Object.assign(state.status, { ready: true, vm_running: true });
    state.tabs = [{ id: "first", kind: "web", title: "First site", url: "https://example.test/first" }];
    state.active = "first";
  } });
const view = () => page.evaluate(() => ({
  browser: Boolean(document.querySelector("section.browser-lane:not([hidden])")),
  terminals: document.querySelectorAll(".terminal-view:not(.concealed)").length,
  hint: [...document.querySelectorAll(".split-drop.shown")].map((e) => e.innerText.trim()).join(),
}));
// While a tab is dragged a copy of it follows the pointer, and the workbench
// is outlined when the tab can go there (12-13).
const extras = () => page.evaluate(() => ({
  ghost: document.querySelector(".split-ghost")?.innerText.trim() || "",
  zone: Boolean(document.querySelector(".split-drop-zone.shown")),
}));
const seen = [];
const drag = async (row, points) => {
  const box = await row.boundingBox();
  await page.mouse.move(box.x + 40, box.y + box.height / 2); await page.mouse.down();
  await page.mouse.move(box.x + 70, box.y + 10, { steps: 4 });
  const hints = [];
  for (const [x, y] of points) { await page.mouse.move(x, y, { steps: 6 }); await page.waitForTimeout(160); hints.push((await view()).hint); }
  seen.push(await extras());
  await page.mouse.up(); await page.waitForTimeout(700);
  assert.deepEqual(await extras(), { ghost: "", zone: false }, "the ghost or the zone stayed after the drop");
  return hints;
};
try {
  await page.getByRole("button", { name: /^在 .* 新建终端$/ }).click();
  await page.getByRole("menuitem", { name: "普通终端", exact: true }).click();
  await page.locator(".terminal-view:not(.concealed)").first().waitFor();
  await page.waitForTimeout(2500);
  assert.deepEqual(await view(), { browser: false, terminals: 1, hint: "" }, "the terminal alone on screen");
  const ws = await page.locator(".workspace").boundingBox();
  const everywhere = [[ws.x + ws.width * 0.2, ws.y + ws.height * 0.5], [ws.x + ws.width * 0.5, ws.y + ws.height * 0.5], [ws.x + ws.width * 0.9, ws.y + ws.height * 0.5],
    [ws.x + ws.width * 0.7, ws.y + 3], [ws.x + ws.width * 0.7, ws.y + ws.height - 3], [ws.x + 2, ws.y + ws.height * 0.5], [ws.x + ws.width - 2, ws.y + ws.height * 0.5]];
  const hints = await drag(page.locator(".sidebar-tabs [data-tab-id]").first(), everywhere);
  assert.deepEqual(hints.filter(Boolean), [], "a hint for the only terminal");
  assert.deepEqual(await view(), { browser: false, terminals: 1, hint: "" }, "the only terminal pulled something in");
  assert.ok(seen.at(-1).ghost, "no ghost under the pointer"); assert.equal(seen.at(-1).zone, false, "a zone for the only terminal");
  console.log("1 only terminal: no hint, no change");

  await page.getByRole("button", { name: /^在 .* 新建终端$/ }).click();
  await page.getByRole("menuitem", { name: "普通终端", exact: true }).click();
  await page.waitForTimeout(1200);
  const pane = await page.locator("[data-terminal-pane]:visible").first().boundingBox();
  // The middle and the meeting of two edges keep the hint (user 12-11).
  const at = (u, v) => [pane.x + pane.width * u, pane.y + pane.height * v];
  const h2 = await drag(page.locator(".sidebar-tabs [data-tab-id]").first(), [at(0.92, 0.5), at(0.5, 0.5), at(0.86, 0.13), at(0.5, 0.06)]);
  const v2 = await view();
  assert.deepEqual(h2, ["向右拆分", "向右拆分", "向右拆分", "向上拆分"], "the hint did not hold in the middle or where two edges meet");
  assert.equal(v2.terminals, 2, "two terminals did not split");
  assert.equal(seen.at(-1).zone, true, "no zone while a terminal could split");
  console.log("2 terminal beside terminal:", JSON.stringify(v2));

  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  await page.waitForTimeout(1200);
  const v3a = await view(); assert.equal(v3a.browser, true);
  const h3 = await drag(page.locator(".sidebar-tabs [data-tab-id]").first(), [[ws.x + ws.width * 0.8, ws.y + ws.height * 0.5]]);
  const v3 = await view();
  assert.equal(h3[0], "放到右侧"); assert.equal(v3.browser, true); assert.ok(v3.terminals >= 1, "the terminal did not go beside the browser");
  console.log("3 terminal beside the browser:", JSON.stringify(v3));
  console.log("PASS");
} finally { await browser.close(); }
