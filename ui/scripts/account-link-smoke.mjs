import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createWorkbench, revealDesktopTitleBar } from "./workbench-fixture.mjs";

// A Claude sign-in page opens in the account browser on the network of the
// terminal that started it. 普通终端 has one before any account: its row is
// under 浏览器, and the 普通终端 account's name takes it over, on the same
// display. With an exit that account has a second browser on it, the one its
// card opens; a manual network's runs on that network. The browser's own page
// shows at once and waits for the job that opens it; one that cannot open
// shows why there, on the veil, in a failure card that names the account and
// the node. A page another window took shows nothing. Two windows hear of every
// page: the one that gets it shows what became of it. A stand-in for the backend; nothing here reaches a running
// Cage. CAGE_SHOTS: a folder for screenshots; CAGE_SHOTS_LANG: zh (default) or
// en.
const shots = process.env.CAGE_SHOTS || "";
const english = process.env.CAGE_SHOTS_LANG === "en";
const plainDisplay = "f".repeat(24);
const workID = "a".repeat(24);
const defaultID = "d".repeat(24);
const manualID = "c".repeat(24);
const manualDesktop = "e".repeat(24);
const work = { id: workID, number: 1, label: "工作", email: "work@example.test", source: "managed", status: "ready", enabled: true,
  browser_profile: true, browser_instance_id: workID };
const card = { id: defaultID, number: 2, label: "", email: "home@example.test", source: "default", status: "ready", enabled: true };
const manual = { id: manualID, number: 3, label: "实验室", email: "lab@example.test", source: "managed", status: "ready", enabled: true,
  desktop_dedicated_network: true, desktop_instance_id: manualDesktop };
const nodes = [{ id: "jp", name: "日本 01", protocol: "ss", server: "jp.example.test" }];
let accounts = [];
let plain = false;
const running = new Set();
const instances = () => [
  { id: "default", label: "默认 Desktop" },
  ...(plain ? [{ id: plainDisplay, terminal_browser: true, browser_profile: true, browser_standalone: true, browser_only: true,
    ...(accounts.includes(card) && !card.proxy_node_id ? { account_id: defaultID, number: 2, label: "home@example.test", account_bound: true } : { label: "普通终端" }) }] : []),
  ...(accounts.includes(work) ? [{ id: workID, account_id: workID, number: 1, label: "工作", browser_profile: true, browser_standalone: true, browser_only: true, account_bound: true }] : []),
  ...(card.browser_profile ? [{ id: defaultID, account_id: defaultID, number: 2, label: "home@example.test", browser_profile: true, browser_standalone: true, browser_only: true,
    account_bound: true, dedicated: true, proxy_node_id: card.proxy_node_id }] : []),
  ...(accounts.includes(manual) ? [{ id: manualDesktop, account_id: manualID, number: 3, label: "实验室", browser_profile: Boolean(manual.browser_profile), browser_only: Boolean(manual.browser_profile), account_bound: true, dedicated: true }] : []),
].map((entry) => ({ ...entry, running: running.has(entry.id), browser_running: running.has(entry.id), generation: 1 }));

const { browser, context, page, state, errors } = await createWorkbench({ viewport: { width: 1280, height: 860 } });
const en = english ? JSON.parse(readFileSync(new URL("../src/locales/en.json", import.meta.url), "utf8")) : {};
const tr = (text, ...values) => values.reduce((out, value, i) => out.replace(`{${i}}`, value), en[text] || text);
let step = 0;
// variant: a letter for another look of the step before.
const shot = async (name, variant = "") => {
  if (!variant) step++;
  if (!shots) return;
  await page.waitForTimeout(300);
  await page.screenshot({ path: `${shots}/${String(step).padStart(2, "0")}${variant}-${name}-${english ? "en" : "zh"}.png`, animations: "disabled" });
};
const eventually = async (check, message) => {
  for (let i = 0; i < 100; i++) {
    if (await check()) return;
    await page.waitForTimeout(50);
  }
  assert.fail(message);
};

const created = [];
const actions = [];
const taken = [];
// What the next 账号浏览器 actions fail with, one each.
const refusals = [];
// The events the next connection of each window's browser event stream sends.
const events = new Map();
const send = async (id) => {
  for (const window of context.pages()) events.set(window, [...(events.get(window) || []), `event: account-link\ndata: ${JSON.stringify({ id })}\n\n`]);
  await eventually(() => ![...events.values()].flat().length && taken.includes(id), `${id}: the page was not taken`);
};
const changed = () => { state.status = { ...state.status, desktop_catalog_revision: state.status.desktop_catalog_revision + 1 }; };
await context.route(/\/api\/browser\/events(\?|$)/, (route) => {
  const window = route.request().frame().page();
  const body = "retry: 100\n\n" + (events.get(window) || []).join("");
  events.delete(window);
  return route.fulfill({ contentType: "text/event-stream", body });
});
await context.route("**/api/proxy", (route) => route.request().method() === "GET"
  ? route.fulfill({ json: { selected: "", sources: [{ id: "s", name: "Nodes", nodes }] } }) : route.fallback());
await context.route("**/api/claude-accounts*", (route) => route.fulfill({ json: {
  accounts, detection_status: accounts.length ? "ready" : "signed_out", scheduling: { mode: "balanced", switch_policy: "ask" },
} }));
await context.route("**/api/claude-account-browsers", (route) => {
  const body = route.request().postDataJSON();
  created.push(body.account_id);
  if (body.account_id === defaultID && card.proxy_node_id) Object.assign(card, { browser_profile: true, browser_instance_id: defaultID });
  return route.fulfill({ json: instances().find((entry) => entry.account_id === body.account_id) });
});
await context.route("**/api/desktop-instances", (route) => route.fulfill({ json: {
  supported: true, instances: instances(), accounts: [], redirects: {},
} }));
await context.route("**/api/desktop-instances/*/*", (route) => {
  const [target, action] = new URL(route.request().url()).pathname.split("/").slice(-2);
  if (action === "vnc-credentials") return route.fulfill({ json: { native_input: false, display_scale: 1 } });
  if (route.request().method() !== "POST") return route.fallback();
  actions.push(target + ":" + action);
  const failure = refusals.shift();
  if (failure) return route.fulfill({ json: { id: action, running: false, error: "joined", failure } });
  if (action === "stop") running.delete(target);
  else running.add(target);
  return route.fulfill({ json: { id: action, running: false } });
});
// The workbench takes a page: 普通终端's, the manual network's, one that
// cannot open, and one another window took.
const exitFailure = { level: "error", lead: "打开账号浏览器失败", reason: "原因是所选节点没有通过出口检查：出口位于中国大陆", subject: "日本 01",
  account: { number: 2, label: "home@example.test" }, next: "在「网络与代理」查看该节点，或在账号设置里换一个出口", tools: ["account-exit", "settings:network", "log"], target: defaultID };
const startFailure = { level: "error", lead: "打开账号浏览器失败", reason: "原因是浏览器窗口没有启动", account: { number: 2, label: "home@example.test" },
  next: "重新打开；仍失败时导出诊断包", tools: ["diagnostics", "log"] };
const busyFailure = { level: "error", lead: "打开账号浏览器失败", reason: "原因是另一个操作仍在进行", account: { label: "普通终端" }, next: "等它结束后重新打开" };
const refuse = (route, failure, status = 400) => route.fulfill({ status, contentType: "text/plain; charset=utf-8", body: "joined",
  headers: { "X-Cage-Failure": Buffer.from(JSON.stringify(failure)).toString("base64").replace(/\+/g, "-").replace(/\//g, "_") } });
// The jobs that open a page: held ones end when the test says so.
const jobs = new Map(), held = new Set();
const end = (id) => {
  const job = jobs.get("job-" + id);
  job.ended = true;
  if (!job.failure) running.add(job.display);
  changed();
};
await context.route("**/api/agent/jobs/*", (route) => {
  const id = new URL(route.request().url()).pathname.split("/").at(-1);
  const job = jobs.get(id);
  if (!job) return route.fallback();
  return route.fulfill({ json: { id, kind: "desktop-instance-browser", target: job.display, running: !job.ended,
    ...(job.ended && job.failure ? { error: "joined", failure: job.failure } : {}) } });
});
// The window each page went to, and how many asked for it.
const winner = new Map(), asked = new Map();
await context.route("**/api/browser/account-link", async (route) => {
  const { id } = route.request().postDataJSON();
  asked.set(id, (asked.get(id) || 0) + 1);
  // The controller gives a page once.
  if (id !== "elsewhere" && winner.has(id)) return route.fulfill({ status: 404, body: "404 page not found" });
  winner.set(id, route.request().frame().page());
  taken.push(id);
  // The reply names the browser and the job that opens it there; the browser
  // runs, or does not, only once that job has ended (end).
  const opens = (display, account_id = "", failure = null) => {
    const job = { id: "job-" + id, kind: "desktop-instance-browser", target: display, running: true };
    jobs.set(job.id, { display, failure });
    changed();
    if (!held.has(id)) setTimeout(() => end(id), 300);
    return route.fulfill({ json: { desktop_instance_id: display, account_id, job } });
  };
  if (id.startsWith("plain")) {
    plain = true;
    return opens(plainDisplay);
  }
  if (id === "manual") {
    Object.assign(manual, { browser_profile: true, browser_instance_id: manualDesktop });
    return opens(manualDesktop, manualID);
  }
  if (id === "refused") return opens(defaultID, defaultID, exitFailure);
  if (id === "both-busy") {
    // The operation that keeps this window waiting, then is given up on.
    await new Promise((resolve) => setTimeout(resolve, 400));
    return refuse(route, busyFailure);
  }
  return route.fulfill({ status: 404, body: "404 page not found" });
});

try {
  if (english) state.language = { ...state.language, language: "en", active: "en" };
  state.status = { ...state.status, ready: true, vm_running: true, account_desktops_supported: true, desktop_catalog_revision: 1 };
  await page.reload();
  const nav = page.getByRole("navigation", { name: tr("主导航") });
  const rows = nav.getByRole("group", { name: tr("账号浏览器"), exact: true });
  const row = (name) => rows.getByRole("button", { name, exact: true });
  const pressed = async (name, value = "true") => (await row(name).getAttribute("aria-pressed")) === value;
  const accountsPage = () => nav.getByRole("button", { name: tr("Claude 账号管理"), exact: true }).click();
  const plainName = tr("普通终端"), cardName = "#02 home@example.test";
  await nav.waitFor();

  // No account at all: a plain terminal's sign-in page has its browser.
  // Its page and row show before it runs, with the wait on the veil.
  held.add("plain-1");
  await send("plain-1");
  const pane = page.locator("#desktop-pane-" + plainDisplay);
  await pane.getByRole("heading", { name: tr("正在打开账号浏览器"), exact: true }).waitFor();
  const working = rows.getByRole("button", { name: plainName + " " + tr("· 处理中"), exact: true });
  await eventually(async () => (await working.getAttribute("aria-pressed")) === "true", "the row of the browser being opened is not lit");
  await shot("plain-terminal-waits");
  end("plain-1");
  await row(plainName).waitFor();
  await eventually(() => pressed(plainName), "普通终端's browser is not in front");
  await pane.locator(".desktop-not-started").waitFor({ state: "detached" });
  // Its row alone is lit, not Claude Desktop's.
  assert.equal(await nav.locator(".account-desktop-row.active").count(), 1);
  await revealDesktopTitleBar(page, pane);
  assert.equal(await pane.locator(".account-browser-heading .account-desktop-label").textContent(), plainName);
  await pane.getByText(tr("跟随环境出口"), { exact: true }).waitFor();
  // It signs no account in to Code itself and has no Desktop.
  assert.equal(await pane.getByRole("button", { name: tr("授权 Code"), exact: true }).count(), 0);
  await pane.locator(".account-browser-actions > button").first().click();
  const menu = page.locator(".account-browser-menu");
  await menu.waitFor();
  assert.equal(await menu.getByRole("menuitem", { name: "Claude Desktop" }).count(), 0);
  await page.keyboard.press("Escape");
  await menu.waitFor({ state: "detached" });
  assert.equal(await rows.locator(".account-desktop-row").count(), 1);
  await shot("plain-terminal-no-accounts");

  // Accounts appear: the 普通终端 account names that row, its card opens that
  // browser, and no other account got one.
  accounts = [work, card, manual];
  changed();
  await row(cardName).waitFor();
  assert.equal(await row(plainName).count(), 0);
  await accountsPage();
  const profile = (name) => page.locator("article.claude-profile").filter({ hasText: name });
  const button = (name) => profile(name).getByRole("button", { name: tr("账号浏览器"), exact: true });
  await button("home@example.test").waitFor();
  await profile("home@example.test").getByText(tr("普通终端账号"), { exact: true }).waitFor();
  await profile("home@example.test").getByText(tr("浏览器运行中"), { exact: true }).waitFor();
  const looks = await Promise.all(["工作", "home@example.test", "实验室"].map((name) => button(name).getAttribute("class")));
  assert.deepEqual(new Set(looks).size, 1, "the 账号浏览器 buttons differ: " + looks);
  for (const name of ["工作", "home@example.test", "实验室"]) {
    // One line: every item starts above the bottom of every other.
    const boxes = await profile(name).locator(".claude-profile-actions > *").evaluateAll((items) => items
      .map((item) => item.getBoundingClientRect()).filter((box) => box.height > 0).map((box) => [box.top, box.bottom]));
    assert.ok(Math.max(...boxes.map(([top]) => top)) < Math.min(...boxes.map(([, bottom]) => bottom)), `${name}: the card's actions wrap: ${JSON.stringify(boxes)}`);
  }
  await shot("cards");
  await button("home@example.test").click();
  await pane.waitFor();
  await eventually(() => actions.length === 1, "the card did not open the browser");
  assert.deepEqual(created, [defaultID]);
  assert.deepEqual(actions, [plainDisplay + ":browser"]);
  assert.equal(await rows.locator(".account-desktop-row").count(), 1);
  await shot("default-account-row");

  // With an exit: its card opens a browser on the exit, and 普通终端 keeps
  // its own.
  card.proxy_node_id = "jp";
  changed();
  await row(plainName).waitFor();
  await accountsPage();
  await profile("home@example.test").getByText("日本 01", { exact: true }).first().waitFor();
  await button("home@example.test").click();
  await page.locator("#desktop-pane-" + defaultID).waitFor();
  await revealDesktopTitleBar(page, page.locator("#desktop-pane-" + defaultID));
  await page.locator("#desktop-pane-" + defaultID).getByText("日本 01", { exact: true }).waitFor();
  await eventually(() => actions.at(-1) === defaultID + ":browser", "the card's browser was not opened");
  await eventually(() => pressed(cardName), "the card's browser is not in front");
  assert.equal(await pressed(plainName, "false"), true);
  await shot("two-rows-with-exit");
  await send("plain-2");
  await eventually(() => pressed(plainName), "a plain terminal's page left 普通终端's browser");

  // A program on the manual network: its browser, on that network.
  await send("manual");
  await row("#03 实验室").waitFor();
  await eventually(() => pressed("#03 实验室"), "the manual network's browser is not in front");
  await revealDesktopTitleBar(page, page.locator("#desktop-pane-" + manualDesktop));
  await page.locator("#desktop-pane-" + manualDesktop).getByText(tr("已有手动网络"), { exact: true }).waitFor();
  await shot("manual-network");

  // One that cannot open: its own page says why, on the veil, in a failure
  // card with its tools, and nowhere else; its row is marked.
  running.delete(defaultID);
  changed();
  await row(cardName).waitFor({ state: "detached" });
  await send("refused");
  const onVeil = "[id^=desktop-pane-] .environment-veil.with-card .failure-card";
  const failed = page.locator(onVeil);
  const ownPage = page.locator("#desktop-pane-" + defaultID);
  const failedRow = rows.getByRole("button", { name: cardName + " " + tr("· 打开失败"), exact: true });
  await failed.waitFor();
  assert.equal(await page.locator(".notice").count(), 0);
  assert.equal(await ownPage.locator(".failure-card").count(), 1);
  assert.equal(await failedRow.getAttribute("aria-pressed"), "true");
  assert.equal(await failedRow.locator(".status-icon[data-state=fail]").count(), 1);
  assert.equal(await rows.locator("[aria-pressed=true]").count(), 1);
  assert.equal(await ownPage.getByRole("heading", { name: tr("账号浏览器未启动"), exact: true }).count(), 0);
  // Its first line names the account, as its row does, and the node.
  const lead = (window = page) => window.locator(onVeil + " .failure-card-lead").textContent();
  const why = tr("，") + tr("原因是所选节点没有通过出口检查：{0}", tr("出口位于中国大陆")).replace(tr("所选节点"), tr("「{0}」", "日本 01"));
  const opened = (name) => tr("打开「{0}」的账号浏览器失败", name);
  assert.equal(await lead(), opened(cardName) + why);
  assert.equal(await failed.locator(".failure-card-next").textContent(),
    tr("解决建议") + tr("：") + tr("在「网络与代理」查看该节点，或在账号设置里换一个出口"));
  const tools = async () => failed.locator(".failure-card-tools button").evaluateAll((items) => items.map((item) => item.textContent.trim()));
  assert.deepEqual(await tools(), ["账号出口", "网络与代理", "操作日志", "关闭"].map((text) => tr(text)));
  // 关闭 is a button as the others beside it.
  const alike = await failed.locator(".failure-card-tools button").evaluateAll((items) => items.map((item) => {
    const style = getComputedStyle(item), box = item.getBoundingClientRect();
    return [box.top, box.height, style.fontSize, style.fontWeight, style.borderRadius, style.paddingLeft].join(" ");
  }));
  assert.equal(new Set(alike).size, 1, "the card's buttons differ: " + JSON.stringify(alike));
  await shot("failure-card");
  // The privacy mask hides the email there too, at once.
  const mask = page.getByRole("button", { name: tr("隐私打码"), exact: true });
  await mask.click();
  await eventually(async () => await lead() === opened("#02 ••••••") + why, "the card names the account under the privacy mask");
  assert.ok(!(await page.locator("body").innerHTML()).includes("home@example.test"));
  await shot("failure-card-masked", "b");
  await mask.click();
  await eventually(async () => await lead() === opened(cardName) + why, "the card lost the account's name");
  // 账号出口 opens the account's settings on its card.
  await failed.getByRole("button", { name: tr("账号出口"), exact: true }).click();
  await profile("home@example.test").locator(".claude-profile-config").waitFor();
  assert.equal(await page.locator(".claude-profile-config").count(), 1);
  await shot("failure-account-exit");
  // Its row still says it, and leads back to the card; 关闭 there goes back to
  // the page that was in front when the page came, and the row goes.
  await failedRow.click();
  await failed.waitFor();
  await failed.getByRole("button", { name: tr("关闭"), exact: true }).click();
  await failedRow.waitFor({ state: "detached" });
  await page.locator("#desktop-pane-" + manualDesktop).waitFor();

  // The card's own button fails: 重新打开 carries it through, and 关闭 goes
  // back to the accounts page.
  refusals.push(startFailure, startFailure);
  await accountsPage();
  await button("home@example.test").click();
  await failed.waitFor();
  assert.deepEqual(await tools(), ["重新打开", "导出诊断包", "操作日志", "关闭"].map((text) => tr(text)));
  assert.equal(await lead(), opened(cardName) + tr("，") + tr("原因是浏览器窗口没有启动"));
  await shot("failure-card-reopen");
  await failed.getByRole("button", { name: tr("关闭"), exact: true }).click();
  await failed.waitFor({ state: "detached" });
  assert.equal(await failedRow.count(), 0);
  await button("home@example.test").click();
  await failed.waitFor();
  await failed.getByRole("button", { name: tr("重新打开"), exact: true }).click();
  await failed.waitFor({ state: "detached" });
  await row(cardName).waitFor();
  assert.deepEqual(actions.slice(-3), Array(3).fill(defaultID + ":browser"));
  assert.equal(await ownPage.locator(".desktop-not-started").count(), 0);

  // Another window took it: nothing shows.
  await send("elsewhere");
  await page.waitForTimeout(300);
  assert.equal(await page.locator(".notice").count(), 0);
  assert.equal(await failed.count(), 0);
  await page.locator("#desktop-pane-" + defaultID).waitFor();
  assert.deepEqual(taken, ["plain-1", "plain-2", "manual", "refused", "elsewhere"]);

  // Two windows hear of the same page. The one that got it waits and says it
  // was given up on; then one opens the next page. The other stays where it
  // was, both times.
  const second = await context.newPage();
  await second.goto(page.url());
  await second.getByRole("navigation", { name: tr("主导航") }).waitFor();
  await page.bringToFront();
  const windows = [page, second];
  const cards = () => Promise.all(windows.map((window) => window.locator(onVeil).count()));
  const panes = () => Promise.all(windows.map((window) => window.locator("#desktop-pane-" + plainDisplay).count()));
  // Both windows know that its browser stopped; the next page opens it.
  running.delete(plainDisplay);
  const at = (window) => windows.map((item) => Number(item === window));
  for (const window of windows) {
    await window.getByRole("navigation", { name: tr("主导航") }).getByRole("button", { name: tr("Claude 账号管理"), exact: true }).click();
    await window.locator("article.claude-profile").first().waitFor();
  }
  await send("both-busy");
  await eventually(async () => (await cards()).includes(1), "no window said why the page did not open");
  await page.waitForTimeout(300);
  assert.equal(asked.get("both-busy"), 2);
  const busyWindow = winner.get("both-busy"), idleWindow = windows.find((window) => window !== busyWindow);
  assert.deepEqual(await cards(), at(busyWindow));
  assert.equal(await lead(busyWindow), opened(tr("普通终端")) + tr("，") + tr("原因是另一个操作仍在进行"));
  assert.equal(await idleWindow.locator(".notice").count(), 0);
  assert.equal(await idleWindow.locator("article.claude-profile").first().isVisible(), true);
  await busyWindow.getByRole("button", { name: tr("关闭"), exact: true }).last().click();
  await busyWindow.locator("article.claude-profile").first().waitFor();
  await send("plain-both");
  await eventually(async () => (await panes()).includes(1), "no window opened the page");
  await page.waitForTimeout(300);
  assert.equal(asked.get("plain-both"), 2);
  assert.deepEqual(await panes(), at(winner.get("plain-both")));
  assert.deepEqual(await cards(), [0, 0]);
  assert.deepEqual(errors, []);
  console.log("account link smoke: PASS");
} catch (error) {
  if (shots) await page.screenshot({ path: `${shots}/error.png` }).catch(() => {});
  throw error;
} finally {
  await browser.close();
}
