import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createWorkbench } from "./workbench-fixture.mjs";

// Every account has its own account browser, and every sign-in page opens in
// one. The 普通终端 account's card and a manual network's card have the same
// 账号浏览器 button as the others; their browsers get rows under 浏览器 named
// by the account. A sign-in page a program in the environment opened comes as
// an account-link event: the workbench takes it (/browser/account-link) and
// shows the account browser it opened in; one that cannot open shows the
// failure, and one another window took shows nothing. A stand-in for the
// backend; nothing here reaches a running Cage. CAGE_SHOTS: a folder for
// screenshots; CAGE_SHOTS_LANG: zh (default) or en.
const shots = process.env.CAGE_SHOTS || "";
const english = process.env.CAGE_SHOTS_LANG === "en";
const workID = "a".repeat(24);
const defaultID = "d".repeat(24);
const manualID = "c".repeat(24);
const manualDesktop = "e".repeat(24);
const work = { id: workID, number: 1, label: "工作", email: "work@example.test", source: "managed", status: "ready", enabled: true,
  browser_profile: true, browser_instance_id: workID };
const terminal = { id: defaultID, number: 2, label: "", email: "home@example.test", source: "default", status: "ready", enabled: true };
const manual = { id: manualID, number: 3, label: "实验室", email: "lab@example.test", source: "managed", status: "ready", enabled: true,
  desktop_dedicated_network: true, desktop_instance_id: manualDesktop };
const running = new Set();
const instances = () => [
  { id: workID, account_id: workID, number: 1, label: "工作", browser_profile: true, browser_standalone: true, browser_only: true },
  ...(terminal.browser_profile ? [{ id: defaultID, account_id: defaultID, number: 2, label: "home@example.test", browser_profile: true, browser_standalone: true, browser_only: true }] : []),
  { id: manualDesktop, account_id: manualID, number: 3, label: "实验室", browser_profile: Boolean(manual.browser_profile), browser_only: Boolean(manual.browser_profile), dedicated: true },
].map((entry) => ({ ...entry, running: running.has(entry.id), browser_running: running.has(entry.id), generation: 1 }));

const { browser, page, state, errors } = await createWorkbench({ viewport: { width: 1280, height: 860 } });
const en = english ? JSON.parse(readFileSync(new URL("../src/locales/en.json", import.meta.url), "utf8")) : {};
const tr = (text) => en[text] || text;
let step = 0;
const shot = async (name) => {
  if (!shots) return;
  await page.waitForTimeout(300);
  await page.screenshot({ path: `${shots}/${String(++step).padStart(2, "0")}-${name}-${english ? "en" : "zh"}.png`, animations: "disabled" });
};

const created = [];
const actions = [];
const taken = [];
// The events the next connection of the browser event stream sends.
let events = [];
const send = async (id) => {
  events.push(`event: account-link\ndata: ${JSON.stringify({ id })}\n\n`);
  for (let i = 0; i < 100 && events.length; i++) await page.waitForTimeout(50);
  assert.equal(events.length, 0, "the event stream did not connect again");
};
await page.route(/\/api\/browser\/events(\?|$)/, (route) => {
  const body = "retry: 100\n\n" + events.join("");
  events = [];
  return route.fulfill({ contentType: "text/event-stream", body });
});
await page.route("**/api/claude-accounts*", (route) => route.fulfill({ json: {
  accounts: [work, terminal, manual], detection_status: "ready", scheduling: { mode: "balanced", switch_policy: "ask" },
} }));
await page.route("**/api/claude-account-browsers", (route) => {
  const body = route.request().postDataJSON();
  created.push(body.account_id);
  if (body.account_id === defaultID) Object.assign(terminal, { browser_profile: true, browser_instance_id: defaultID });
  if (body.account_id === manualID) Object.assign(manual, { browser_profile: true, browser_instance_id: manualDesktop });
  return route.fulfill({ json: instances().find((entry) => entry.account_id === body.account_id) });
});
await page.route("**/api/desktop-instances", (route) => route.fulfill({ json: {
  supported: true, instances: instances(), accounts: [], redirects: {},
} }));
await page.route("**/api/desktop-instances/*/*", (route) => {
  const [target, action] = new URL(route.request().url()).pathname.split("/").slice(-2);
  if (action === "vnc-credentials") return route.fulfill({ json: { native_input: false, display_scale: 1 } });
  if (route.request().method() !== "POST") return route.fallback();
  actions.push(target + ":" + action);
  if (action === "stop") running.delete(target);
  else running.add(target);
  return route.fulfill({ json: { id: action, running: false } });
});
// The workbench takes the page: the manual network's sign-in opens in its
// browser; the second cannot open; the third another window took.
const failure = { level: "error", lead: "打开账号浏览器失败", reason: "原因是此账号的手动网络不存在", next: "在账号出口里选择代理节点或「跟随环境出口」", tools: [] };
const failureText = "打开账号浏览器失败，原因是此账号的手动网络不存在。解决建议：在账号出口里选择代理节点或「跟随环境出口」。";
await page.route("**/api/browser/account-link", (route) => {
  const { id } = route.request().postDataJSON();
  taken.push(id);
  if (id === "first") {
    // The controller gave the account its browser on its Desktop's display.
    Object.assign(manual, { browser_profile: true, browser_instance_id: manualDesktop });
    running.add(manualDesktop);
    state.status = { ...state.status, desktop_catalog_revision: state.status.desktop_catalog_revision + 1 };
    return route.fulfill({ json: { desktop_instance_id: manualDesktop, account_id: manualID } });
  }
  if (id === "second") {
    const header = Buffer.from(JSON.stringify(failure)).toString("base64").replace(/\+/g, "-").replace(/\//g, "_");
    return route.fulfill({ status: 400, contentType: "text/plain; charset=utf-8", headers: { "X-Cage-Failure": header }, body: failureText });
  }
  return route.fulfill({ status: 404, body: "404 page not found" });
});

try {
  if (english) state.language = { ...state.language, language: "en", active: "en" };
  state.status = { ...state.status, ready: true, vm_running: true, account_desktops_supported: true, desktop_catalog_revision: 1 };
  await page.reload();
  const nav = page.getByRole("navigation", { name: tr("主导航") });
  await nav.getByRole("button", { name: tr("Claude 账号管理"), exact: true }).click();

  // The same button on every card, the 普通终端 account's and the manual
  // network's included.
  const card = (name) => page.locator("article.claude-profile").filter({ hasText: name });
  const button = (name) => card(name).getByRole("button", { name: tr("账号浏览器"), exact: true });
  await button("home@example.test").waitFor();
  await card("home@example.test").getByText(tr("普通终端账号"), { exact: true }).waitFor();
  const looks = await Promise.all(["工作", "home@example.test", "实验室"].map((name) => button(name).getAttribute("class")));
  assert.deepEqual(new Set(looks).size, 1, "the 账号浏览器 buttons differ: " + looks);
  for (const name of ["工作", "home@example.test", "实验室"]) {
    // One line: every item starts above the bottom of every other.
    const boxes = await card(name).locator(".claude-profile-actions > *").evaluateAll((items) => items
      .map((item) => item.getBoundingClientRect()).filter((box) => box.height > 0).map((box) => [box.top, box.bottom]));
    assert.ok(Math.max(...boxes.map(([top]) => top)) < Math.min(...boxes.map(([, bottom]) => bottom)), `${name}: the card's actions wrap: ${JSON.stringify(boxes)}`);
  }
  await shot("cards");

  // The 普通终端 account's browser: made for it, then opened; its row is
  // under 浏览器, named by the account.
  await button("home@example.test").click();
  await page.locator("#desktop-pane-" + defaultID).waitFor();
  assert.deepEqual(created, [defaultID]);
  assert.deepEqual(actions, [defaultID + ":browser"]);
  const rows = nav.getByRole("group", { name: tr("账号浏览器"), exact: true });
  const defaultRow = rows.getByRole("button", { name: "#02 home@example.test" });
  await defaultRow.waitFor();
  assert.equal(await defaultRow.getAttribute("aria-pressed"), "true");
  await shot("default-browser-row");

  // A sign-in page a program on the manual network opened: its browser
  // shows, with its row beside the 普通终端 account's.
  await page.getByRole("navigation", { name: tr("主导航") }).getByRole("button", { name: tr("Claude 账号管理"), exact: true }).click();
  await send("first");
  const manualRow = rows.getByRole("button", { name: "#03 实验室" });
  await manualRow.waitFor();
  await page.locator("#desktop-pane-" + manualDesktop).waitFor();
  for (let i = 0; i < 50 && (await manualRow.getAttribute("aria-pressed")) !== "true"; i++) await page.waitForTimeout(50);
  assert.equal(await manualRow.getAttribute("aria-pressed"), "true");
  assert.equal(await defaultRow.getAttribute("aria-pressed"), "false");
  await shot("link-opened");

  // One that cannot open: the failure, and nothing else opens.
  await send("second");
  const notice = page.locator(".notice");
  await notice.waitFor();
  const shown = await notice.textContent();
  assert.match(shown, new RegExp(tr("打开账号浏览器失败")));
  await shot("link-failed");
  await notice.getByRole("button", { name: tr("关闭") }).click();

  // Another window took it: nothing shows.
  await send("third");
  for (let i = 0; i < 50 && taken.length < 3; i++) await page.waitForTimeout(50);
  await page.waitForTimeout(300);
  assert.equal(await notice.count(), 0);
  assert.deepEqual(taken, ["first", "second", "third"]);
  assert.deepEqual(errors, []);
  console.log("account link smoke: PASS");
} finally {
  await browser.close();
}
