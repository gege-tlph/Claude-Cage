// One rule per action (button audit, cage-6d 12-12; action-availability.mjs):
// the browser's buttons wait only for a job that stops or restarts the
// browser (B1), and while the browser has not come back (浏览器待恢复) a
// page can be neither shown nor closed (A5); a close the browser refused
// leaves the page in its place (A5); a history session opens only while the
// environment runs (A6), and its 置顶, 重命名 and 归档 need no running
// environment; a Desktop's 重命名 needs none either (B4). A stand-in for
// the backend; nothing here reaches a running Cage. The project menu, a
// plain terminal's close and a session's 置顶 during the Claude Desktop
// install are in desktop-install-progress-smoke.mjs.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const pages = [
  { id: "page-one", kind: "web", title: "网页一", url: "https://example.test/one" },
  { id: "page-two", kind: "web", title: "网页二", url: "https://example.test/two" },
];
const job = kind => ({ id: kind + "-1", kind, running: true, stage: kind, message: kind });
const waitUntil = async (page, check, what) => {
  for (let i = 0; i < 100 && !(await check()); i++) await page.waitForTimeout(50);
  assert.ok(await check(), what);
};

// The browser's buttons by the job that runs (B1), and 浏览器待恢复 (A5).
{
  const { browser, page, state, errors } = await createWorkbench({
    beforeNavigate: async (_page, fixture) => {
      Object.assign(fixture.status, { ready: true, vm_running: true });
      fixture.tabs = pages.map(tab => ({ ...tab }));
      fixture.active = "page-one";
    },
  });
  try {
    const sent = path => state.requests.filter(r => r.path === path).length;
    await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
    const tabTwo = page.getByRole("tab", { name: "网页二", exact: true });
    const closeTwo = page.getByRole("button", { name: "关闭 网页二", exact: true });
    const newPage = page.locator(".browser-chrome .browser-new-tab").first();
    const claudeWeb = page.getByRole("button", { name: "claude.ai", exact: true });
    await tabTwo.waitFor();

    // A project job leaves the browser alone: its buttons stay.
    state.status.job = job("project");
    await page.waitForTimeout(1200);
    for (const [name, control] of [["新建网页", newPage], ["a page's tab", tabTwo], ["a page's close", closeTwo], ["claude.ai", claudeWeb]])
      assert.ok(await control.isEnabled(), `during a project job ${name} stays`);
    const activations = sent("/browser/activate");
    await tabTwo.click();
    await waitUntil(page, async () => sent("/browser/activate") > activations, "switching pages goes out during a project job");

    // A settings job may restart the browser: they wait.
    state.status.job = job("settings");
    await waitUntil(page, () => newPage.isDisabled(), "新建网页 waits during a settings job");
    for (const [name, control] of [["a page's tab", tabTwo], ["a page's close", closeTwo], ["claude.ai", claudeWeb]])
      assert.ok(await control.isDisabled(), `during a settings job ${name} waits`);

    // The tab menu open when the browser goes (浏览器待恢复): 关闭标签 and the
    // batch closes wait, the name and pin stay on this computer.
    state.status.job = { ...state.status.job, running: false, message: "已完成" };
    await waitUntil(page, () => tabTwo.isEnabled(), "the tab is usable again");
    await tabTwo.click({ button: "right" });
    const menu = page.getByRole("menu", { name: "标签操作", exact: true });
    await menu.waitFor();
    state.status.ready = false;
    const closeItem = menu.getByRole("menuitem", { name: /^关闭标签/ });
    await waitUntil(page, () => closeItem.isDisabled(), "关闭标签 waits for the browser");
    assert.ok(await menu.getByRole("menuitem", { name: "关闭其他标签", exact: true }).isDisabled(), "关闭其他标签 waits");
    assert.ok(await menu.getByRole("menuitem", { name: "重命名标签", exact: true }).isEnabled(), "重命名标签 stays");
    await page.keyboard.press("Escape");
    assert.ok(await closeTwo.isDisabled(), "a page's close waits for the browser");
    assert.ok(await tabTwo.isDisabled(), "a page waits for the browser");
    // 搜索标签页 still opens and finds the page; it cannot be shown.
    await page.getByRole("button", { name: "搜索标签页", exact: true }).click();
    const search = page.getByRole("dialog", { name: "搜索标签页", exact: true });
    await search.getByRole("textbox").fill("网页二");
    assert.ok(await search.getByRole("button", { name: "网页二" }).isDisabled(), "a search result waits for the browser");
    const before = sent("/browser/activate");
    await search.getByRole("textbox").press("Enter");
    await page.waitForTimeout(300);
    assert.equal(sent("/browser/activate"), before, "Enter shows no page while the browser is away");
    await page.keyboard.press("Escape");
    assert.equal(sent("/browser/close"), 0, "nothing closed");
    assert.deepEqual(errors, []);
    console.log("PASS: the browser's buttons stay during a project job and wait during a settings job; while the browser is away a page can be neither shown nor closed (tab, close, menu, batch, search), its name and pin stay.");
  } finally { await browser.close(); }
}

// A close the browser refused leaves the page in its place, though the
// browser could not say what it holds (A5).
{
  const { browser, page, state, errors } = await createWorkbench({
    beforeNavigate: async (_page, fixture) => {
      Object.assign(fixture.status, { ready: true, vm_running: true });
      fixture.tabs = pages.map(tab => ({ ...tab }));
      fixture.active = "page-one";
    },
  });
  try {
    let refusing = false;
    await page.route("**/api/browser/tabs", route => refusing
      ? route.fulfill({ status: 503, contentType: "text/plain; charset=utf-8", body: "浏览器尚未就绪" })
      : route.fallback());
    await page.route("**/api/browser/close", async route => {
      // The browser goes while the close waits behind it.
      refusing = true;
      state.status.ready = false;
      await new Promise(resolve => setTimeout(resolve, 1500));
      return route.fulfill({ status: 409, contentType: "text/plain; charset=utf-8", body: "浏览器尚未就绪" });
    });
    await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
    const tabTwo = page.getByRole("tab", { name: "网页二", exact: true });
    await tabTwo.waitFor();
    await page.getByRole("button", { name: "关闭 网页二", exact: true }).click();
    await tabTwo.waitFor({ state: "detached" });
    await tabTwo.waitFor({ timeout: 8000 });
    const order = await page.locator(".browser-chrome").first().getByRole("tab").allInnerTexts();
    assert.deepEqual(order.map(text => text.trim()), ["网页一", "网页二"], "the page is back where it was");
    assert.equal(errors.filter(error => !/浏览器尚未就绪|503|409/.test(error)).length, 0, errors.join("\n"));
    console.log("PASS: a close the browser refused brings the page back in its place.");
  } finally { await browser.close(); }
}

// History sessions while the environment is stopped (A6): opening one waits,
// its 置顶, 重命名 and 归档 stay.
{
  const sessions = [{ id: "available", title: "可以接续的会话" }];
  const { browser, page, state, errors } = await createWorkbench({
    beforeNavigate: async (_page, fixture) => {
      Object.assign(fixture.status, { ready: false, vm_running: false });
      sessions.forEach(session => { session.workspace = fixture.settings.workspace; });
    },
    cliRequest: async (route, path) => {
      if (path === "/cli/sessions") return route.fulfill({ json: { sessions } });
      return route.fulfill({ json: {} });
    },
  });
  try {
    const row = page.getByRole("button", { name: "可以接续的会话", exact: true });
    await row.waitFor();
    assert.ok(await row.isDisabled(), "a history session waits for the environment");
    const actions = page.getByRole("group", { name: "可以接续的会话 的操作", exact: true, includeHidden: true });
    for (const name of ["置顶", "重命名", "归档"])
      assert.ok(await actions.getByRole("button", { name, exact: true, includeHidden: true }).isEnabled(), `${name} needs no running environment`);
    state.status.vm_running = true;
    state.status.ready = true;
    await waitUntil(page, () => row.isEnabled(), "a history session opens once the environment runs");
    assert.deepEqual(errors, []);
    console.log("PASS: a history session opens only while the environment runs; its 置顶, 重命名 and 归档 stay.");
  } finally { await browser.close(); }
}

// A Desktop's 重命名 while the environment is stopped (B4): its record only.
{
  const instanceA = "b".repeat(24);
  const instances = [
    { id: "default", number: 0, label: "默认 Desktop", running: false, dedicated: false },
    { id: instanceA, account_id: "a".repeat(24), number: 1, label: "工作账号", running: false, dedicated: false },
  ];
  const renamed = [], sent = [];
  const { browser, page, state, errors } = await createWorkbench({
    beforeNavigate: async (page, fixture) => {
      Object.assign(fixture.status, { ready: false, vm_running: false, account_desktops_supported: true, desktop_catalog_revision: 1 });
      await page.route("**/api/desktop-instances**", route => {
        const request = route.request();
        const path = new URL(request.url()).pathname.replace("/api", "");
        if (path === "/desktop-instances" && request.method() === "GET")
          return route.fulfill({ json: { supported: true, accounts: [], instances, redirects: {} } });
        const metadata = path.match(/^\/desktop-instances\/([^/]+)\/metadata$/);
        if (metadata && request.method() === "POST") {
          const target = instances.find(item => item.id === metadata[1]);
          target.label = request.postDataJSON().label.trim();
          renamed.push(target.id);
          return route.fulfill({ json: target });
        }
        if (request.method() === "POST") sent.push(path);
        return route.fulfill({ status: 409, contentType: "text/plain; charset=utf-8", body: "环境未运行" });
      });
    },
  });
  try {
    await page.getByRole("button", { name: "Claude Desktop", exact: true }).click();
    const row = page.getByRole("button", { name: "默认 Desktop", exact: true });
    await row.waitFor();
    await row.hover();
    const actions = page.getByRole("group", { name: "默认 Desktop 的操作" });
    const rename = actions.getByRole("button", { name: "重命名", exact: true });
    assert.ok(await rename.isEnabled(), "重命名 needs no running environment");
    await rename.click();
    const dialog = page.getByRole("dialog", { name: "重命名 Desktop" });
    await dialog.getByRole("textbox", { name: "Desktop 名称" }).fill("主力桌面");
    await dialog.getByRole("button", { name: "保存名称", exact: true }).click();
    await dialog.waitFor({ state: "hidden" });
    assert.deepEqual(renamed, ["default"], "the name is saved while the environment is stopped");

    // The default row only shows its page, as a numbered row does, so both
    // stay while the environment starts or another job runs (user 12-13: the
    // default was off while the others opened).
    const main = page.getByRole("button", { name: "主力桌面", exact: true });
    const work = page.getByRole("button", { name: "#01 工作账号 · 未启动", exact: true });
    for (const [label, change] of [
      ["while the environment starts", { vm_running: true, ready: false, job: job("start") }],
      ["during a settings job", { vm_running: true, ready: true, job: job("settings") }],
    ]) {
      Object.assign(state.status, change);
      await page.waitForTimeout(1500);
      assert.ok(await main.isEnabled(), `the default Desktop's row stays ${label}`);
      assert.ok(await work.isEnabled(), `a numbered Desktop's row stays ${label}`);
      await main.click();
      await work.click();
    }
    assert.deepEqual(sent, [], "showing a Desktop starts nothing");
    assert.deepEqual(errors, []);
    console.log("PASS: a Desktop is renamed while the environment is stopped; every Desktop's row shows it while the environment starts or a job runs, and starts nothing.");
  } finally { await browser.close(); }
}
