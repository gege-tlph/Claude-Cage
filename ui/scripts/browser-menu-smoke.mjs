import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { createWorkbench } from "./workbench-fixture.mjs";

// Isolated UI data; no running environment, credentials or personal files.
const { browser, page, state, errors } = await createWorkbench();
page.setDefaultTimeout(10000);
const output = process.env.CAGE_MENU_CAPTURE || `/tmp/cage-browser-menu-${browser.browserType().name()}`;
await fs.mkdir(output, { recursive: true });
let vaultEntries = [];
await page.route("**/api/vault/browser", route => route.fulfill({ json: {
  available: true, entries: vaultEntries, candidates: [], origin: "https://example.test",
} }));
try {
  state.status.ready = state.status.vm_running = true;
  state.tabs = [{ id: "menu-web", kind: "web", title: "测试网页", url: "https://example.test" }];
  state.active = "menu-web";
  await page.reload();
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  await page.getByRole("button", { name: "收起侧栏", exact: true }).click();
  const trigger = page.getByRole("button", { name: "浏览器菜单", exact: true });
  const menu = page.getByRole("menu", { name: "浏览器菜单", exact: true });
  const header = page.locator(".browser-chrome");
  const star = header.getByRole("button", { name: "收藏此页", exact: true });
  const folder = header.getByRole("button", { name: "收藏夹", exact: true });
  for (const width of [1280, 375]) {
    await page.setViewportSize({ width, height: 850 });
    const address = await page.locator(".address-bar").boundingBox();
    const starBox = await star.boundingBox(), folderBox = await folder.boundingBox(), triggerBox = await trigger.boundingBox();
    assert.ok(address.x + address.width <= starBox.x && starBox.x + starBox.width <= folderBox.x && folderBox.x + folderBox.width <= triggerBox.x, "favorites stay beside the address bar without overlapping");
    assert.ok(triggerBox.x + triggerBox.width <= width, "toolbar actions stay within the viewport");
    await page.screenshot({ path: `${output}/toolbar-${width}.png` });
    const closed = await header.boundingBox();
    await trigger.focus();
    await trigger.press("ArrowDown");
    await menu.waitFor();
    const opened = await header.boundingBox(), box = await menu.boundingBox();
    assert.ok(Math.abs(opened.height - closed.height) < 1, "menu does not change the header height");
    const body = await page.locator(".browser-lane .pane-body").boundingBox();
    assert.ok(box.y >= body.y - 1 && box.y < body.y + 10, "menu overlays the browser content below the toolbar");
    // 244px wide since a9832e68 (was 240).
    assert.ok(box.width <= 244 && box.x >= 0 && box.x + box.width <= width, "menu stays compact and within the viewport");
    const items = menu.getByRole("menuitem");
    const required = ["下载", "密码"];
    assert.deepEqual((await items.allTextContents()).filter(text => required.includes(text)), required);
    assert.equal(await menu.getByRole("menuitem", { name: /收藏/ }).count(), 0);
    for (let i = 1; i < await items.count(); i++) assert.ok((await items.nth(i).boundingBox()).y > (await items.nth(i - 1).boundingBox()).y);
    assert.equal(await items.first().evaluate(el => el === document.activeElement), true);
    await page.keyboard.press("ArrowDown");
    assert.equal(await items.nth(1).evaluate(el => el === document.activeElement), true);
    await page.keyboard.press("End");
    // 关闭浏览器 is the last item, after 设置 (30ce3d4a).
    assert.equal(await menu.getByRole("menuitem", { name: "关闭浏览器", exact: true }).evaluate(el => el === document.activeElement), true);
    await page.screenshot({ path: `${output}/menu-${width}.png` });
    // 密码 opens the address bar key's panel in place of the menu: one popup
    // at a time, floating, inside the window (user 12-13).
    await menu.getByRole("menuitem", { name: "密码", exact: true }).focus();
    await page.keyboard.press("Enter");
    const panel = page.getByRole("dialog", { name: "密码", exact: true });
    await panel.waitFor();
    await menu.waitFor({ state: "hidden" });
    await panel.getByText("无已保存的账号", { exact: true }).waitFor();
    assert.equal(await panel.getByRole("button", { name: "管理密码", exact: true }).evaluate(el => el === document.activeElement), true);
    const panelBox = await panel.boundingBox();
    assert.ok(panelBox.x >= 0 && panelBox.x + panelBox.width <= width, "the passwords panel stays within the window");
    assert.ok(Math.abs((await header.boundingBox()).height - closed.height) < 1, "the passwords panel floats over the page");
    await page.screenshot({ path: `${output}/passwords-${width}.png` });
    // No account, nothing to save: the key goes with its panel, the focus back to ⋯.
    await page.keyboard.press("Escape");
    await panel.waitFor({ state: "hidden" });
    assert.equal(await header.getByRole("button", { name: "密码", exact: true }).count(), 0);
    await page.waitForFunction(() => document.activeElement?.getAttribute("aria-label") === "浏览器菜单");
    assert.ok(Math.abs((await header.boundingBox()).height - closed.height) < 1, "closing restores the original layout");
    await trigger.click();
    await page.getByRole("textbox", { name: "网页地址或搜索" }).click();
    await menu.waitFor({ state: "hidden" });
  }
  await star.click();
  const editor = page.getByRole("dialog", { name: "添加收藏", exact: true });
  await editor.waitFor();
  await menu.waitFor({ state: "hidden" });
  // 保存 waits for a name and an address; the address is a plain text
  // field: no bubble of the browser's own (UI scan 12-14).
  const saveFavorite = editor.getByRole("button", { name: "保存", exact: true });
  assert.equal(await saveFavorite.isEnabled(), true);
  assert.equal(await editor.getByLabel("收藏网址", { exact: true }).getAttribute("type"), "text");
  await editor.getByLabel("收藏网址", { exact: true }).fill("");
  assert.equal(await saveFavorite.isDisabled(), true, "保存 with no address");
  await editor.getByLabel("收藏网址", { exact: true }).fill("example.test");
  await editor.getByLabel("收藏名称", { exact: true }).fill(" ");
  assert.equal(await saveFavorite.isDisabled(), true, "保存 with no name");
  await editor.getByRole("button", { name: "取消", exact: true }).click();
  await editor.waitFor({ state: "hidden" });
  assert.equal(await star.evaluate(el => el === document.activeElement), true);
  await folder.focus();
  await folder.press("Enter");
  const favorites = page.getByRole("dialog", { name: "收藏夹", exact: true });
  await favorites.waitFor();
  await menu.waitFor({ state: "hidden" });
  await favorites.getByRole("button", { name: "关闭收藏夹", exact: true }).click();
  assert.equal(await folder.evaluate(el => el === document.activeElement), true);
  await trigger.click();
  await menu.getByRole("menuitem", { name: "浏览器下载", exact: true }).click();
  const downloads = page.getByRole("dialog", { name: "下载文件", exact: true });
  await downloads.waitFor();
  await menu.waitFor({ state: "hidden" });
  await downloads.getByRole("button", { name: "关闭面板", exact: true }).click();
  await downloads.waitFor({ state: "hidden" });
  assert.equal(await trigger.evaluate(el => el === document.activeElement), true);
  // The shortcuts follow the host (navigator.platform): Ctrl on Windows and Linux, ⌘ on macOS.
  await page.keyboard.press("ControlOrMeta+d");
  await editor.waitFor();
  await editor.getByRole("button", { name: "取消", exact: true }).click();
  await page.keyboard.press("ControlOrMeta+Shift+o");
  await favorites.waitFor();
  // The panel takes Escape once it has put the focus in its search box (the same effect).
  await page.waitForFunction(() => document.activeElement?.getAttribute("aria-label") === "搜索收藏");
  await page.keyboard.press("Escape");
  await favorites.waitFor({ state: "hidden" });
  assert.equal(await folder.evaluate(el => el === document.activeElement), true);
  // English: one account takes the singular key.
  vaultEntries = [{ id: "one", origin: "https://example.test", username: "alice" }];
  state.language = { ...state.language, language: "en", active: "en" };
  await page.setViewportSize({ width: 1280, height: 850 });
  await page.reload();
  await page.waitForFunction(() => document.documentElement.lang === "en");
  await page.getByRole("button", { name: "Expand sidebar", exact: true }).click();
  await page.getByRole("button", { name: "Open browser", exact: true }).click();
  const englishTrigger = page.getByRole("button", { name: "Browser menu", exact: true });
  const englishMenu = page.getByRole("menu", { name: "Browser menu", exact: true });
  await page.locator(".browser-chrome .vault-key").waitFor();
  await englishTrigger.click();
  await englishMenu.waitFor();
  assert.equal(await englishMenu.locator(".browser-passwords-item .browser-menu-shortcut").textContent(), "1 account");
  vaultEntries = [...vaultEntries, { id: "two", origin: "https://example.test", username: "bob" }];
  await page.waitForFunction(() => document.querySelector(".browser-passwords-item .browser-menu-shortcut")?.textContent === "2 accounts");
  // 下载 in the menu and over its panel uses the list's context key
  // (Downloads); the verb keeps its own key (Download).
  const englishDownloads = englishMenu.getByRole("menuitem", { name: "Browser downloads", exact: true });
  assert.equal(await englishDownloads.textContent(), "Downloads");
  await englishDownloads.click();
  const englishPanel = page.getByRole("dialog", { name: "Download file", exact: true });
  assert.equal(await englishPanel.getByRole("heading", { level: 2 }).textContent(), "Downloads");
  await englishPanel.getByRole("button", { name: "Close panel", exact: true }).click();
  await englishPanel.waitFor({ state: "hidden" });
  assert.deepEqual(errors, []);
  console.log(`PASS: favorites toolbar at 1280/375, direct and keyboard access, focus restoration, browser menu, downloads, passwords and favorites shortcuts. Screenshots: ${output}`);
} finally { await browser.close(); }
