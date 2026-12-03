import assert from "node:assert/strict";
import { chooseInline, createWorkbench } from "./workbench-fixture.mjs";

// The account browser (upstream 3fef1ebc, 67548fdf) in our UI: 添加账号 →
// 账号浏览器 (version A), its pane with 打开 ▾ floating under its button
// (version B), its card, and a route change while it runs, which names the
// closing windows (version B; user, 2026-12-03). A stand-in for the backend;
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
let routeApplied = false;
const created_with = [];
const actions = [];
const changes = [];
const instance = () => ({
  id, account_id: id, number: draft.number, label: "", proxy_node_id: draft.proxy_node_id, proxy_via_id: draft.proxy_via_id,
  browser_profile: true, browser_only: true, running, generation: 1, dedicated: true,
});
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
    // The windows close first, once the user agreed (accountRouteRecovery).
    if (running && !body.confirm_close) return asks(route, "account-route-confirm-close");
    running = false;
    draft.proxy_node_id = body.proxy_node_id;
  }
  return route.fulfill({ json: {
    accounts: created ? [work, draft] : [work],
    detection_status: "signed_out", scheduling: { mode: "balanced", switch_policy: "ask" },
  } });
});
await page.route("**/api/claude-account-browsers", (route) => {
  const body = route.request().postDataJSON();
  created_with.push(body);
  if (!routeApplied && !body.confirm_apply) return asks(route, "account-route-confirm");
  routeApplied = true;
  created = true;
  Object.assign(draft, { proxy_node_id: body.proxy_node_id, proxy_via_id: body.proxy_via_id });
  state.status = { ...state.status, job: { id: "route-job", kind: "proxy", running: false, error: "" } };
  return route.fulfill({ json: { ...instance(), apply_job: "route-job" } });
});
await page.route("**/api/desktop-instances", (route) => route.fulfill({ json: {
  supported: true, instances: created ? [instance()] : [], accounts: [], redirects: {},
} }));
await page.route("**/api/desktop-instances/" + id + "/*", (route) => {
  const action = new URL(route.request().url()).pathname.split("/").at(-1);
  if (action === "vnc-credentials") return route.fulfill({ json: { native_input: false, display_scale: 1 } });
  if (route.request().method() !== "POST") return route.fallback();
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

  // The pane: number, route as 前置 → 出口, then 打开 ▾, 授权 Code, 关闭.
  const header = pane.locator("header");
  assert.equal(await header.locator(".account-desktop-label").textContent(), "#02");
  assert.equal(await header.locator(".account-browser-route").textContent(), "香港 01 → VPS 日本");
  const buttons = await header.evaluate((el) => [...el.querySelectorAll(":scope > .account-browser-actions > button, :scope > button")].map((b) => b.textContent.trim()));
  assert.deepEqual(buttons, ["打开", "授权 Code", "关闭"]);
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

  // A Desktop signed in as another card's identity: a red pill, and the
  // failure on its own line.
  Object.assign(draft, { desktop_status: "identity_conflict", desktop_conflict: workID });
  await page.getByRole("button", { name: "工作台", exact: true }).click();
  await page.getByRole("navigation", { name: "主导航" }).getByRole("button", { name: "Claude 账号管理", exact: true }).click();
  await card.getByText("Desktop 登录身份不符", { exact: true }).waitFor();
  assert.equal(await card.locator('.claude-status-pill[data-conflict="true"]').count(), 1);
  assert.equal(await card.getByRole("alert").textContent(),
    "绑定 Desktop 登录失败，原因是登录身份已属于「#01 工作」。解决建议：在账号浏览器中登录另一个账号后重新授权。");
  await shot("card-conflict");
  assert.deepEqual(errors, []);
  console.log("account browser smoke passed");
} finally {
  await browser.close();
}
