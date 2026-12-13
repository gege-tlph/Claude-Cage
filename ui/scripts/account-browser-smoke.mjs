import assert from "node:assert/strict";
import { chooseInline, createWorkbench, revealDesktopTitleBar } from "./workbench-fixture.mjs";

// The account browser (upstream 3fef1ebc, 67548fdf) in our UI: 添加账号 →
// 账号浏览器 (version A), its pane with 打开 ▾ floating under its button
// (version B), its card, and a route change while it runs, which names the
// closing windows (version B). Also (cage-7d, 2026-12-03):
// an ordinary account whose Desktop runs is asked the same way; 浏览器运行中
// only while a window of the browser is open; an account in the list asks
// before it becomes a browser account, a draft does not. 撤销添加 names the
// draft by its number and, with its browser running, asks once and closes it
// (live test 12-13). A stand-in for the backend;
// nothing here reaches a running Cage. With CAGE_SHOTS set to a folder, each
// state is saved there as an image.
const shots = process.env.CAGE_SHOTS || "";
const theme = process.env.CAGE_SHOTS_THEME || "light";
const id = "b".repeat(24);
const workID = "a".repeat(24);
const sources = [
  { id: "airport", name: "机场", nodes: [{ id: "hk", name: "香港 01" }] },
  { id: "own", name: "自建", nodes: [{ id: "vps", name: "VPS 日本" }, { id: "vps2", name: "VPS 新加坡" }] },
];
const work = { id: workID, number: 1, label: "工作", email: "work@example.test", source: "managed", status: "ready", enabled: true };
const draft = {
  id, number: 2, label: "", source: "managed", status: "signed_out", enabled: false,
  browser_profile: true, desktop_instance_id: id, proxy_node_id: "", proxy_via_id: "",
};
let created = false;
let running = false;
// A window of the account browser is open (browser_running), apart from
// Desktop in the same unit.
let browserWindow = true;
// The Desktop of 「#01 工作」, an account without a browser.
let workRunning = false;
// 「#01 工作」 is signed in to the restored default Desktop too (review S4).
let workRestored = false;
let workBrowser = false;
let routeApplied = false;
// The unit of 「#02」 runs while the catalog does not show it yet.
let hiddenRunning = false;
const cancels = [];
const created_with = [];
const actions = [];
const changes = [];
const instance = () => ({
  id, account_id: id, number: draft.number, label: "", proxy_node_id: draft.proxy_node_id, proxy_via_id: draft.proxy_via_id,
  browser_profile: true, browser_only: true, running, browser_running: running && browserWindow, generation: 1, dedicated: true,
});
const workInstance = () => ({
  id: workID, account_id: workID, number: 1, label: "工作", proxy_node_id: work.proxy_node_id || "", proxy_via_id: "",
  browser_profile: workBrowser, browser_only: workBrowser, running: workRunning, browser_running: workBrowser && workRunning, generation: 1, dedicated: true,
});
const until = async (ready) => {
  for (let i = 0; i < 100 && !ready(); i++) await new Promise((done) => setTimeout(done, 50));
  assert.ok(ready(), "timed out");
};
const refreshCatalog = () => {
  state.status = { ...state.status, desktop_catalog_revision: state.status.desktop_catalog_revision + 1 };
};
const asks = (route, recovery) => route.fulfill({
  status: 409, contentType: "text/plain; charset=utf-8", headers: { "X-Cage-Recovery": recovery }, body: "需要确认",
});

const { browser, page, state, errors } = await createWorkbench({ viewport: { width: 1280, height: 860 } });
await page.emulateMedia({ colorScheme: theme });
let step = 0;
const shot = async (name) => {
  if (!shots) return;
  await page.waitForTimeout(250);
  await page.screenshot({ path: `${shots}/${theme}-${String(++step).padStart(2, "0")}-${name}.png`, animations: "disabled" });
};

await page.route("**/api/proxy", (route) => route.request().method() === "GET"
  ? route.fulfill({ json: { sources, selected: "vps", route: ["vps"], running: true, network_open: true } })
  : route.fallback());
await page.route("**/api/claude-accounts*", (route) => {
  const body = route.request().postDataJSON();
  if (body?.action === "update") {
    changes.push(body);
    // The windows close first, once the user agreed (accountRouteRecovery);
    // "-desktop": an account without a browser, whose Desktop alone closes.
    if (body.id === workID) {
      if (workRunning && !body.confirm_close) return asks(route, workRestored ? "account-route-confirm-close-desktop-default" : "account-route-confirm-close-desktop");
      workRunning = false;
      work.proxy_node_id = body.proxy_node_id;
    } else {
      if (running && !body.confirm_close) return asks(route, "account-route-confirm-close");
      running = false;
      draft.proxy_node_id = body.proxy_node_id;
    }
  }
  // 撤销添加: with its browser running, the backend asks first; agreed, the
  // browser closes and the draft goes (draftWindowsOpenError).
  if (body?.action === "cancel") {
    cancels.push(body);
    if ((running || hiddenRunning) && !body.confirm_close) return asks(route, "account-cancel-confirm-close");
    running = hiddenRunning = false;
    created = false;
  }
  return route.fulfill({ json: {
    accounts: created ? [work, draft] : [work],
    detection_status: "signed_out", scheduling: { mode: "balanced", switch_policy: "ask" },
  } });
});
await page.route("**/api/claude-account-browsers", (route) => {
  const body = route.request().postDataJSON();
  created_with.push(body);
  if (body.account_id === workID) {
    workBrowser = work.browser_profile = true;
    Object.assign(work, { desktop_instance_id: workID });
    return route.fulfill({ json: workInstance() });
  }
  if (!routeApplied && !body.confirm_apply) return asks(route, "account-route-confirm");
  routeApplied = true;
  created = true;
  Object.assign(draft, { proxy_node_id: body.proxy_node_id, proxy_via_id: body.proxy_via_id });
  state.status = { ...state.status, job: { id: "route-job", kind: "proxy", running: false, error: "" } };
  return route.fulfill({ json: { ...instance(), apply_job: "route-job" } });
});
await page.route("**/api/desktop-instances", (route) => route.fulfill({ json: {
  supported: true, instances: [...(created ? [instance()] : []), ...(workBrowser || workRunning ? [workInstance()] : [])], accounts: [], redirects: {},
} }));
await page.route("**/api/desktop-instances/*/*", (route) => {
  const [target, action] = new URL(route.request().url()).pathname.split("/").slice(-2);
  if (action === "vnc-credentials") return route.fulfill({ json: { native_input: false, display_scale: 1 } });
  if (route.request().method() !== "POST") return route.fallback();
  if (target === workID) {
    actions.push("work:" + action);
    workRunning = action !== "stop";
    return route.fulfill({ json: { id: action, running: false } });
  }
  actions.push(action);
  running = action !== "stop";
  return route.fulfill({ json: { id: action, running: false } });
});
await page.route("**/api/terminals**", (route) => {
  const request = route.request();
  if (request.method() === "DELETE") {
    actions.push("cancel-login");
    state.terminals = [];
    return route.fulfill({ json: {} });
  }
  if (request.method() !== "POST" || !request.url().endsWith("/api/terminals")) return route.fallback();
  const body = request.postDataJSON();
  assert.deepEqual(body, { kind: "claude-login", background_login: true, claude_account_id: id });
  state.terminals = [{ id: "fixture-login", kind: "claude-login", background_login: true, claude_account_id: id }];
  actions.push("code-login");
  return route.fulfill({ json: state.terminals[0] });
});

try {
  state.status = { ...state.status, ready: true, vm_running: true, account_desktops_supported: true, desktop_catalog_revision: 1 };
  await page.reload();
  await page.getByRole("navigation", { name: "主导航" }).getByRole("button", { name: "Claude 账号管理", exact: true }).click();
  const dialog = page.getByRole("dialog").filter({ hasText: "应用账号线路？" });

  // 添加账号: the exit and its 前置, then 账号浏览器 beside 开始授权.
  await page.getByRole("button", { name: "添加账号", exact: true }).click();
  const menu = page.getByRole("menu", { name: "添加账号" });
  await menu.getByRole("menuitemradio", { name: "VPS 日本" }).click();
  await menu.getByRole("switch", { name: "需要前置" }).click();
  await menu.getByRole("group", { name: "前置", exact: true }).getByRole("menuitemradio", { name: "香港 01" }).click();
  const footer = await menu.locator(".popup-menu-footer").evaluate((el) => [...el.querySelectorAll("button")].map((b) => b.textContent));
  assert.deepEqual(footer, ["账号浏览器", "开始授权"]);
  await shot("add-menu");
  await menu.getByRole("menuitem", { name: "账号浏览器", exact: true }).click();

  // A route the core lacks: the usual question, then the browser opens.
  await dialog.waitFor();
  assert.match(await dialog.textContent(), /代理核心会重启，所有连接会断开。/);
  assert.doesNotMatch(await dialog.textContent(), /会关闭/);
  await dialog.getByRole("button", { name: "应用", exact: true }).click();
  const pane = page.locator("#desktop-pane-" + id);
  await pane.waitFor();
  assert.deepEqual(created_with, [
    { proxy_node_id: "vps", proxy_via_id: "hk" },
    { proxy_node_id: "vps", proxy_via_id: "hk", confirm_apply: true },
  ]);
  assert.deepEqual(actions, ["browser"]);

  // Its row is under 浏览器, lit; Claude Desktop is not lit and does not list
  // it; after another page the row brings the pane back.
  const nav = page.getByRole("navigation", { name: "主导航" });
  const browserRows = nav.getByRole("group", { name: "账号浏览器", exact: true });
  const row = browserRows.getByRole("button", { name: /^#02/ });
  await row.waitFor();
  assert.equal(await row.getAttribute("aria-pressed"), "true");
  const desktopHeader = nav.getByRole("button", { name: /^Claude Desktop/ }).first();
  assert.ok(!(await desktopHeader.getAttribute("class")).includes("selected"), "Claude Desktop lit for an account browser");
  if ((await desktopHeader.getAttribute("aria-expanded")) !== "true") await desktopHeader.click();
  assert.equal(await nav.locator(".account-desktop-nav").getByRole("button", { name: /^#02/ }).count(), 0, "the account browser listed under Claude Desktop");
  const order = await nav.evaluate((el) => [...el.querySelectorAll(".sidebar-browser-row, .account-browser-list, .account-desktop-nav")].map((n) => n.className.split(" ")[0]));
  assert.deepEqual(order, ["sidebar-browser-row", "account-desktop-list", "account-desktop-nav"]);
  await shot("sidebar-row");
  await nav.getByRole("button", { name: "Claude 账号管理", exact: true }).click();
  await pane.waitFor({ state: "hidden" });
  await row.click();
  await pane.waitFor();
  assert.equal(await row.getAttribute("aria-pressed"), "true");

  // The pane: its icon (关闭 on hover), number, route as 前置 → 出口, then
  // 打开 ▾, 授权 Code, 向右拆分 (other Desktops are there) and the pin of
  // its title bar last, read by their accessible names. The bar is
  // unpinned: it comes down when the pointer rests at the pane's top.
  await revealDesktopTitleBar(page, pane);
  const header = pane.locator("header");
  assert.equal(await header.locator(".account-desktop-label").textContent(), "#02");
  assert.equal(await header.locator(".account-browser-route").textContent(), "香港 01 → VPS 日本");
  const buttons = await header.evaluate((el) => [...el.querySelectorAll(":scope > .account-browser-actions > button, :scope > button")]
    .map((b) => b.getAttribute("aria-label") || b.textContent.trim()));
  assert.deepEqual(buttons.slice(0, 3), ["打开", "授权 Code", "向右拆分"]);
  assert.equal(buttons.length, 4, `unexpected header buttons: ${buttons}`);
  assert.match(buttons[3], /^钉住 .+ 的工具栏$/);
  // 关闭 is the title's leading icon; the pin stays last.
  assert.equal(await header.locator(".account-desktop-title .desktop-title-close").getAttribute("aria-label"), "关闭");
  await shot("pane");

  // 打开 ▾ floats under its button and does not make the page longer.
  const open = header.getByRole("button", { name: "打开", exact: true });
  const height = await page.evaluate(() => document.documentElement.scrollHeight);
  await open.click();
  const openMenu = page.getByRole("menu", { name: "打开" });
  await openMenu.waitFor();
  const [button, list] = [await open.boundingBox(), await openMenu.boundingBox()];
  assert.ok(list.y >= button.y + button.height - 1, "the menu is under its button");
  assert.equal(await page.evaluate(() => document.documentElement.scrollHeight), height);
  assert.deepEqual(await openMenu.getByRole("menuitem").allTextContents(), ["浏览器窗口", "查询出口 IP", "claude.ai", "Claude Desktop"]);
  await shot("open-menu");
  await openMenu.getByRole("menuitem", { name: "查询出口 IP" }).click();
  await openMenu.waitFor({ state: "detached" });
  await open.click();
  await openMenu.getByRole("menuitem", { name: "claude.ai" }).click();
  await page.waitForFunction(() => !document.querySelector(".account-browser-actions button:disabled"));
  assert.deepEqual(actions, ["browser", "browser-ip", "browser-claude"]);

  // 授权 Code signs in here; 取消授权 replaces it while that runs.
  await header.getByRole("button", { name: "授权 Code", exact: true }).click();
  await header.getByRole("button", { name: "取消授权", exact: true }).waitFor();
  await shot("signing-in");
  await header.getByRole("button", { name: "取消授权", exact: true }).click();
  await header.getByRole("button", { name: "授权 Code", exact: true }).waitFor();
  assert.deepEqual(actions.slice(3), ["code-login", "cancel-login"]);

  // The card: 浏览器运行中, and its own 账号浏览器 button.
  await page.getByRole("navigation", { name: "主导航" }).getByRole("button", { name: "Claude 账号管理", exact: true }).click();
  const card = page.getByRole("article", { name: "#02", exact: true });
  await card.getByText("浏览器运行中", { exact: true }).waitFor();
  await card.getByRole("button", { name: "账号浏览器", exact: true }).waitFor();
  await shot("card");

  // Desktop alone in the unit, no window of the browser: no 浏览器运行中.
  browserWindow = false;
  refreshCatalog();
  await card.getByText("浏览器运行中", { exact: true }).waitFor({ state: "detached" });
  await shot("card-desktop-only");
  browserWindow = true;
  refreshCatalog();
  await card.getByText("浏览器运行中", { exact: true }).waitFor();

  // Another exit while it runs: one question names the closing windows; the
  // reply agrees to that only.
  await card.getByRole("button", { name: /设置|配置/ }).first().click();
  await chooseInline(card.getByRole("combobox", { name: /的代理节点$/ }), "vps2");
  await dialog.waitFor();
  assert.match(await dialog.textContent(), /该账号的浏览器和 Desktop 会关闭。/);
  assert.doesNotMatch(await dialog.textContent(), /代理核心会重启/);
  await shot("exit-confirm");
  await dialog.getByRole("button", { name: "应用", exact: true }).click();
  await dialog.waitFor({ state: "hidden" });
  assert.deepEqual(changes.map(({ proxy_node_id, confirm_apply, confirm_close }) => ({ proxy_node_id, confirm_apply, confirm_close })), [
    { proxy_node_id: "vps2", confirm_apply: undefined, confirm_close: undefined },
    { proxy_node_id: "vps2", confirm_apply: undefined, confirm_close: true },
  ]);

  // An ordinary account whose Desktop runs: the same question names its
  // Desktop only; once agreed, it closes and the route changes.
  workRunning = true;
  refreshCatalog();
  const workCard = page.getByRole("article", { name: "#01 工作", exact: true });
  assert.equal(await workCard.getByText("浏览器运行中", { exact: true }).count(), 0);
  await workCard.getByRole("button", { name: /设置|配置/ }).first().click();
  await chooseInline(workCard.getByRole("combobox", { name: /的代理节点$/ }), "vps2");
  await dialog.waitFor();
  assert.match(await dialog.textContent(), /该账号的 Desktop 会关闭。/);
  assert.doesNotMatch(await dialog.textContent(), /浏览器|代理核心会重启|请先关闭/);
  await shot("exit-confirm-desktop");
  await dialog.getByRole("button", { name: "应用", exact: true }).click();
  await dialog.waitFor({ state: "hidden" });
  assert.deepEqual(changes.slice(2).map(({ id: who, proxy_node_id, confirm_close }) => ({ who, proxy_node_id, confirm_close })), [
    { who: workID, proxy_node_id: "vps2", confirm_close: undefined },
    { who: workID, proxy_node_id: "vps2", confirm_close: true },
  ]);

  // Signed in to the restored default Desktop as well: the question names
  // that one too (review S4).
  workRunning = true;
  workRestored = true;
  refreshCatalog();
  await chooseInline(workCard.getByRole("combobox", { name: /的代理节点$/ }), "hk");
  await dialog.waitFor();
  assert.match(await dialog.textContent(), /该账号的 Desktop 和默认 Desktop 会关闭。/);
  assert.doesNotMatch(await dialog.textContent(), /浏览器|代理核心会重启/);
  await shot("exit-confirm-default");
  await dialog.getByRole("button", { name: "应用", exact: true }).click();
  await dialog.waitFor({ state: "hidden" });
  assert.deepEqual(changes.slice(4).map(({ id: who, proxy_node_id, confirm_close }) => ({ who, proxy_node_id, confirm_close })), [
    { who: workID, proxy_node_id: "hk", confirm_close: undefined },
    { who: workID, proxy_node_id: "hk", confirm_close: true },
  ]);
  workRestored = false;
  await workCard.getByRole("button", { name: /设置|配置/ }).first().click();

  // A Desktop signed in as another card's identity: a red pill, and the
  // failure on its own line.
  Object.assign(draft, { desktop_status: "identity_conflict", desktop_conflict: workID });
  await page.getByRole("button", { name: "首页", exact: true }).click();
  await page.getByRole("navigation", { name: "主导航" }).getByRole("button", { name: "Claude 账号管理", exact: true }).click();
  await card.getByText("Desktop 登录身份不符", { exact: true }).waitFor();
  assert.equal(await card.locator('.claude-status-pill[data-conflict="true"]').count(), 1);
  assert.equal(await card.getByRole("alert").textContent(),
    "绑定 Desktop 登录失败，原因是登录身份已属于「#01 工作」。解决建议：在账号浏览器中登录另一个账号后重新授权。");
  await shot("card-conflict");

  // 账号浏览器 on a draft opens it at once.
  const opened = actions.length;
  await card.getByRole("button", { name: "账号浏览器", exact: true }).click();
  await until(() => actions.length > opened);
  await pane.waitFor();
  assert.equal(await page.getByRole("dialog").filter({ hasText: "改成浏览器账号？" }).count(), 0);
  assert.deepEqual(actions.slice(opened), ["browser"]);

  // On an account in the list it asks first; 取消 leaves it as it was.
  await page.getByRole("navigation", { name: "主导航" }).getByRole("button", { name: "Claude 账号管理", exact: true }).click();
  const browserDialog = page.getByRole("dialog").filter({ hasText: "改成浏览器账号？" });
  const asked = created_with.length;
  await workCard.getByRole("button", { name: "账号浏览器", exact: true }).click();
  await browserDialog.waitFor();
  assert.match(await browserDialog.textContent(), /此账号的 Claude Code 授权将在它自己的浏览器里打开。/);
  await shot("to-browser-account");
  await browserDialog.getByRole("button", { name: "取消", exact: true }).click();
  await browserDialog.waitFor({ state: "hidden" });
  assert.equal(created_with.length, asked);
  await workCard.getByRole("button", { name: "账号浏览器", exact: true }).click();
  await browserDialog.getByRole("button", { name: "改成浏览器账号", exact: true }).click();
  await page.locator("#desktop-pane-" + workID).waitFor();
  await until(() => actions.at(-1) === "work:browser");
  assert.deepEqual(created_with.slice(asked), [{ account_id: workID }]);

  // 撤销添加 names the draft by its number, as its card does (live test
  // 12-13: 「撤销添加「」？」); so do the labels of its card.
  await page.getByRole("navigation", { name: "主导航" }).getByRole("button", { name: "Claude 账号管理", exact: true }).click();
  await card.getByRole("button", { name: "修改 #02 的备注", exact: true }).waitFor();
  const undoTitle = "撤销添加「#02」？";
  const undo = page.getByRole("dialog").filter({ hasText: undoTitle });
  await card.getByRole("button", { name: "撤销添加", exact: true }).click();
  await undo.waitFor();
  await shot("undo-add");
  await undo.getByRole("button", { name: "取消", exact: true }).click();
  await undo.waitFor({ state: "hidden" });

  // Its browser runs where the page does not know it yet: the backend asks,
  // and the second question says the browser closes; 取消 keeps the draft and
  // shows no failure.
  running = false;
  hiddenRunning = true;
  refreshCatalog();
  await card.getByText("浏览器运行中", { exact: true }).waitFor({ state: "detached" });
  await card.getByRole("button", { name: "撤销添加", exact: true }).click();
  await undo.waitFor();
  assert.match(await undo.textContent(), /此账号会从列表中移除/);
  await undo.getByRole("button", { name: "撤销添加", exact: true }).click();
  const closing = page.getByRole("dialog").filter({ hasText: "账号浏览器将关闭，请确认你的工作已保存。" });
  await closing.waitFor();
  assert.match(await closing.textContent(), new RegExp(undoTitle));
  await closing.getByRole("button", { name: "取消", exact: true }).click();
  await closing.waitFor({ state: "hidden" });
  assert.deepEqual(cancels, [{ action: "cancel", id }]);
  assert.equal(await page.getByRole("alert").filter({ hasText: "撤销添加失败" }).count(), 0);
  await card.waitFor();

  // Known to run: one question says the browser closes; agreed, it closes
  // and the draft goes, without a refusal after the question.
  running = true;
  hiddenRunning = false;
  refreshCatalog();
  await card.getByText("浏览器运行中", { exact: true }).waitFor();
  await card.getByRole("button", { name: "撤销添加", exact: true }).click();
  await closing.waitFor();
  await shot("undo-add-closing");
  await closing.getByRole("button", { name: "撤销添加", exact: true }).click();
  await card.waitFor({ state: "detached" });
  assert.deepEqual(cancels.slice(1), [{ action: "cancel", id, confirm_close: true }]);
  assert.equal(await page.getByRole("dialog").count(), 0);
  assert.equal(await page.getByRole("alert").filter({ hasText: "撤销添加失败" }).count(), 0);
  assert.deepEqual(errors, []);
  console.log("account browser smoke passed");
} finally {
  await browser.close();
}
