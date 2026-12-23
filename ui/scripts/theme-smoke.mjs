import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chooseInline, createWorkbench, openSettings } from "./workbench-fixture.mjs";
import {
  themeDocument,
  parseThemeDocument,
  sameTheme,
} from "../src/appearance-state.mjs";
const output = fileURLToPath(
  new URL("../../docs/test-reports/2026-11-02-themes/", import.meta.url),
);
await fs.mkdir(output, { recursive: true });
let imported = "",
  exported,
  cancelExport = false;
const { browser, page, state, errors } = await createWorkbench({
  // A holiday tints the colours checked here (holiday-egg-smoke.mjs).
  beforeNavigate: (page, state) => { state.appearance.holidayTheme = false; },
  nativeRequest: (body) => {
    if (body.action === "importTheme") return imported;
    if (body.action === "exportTheme") {
      exported = body;
      return !cancelExport;
    }
    return true;
  },
});
const checks = [];
const open = async () => {
  await openSettings(page);
  await page.getByRole("button", { name: "外观", exact: true }).click();
  await page.getByRole("heading", { name: "外观", exact: true }).waitFor();
  await page.locator(".appearance-fields").evaluate((el) => {
    if (el.disabled) throw new Error("appearance still loading");
  });
};
// The page no longer says 更改自动保存: wait for a new save to be sent and done.
let savesSeen = 0;
const saved = async () => {
  const saves = () => state.requests.filter((r) => r.path === "/appearance" && r.method === "POST").length;
  for (let waited = 0; saves() <= savesSeen; waited += 50) {
    if (waited > 10000) throw new Error("no appearance save was sent");
    await page.waitForTimeout(50);
  }
  savesSeen = saves();
  await page.waitForFunction(() => !/未保存/.test(document.querySelector(".appearance-save-state")?.textContent || ""));
};
const edit = async (label, value) => {
  const input = page.getByLabel(label, { exact: true });
  await input.fill(value);
  await input.press("Enter");
  await saved();
};
const light = () => page.getByRole("region", { name: "浅色主题", exact: true });
const editor = () => page.getByRole("dialog", { name: "自定义浅色主题", exact: true });
const library = () => page.getByRole("region", { name: "我的主题", exact: true });
const customize = async (group) => {
  // Where it sits in the page, not on screen: the click may scroll.
  const place = () => library().evaluate((el) => [el.offsetTop, el.offsetHeight]);
  const before = await place();
  await light().getByRole("button", { name: "自定义…", exact: true }).click();
  await editor().waitFor();
  // The dialog floats: 我的主题 stays where it was.
  assert.deepEqual(await place(), before);
  if (group) await editor().getByRole("tab", { name: group, exact: true }).click();
};
const done = async () => {
  await editor().getByRole("button", { name: "完成", exact: true }).click();
  await editor().waitFor({ state: "detached" });
};
const color = (key) =>
  page.evaluate(
    (key) => getComputedStyle(document.documentElement).getPropertyValue(key),
    key,
  );
const shot = async (name) => {
  await page.screenshot({
    path: output + name + ".png",
    animations: "disabled",
  });
};
try {
  await page.emulateMedia({ colorScheme: "light" });
  await open();
  await shot("themes-light");
  await edit("浅色主题的背景", "#fdf6e3");
  await customize("界面与层级");
  await edit("浅色主题的面板背景", "#e8dec3");
  assert.equal(await color("--chrome"), "#e8dec3");
  await editor().getByRole("tab", { name: "界面与层级", exact: true }).press("ArrowDown");
  assert.equal(
    await editor().getByRole("tab", { name: "按钮与交互", exact: true }).getAttribute("aria-selected"),
    "true",
  );
  await edit("浅色主题的主按钮背景", "#426b52");
  await edit("浅色主题的主按钮文字", "#ffffff");
  assert.equal(await color("--button"), "#426b52");
  await editor().getByRole("tab", { name: "终端", exact: true }).click();
  await edit("浅色主题的终端背景", "#101820");
  await editor().getByRole("tab", { name: "终端 ANSI 配色", exact: true }).click();
  await edit("浅色主题的终端红色", "#f08080");
  await shot("themes-colors");
  await editor().getByRole("tab", { name: "界面与层级", exact: true }).click();
  const originalChrome = state.appearance.lightTheme.colors.chrome;
  await page.getByLabel("浅色主题的面板背景", { exact: true }).fill("#oops");
  await page.getByLabel("浅色主题的面板背景", { exact: true }).press("Tab");
  assert.equal(state.appearance.lightTheme.colors.chrome, originalChrome);
  // Escape closes the dialog, the unfinished value is dropped.
  await page.getByLabel("浅色主题的面板背景", { exact: true }).press("Escape");
  await editor().waitFor({ state: "detached" });
  assert.equal(state.appearance.lightTheme.colors.chrome, originalChrome);
  await customize();
  checks.push("自定义弹窗：分组切换、即时生效、终端和 ANSI 独立覆盖、无效 HEX 不提交、Esc 关闭、我的主题位置不变");
  // The head drags the dialog: it stays inside the window, a
  // double-click on the head puts it back, the close button still closes.
  {
    const head = editor().locator(".modal-head");
    const box = () => editor().boundingBox();
    // Measured after the opening animation, which scales it.
    await editor().evaluate((el) => Promise.all(el.getAnimations().map((a) => a.finished)));
    const from = await box();
    const grip = await head.boundingBox();
    const gx = grip.x + 60, gy = grip.y + grip.height / 2;
    await page.mouse.move(gx, gy);
    await page.mouse.down();
    await page.mouse.move(gx - 300, gy + 40, { steps: 6 });
    await page.mouse.up();
    const moved = await box();
    assert.ok(Math.abs(moved.x - (from.x - 300)) <= 1 && Math.abs(moved.y - (from.y + 40)) <= 1, JSON.stringify([from, moved]));
    await page.mouse.move(gx - 300, gy + 40);
    await page.mouse.down();
    await page.mouse.move(-500, 5000, { steps: 6 });
    await page.mouse.up();
    const kept = await box();
    const view = page.viewportSize();
    assert.ok(kept.x >= 7 && kept.y + kept.height <= view.height - 7, JSON.stringify(kept));
    await head.dblclick({ position: { x: 60, y: grip.height / 2 } });
    const back = await box();
    assert.ok(Math.abs(back.x - from.x) <= 1 && Math.abs(back.y - from.y) <= 1, JSON.stringify([from, back]));
    await editor().waitFor();
  }
  checks.push("自定义弹窗：按住标题栏可拖动，不出窗口，双击标题栏归位");
  // Escape in the name field only leaves naming: the dialog stays, the
  // focus returns to 另存为我的主题.
  await editor().getByRole("button", { name: "另存为我的主题", exact: true }).click();
  await editor().getByLabel("主题名称", { exact: true }).fill("半成品");
  await editor().getByLabel("主题名称", { exact: true }).press("Escape");
  await editor().getByLabel("主题名称", { exact: true }).waitFor({ state: "detached" });
  assert.equal(await editor().count(), 1, "Escape in the name field closed the dialog");
  // The button comes back with the footer; the focus follows on the next frame.
  await page.waitForFunction(() => document.activeElement?.textContent === "另存为我的主题", null, { timeout: 2000 })
    .catch(async () => assert.fail(`the focus is on ${await page.evaluate(() => document.activeElement?.outerHTML.slice(0, 80))}, not on 另存为我的主题`));
  assert.equal(state.appearance.customThemes.length, 0);
  checks.push("命名框 Esc 只取消命名，弹窗保留，焦点回到另存为");
  await editor().getByRole("button", { name: "另存为我的主题", exact: true }).click();
  await editor().getByLabel("主题名称", { exact: true }).fill("森林日光");
  await editor().getByRole("button", { name: "保存", exact: true }).click();
  await editor().getByRole("status").filter({ hasText: "主题已保存" }).waitFor();
  assert.equal(state.appearance.customThemes.length, 1);
  assert.equal(state.appearance.customThemes[0].name, "森林日光");
  await done();
  const savedTheme = structuredClone(state.appearance.customThemes[0]);
  await edit("浅色主题的背景", "#eeeeee");
  await page
    .getByRole("button", { name: "恢复已保存配色", exact: true })
    .click();
  await saved();
  assert.equal(state.appearance.lightTheme.surface, "#fdf6e3");
  await page.getByRole("button", { name: "导出主题", exact: true }).click();
  await page.getByRole("status").filter({ hasText: "主题已导出" }).waitFor();
  assert.ok(sameTheme(parseThemeDocument(exported.text), savedTheme));
  assert.equal(exported.filename, "森林日光.cage-theme.json");
  cancelExport = true;
  await page.getByRole("button", { name: "导出主题", exact: true }).click();
  await page.waitForFunction(
    () =>
      !Array.from(document.querySelectorAll("button")).find(
        (button) => button.textContent === "导出主题",
      )?.disabled,
  );
  assert.equal(
    await page.getByRole("status").filter({ hasText: "主题已导出" }).count(),
    0,
  );
  cancelExport = false;
  const original = JSON.stringify(state.appearance);
  imported = "";
  await page.getByRole("button", { name: "导入主题", exact: true }).click();
  assert.equal(JSON.stringify(state.appearance), original);
  imported = '{"format":"cage-theme","version":2}';
  await page.getByRole("button", { name: "导入主题", exact: true }).click();
  await page
    .getByRole("alert")
    .filter({ hasText: "不支持的主题格式或版本" })
    .waitFor();
  assert.equal(JSON.stringify(state.appearance), original);
  imported = exported.text;
  await page.getByRole("button", { name: "导入主题", exact: true }).click();
  await page
    .getByRole("status")
    .filter({ hasText: "主题已导入并应用" })
    .waitFor();
  assert.equal(state.appearance.customThemes.length, 2);
  assert.ok(sameTheme(state.appearance, savedTheme));
  checks.push(
    "命名保存、切换还原、原生导出内容、同名导入不覆盖、取消和无效文件保留设置",
  );
  const second = state.appearance.customThemes[1];
  await edit("浅色主题的背景", "#f5efdd");
  await page.getByLabel("主题名称", { exact: true }).fill("森林日光 II");
  await page.getByRole("button", { name: "更新此主题", exact: true }).click();
  await page.getByRole("status").filter({ hasText: "主题已保存" }).waitFor();
  assert.equal(state.appearance.customThemes[1].id, second.id);
  assert.equal(state.appearance.customThemes[1].name, "森林日光 II");
  assert.equal(state.appearance.customThemes[0].name, "森林日光");
  state.failAppearance = true;
  await page.getByLabel("浅色主题的背景", { exact: true }).fill("#fafafa");
  await page.getByLabel("浅色主题的背景", { exact: true }).press("Enter");
  await page
    .getByRole("alert")
    .filter({ hasText: "外观设置未能保存" })
    .waitFor();
  assert.equal(await color("--paper"), "#fafafa");
  assert.equal(state.appearance.lightTheme.surface, "#f5efdd");
  state.failAppearance = false;
  await page.getByRole("button", { name: "重试保存", exact: true }).click();
  await saved();
  await page.reload();
  await open();
  assert.equal(state.appearance.customThemes.length, 2);
  assert.equal(
    await page.getByLabel("浅色主题的背景", { exact: true }).inputValue(),
    "#fafafa",
  );
  await chooseInline(page
    .getByLabel("已保存的主题", { exact: true }), second.id);
  await saved();
  assert.equal(
    await page.getByLabel("浅色主题的背景", { exact: true }).inputValue(),
    "#f5efdd",
  );
  page.once("dialog", (dialog) => dialog.dismiss());
  await page.getByRole("button", { name: "删除", exact: true }).click();
  assert.equal(state.appearance.customThemes.length, 2);
  page.once("dialog", (dialog) => dialog.accept());
  await page.getByRole("button", { name: "删除", exact: true }).click();
  await saved();
  assert.equal(state.appearance.customThemes.length, 1);
  assert.equal(state.appearance.lightTheme.surface, "#f5efdd");
  checks.push(
    "更新主题、失败保留预览并重试、刷新读回、删除确认和保留当前配色",
  );
  // Exercise the actual browser file input and download fallback as well.
  await page.evaluate(() => {
    delete window.webkit;
  });
  const downloadEvent = page.waitForEvent("download");
  await page.getByRole("button", { name: "导出主题", exact: true }).click();
  const download = await downloadEvent;
  const path = output + "browser-export.cage-theme.json";
  await download.saveAs(path);
  const data = parseThemeDocument(await fs.readFile(path, "utf8"));
  assert.ok(sameTheme(data, state.appearance));
  await page.getByLabel("选择主题文件", { exact: true }).setInputFiles(path);
  await page
    .getByRole("status")
    .filter({ hasText: "主题已导入并应用" })
    .waitFor();
  assert.equal(state.appearance.customThemes.length, 2);
  await page.getByRole("button", { name: "深色", exact: true }).click();
  await saved();
  await page.locator(".settings-content").evaluate((el) => el.scrollTo(0, 0));
  await shot("themes-dark");
  await page.setViewportSize({ width: 820, height: 558 });
  await shot("themes-minimum");
  assert.equal(
    await page.evaluate(
      () => document.documentElement.scrollWidth > innerWidth,
    ),
    false,
  );
  await customize("界面与层级");
  const row = page.getByLabel("浅色主题的面板背景", { exact: true });
  await row.scrollIntoViewIfNeeded();
  await shot("themes-minimum-colors");
  const bounds = await row.boundingBox();
  assert.ok(bounds.x + bounds.width <= 820);
  const box = await editor().boundingBox();
  assert.ok(box.x >= 0 && box.x + box.width <= 820 && box.y + box.height <= 558);
  await page.keyboard.press("Escape");
  await editor().waitFor({ state: "detached" });
  await page.getByRole("button", { name: "浅色", exact: true }).click();
  await saved();
  await page.getByRole("button", { name: "返回", exact: true }).click();
  await page
    .getByRole("button", { name: "启动环境", exact: true })
    .click();
  await page
    .getByRole("button", { name: "新建终端", exact: true })
    .first()
    .click();
  await page.getByRole("menuitem", { name: "普通终端", exact: true }).click();
  await page.getByRole("tab", { name: "终端 1", exact: true }).waitFor();
  await page.waitForFunction(() =>
    [...document.querySelectorAll(".xterm-scrollable-element")].some(
      (el) => getComputedStyle(el).backgroundColor === "rgb(16, 24, 32)",
    ),
  );
  await shot("themes-terminal");
  const connections = state.terminalConnections;
  await open();
  await customize("终端");
  await edit("浅色主题的终端背景", "#202830");
  await done();
  await page.getByRole("button", { name: "返回", exact: true }).click();
  await page.waitForFunction(() =>
    [...document.querySelectorAll(".xterm-scrollable-element")].some(
      (el) => getComputedStyle(el).backgroundColor === "rgb(32, 40, 48)",
    ),
  );
  assert.equal(state.terminalConnections, connections);
  await open();
  await customize();
  await editor().getByRole("button", { name: "恢复默认", exact: true }).click();
  await saved();
  assert.deepEqual(state.appearance.lightTheme.colors, {});
  assert.deepEqual(state.appearance.lightTheme.terminal, {});
  assert.equal(
    await editor().getByRole("button", { name: "恢复默认", exact: true }).isDisabled(),
    true,
  );
  await done();
  checks.push("恢复默认清空元素色与终端色，Esc 与「完成」关闭弹窗");
  checks.push(
    "浏览器文件上传与下载往返、浅深色与 820px 无溢出、已有终端实时改色且不重连",
  );
  assert.deepEqual(errors, []);
  assert.ok(
    !state.requests.some(
      (request) => request.path === "/settings" && request.method === "POST",
    ),
  );
  await fs.writeFile(
    output + "result.json",
    JSON.stringify(
      {
        passed: true,
        checks,
        scope: "真实前端与 xterm，隔离控制接口；Go 写盘与原生编译另验",
      },
      null,
      2,
    ),
  );
  console.log(JSON.stringify({ passed: true, checks }));
} finally {
  await browser.close();
}
