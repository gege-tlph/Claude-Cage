import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { createWorkbench } from "./workbench-fixture.mjs";

// Browser tab menu: 关闭其他标签 / 关闭左侧标签 / 关闭右侧标签.
// Greyed when there is nothing to close; pinned tabs and the tab the menu is
// on stay; editors in the batch get one save confirm; then 已关闭 N 个标签
// with 恢复, which opens the same pages again.
const output = process.env.CAGE_TEST_CAPTURE || "/tmp/cage-browser-tab-batch-close";
const { browser, page, state, errors } = await createWorkbench({ url: process.env.CAGE_UI_URL || "http://127.0.0.1:5217" });
page.setDefaultTimeout(10000);
try {
  await page.addInitScript(() => {
    window.EventSource = class extends EventTarget {
      constructor() { super(); window.batchBrowserEvents = this; queueMicrotask(() => this.onopen?.()); }
      close() {}
    };
  });
  state.status.ready = state.status.vm_running = true;
  state.tabs = ["一", "二", "三", "四", "五"].map((name, index) =>
    ({ id: `page-${index + 1}`, title: `网页${name}`, kind: "web", url: `https://example.test/${index + 1}` }));
  state.active = "page-3";
  await page.reload();
  const send = () => page.evaluate(snapshot => window.batchBrowserEvents.onmessage({ data: JSON.stringify(snapshot) }),
    { tabs: state.tabs, active: state.active });
  page.on("response", response => {
    if (/\/api\/browser\/(new|editor)$/.test(new URL(response.url()).pathname)) send().catch(() => {});
  });
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  const bar = page.locator(".browser-tab-bar");
  const tab = name => bar.getByRole("tab", { name, exact: true });
  const titles = () => bar.getByRole("tab").allInnerTexts().then(list => list.map(text => text.trim()));
  await tab("网页三").waitFor();
  const menu = page.getByRole("menu", { name: "标签操作", exact: true });
  const openMenu = async name => { await tab(name).click({ button: "right" }); await menu.waitFor(); };
  const item = name => menu.getByRole("menuitem", { name, exact: true });

  // Pin 网页一: batch closes never take it.
  await openMenu("网页一");
  await item("置顶标签").click();
  await openMenu("网页三");
  assert.equal(await item("关闭左侧标签").isEnabled(), true);
  assert.equal(await item("关闭右侧标签").isEnabled(), true);
  await mkdir(output, { recursive: true });
  await page.waitForTimeout(300);
  await page.screenshot({ path: `${output}/menu.png` });
  await item("关闭右侧标签").click();
  await page.waitForFunction(() => document.querySelectorAll(".browser-tab-bar [role=tab]").length === 3);
  assert.deepEqual(await titles(), ["网页一", "网页二", "网页三"]);
  const notice = page.locator(".notice");
  await notice.getByText("已关闭 2 个标签").waitFor();
  assert.equal(await tab("网页三").getAttribute("aria-selected"), "true");

  // Left of 网页三 only 网页二 (网页一 is pinned); then nothing is left to close.
  await openMenu("网页三");
  await item("关闭左侧标签").click();
  await page.waitForFunction(() => document.querySelectorAll(".browser-tab-bar [role=tab]").length === 2);
  await openMenu("网页三");
  for (const name of ["关闭其他标签", "关闭左侧标签", "关闭右侧标签"])
    assert.equal(await item(name).isDisabled(), true, `${name} is greyed when nothing can close`);
  await page.waitForTimeout(300);
  await page.screenshot({ path: `${output}/menu-greyed.png` });
  await page.keyboard.press("Escape");
  await menu.waitFor({ state: "detached" });

  // 恢复 opens the closed page again.
  await notice.getByText("已关闭 1 个标签").waitFor();
  // The step back can be taken for ten seconds.
  await page.waitForTimeout(6000);
  await notice.screenshot({ path: `${output}/notice.png` });
  await notice.getByRole("button", { name: "恢复", exact: true }).click();
  await page.waitForFunction(() => document.querySelectorAll(".browser-tab-bar [role=tab]").length === 3);
  assert.ok(state.tabs.some(item => item.url === "https://example.test/2"), "恢复 reopened the page's address");

  // An editor in the batch: one confirm for all of them; 取消 closes nothing.
  state.tabs.push({ id: "editor-1", title: "文件编辑器", kind: "editor", workspace: state.settings.workspace, url: "http://127.0.0.1:18080/" });
  await send();
  await bar.getByRole("tab", { name: /^文件 · / }).waitFor();
  const before = (await titles()).length;
  await openMenu("网页三");
  await item("关闭其他标签").click();
  const dialog = page.getByRole("dialog");
  await dialog.waitFor();
  assert.match(await dialog.innerText(), /编辑器里未保存的修改将丢失/);
  await dialog.getByRole("button", { name: "取消", exact: true }).click();
  assert.equal((await titles()).length, before, "取消 closes nothing");
  await openMenu("网页三");
  await item("关闭其他标签").click();
  await dialog.getByRole("button", { name: "关闭标签", exact: true }).click();
  await page.waitForFunction(() => document.querySelectorAll(".browser-tab-bar [role=tab]").length === 2);
  assert.deepEqual(await titles(), ["网页一", "网页三"], "the pinned tab and the menu's tab stay");
  assert.equal(await page.getByRole("dialog").count(), 0, "one confirm for the whole batch");
  assert.deepEqual(errors, []);
  console.log("chromium: 关闭其他/左侧/右侧标签, greyed rows, pinned tab kept, one editor confirm, 恢复 reopens");
} finally { await browser.close(); }
