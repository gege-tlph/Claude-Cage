import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

// 移出分屏 (user 12-13): only that pane leaves the terminal split, the others
// keep theirs, and the terminal stays open in the sidebar. Two panes show it
// too; leaving one of two leaves the other alone. Workspace halves have none.
const { browser, page } = await createWorkbench({ viewport: { width: 1280, height: 760 }, nativeRequest: async () => null,
  beforeNavigate: async (page, state) => {
    Object.assign(state.status, { ready: true, vm_running: true });
    state.tabs = [{ id: "first", kind: "web", title: "First site", url: "https://example.test/first" }];
    state.active = "first";
  } });
const newTerm = async () => {
  await page.getByRole("button", { name: /^在 .* 新建终端$/ }).click();
  await page.getByRole("menuitem", { name: "普通终端", exact: true }).click();
  await page.waitForTimeout(1300);
};
const rows = page.locator(".sidebar-tabs [data-tab-id]");
const drag = async (index, u, v) => {
  const box = await rows.nth(index).boundingBox();
  const pane = await page.locator("[data-terminal-pane]:visible").first().boundingBox();
  await page.mouse.move(box.x + 40, box.y + box.height / 2); await page.mouse.down();
  await page.mouse.move(box.x + 70, box.y + 10, { steps: 4 });
  await page.mouse.move(pane.x + pane.width * u, pane.y + pane.height * v, { steps: 8 }); await page.waitForTimeout(250);
  await page.mouse.up(); await page.waitForTimeout(900);
};
const shown = () => page.locator("[data-terminal-pane]:visible").evaluateAll(panes => panes.map(pane => pane.dataset.terminalPane));
const focused = () => page.locator('[data-terminal-pane][data-focused="true"]:visible').evaluateAll(panes => panes.map(pane => pane.dataset.terminalPane));
const leave = id => page.locator(`[data-terminal-pane="${id}"]`).getByRole("button", { name: "移出分屏", exact: true });
try {
  await newTerm(); await newTerm(); await newTerm();
  const ids = await rows.evaluateAll(list => list.map(row => row.dataset.tabId));
  assert.equal(ids.length, 3);
  assert.equal(await page.getByRole("button", { name: "移出分屏", exact: true }).count(), 0, "移出分屏 without a split");
  await drag(0, 0.92, 0.5); await drag(1, 0.5, 0.94);
  const three = await shown();
  assert.equal(three.length, 3, "three panes did not split");
  assert.equal(await page.getByRole("button", { name: "移出分屏", exact: true }).count(), 3, "one 移出分屏 per pane");

  // A pane that is not focused leaves; focus stays where it was.
  const before = await focused();
  const out = three.find(id => !before.includes(id));
  await leave(out).click(); await page.waitForTimeout(700);
  const two = await shown();
  assert.deepEqual(two.sort(), three.filter(id => id !== out).sort(), "the others did not keep their split");
  assert.deepEqual(await focused(), before, "focus moved");
  assert.equal(await rows.count(), 3, "the terminal left the sidebar");
  console.log("1 three → two:", JSON.stringify({ out, two }));

  // The focused one of two leaves: the other is alone and focused.
  const [current] = await focused();
  await leave(current).click(); await page.waitForTimeout(700);
  const one = await shown();
  assert.deepEqual(one, two.filter(id => id !== current), "the other pane was not left alone");
  assert.deepEqual(await focused(), one, "focus did not move to the pane left");
  assert.equal(await page.getByRole("button", { name: "移出分屏", exact: true }).count(), 0, "移出分屏 on a pane alone");
  console.log("2 two → one:", JSON.stringify(one));

  // The terminal that left opens alone from the sidebar.
  await page.locator(`.sidebar-tabs [data-tab-id="${out}"] button`).first().click(); await page.waitForTimeout(700);
  assert.deepEqual(await shown(), [out], "the terminal that left did not open alone");

  // Workspace halves (browser | terminal) have no 移出分屏.
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click(); await page.waitForTimeout(1200);
  const ws = await page.locator(".workspace").boundingBox();
  const box = await rows.nth(0).boundingBox();
  await page.mouse.move(box.x + 40, box.y + box.height / 2); await page.mouse.down();
  await page.mouse.move(box.x + 70, box.y + 10, { steps: 4 });
  await page.mouse.move(ws.x + ws.width * 0.8, ws.y + ws.height * 0.5, { steps: 8 }); await page.waitForTimeout(250);
  await page.mouse.up(); await page.waitForTimeout(900);
  assert.ok(await page.locator(".workspace-split").count(), "browser | terminal did not split");
  assert.equal(await page.getByRole("button", { name: "移出分屏", exact: true }).count(), 0, "移出分屏 on workspace halves");
  console.log("3 halves: none");
  console.log("PASS");
} finally { await browser.close(); }
