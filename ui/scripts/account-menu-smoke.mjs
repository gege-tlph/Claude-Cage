// The avatar menu (account.jsx AccountMenu; user 12-14, mock B, 695d9f45):
// its items in their groups and order; 账户, 密码保险箱, 已归档会话, 设置 and
// 关于 open their settings sections; 外观 and 语言 switch in place with the
// menu open, and are saved; the line under the name names only a state to
// mind; the footer has no 设置 button of its own; the menu keeps within the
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
  // A plain account: the name alone, no 本地账户 under it.
  assert.equal(await trigger.locator(".account-trigger-name small").count(), 0, "a line under the name of a plain account");
  assert.equal((await trigger.innerText()).includes("本地账户"), false);
  assert.equal((await trigger.locator(".account-trigger-name").innerText()).trim(), "林间工作室");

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

// A trusted computer (no password): 受信任的本机 under the name; 设置账户密码 in
// place of 锁定, to 设置 › 账户.
({ browser, page, state, errors } = await createWorkbench({
  beforeNavigate: async (_page, fixture) => { fixture.account.trusted_local = true; },
}));
try {
  const trigger = accountMenuTrigger(page);
  assert.equal(await trigger.locator(".account-trigger-name small").innerText(), "受信任的本机");
  assert.equal((await trigger.innerText()).includes("本地账户"), false);
  const menu = await openAccountMenu(page);
  assert.deepEqual((await layout(menu)).at(-1), ["menuitem 设置账户密码", "menuitem 退出 Cage lite"]);
  assert.equal(await menu.getByRole("menuitem", { name: "锁定 Cage lite", exact: true }).count(), 0);
  await shot(page, "menu-trusted-light");
  await menu.getByRole("menuitem", { name: "设置账户密码", exact: true }).click();
  await current(page).filter({ hasText: "账户" }).waitFor();
  assert.deepEqual(errors, []);
} finally { await browser.close(); }

console.log(`PASS: avatar menu items and order, sections, 外观 and 语言 in place and saved, name line, no footer 设置, within the footer, 退出 only with the bridge (shots: ${output})`);
