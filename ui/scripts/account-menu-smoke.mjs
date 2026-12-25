// The avatar menu (account.jsx AccountMenu; mock B, 695d9f45):
// its items in their groups and order; 账户, 密码保险箱, 已归档会话, 设置 and
// 关于 open their settings sections; 外观 and 语言 switch in place with the
// menu open, and are saved; the words after the name are only a state to
// mind; the row is one line in the links' columns, a long name cut within it;
// the footer has no 设置 button of its own; the menu keeps within the
// footer's edges; 退出 Cage lite only with the native bridge, quitting
// through cageWorkbenchAction("quit").
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { smokeCaptureDirectory } from "./smoke-captures.mjs";
import { accountMenuSettings, accountMenuTrigger, createWorkbench, openAccountMenu } from "./workbench-fixture.mjs";

const output = await smokeCaptureDirectory("account-menu");
const en = JSON.parse(await readFile(new URL("../src/locales/en.json", import.meta.url), "utf8"));
const waitUntil = async (check, message) => {
  for (let i = 0; i < 100 && !(await check()); i++) await new Promise((resolve) => setTimeout(resolve, 50));
  assert.ok(await check(), message);
};
// Each item by group (the dividers part them): a button's name, its shortcut
// left out; a choice row's label and its choices, with which one is checked.
const layout = (menu) => menu.evaluate((root) => {
  const groups = [[]];
  for (const child of root.children) {
    if (child.classList.contains("account-menu-divider")) { groups.push([]); continue; }
    if (child.classList.contains("account-menu-choice")) {
      const choices = [...child.querySelectorAll('[role="menuitemradio"]')].map((radio) =>
        `${radio.getAttribute("aria-label") || radio.textContent.trim()}${radio.getAttribute("aria-checked") === "true" ? "*" : ""}`);
      groups.at(-1).push(`${child.querySelector(":scope > span").textContent}: ${choices.join(" ")}`);
      continue;
    }
    const own = [...child.childNodes].filter((node) => node.nodeName !== "SMALL").map((node) => node.textContent).join("").trim();
    groups.at(-1).push(`${child.getAttribute("role")} ${own}`);
  }
  return groups;
});
const current = (page, nav = "设置分组") => page.getByRole("navigation", { name: nav, exact: true }).locator('[aria-current="page"]');
const checked = (menu, name) => menu.getByRole("menuitemradio", { name, exact: true }).getAttribute("aria-checked");
const shot = async (page, name) => {
  await page.waitForFunction(() => document.getAnimations().every((a) => a.playState !== "running" || a.effect?.getComputedTiming().iterations === Infinity));
  await page.screenshot({ path: join(output, name + ".png") });
};

// A local account in the app's window (the native bridge is there).
const quits = [];
let { browser, page, state, errors } = await createWorkbench({
  nativeRequest: async (body) => { if (body?.action === "quitNow") quits.push(body); return null; },
});
try {
  await page.emulateMedia({ colorScheme: "light" });
  const trigger = accountMenuTrigger(page);
  const footer = page.locator(".sidebar-footer-actions");
  // Only the avatar in the footer: no 设置 button, no gear.
  assert.equal(await footer.getByRole("button", { name: /^设置/ }).count(), 0, "the footer still has a 设置 button");
  assert.equal(await footer.locator("svg.lucide-settings").count(), 0, "the footer still has a gear");
  assert.deepEqual(await footer.getByRole("button").evaluateAll((all) => all.map((b) => b.className)), ["account-trigger"]);
  // A plain account: the name alone, no 本地账户 after it.
  assert.equal(await trigger.locator(".account-trigger-name small").count(), 0, "words after the name of a plain account");
  assert.equal((await trigger.innerText()).includes("本地账户"), false);
  assert.equal((await trigger.locator(".account-trigger-name").innerText()).trim(), "林间工作室");
  // Lower than a link, the avatar and the name in the links' columns.
  const link = page.locator(".sidebar-navigation .sidebar-link").first();
  const place = async (locator) => { const b = await locator.boundingBox(); return { ...b, center: b.x + b.width / 2 }; };
  const textLeft = (locator) => locator.evaluate((el) => { const range = document.createRange(); range.selectNodeContents(el); return Math.min(...[...range.getClientRects()].filter((r) => r.width).map((r) => r.left)); });
  const name = trigger.locator(".account-trigger-name strong");
  assert.ok((await place(trigger)).height < (await place(link)).height, "the account row is not lower than a link");
  assert.ok(Math.abs((await place(trigger.locator(".account-avatar"))).center - (await place(link.locator("svg").first())).center) <= 1, "the avatar is not under the links' icons");
  const linkText = await link.evaluate((el) => { const range = document.createRange(); const text = document.createTreeWalker(el, NodeFilter.SHOW_TEXT).nextNode(); range.selectNodeContents(text); return range.getBoundingClientRect().left; });
  assert.ok(Math.abs(await textLeft(name) - linkText) <= 1, "the name is not under the links' text");

  // Quiet as the list above it: no line over the row, the name in the muted
  // colour, and no dot while the network is open; a closed network has one.
  assert.equal(await page.locator(".sidebar-bottom").evaluate((el) => getComputedStyle(el).borderTopWidth), "0px", "a line above the account row");
  assert.equal(await name.evaluate((el) => {
    const probe = Object.assign(document.createElement("i"), { style: "color: var(--muted)" });
    el.after(probe);
    const same = getComputedStyle(el).color === getComputedStyle(probe).color;
    probe.remove();
    return same;
  }), true, "the name is not muted");
  const dot = (mode) => trigger.locator(".account-status-dot").evaluate((el, mode) => {
    const before = el.className, transition = el.style.transition;
    el.style.transition = "none";
    el.className = `status-dot ${mode} account-status-dot`;
    const { opacity, backgroundColor } = getComputedStyle(el);
    el.className = before;
    el.style.transition = transition;
    return { opacity, backgroundColor };
  }, mode);
  assert.equal((await dot("open")).opacity, "0", "a dot while the network is open");
  const [closed, stopped] = [await dot("closed"), await dot("stopped")];
  assert.deepEqual([closed.opacity, stopped.opacity], ["1", "1"], "no dot for a state to mind");
  assert.notEqual(closed.backgroundColor, stopped.backgroundColor, "a closed network looks like a stopped environment");

  // The avatar and the name, no arrow.
  assert.equal(await trigger.locator("svg").count(), 0, "an arrow in the account row");

  // The items, their groups and order.
  let menu = await openAccountMenu(page);
  assert.deepEqual(await layout(menu), [
    ["menuitem 账户", "menuitem 密码保险箱", "menuitem 已归档会话"],
    ["外观: 浅色 深色 跟随系统*", "语言: 中文* EN"],
    ["menuitem 设置", "menuitem 关于 Cage lite"],
    ["menuitem 锁定 Cage lite", "menuitem 退出 Cage lite"],
  ]);
  assert.match(await menu.getByRole("menuitem", { name: accountMenuSettings() }).locator("small").innerText(), /^(⌘|Ctrl\+),$/);
  assert.equal(await menu.getByRole("group", { name: "外观", exact: true }).count(), 1);
  assert.equal(await menu.getByRole("group", { name: "界面语言", exact: true }).count(), 1);
  // Within the footer's left and right edges, above the avatar, on top.
  const box = await menu.boundingBox(), edges = await footer.boundingBox(), row = await trigger.boundingBox();
  assert.ok(box.x >= edges.x - 0.5 && box.x + box.width <= edges.x + edges.width + 0.5, `menu ${JSON.stringify(box)} past the footer ${JSON.stringify(edges)}`);
  assert.ok(box.y >= 0 && box.y + box.height <= row.y, "menu not above the avatar row");
  assert.equal(await menu.evaluate((el) => { const r = el.getBoundingClientRect(); return el.contains(document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2)); }), true);
  await page.keyboard.press("Escape");
  await menu.waitFor({ state: "detached" });

  // Each entry opens its settings section; the menu closes.
  for (const [item, section] of [[ "账户", "账户" ], [ "密码保险箱", "密码保险箱" ], [ "已归档会话", "已归档会话" ], [ accountMenuSettings(), "通用" ], [ "关于 Cage lite", "关于" ]]) {
    menu = await openAccountMenu(page);
    await menu.getByRole("menuitem", { name: item, exact: typeof item === "string" }).click();
    await menu.waitFor({ state: "detached" });
    await current(page).filter({ hasText: section }).waitFor();
    assert.equal((await current(page).innerText()).trim(), section, `${item} opened ${await current(page).innerText()}`);
    await page.getByRole("button", { name: "返回", exact: true }).click();
    await page.getByRole("navigation", { name: "设置分组", exact: true }).waitFor({ state: "hidden" });
  }
  // Ctrl+, still opens 设置 › 通用.
  await page.keyboard.press("Control+,");
  await current(page).filter({ hasText: "通用" }).waitFor();
  await page.getByRole("button", { name: "返回", exact: true }).click();
  await page.getByRole("navigation", { name: "设置分组", exact: true }).waitFor({ state: "hidden" });

  // 外观 switches in place: the page's theme, the checked one, the menu open; saved.
  const theme = () => page.evaluate(() => document.documentElement.dataset.theme);
  const appearanceSaves = () => state.requests.filter((r) => r.path === "/appearance" && r.method === "POST").map((r) => r.body.mode);
  menu = await openAccountMenu(page);
  assert.equal(await theme(), "light");
  await menu.getByRole("menuitemradio", { name: "深色", exact: true }).click();
  await page.waitForFunction(() => document.documentElement.dataset.theme === "dark");
  assert.ok(await menu.isVisible(), "the menu closed on 深色");
  assert.deepEqual([await checked(menu, "浅色"), await checked(menu, "深色"), await checked(menu, "跟随系统")], ["false", "true", "false"]);
  await waitUntil(() => state.appearance.mode === "dark", "深色 was not saved");
  assert.deepEqual(appearanceSaves(), ["dark"]);
  await shot(page, "menu-dark");
  await menu.getByRole("menuitemradio", { name: "浅色", exact: true }).click();
  await page.waitForFunction(() => document.documentElement.dataset.theme === "light");
  assert.ok(await menu.isVisible(), "the menu closed on 浅色");
  assert.deepEqual([await checked(menu, "浅色"), await checked(menu, "深色"), await checked(menu, "跟随系统")], ["true", "false", "false"]);
  await waitUntil(() => state.appearance.mode === "light", "浅色 was not saved");
  await shot(page, "menu-light");
  // The checked one again: nothing to save.
  await menu.getByRole("menuitemradio", { name: "浅色", exact: true }).click();
  // 跟随系统 follows the system's scheme.
  await page.emulateMedia({ colorScheme: "dark" });
  assert.equal(await theme(), "light", "浅色 followed the system");
  await menu.getByRole("menuitemradio", { name: "跟随系统", exact: true }).click();
  await page.waitForFunction(() => document.documentElement.dataset.theme === "dark");
  await waitUntil(() => state.appearance.mode === "system", "跟随系统 was not saved");
  await page.emulateMedia({ colorScheme: "light" });
  await page.waitForFunction(() => document.documentElement.dataset.theme === "light");
  assert.ok(await menu.isVisible(), "the menu closed on 跟随系统");
  assert.deepEqual(appearanceSaves(), ["dark", "light", "system"]);
  // Saved: after a reload the menu shows 深色 and the page is dark.
  await menu.getByRole("menuitemradio", { name: "深色", exact: true }).click();
  await waitUntil(() => state.appearance.mode === "dark", "深色 was not saved");
  await page.reload();
  await page.waitForFunction(() => document.documentElement.dataset.theme === "dark");
  menu = await openAccountMenu(page);
  assert.equal(await checked(menu, "深色"), "true");
  await menu.getByRole("menuitemradio", { name: "跟随系统", exact: true }).click();
  await waitUntil(() => state.appearance.mode === "system", "跟随系统 was not saved");

  // 语言 EN: the whole UI in English, the menu open; saved; 中文 back.
  const languageSaves = () => state.requests.filter((r) => r.path === "/client/language" && r.method === "POST").map((r) => r.body.language);
  await menu.getByRole("menuitemradio", { name: "EN", exact: true }).click();
  await page.waitForFunction(() => document.documentElement.lang === "en");
  await waitUntil(() => state.language.language === "en", "EN was not saved");
  assert.deepEqual(languageSaves(), ["en"]);
  menu = page.getByRole("menu", { name: en["本地账户菜单"], exact: true });
  assert.ok(await menu.isVisible(), "the menu closed on EN");
  assert.deepEqual(await layout(menu), [
    [`menuitem ${en["账户"]}`, `menuitem ${en["密码保险箱"]}`, `menuitem ${en["已归档会话"]}`],
    [`${en["外观"]}: ${en["浅色"]} ${en["深色"]} ${en["跟随系统"]}*`, `${en["语言"]}: 中文 EN*`],
    [`menuitem ${en["设置"]}`, `menuitem ${en["关于 Cage lite"]}`],
    [`menuitem ${en["锁定 Cage lite"]}`, `menuitem ${en["退出 Cage lite"]}`],
  ]);
  assert.equal(await accountMenuTrigger(page, { lang: "en" }).count(), 1);
  assert.equal(await page.getByRole("complementary", { name: en["项目与终端"], exact: true }).count(), 1, "the sidebar is not in English");
  await menu.getByRole("menuitem", { name: accountMenuSettings("en") }).click();
  await current(page, en["设置分组"]).filter({ hasText: en["通用"] }).waitFor();
  await page.getByRole("button", { name: en["返回"], exact: true }).click();
  menu = await openAccountMenu(page, { lang: "en" });
  await menu.getByRole("menuitemradio", { name: "中文", exact: true }).click();
  await page.waitForFunction(() => document.documentElement.lang === "zh-CN");
  await waitUntil(() => state.language.language === "zh-CN", "中文 was not saved");
  assert.deepEqual(languageSaves(), ["en", "zh-CN"]);
  menu = page.getByRole("menu", { name: "本地账户菜单", exact: true });
  assert.ok(await menu.isVisible(), "the menu closed on 中文");
  assert.equal(await checked(menu, "中文"), "true");
  assert.equal(await menu.getByRole("menuitem", { name: "账户", exact: true }).count(), 1);
  await page.keyboard.press("Escape");
  await menu.waitFor({ state: "detached" });

  // 退出 Cage lite goes the tray's way, cageWorkbenchAction("quit"): with the
  // environment stopped it quits at once.
  const spyQuit = () => page.evaluate(() => {
    const action = window.cageWorkbenchAction;
    window.quitCommands = [];
    window.cageWorkbenchAction = (command) => { window.quitCommands.push(command); return action(command); };
  });
  menu = await openAccountMenu(page);
  await spyQuit();
  await menu.getByRole("menuitem", { name: "退出 Cage lite", exact: true }).click();
  await menu.waitFor({ state: "detached" });
  await waitUntil(() => quits.length === 1, "退出 Cage lite did not quit");
  assert.deepEqual(await page.evaluate(() => window.quitCommands), ["quit"]);
  // With the environment running it asks first, as the tray's 退出 does.
  // (Quitting ended the session, account/suspend: a new start, unlocked.)
  Object.assign(state.status, { ready: true, vm_running: true });
  state.account.unlocked = true;
  await page.reload();
  menu = await openAccountMenu(page);
  await spyQuit();
  await menu.getByRole("menuitem", { name: "退出 Cage lite", exact: true }).click();
  const ask = page.getByRole("dialog", { name: "退出 Cage lite", exact: true });
  await ask.getByRole("button", { name: "停止环境并退出", exact: true }).waitFor();
  assert.deepEqual(await page.evaluate(() => window.quitCommands), ["quit"]);
  assert.equal(quits.length, 1, "quit with the environment running, without asking");
  await ask.getByRole("button", { name: "取消", exact: true }).click();
  await ask.waitFor({ state: "detached" });

  // 锁定 Cage lite locks.
  menu = await openAccountMenu(page);
  await menu.getByRole("menuitem", { name: "锁定 Cage lite", exact: true }).click();
  await page.getByRole("button", { name: "解锁 Cage lite", exact: true }).waitFor();
  assert.equal(state.account.unlocked, false);
  assert.deepEqual(errors, []);
} finally { await browser.close(); }

// A plain browser page, without the native bridge: no 退出 Cage lite.
({ browser, page, state, errors } = await createWorkbench({ nativeBridge: false }));
try {
  assert.equal(await page.evaluate(() => Boolean(window.webkit || window.cageNativeBridge)), false);
  const menu = await openAccountMenu(page);
  assert.deepEqual((await layout(menu)).at(-1), ["menuitem 锁定 Cage lite"]);
  assert.equal(await menu.getByRole("menuitem", { name: "退出 Cage lite", exact: true }).count(), 0);
  assert.deepEqual(errors, []);
} finally { await browser.close(); }

// A trusted computer (no password): 受信任的本机 after the name; 设置账户密码 in
// place of 锁定, to 设置 › 账户.
({ browser, page, state, errors } = await createWorkbench({
  beforeNavigate: async (_page, fixture) => { fixture.account.trusted_local = true; },
}));
try {
  const trigger = accountMenuTrigger(page);
  assert.equal(await trigger.locator(".account-trigger-name small").innerText(), "受信任的本机");
  assert.equal((await trigger.innerText()).includes("本地账户"), false);
  // On the name's line.
  const [own, state1] = [await trigger.locator("strong").boundingBox(), await trigger.locator("small").boundingBox()];
  assert.ok(state1.x >= own.x + own.width && state1.y < own.y + own.height && state1.y + state1.height > own.y, "受信任的本机 is not on the name's line");
  const menu = await openAccountMenu(page);
  assert.deepEqual((await layout(menu)).at(-1), ["menuitem 设置账户密码", "menuitem 退出 Cage lite"]);
  assert.equal(await menu.getByRole("menuitem", { name: "锁定 Cage lite", exact: true }).count(), 0);
  await shot(page, "menu-trusted-light");
  await menu.getByRole("menuitem", { name: "设置账户密码", exact: true }).click();
  await current(page).filter({ hasText: "账户" }).waitFor();
  assert.deepEqual(errors, []);
} finally { await browser.close(); }

// A long name with a state and an update: all within the footer, the name cut,
// the state whole, the update's disc 24px in a row that keeps its height.
const update = { phase: "available", currentVersion: "0.3.3", latestVersion: "0.3.4" };
({ browser, page, state, errors } = await createWorkbench({
  nativeRequest: async (body) => (body?.action === "appUpdate" ? update : null),
  beforeNavigate: async (_page, fixture) => { Object.assign(fixture.account, { trusted_local: true, username: "a-very-long-account-name-that-does-not-fit" }); },
}));
try {
  await page.evaluate((detail) => window.dispatchEvent(new CustomEvent("cage-app-update", { detail })), update);
  const footer = page.locator(".sidebar-footer-actions"), trigger = accountMenuTrigger(page), disc = footer.locator(".app-update-button");
  await disc.waitFor();
  const [bottom, row, round, avatar] = await Promise.all([page.locator(".sidebar-bottom"), trigger, disc, trigger.locator(".account-avatar")].map((item) => item.boundingBox()));
  assert.ok(row.x + row.width <= round.x && round.x + round.width <= bottom.x + bottom.width, "the long name pushes the update out of the sidebar");
  assert.deepEqual([round.width, round.height, avatar.width, row.height], [24, 24, 18, 32], "the update's disc, the avatar or the row changed size");
  const cut = (selector) => trigger.locator(selector).evaluate((el) => el.scrollWidth > el.clientWidth);
  assert.deepEqual([await cut("strong"), await cut("small")], [true, false], "the name is to be cut, the state is not");
  await shot(page, "row-long-name");
  assert.deepEqual(errors, []);
} finally { await browser.close(); }

console.log(`PASS: avatar menu items and order, sections, 外观 and 语言 in place and saved, one-line row, long name, no footer 设置, within the footer, 退出 only with the bridge (shots: ${output})`);
