// Real DOM pointer interactions and real favorites persistence; browser/VM tabs
// use the existing isolated fixture and never touch the user's environment.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import { spawn } from "node:child_process";
import { fileURLToPath } from "node:url";
import { chooseInline, createWorkbench } from "./workbench-fixture.mjs";

const root = fileURLToPath(new URL("../../", import.meta.url));
const output = path.join(
  root,
  "docs/test-reports/2026-11-01-browser-tabs-favorites",
);
await fs.mkdir(output, { recursive: true });
const profile = await fs.mkdtemp(path.join(os.tmpdir(), "cage-favorites-qa-"));
await fs.writeFile(path.join(profile, "config.json"), "{}", { mode: 0o600 });
await fs.writeFile(
  path.join(profile, "workbench.json"),
  JSON.stringify({ workspace: path.join(profile, "workspace") }),
  { mode: 0o600 },
);
let service, origin, cookie, browser;
const checks = [];
async function stop() {
  if (!service || service.exitCode !== null) return;
  await new Promise((resolve) => {
    service.once("exit", resolve);
    service.kill("SIGTERM");
  });
}
async function start() {
  await fs.rm(path.join(profile, "control.json"), { force: true });
  service = spawn(path.join(root, "_output/bin/cage"), ["serve"], {
    env: {
      ...process.env,
      CLAUDE_CAGE_CONFIG: path.join(profile, "config.json"),
    },
    stdio: "ignore",
  });
  let control;
  for (let i = 0; i < 100; i++) {
    try {
      control = JSON.parse(
        await fs.readFile(path.join(profile, "control.json"), "utf8"),
      );
      break;
    } catch {
      await new Promise((resolve) => setTimeout(resolve, 100));
    }
  }
  assert.ok(control, "isolated control service did not start");
  origin = `http://localhost:${control.port}`;
  const launch = await fetch(origin + "/api/launch", {
    method: "POST",
    headers: { Origin: origin, "Content-Type": "application/json" },
    body: JSON.stringify({ token: control.token }),
  });
  const { url } = await launch.json();
  const session = await fetch(origin + "/api/session", {
    method: "POST",
    headers: { Origin: origin, "Content-Type": "application/json" },
    body: JSON.stringify({ token: new URL(url).hash.slice(1) }),
  });
  cookie = session.headers.get("set-cookie").split(";")[0];
  const headers = { Origin: origin, Cookie: cookie, "Content-Type": "application/json" };
  const account = await (await fetch(origin + "/api/account", { headers })).json();
  const password = "favorites-fixture-only";
  const unlocked = await fetch(origin + "/api/account/" + (account.exists ? "unlock" : "create"), {
    method: "POST", headers, body: JSON.stringify({ username: "收藏测试", password, confirm_password: password }),
  });
  assert.ok(unlocked.ok, "the isolated favorites fixture requires an unlocked local account");
}
try {
  await start();
  const fixture = await createWorkbench({
    favoritesRequest: async (request) => {
      const response = await fetch(origin + "/api/favorites", {
        method: request.method(),
        headers: {
          Origin: origin,
          Cookie: cookie,
          "Content-Type": "application/json",
        },
        body: request.postData() || undefined,
      });
      return {
        status: response.status,
        contentType: response.headers.get("content-type"),
        body: await response.text(),
      };
    },
  });
  browser = fixture.browser;
  const { page, state, errors } = fixture;
  const shot = (name) =>
    page.screenshot({
      path: path.join(output, name + ".png"),
      animations: "disabled",
    });
  const tabs = page.getByRole("tablist", { name: "浏览器标签页" });
  await page
    .getByRole("button", { name: "启动环境", exact: true })
    .click();
  await page.locator('.welcome[data-environment="ready"]')
    .waitFor();
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  await tabs.getByRole("tab").waitFor();
  await page.getByRole("button", { name: "新建网页", exact: true }).click();
  await page.waitForFunction(
    () => document.querySelectorAll('.browser-tabs [role="tab"]').length === 2,
  );
  // 新建网页 follows the last tab; 搜索标签页 stays at the bar's end.
  await page.waitForFunction(() =>
    [...document.querySelectorAll(".browser-tabs .browser-tab")].every(tab =>
      Math.abs(tab.getBoundingClientRect().width - parseFloat(tab.style.width)) < 1));
  const ends = await page.evaluate(() => {
    const tabs = [...document.querySelectorAll(".browser-tabs .browser-tab")];
    const last = tabs[tabs.length - 1].getBoundingClientRect();
    const add = document.querySelector(".browser-new-tab").getBoundingClientRect();
    const search = document.querySelector('.browser-all-tabs .icon-button').getBoundingClientRect();
    const bar = document.querySelector(".browser-tab-bar").getBoundingClientRect();
    return { addGap: add.left - last.right, searchToEnd: bar.right - search.right, addToSearch: search.left - add.right };
  });
  assert.ok(ends.addGap >= 0 && ends.addGap <= 8, `新建网页 right after the last tab: ${JSON.stringify(ends)}`);
  assert.ok(ends.searchToEnd <= 16, `搜索标签页 at the bar's end: ${JSON.stringify(ends)}`);
  assert.ok(ends.addToSearch > 100, `room between 新建网页 and 搜索标签页 with two tabs: ${JSON.stringify(ends)}`);
  await shot("few-tabs");
  for (let i = 3; i <= 8; i++)
    state.tabs.push({
      id: "qa-" + i,
      kind: "web",
      title: "设计文档 " + i,
      url: `https://example.com/${i}`,
    });
  await page.waitForFunction(
    () => document.querySelectorAll('.browser-tabs [role="tab"]').length === 8,
  );
  await page.waitForFunction(() => {
    const list = document.querySelector(".browser-tabs");
    return (
      list.querySelector(".active").getBoundingClientRect().width >
      list.querySelector(".browser-tab:not(.active)").getBoundingClientRect()
        .width +
        20
    );
  });
  // Tabs ease to their widths (160 ms); measure once they have arrived.
  await page.waitForFunction(() =>
    [...document.querySelectorAll(".browser-tabs .browser-tab")].every(tab =>
      Math.abs(tab.getBoundingClientRect().width - parseFloat(tab.style.width)) < 1));
  let layout = await page.evaluate(() => {
    const list = document.querySelector(".browser-tabs");
    const active = list.querySelector(".active").getBoundingClientRect();
    const add = document
      .querySelector(".browser-new-tab")
      .getBoundingClientRect();
    return {
      overflow: list.scrollWidth > list.clientWidth + 1,
      active: active.width,
      other: list.querySelector(":not(.active)").getBoundingClientRect().width,
      centers: Math.abs(active.y + active.height / 2 - add.y - add.height / 2),
    };
  });
  assert.equal(layout.overflow, false);
  assert.ok(layout.active > layout.other);
  assert.ok(layout.centers < 1);
  await shot("desktop-tabs");
  const from = tabs.getByRole("tab", { name: "设计文档 3", exact: true });
  const to = tabs.getByRole("tab", { name: "设计文档 6", exact: true });
  const initial = await from.boundingBox(),
    target = await to.boundingBox();
  const before = await to.boundingBox();
  await page.mouse.move(initial.x + initial.width / 2, initial.y + 16);
  await page.mouse.down();
  await page.mouse.move(target.x + target.width - 6, target.y + 16, {
    steps: 18,
  });
  await page.locator(".browser-tab.dragging").waitFor();
  assert.ok(
    Math.abs((await from.boundingBox()).x - initial.x) > 100,
    "dragged tab must follow pointer before mouseup",
  );
  await page.waitForFunction(
    (x) =>
      document.querySelector('[data-tab-id="qa-6"]').getBoundingClientRect().x <
      x - 20,
    before.x,
  );
  await shot("drag-in-progress");
  await page.mouse.up();
  await page.waitForFunction(
    () =>
      [...document.querySelectorAll(".browser-tab")].findIndex(
        (e) => e.dataset.tabId === "qa-3",
      ) >
      [...document.querySelectorAll(".browser-tab")].findIndex(
        (e) => e.dataset.tabId === "qa-6",
      ),
  );
  const ordered = await tabs.getByRole("tab").allTextContents();
  const again = await from.boundingBox();
  await page.mouse.move(again.x + 20, again.y + 16);
  await page.mouse.down();
  await page.mouse.move(again.x - 200, again.y + 16, { steps: 12 });
  await page.keyboard.press("Escape");
  await page.mouse.up();
  assert.deepEqual(await tabs.getByRole("tab").allTextContents(), ordered);
  await page.reload();
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  assert.deepEqual(await tabs.getByRole("tab").allTextContents(), ordered);
  checks.push(
    "8 tabs: aligned add button, active expansion, pointer tracking and live neighbor movement, Escape cancellation, persisted order",
  );

  await tabs.getByRole("tab", { name: "设计文档 3", exact: true }).click();
  await page.getByRole("button", { name: "收藏此页", exact: true }).click();
  await page.getByLabel("收藏名称", { exact: true }).fill("Cage 设计资料");
  // 新建收藏夹 is the folder list's last entry; a name field takes its place.
  await page.getByRole("combobox", { name: "保存到收藏夹", exact: true }).click();
  await page.getByRole("option", { name: "新建收藏夹", exact: true }).click();
  await page.getByLabel("新收藏夹名称", { exact: true }).fill("工作资料");
  await page.getByRole("button", { name: "保存", exact: true }).click();
  await page
    .getByRole("dialog", { name: "添加收藏", exact: true })
    .waitFor({ state: "hidden" });
  await page
    .getByRole("button", { name: "编辑此页收藏", exact: true })
    .waitFor();
  let saved = JSON.parse(
    await fs.readFile(path.join(profile, "favorites.json"), "utf8"),
  );
  assert.equal(saved.items[0].title, "Cage 设计资料");
  assert.equal(saved.folders[0].title, "工作资料");
  await page.keyboard.press("ControlOrMeta+d");
  await page.getByLabel("收藏名称", { exact: true }).fill("待重试的收藏");
  // Make the real persistence path unreadable as a file, then restore it.
  await fs.rename(
    path.join(profile, "favorites.json"),
    path.join(profile, "favorites.backup"),
  );
  await fs.mkdir(path.join(profile, "favorites.json"));
  await page.getByRole("button", { name: "保存", exact: true }).click();
  await page
    .getByRole("dialog", { name: "编辑收藏", exact: true })
    .getByRole("alert")
    .waitFor();
  assert.equal(
    await page.getByLabel("收藏名称", { exact: true }).inputValue(),
    "待重试的收藏",
  );
  await fs.rmdir(path.join(profile, "favorites.json"));
  await fs.rename(
    path.join(profile, "favorites.backup"),
    path.join(profile, "favorites.json"),
  );
  await page.getByRole("button", { name: "保存", exact: true }).click();
  await page
    .getByRole("dialog", { name: "编辑收藏", exact: true })
    .waitFor({ state: "hidden" });
  await stop();
  await start();
  await page.reload();
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  await page.keyboard.press("ControlOrMeta+Shift+o");
  const panel = page.getByRole("dialog", { name: "收藏夹", exact: true });
  await panel
    .getByRole("button", { name: "编辑收藏 待重试的收藏", exact: true })
    .waitFor();
  await shot("favorites");
  await page.getByLabel("搜索收藏", { exact: true }).fill("不存在");
  await panel.getByText("没有匹配的收藏").waitFor();
  await page.getByLabel("搜索收藏", { exact: true }).fill("example.com/3");
  await panel
    .getByRole("button", { name: "编辑收藏 待重试的收藏", exact: true })
    .click();
  await chooseInline(page.getByLabel("保存到收藏夹", { exact: true }), "");
  // A bare host is saved as an HTTPS address (UI scan 12-14).
  await page.getByLabel("收藏网址", { exact: true }).fill("example.com/3");
  await page.getByRole("button", { name: "保存", exact: true }).click();
  await page
    .getByRole("dialog", { name: "编辑收藏", exact: true })
    .waitFor({ state: "hidden" });
  saved = JSON.parse(
    await fs.readFile(path.join(profile, "favorites.json"), "utf8"),
  );
  assert.equal(saved.items[0].folder_id, "");
  assert.equal(saved.items[0].url, "https://example.com/3");
  await page.getByLabel("搜索收藏", { exact: true }).fill("");
  await chooseInline(page
    .getByLabel("筛选收藏夹", { exact: true }), saved.folders[0].id);
  await page.getByRole("button", { name: "重命名收藏夹", exact: true }).click();
  await page.getByLabel("收藏名称", { exact: true }).fill("常用资料");
  await page.getByRole("button", { name: "保存", exact: true }).click();
  await page
    .getByRole("dialog", { name: "重命名收藏夹", exact: true })
    .waitFor({ state: "hidden" });
  await page
    .getByRole("button", { name: "删除收藏夹，收藏移至未分类", exact: true })
    .click();
  await page
    .getByRole("button", { name: "重命名收藏夹", exact: true })
    .waitFor({ state: "hidden" });
  await panel.getByRole("button", { name: /^待重试的收藏/ }).click();
  await panel.waitFor({ state: "hidden" });
  assert.equal(state.tabs.at(-1).url, "https://example.com/3");
  await page.getByRole("button", { name: "编辑此页收藏", exact: true }).click();
  await page.getByRole("button", { name: "删除收藏", exact: true }).click();
  await page.getByRole("button", { name: "收藏此页", exact: true }).waitFor();
  saved = JSON.parse(
    await fs.readFile(path.join(profile, "favorites.json"), "utf8"),
  );
  assert.equal(saved.items.length, 0);
  assert.equal(saved.folders.length, 0);
  checks.push(
    "Real favorites service: create folder and favorite, edit, failed persistence retains input, retry, restart, search, move, folder rename/delete, open via guest tab API, delete favorite",
  );

  for (let i = 9; i <= 32; i++)
    state.tabs.push({
      id: "qa-" + i,
      kind: "web",
      title: "参考网页 " + i,
      url: `https://example.com/${i}`,
    });
  await page.waitForFunction(
    () => document.querySelectorAll('.browser-tabs [role="tab"]').length === 33,
  );
  for (const width of [1280, 820, 375]) {
    await page.setViewportSize({ width, height: 850 });
    await page.waitForFunction(() => {
      const list = document.querySelector(".browser-tabs");
      return list.scrollWidth <= list.clientWidth + 1;
    });
    await shot("many-tabs-" + width);
  }
  await page.setViewportSize({ width: 820, height: 558 });
  const barHeight = () => page.locator(".browser-tab-bar").evaluate(bar => bar.getBoundingClientRect().height);
  const closedHeight = await barHeight();
  await page.getByRole("button", { name: "搜索标签页", exact: true }).click();
  const search = page.getByRole("dialog", { name: "搜索标签页", exact: true });
  await search.waitFor();
  // The popup floats under its button; the tab bar and the page keep their size.
  assert.equal(await barHeight(), closedHeight, "tab search does not grow the tab bar");
  assert.equal(await search.evaluate(element => getComputedStyle(element).position), "fixed");
  assert.equal(await page.getByLabel("搜索已打开的标签页", { exact: true })
    .evaluate(element => element === document.activeElement), true, "the search field takes focus");
  await shot("tab-search-open");
  const searchField = page.getByLabel("搜索已打开的标签页", { exact: true });
  const selectedTab = () => page.evaluate(() =>
    document.querySelector('.browser-tabs [aria-selected="true"]').textContent);
  // Enter with no match keeps the popup and the selected tab.
  const selectedBefore = await selectedTab();
  await searchField.fill("没有这个标签页");
  await searchField.press("Enter");
  assert.equal(await search.isVisible(), true, "Enter without a match keeps the popup open");
  assert.equal(await selectedTab(), selectedBefore, "Enter without a match selects nothing");
  // Enter opens the first match and closes the popup.
  await searchField.fill("参考网页 27");
  await searchField.press("Enter");
  await search.waitFor({ state: "hidden" });
  await page.waitForFunction(() =>
    document.querySelector('.browser-tabs [aria-selected="true"]').textContent === "参考网页 27");
  await page.getByRole("button", { name: "搜索标签页", exact: true }).click();
  await page
    .getByLabel("搜索已打开的标签页", { exact: true })
    .fill("参考网页 28");
  await page
    .getByRole("dialog", { name: "搜索标签页", exact: true })
    .getByRole("button", { name: "参考网页 28", exact: true })
    .click();
  await page.waitForFunction(
    () =>
      document.querySelector('.browser-tabs [aria-selected="true"]')
        .textContent === "参考网页 28",
  );
  // A double click on 关闭 closes one tab: its second click would land on the
  // tab that moved under the pointer. Separate clicks each close one.
  const tabCount = () => page.locator('.browser-tabs [role="tab"]').count();
  const activeClose = page.locator(".browser-tab.active .tab-close");
  const beforeDouble = await tabCount();
  await activeClose.dblclick();
  await page.waitForFunction((n) => document.querySelectorAll('.browser-tabs [role="tab"]').length === n, beforeDouble - 1);
  await page.waitForTimeout(600);
  assert.equal(await tabCount(), beforeDouble - 1, "a double click closes one tab");
  await activeClose.click();
  await page.waitForFunction((n) => document.querySelectorAll('.browser-tabs [role="tab"]').length === n, beforeDouble - 2);
  await page.waitForTimeout(600);
  await activeClose.click();
  await page.waitForFunction((n) => document.querySelectorAll('.browser-tabs [role="tab"]').length === n, beforeDouble - 3);
  checks.push("关闭: a double click closes one tab, separate clicks close one each");
  await page.evaluate(() =>
    document.documentElement.style.setProperty("--ui-font-size", "20px"),
  );
  await shot("narrow-large-text");
  checks.push(
    "33 tabs: no horizontal scroll at 1280/820/375, tab search selects crowded tabs, 820px large text",
  );
  assert.deepEqual(errors, []);
  await fs.writeFile(
    path.join(output, "result.json"),
    JSON.stringify(
      {
        passed: true,
        checks,
        pageErrors: errors,
        scope:
          "Real DOM and favorites Go service; VM pages, navigation and noVNC are simulated.",
      },
      null,
      2,
    ),
  );
  console.log(JSON.stringify({ passed: true, checks }, null, 2));
} finally {
  await browser?.close();
  await stop();
  await fs.rm(profile, { recursive: true, force: true });
}
