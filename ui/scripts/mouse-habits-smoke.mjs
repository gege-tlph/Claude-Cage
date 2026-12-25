import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

// What a hand does without looking: typing on in the terminal after a click
// beside it, a double click where one is enough, the middle and the right
// button, a new name typed over the old one.
const workspace = "/Users/shihao/.claude-cage-workspace";
const SESSION = "12345678-1234-4321-aaaa-123456789001";
let archived = false;
const { browser, page, state, errors } = await createWorkbench({
  cliRequest: async (route, path) => {
    if (path.endsWith("/archive")) { archived = true; return route.fulfill({ json: { ok: true } }); }
    return route.fulfill({ json: { sessions: path === "/cli/sessions" && !archived ? [{ id: SESSION, title: "会话", workspace, updated_at: new Date().toISOString(), revision: 1, running: true, desktop_terminal_id: "term-3" }] : [], notice: "", supported: false, candidates: [], session: { id: SESSION } } });
  },
  beforeNavigate: async (page, state) => {
    Object.assign(state.status, { ready: true, vm_running: true, local_vm_storage: true });
    state.tabs = [1, 2, 3].map((n) => ({ id: `web-${n}`, kind: "web", url: `https://example.com/${n}`, title: `网页 ${n}` }));
    state.active = "web-1";
    state.terminals = [{ id: "term-1", title: "终端 1", workspace }, { id: "term-2", title: "终端 2", workspace }, { id: "term-3", title: "会话", workspace, kind: "claude", cli_session_id: SESSION }];
    state.status.projects = [workspace];
    await page.emulateMedia({ reducedMotion: "no-preference" });
    await page.route("**/api/host-tools**", route => route.fulfill({ json: { available: true, enabled: true, folders: [], plugins: [], catalog: [], entries: [], drafts: [] } }));
  },
});
page.setDefaultTimeout(8000);
const failures = [];
const check = async (name, run) => {
  try { await run(); console.log(`PASS: ${name}`); }
  catch (error) { failures.push(name); console.log(`FAIL: ${name}: ${error.message.split("\n").slice(0, 6).join(" | ")}`); }
};
const typing = () => page.evaluate(() => Boolean(document.activeElement?.closest(".xterm")));
const where = () => page.evaluate(() => { const e = document.activeElement; return `${e.tagName}.${e.className} ${e.getAttribute("aria-label") || ""}`; });
const keeps = async (what) => { await page.waitForTimeout(260); assert.equal(await typing(), true, `${what}: the keyboard is in ${await where()}`); };
const input = page.locator(".xterm-helper-textarea").first();
const type = async () => { await page.locator(".xterm:visible").first().click(); assert.equal(await typing(), true); };
const tab = page.getByRole("tab", { name: "终端 1", exact: true });
const row = page.locator(".sidebar-tab", { has: tab });

try {
  await tab.click();
  await input.waitFor({ state: "attached" });
  await page.waitForTimeout(400);

  await check("the sidebar folds and shows again without taking the keyboard", async () => {
    await type();
    await page.getByRole("button", { name: "收起侧栏" }).click();
    await keeps("收起侧栏");
    await page.getByRole("button", { name: "展开侧栏" }).click();
    await keeps("展开侧栏");
    // The corner beside the button, once the sidebar floats out over it.
    await page.getByRole("button", { name: "收起侧栏" }).first().click();
    await page.mouse.move(700, 400);
    await page.waitForTimeout(400);
    const button = await page.getByRole("button", { name: "展开侧栏" }).boundingBox();
    await page.mouse.move(button.x + button.width / 2, button.y + button.height / 2);
    await page.locator(".sidebar-peek.open").waitFor();
    await page.waitForTimeout(300);
    await page.mouse.click(8, button.y + button.height / 2);
    await keeps("the corner beside 展开侧栏");
    await page.mouse.move(700, 400);
    await page.locator(".sidebar-peek").waitFor({ state: "detached" });
    await page.locator(".project-disclosure").first().click();
    await keeps("folding a project");
    await page.locator(".project-disclosure").first().click();
    await keeps("unfolding it");
    await page.locator(".status-bar button[aria-pressed]").first().click();
    await keeps("the privacy mask");
    await page.locator(".status-bar button[aria-pressed]").first().click();
  });

  await check("menus and panels beside the terminal give it back", async () => {
    await type();
    const network = page.locator(".status-network");
    await network.click();
    await page.locator(".status-network-menu").waitFor();
    await page.keyboard.press("Escape");
    await keeps("the network menu, Escape");
    await network.click();
    await page.waitForTimeout(700);
    await network.click();
    await page.locator(".status-network-menu").waitFor({ state: "detached" });
    await keeps("the network menu, its button");
    const log = page.locator(".status-log-button");
    await log.click();
    await page.locator(".operation-log").waitFor();
    await page.keyboard.press("Escape");
    await page.locator(".operation-log").waitFor({ state: "detached" });
    await keeps("the operation log, Escape");
    await log.click();
    await page.locator(".operation-log-close").click();
    await keeps("the operation log, ×");
    await page.locator(".account-trigger").click();
    await page.locator(".account-menu").waitFor();
    await page.keyboard.press("Escape");
    await keeps("the account menu");
    await page.locator(".project-more-button").first().click();
    await page.locator(".project-action-menu").waitFor();
    await page.keyboard.press("Escape");
    await keeps("the project menu");
    await page.locator(".audio-controls button").first().click();
    assert.equal(await typing(), false, "Escape would go to the terminal");
    await page.keyboard.press("Escape");
    await keeps("the volume");
    await page.locator(".sidebar-project").first().hover();
    await page.locator('.sidebar-project button[aria-label*="新建终端"]').first().click();
    await page.locator(".terminal-create-menu").waitFor();
    await page.keyboard.press("Escape");
    await page.locator(".terminal-create-menu").waitFor({ state: "detached" });
    await keeps("新建终端");
  });

  await check("the sidebar's sub-panels give it back, and open once", async () => {
    for (const [button, panel] of [[".host-plugins-entry", "#plugin-sidebar"], [".ssh-navigation", ".ssh-sidebar"]]) {
      const open = page.locator(`${panel}[data-open="true"]`), inside = () => page.locator(panel).evaluate((node) => node.contains(document.activeElement));
      for (const press of ["click", "dblclick"]) {
        await type();
        await page.keyboard.press("a");
        await page.locator(button)[press]();
        await open.waitFor();
        await page.waitForTimeout(300);
        assert.equal(await inside(), true, `${panel}, ${press}: the focus is on ${await where()}`);
        await page.keyboard.press("Escape");
        await open.waitFor({ state: "detached" });
        await keeps(`${panel}, ${press}`);
      }
      // Opened with the keyboard, it goes back to the entry.
      await page.locator(button).focus();
      await page.keyboard.press("Enter");
      await open.waitFor();
      await page.waitForTimeout(100);
      await page.keyboard.press("Escape");
      await open.waitFor({ state: "detached" });
      await page.waitForTimeout(100);
      assert.equal(await page.locator(button).evaluate((node) => node === document.activeElement), true, `${panel}: back on ${await where()}`);
    }
  });

  await check("what the mouse opened after typing shows no focus ring; the keyboard brings it", async () => {
    const ring = () => page.evaluate(() => { const e = document.activeElement; return e.matches(":focus-visible") && !e.matches("input, textarea"); });
    const typed = async () => { await type(); await page.keyboard.press("a"); };
    for (const [button, layer] of [[".status-network", ".status-network-menu"], [".account-trigger", ".account-menu"], [".project-more-button", ".project-action-menu"], [".status-log-button", ".operation-log"], [".audio-controls button", ".audio-volume-panel"]]) {
      await typed();
      await page.locator(button).first().click();
      await page.locator(layer).waitFor();
      await page.waitForTimeout(100);
      assert.equal(await ring(), false, `${layer}: a ring on ${await where()}`);
      if (layer === ".project-action-menu") {
        await page.keyboard.press("ArrowDown");
        assert.equal(await ring(), true, "the arrow keys show no ring");
      }
      await page.keyboard.press("Escape");
      await page.locator(layer).waitFor({ state: "detached" });
    }
    await typed();
    await page.locator(".status-bar").getByRole("button", { name: "停止环境" }).click();
    const dialog = page.getByRole("dialog");
    await dialog.waitFor();
    await page.waitForTimeout(100);
    assert.equal(await ring(), false, `the question: a ring on ${await where()}`);
    await page.keyboard.press("Escape");
    await dialog.waitFor({ state: "detached" });
    // A page moves the focus to its title.
    await typed();
    await page.locator(".sidebar-link", { hasText: "Tailscale" }).first().click();
    await page.waitForFunction(() => document.activeElement?.closest(".management-page"));
    assert.equal(await ring(), false, `the page: a ring on ${await where()}`);
    await page.locator(".sidebar-link", { hasText: "浏览器" }).first().focus();
    await tab.click();
  });

  await check("a question answered with 取消, and a new name", async () => {
    await type();
    await page.locator(".status-bar").getByRole("button", { name: "停止环境" }).click();
    await page.getByRole("dialog").getByRole("button", { name: "取消" }).click();
    await keeps("停止环境, 取消");
    await row.hover();
    await row.getByRole("button", { name: "重命名" }).click();
    const name = page.locator("#tab-title");
    await name.waitFor();
    assert.equal(await name.evaluate((node) => node.selectionEnd - node.selectionStart), 4, "the old name is not selected");
    // The window went away and came back: the field gets the focus again.
    await page.keyboard.type("发布");
    await name.evaluate((node) => { node.blur(); node.focus(); });
    await page.keyboard.type("版");
    assert.equal(await name.inputValue(), "发布版", "the name being typed was replaced");
    await name.fill("终端 1");
    await page.keyboard.press("Enter");
    await name.waitFor({ state: "detached" });
    await keeps("重命名");
  });

  await check("the dialogs of a row and of a project give it back", async () => {
    for (const item of ["外观", "编辑项目", "重命名"]) {
      await type();
      await page.locator(".project-more-button").first().click();
      await page.locator(".project-action-menu").getByText(item, { exact: true }).click();
      await page.getByRole("dialog").waitFor();
      await page.waitForTimeout(100);
      assert.equal(await typing(), false, item);
      await page.keyboard.press("Escape");
      await page.getByRole("dialog").waitFor({ state: "detached" });
      await keeps(item);
    }
    const session = page.locator(".sidebar-tab", { hasText: "会话" }).first();
    for (const answer of ["Escape", "归档会话"]) {
      await type();
      await session.hover();
      await session.locator(".terminal-row-actions button").last().click();
      const dialog = page.getByRole("dialog");
      await dialog.waitFor();
      if (answer === "Escape") await page.keyboard.press("Escape");
      else await dialog.getByRole("button", { name: answer, exact: true }).click();
      await dialog.waitFor({ state: "detached" });
      await keeps("归档, " + answer);
    }
  });

  await check("from one menu to the next, the last one gives it back", async () => {
    const layers = { ".status-network": ".status-network-menu", ".account-trigger": ".account-menu", ".project-more-button": ".project-action-menu", ".status-log-button": ".operation-log" };
    const buttons = Object.keys(layers);
    for (const [index, first] of buttons.entries()) {
      const next = buttons[(index + 1) % buttons.length];
      await type();
      await page.locator(first).first().click();
      await page.locator(layers[first]).waitFor();
      await page.waitForTimeout(300);
      await page.locator(next).first().click();
      await page.locator(layers[next]).waitFor();
      if (first !== ".status-log-button") await page.locator(layers[first]).waitFor({ state: "detached" });
      await page.waitForTimeout(100);
      await page.keyboard.press("Escape");
      await page.locator(layers[next]).waitFor({ state: "detached" });
      await keeps(`${first}, then ${next}`);
    }
  });

  await check("with the keyboard, the focus goes back to the button", async () => {
    const network = page.locator(".status-network");
    await network.focus();
    await page.keyboard.press("Enter");
    await page.locator(".status-network-menu").waitFor();
    await page.keyboard.press("Escape");
    assert.equal(await network.evaluate((node) => node === document.activeElement), true);
    await page.keyboard.press("Enter");
    await page.locator(".status-network-menu").waitFor();
    await page.keyboard.press("Tab");
    await page.locator(".status-network-menu").waitFor({ state: "detached" });
    assert.equal(await typing(), false);
  });

  await check("a field elsewhere keeps the keyboard it was given", async () => {
    await type();
    await page.locator(".status-network").click();
    await page.locator(".status-network-menu").waitFor();
    await page.locator(".status-network-menu").getByRole("button", { name: "网络检查" }).click();
    const dialog = page.getByRole("dialog", { name: /网络与隔离检查/ });
    await dialog.waitFor();
    assert.equal(await dialog.evaluate((node) => node.contains(document.activeElement)), true, "the dialog lost the focus to the terminal");
    await page.keyboard.press("Escape");
    await keeps("网络检查, closed");
  });

  await check("a double click opens once", async () => {
    await page.locator(".status-bar").getByRole("button", { name: "停止环境" }).dblclick();
    await page.waitForTimeout(400);
    assert.equal(await page.getByRole("dialog").count(), 1, "the dialog went with the second click");
    await page.mouse.click(4, 300);
    await page.getByRole("dialog").waitFor({ state: "detached" });
    for (const [button, layer] of [[".status-network", ".status-network-menu"], [".account-trigger", ".account-menu"], [".status-log-button", ".operation-log"], [".project-more-button", ".project-action-menu"]]) {
      await page.locator(button).first().dblclick();
      await page.waitForTimeout(400);
      assert.equal(await page.locator(layer).count(), 1, `${layer} went with the second click`);
      await page.waitForTimeout(300);
      await page.locator(button).first().click();
      await page.locator(layer).waitFor({ state: "detached" });
    }
    for (const [button, there] of [["收起侧栏", "展开侧栏"], ["展开侧栏", "收起侧栏"]]) {
      await page.getByRole("button", { name: button, exact: true }).first().dblclick();
      await page.waitForTimeout(400);
      assert.equal(await page.getByRole("button", { name: there, exact: true }).first().isVisible(), true, `${button} was undone by the second click`);
      await page.waitForTimeout(300);
    }
    const speaker = page.locator(".audio-controls button").first();
    await speaker.dblclick();
    assert.equal(await page.locator(".audio-volume-panel").count(), 1);
    assert.equal(await speaker.getAttribute("aria-pressed"), "false", "the second click muted the sound");
    await page.waitForTimeout(700);
    await speaker.dblclick();
    assert.equal(await speaker.getAttribute("aria-pressed"), "false", "muted and back");
    await page.keyboard.press("Escape");
  });

  await check("a click beside the form of a new host keeps what was typed", async () => {
    await page.locator(".ssh-navigation").click();
    const add = page.locator(".ssh-sidebar").getByRole("button", { name: "添加远程主机" }), dialog = page.getByRole("dialog", { name: "添加远程主机" });
    await add.click();
    const address = dialog.getByLabel("服务器地址", { exact: true });
    await address.fill("203.0.113.8");
    await page.waitForTimeout(700);
    await page.mouse.click(4, 300);
    await page.waitForTimeout(300);
    assert.equal(await dialog.count(), 1, "the form went with what was typed");
    assert.equal(await address.inputValue(), "203.0.113.8");
    await page.keyboard.press("Escape");
    await dialog.waitFor({ state: "detached" });
    // With nothing typed it closes, as every dialog does.
    await add.click();
    await address.waitFor();
    await page.waitForTimeout(700);
    await page.mouse.click(4, 300);
    await dialog.waitFor({ state: "detached" });
    await page.locator(".ssh-sidebar").getByRole("button", { name: "返回", exact: true }).click();
    await page.locator('.ssh-sidebar[data-open="true"]').waitFor({ state: "detached" });
  });

  await check("a list opens once as well", async () => {
    await page.keyboard.press("Control+,");
    const list = page.locator('.settings-page button[role="combobox"]').first();
    await list.dblclick();
    await page.waitForTimeout(400);
    assert.equal(await page.locator(".inline-select-list").count(), 1, "the list went with the second click");
    await page.keyboard.press("Escape");
    await page.keyboard.press("Escape");
    await page.locator(".settings-page").waitFor({ state: "detached" });
  });

  await check("a right click on a row moves no focus; the menu key does", async () => {
    await type();
    await tab.click({ button: "right" });
    await keeps("a right click");
    await tab.focus();
    await page.keyboard.press("Shift+F10");
    assert.match(await where(), /置顶/);
  });

  await check("menus come from their button", async () => {
    const from = async (button, layer) => {
      await page.locator(button).first().click();
      await page.locator(layer).waitFor();
      const value = await page.locator(layer).evaluate((node) => getComputedStyle(node).getPropertyValue("--popover-from").trim() || "-4px");
      await page.keyboard.press("Escape");
      await page.locator(layer).waitFor({ state: "detached" });
      return value;
    };
    assert.equal(await from(".status-network", ".status-network-menu"), "4px");
    assert.equal(await from(".account-trigger", ".account-menu"), "4px");
    assert.equal(await from(".project-more-button", ".project-action-menu"), "-4px");
    const from4 = (node) => getComputedStyle(node).getPropertyValue("--popover-from").trim();
    // Near the lower edge a project's menu and a row's question come from below.
    const whole = page.viewportSize(), more = page.locator(".project-more-button").first(), place = await more.boundingBox();
    await page.setViewportSize({ width: whole.width, height: Math.round(place.y + place.height + 60) });
    await more.click();
    assert.equal(await page.locator(".project-action-menu").evaluate(from4), "4px", "a project's menu above its button");
    await page.keyboard.press("Escape");
    await page.setViewportSize(whole);
    // A list without the room under its button opens above it.
    await page.keyboard.press("Control+,");
    const list = page.locator('.settings-page button[role="combobox"]').first();
    await list.click();
    assert.equal(await page.locator(".inline-select-list").evaluate(from4), "-4px", "a list under its button");
    await page.keyboard.press("Escape");
    const size = page.viewportSize(), button = await list.boundingBox();
    await page.setViewportSize({ width: size.width, height: Math.round(button.y + button.height + 40) });
    await list.click();
    assert.equal(await page.locator(".inline-select-list").evaluate(from4), "4px", "a list above its button");
    await page.keyboard.press("Escape");
    await page.setViewportSize(size);
    await page.keyboard.press("Escape");
    await page.locator(".settings-page").waitFor({ state: "detached" });
  });

  await check("a button's words are there with it", async () => {
    await page.locator(".status-network").click();
    await page.locator(".status-network-menu").getByRole("button", { name: "网络检查" }).click();
    const label = page.getByRole("dialog", { name: /网络与隔离检查/ }).locator(".action-button-label").first();
    await label.waitFor();
    assert.equal(await label.evaluate((node) => getComputedStyle(node).animationName), "none", "the words fade in with the dialog");
    await page.keyboard.press("Escape");
    await page.getByRole("dialog").waitFor({ state: "detached" });
  });

  await check("the plugin panel opened with the keyboard has no ring around it", async () => {
    await page.getByRole("button", { name: "插件", exact: true }).focus();
    await page.keyboard.press("Enter");
    await page.waitForFunction(() => document.activeElement?.id === "plugin-sidebar");
    assert.equal(await page.locator("#plugin-sidebar").evaluate((node) => getComputedStyle(node).outlineStyle), "none");
    await page.keyboard.press("Escape");
  });

  await check("settings opens in place, with no name over its title", async () => {
    await page.keyboard.press("Control+,");
    const settings = page.locator(".settings-page");
    await settings.waitFor();
    assert.equal(await settings.evaluate((node) => getComputedStyle(node).animationName), "none");
    await page.waitForTimeout(500);
    assert.equal(await page.locator(".icon-hint").evaluate((node) => node.hidden), true, "a name covers the title");
    await page.keyboard.press("Escape");
    await settings.waitFor({ state: "detached" });
  });
  await check("the middle button closes a page's tab", async () => {
    await page.locator(".sidebar-link", { hasText: "浏览器" }).first().click();
    const tabs = page.locator(".browser-tab-strip .browser-tab");
    await tabs.nth(2).waitFor();
    await tabs.nth(1).click({ button: "middle" });
    await page.waitForFunction(() => document.querySelectorAll(".browser-tab-strip .browser-tab:not(.leaving)").length === 2);
    assert.equal(state.tabs.some((tab) => tab.id === "web-2"), false);
    assert.equal(state.active, "web-1");
  });
  assert.deepEqual(errors, []);
} finally { await browser.close(); }

if (failures.length) { console.log(`${failures.length} failed`); process.exit(1); }
