// #883: the default Desktop and an independent instance side by side in one
// workbench, from either side: 向右拆分 on the default Desktop's title bar to
// the instance, and on the instance's to the default Desktop, which still
// goes left (as a terminal split, nothing on the sidebar rows).
// 退出分屏 keeps this half alone, 移出分屏 takes only this half out. A running
// Desktop is only connected, never restarted.
// SMOKE_LANG=en runs the same checks in English.
import assert from "node:assert/strict";
import { createWorkbench, revealDesktopTitleBar, splitDesktopRight } from "./workbench-fixture.mjs";

const lang = process.env.SMOKE_LANG || "zh-CN";
const en = lang === "en";
const t = en
  ? { split: "Split right", leave: "Remove from split view", exit: "Exit split view", collapse: "Collapse sidebar", expand: "Expand sidebar", running: "· running", pin: "Pin toolbar", unpin: "Unpin", defaultName: "Default Desktop", manage: "Manage", downloads: "Desktop downloads", pinOf: /^Pin the toolbar of .+$/ }
  : { split: "向右拆分", leave: "移出分屏", exit: "退出分屏", collapse: "收起侧栏", expand: "展开侧栏", running: "· 运行中", pin: "钉住工具栏", unpin: "取消钉住", defaultName: "默认 Desktop", manage: "管理", downloads: "Desktop 下载", pinOf: /^钉住 .+ 的工具栏$/ };
const instanceA = "b".repeat(24);
const accounts = [{ id: "a".repeat(24), account_id: "a".repeat(24), number: 1, label: "工作账号", running: true, dedicated: false }];
// The backend names an unrenamed default Desktop this way in every language.
const instances = [
  { id: "default", number: 0, label: "默认 Desktop", running: true, dedicated: false },
  { id: instanceA, account_id: accounts[0].id, number: 1, label: "工作账号", running: true, dedicated: false },
];
const starts = [];
const sockets = [];
const { browser, page, state, errors } = await createWorkbench({
  beforeNavigate: async (page, fixture) => {
    Object.assign(fixture.status, { ready: true, vm_running: true, account_desktops_supported: true, desktop_catalog_revision: 1 });
    if (en) await page.route("**/api/client/language", route => route.fulfill({ json: { language: lang, active: lang, system: lang } }));
    // Registered after the fixture's socket mock, so it sees the screen connections first.
    await page.routeWebSocket(url => url.pathname.endsWith("/vnc"), socket => { sockets.push(new URL(socket.url()).pathname); socket.close(); });
    await page.route("**/api/claude-desktop**", route => {
      const path = new URL(route.request().url()).pathname;
      if (path.endsWith("/vnc-credentials")) return route.fulfill({ json: { password: "fixture1" } });
      if (route.request().method() !== "GET") {
        starts.push(path);
        return route.fulfill({ json: { id: "job-default", running: false } });
      }
      return route.fulfill({ json: { installed: true, running: true, version: "1.0.0", failed: false } });
    });
    await page.route("**/api/desktop-instances**", route => {
      const path = new URL(route.request().url()).pathname.replace("/api", "");
      if (path === "/desktop-instances") return route.fulfill({ json: { supported: true, accounts, instances, redirects: {} } });
      if (path.endsWith("/vnc-credentials")) return route.fulfill({ json: { password: "fixture1" } });
      if (route.request().method() === "POST") starts.push(path);
      return route.fulfill({ json: { id: "job-instance", running: false } });
    });
  },
});
try {
  const rows = page.locator(".account-desktop-row");
  const defaultRow = rows.first();
  const instanceRow = rows.filter({ has: page.getByRole("button", { name: `#01 工作账号 ${t.running}`, exact: true }) });
  const defaultPane = page.locator("#desktop-pane-default");
  const instancePane = page.locator(`#desktop-pane-${instanceA}`);
  const assertSideBySide = async (entry) => {
    await defaultPane.waitFor();
    await instancePane.waitFor();
    const [left, right] = [await defaultPane.boundingBox(), await instancePane.boundingBox()];
    assert.ok(left.x + left.width <= right.x + 1, `${entry}: the default Desktop is not on the left`);
    assert.ok(Math.abs(left.width - right.width) <= 2, `${entry}: the two panes differ in width (${left.width} / ${right.width})`);
    // Unpinned title bars: no row; both screens start at the
    // panes' top, and each half shows its name on a tab.
    assert.equal(await defaultPane.locator(":scope > header").count(), 0, `${entry}: an unpinned bar is no row`);
    assert.equal(await instancePane.locator(":scope > header").count(), 0, `${entry}: an unpinned bar is no row`);
    const [leftScreen, rightScreen] = [await defaultPane.locator(".remote-canvas").boundingBox(), await instancePane.locator(".account-desktop-screen").boundingBox()];
    assert.equal(leftScreen.y, rightScreen.y, `${entry}: the screens start at different heights (${leftScreen.y} / ${rightScreen.y})`);
    assert.equal(leftScreen.y, left.y, `${entry}: the default screen does not start at the pane's top`);
    assert.equal((await defaultPane.locator(".desktop-title-tag").textContent()).trim(), t.defaultName);
    assert.equal((await instancePane.locator(".desktop-title-tag").textContent()).trim(), "#01 工作账号");
    assert.deepEqual(starts, [], `${entry}: a running Desktop was started again`);
  };

  await page.getByRole("button", { name: "Claude Desktop", exact: true }).click();
  await defaultRow.getByRole("button").first().click();
  await defaultPane.waitFor();
  assert.equal(await instancePane.count(), 0);

  // No split button on the sidebar rows.
  assert.equal(await page.locator(".account-desktop-list").getByRole("button", { name: t.split, exact: true }).count(), 0);

  // Entry 1: 向右拆分 on the default Desktop shown alone, to the instance.
  await splitDesktopRight(page, defaultPane, `#01 工作账号 ${t.running}`, t.split);
  await assertSideBySide("instance entry");
  // Each pane opens its own screen connection.
  for (const path of ["/api/claude-desktop/vnc", `/api/desktop-instances/${instanceA}/vnc`]) {
    for (let tries = 0; !sockets.includes(path) && tries < 50; tries++) await page.waitForTimeout(100);
    assert.ok(sockets.includes(path), `no screen connection to ${path}: ${sockets}`);
  }
  // Two halves at most: no 向右拆分 in a split; each half has 移出分屏 and
  // 退出分屏, in that order, as a terminal's header. Its 管理 and 下载 (always
  // there) come before them, the pin last.
  for (const pane of [defaultPane, instancePane]) {
    assert.equal(await pane.getByRole("button", { name: t.split, exact: true }).count(), 0);
    const names = await pane.locator(":is(.leave-pane, .expand-pane)").evaluateAll((nodes) => nodes.map((node) => node.getAttribute("aria-label")));
    assert.deepEqual(names, [t.leave, t.exit]);
    const buttons = await pane.locator(":scope > .desktop-title-float > header").evaluate((header) =>
      [...header.querySelectorAll(":scope > button")].map((node) => node.getAttribute("aria-label")));
    assert.deepEqual(buttons.slice(0, 4), [t.manage, t.downloads, t.leave, t.exit], `title bar buttons: ${buttons}`);
    assert.equal(buttons.length, 5, `title bar buttons: ${buttons}`);
    assert.match(buttons[4], t.pinOf);
  }

  // A collapsed sidebar leaves one reveal button, not one per pane: in the
  // status bar, off the pictures (upstream 8bf7dae9).
  await page.getByRole("button", { name: t.collapse, exact: true }).click();
  assert.equal(await page.getByRole("button", { name: t.expand, exact: true }).count(), 1);
  assert.equal(await page.locator(".sidebar-corner").getByRole("button", { name: t.expand, exact: true }).count(), 1);
  await page.getByRole("button", { name: t.expand, exact: true }).click();

  // 退出分屏 on the instance's title bar (down while the pointer rests at the
  // half's top edge) keeps the instance alone; the default Desktop folds.
  await revealDesktopTitleBar(page, instancePane);
  await instancePane.getByRole("button", { name: t.exit, exact: true }).click();
  await defaultPane.waitFor({ state: "detached" });
  await instancePane.waitFor();

  // Entry 2: 向右拆分 on the instance shown alone, to the default Desktop,
  // which goes left.
  await splitDesktopRight(page, instancePane, new RegExp(`^${t.defaultName}`), t.split);
  await assertSideBySide("default entry");
  // The bar the choice was made from goes up by itself once the menu closed.
  await page.waitForFunction(() => !document.querySelector(".desktop-title-float[data-shown]"));
  // The controller's Chinese name for the default instance follows the interface language.
  const defaultName = defaultRow.locator(".account-desktop-label");
  assert.equal((await defaultName.textContent()).trim(), en ? "Default Desktop" : "默认 Desktop");

  // The title bars (方案 1). Unpinned, a bar comes down over the
  // top of its own half when the pointer rests at that half's top edge, and
  // goes back up after the pointer leaves; the screens keep their size.
  const screens = [
    await defaultPane.locator(".remote-canvas").elementHandle(),
    await instancePane.locator(".account-desktop-screen > .remote-canvas").elementHandle(),
  ];
  const shownBar = (pane) => pane.locator(":scope > .desktop-title-float[data-shown] > header");
  const before = await instancePane.locator(".account-desktop-screen").boundingBox();
  const right = await instancePane.boundingBox();
  await page.mouse.move(right.x + 20, right.y + 2);
  await page.waitForTimeout(100);
  assert.equal(await shownBar(instancePane).count(), 0, "the bar waits before coming down");
  await shownBar(instancePane).waitFor();
  assert.equal(await shownBar(defaultPane).count(), 0, "only the half under the pointer shows its bar");
  const bar = await shownBar(instancePane).boundingBox();
  assert.ok(bar.x >= right.x && bar.x + bar.width <= right.x + right.width, "the bar stays over its own half");
  assert.deepEqual(await instancePane.locator(".account-desktop-screen").boundingBox(), before, "the bar does not resize the screen");
  if (process.env.CAGE_TEST_CAPTURE) await page.screenshot({ path: `${process.env.CAGE_TEST_CAPTURE}/desktop-split-bar.png` });
  // Off the bar and back to the top edge before it goes up: it stays, and
  // goes up once the pointer leaves the edge.
  await page.mouse.move(bar.x + bar.width / 2, bar.y + bar.height / 2);
  await page.mouse.move(right.x + right.width / 2, right.y + right.height / 2);
  await page.waitForTimeout(200);
  await page.mouse.move(right.x + 20, right.y + 2);
  await page.waitForTimeout(1500);
  assert.equal(await shownBar(instancePane).count(), 1, "back at the top edge, the bar still went up");
  // A pass along the top that does not rest there brings nothing down.
  await page.mouse.move(right.x + right.width / 2, right.y + right.height / 2);
  await instancePane.locator(":scope > .desktop-title-float:not([data-shown])").waitFor({ state: "attached" });
  const leftBox = await defaultPane.boundingBox();
  await page.mouse.move(leftBox.x + 20, leftBox.y + 2);
  await page.mouse.move(leftBox.x + 20, leftBox.y + 200);
  await page.waitForTimeout(500);
  assert.equal(await shownBar(defaultPane).count(), 0, "a pointer passing the top edge brings no bar down");

  // Pinned, a bar stays down over the top of its half after the
  // pointer leaves, per half, and takes no row: the screens keep their place.
  // Nothing reconnects (a remount would put new screen containers in place).
  for (const pane of [defaultPane, instancePane]) {
    await revealDesktopTitleBar(page, pane);
    await pane.getByTitle(t.pin, { exact: true }).click();
    // The pinned bar's pin is a new button under the pointer, whose title
    // the tooltip holds while hovered: found by its state.
    await pane.locator('.desktop-toolbar-pin[aria-pressed="true"]').waitFor();
  }
  await page.mouse.move(right.x + right.width / 2, right.y + right.height / 2);
  await page.waitForTimeout(1500);
  for (const pane of [defaultPane, instancePane]) {
    assert.equal(await shownBar(pane).count(), 1, "a pinned bar went up");
    assert.equal(await pane.locator(":scope > header").count(), 0, "a pinned bar is a row");
  }
  const [pinnedLeft, pinnedRight] = [await defaultPane.locator(".remote-canvas").boundingBox(), await instancePane.locator(".account-desktop-screen").boundingBox()];
  assert.equal(pinnedLeft.y, pinnedRight.y, `pinned: the screens start at different heights (${pinnedLeft.y} / ${pinnedRight.y})`);
  assert.equal(pinnedLeft.y, (await defaultPane.boundingBox()).y, "pinned: the screen moved under a bar");
  if (process.env.CAGE_TEST_CAPTURE) await page.screenshot({ path: `${process.env.CAGE_TEST_CAPTURE}/desktop-split-pinned.png` });
  for (const pane of [defaultPane, instancePane]) await pane.locator('.desktop-toolbar-pin[aria-pressed="true"]').click();
  // Unpinned, the bar first stays where the row was, then goes up.
  await page.mouse.move(right.x + right.width / 2, right.y + right.height / 2);
  await page.waitForFunction(() => !document.querySelector(".desktop-title-float[data-shown]"));
  await assertSideBySide("unpinned");
  if (process.env.CAGE_TEST_CAPTURE) await page.screenshot({ path: `${process.env.CAGE_TEST_CAPTURE}/desktop-split.png` });
  for (const screen of screens) assert.ok(await screen.evaluate(node => node.isConnected), "pinning a title bar remounted a screen");

  // 退出分屏 on the default Desktop's half: it is shown alone, its bar hidden
  // behind a handle instead of a name, with 向右拆分 and no split exits.
  await revealDesktopTitleBar(page, defaultPane);
  await defaultPane.getByRole("button", { name: t.exit, exact: true }).click();
  await instancePane.waitFor({ state: "detached" });
  await defaultPane.waitFor();
  await page.mouse.move(10, 300);
  await page.waitForFunction(() => !document.querySelector(".desktop-title-float[data-shown]"));
  assert.equal(await defaultPane.locator(":scope > header").count(), 0);
  assert.equal(await defaultPane.locator(".desktop-title-handle").count(), 1);
  assert.equal(await defaultPane.locator(":is(.leave-pane, .expand-pane)").count(), 0);
  assert.equal(await defaultPane.getByRole("button", { name: t.split, exact: true }).count(), 1);

  assert.deepEqual(errors, []);
  console.log(`desktop side by side (${lang}): 向右拆分 from either half opens default left and instance right, 退出分屏 keeps its own half, title bars come down at the top edge and pin per half, no restart`);
} finally {
  await browser.close();
}
