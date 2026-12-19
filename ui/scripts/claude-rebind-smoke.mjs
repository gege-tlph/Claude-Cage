// Real workbench UI with isolated Claude accounts and Desktop fixtures: an
// account card's Claude Desktop, 更换绑定账号 with the import of the original
// Desktop's local Code sessions, and 重新打开 Desktop after the import
// (upstream baf4ff15, 1374c0a0, d9349f03). No request reaches personal data.
// CAGE_SHOTS: a folder for screenshots in Chinese and in English.
import assert from "node:assert/strict";
import path from "node:path";
import { createWorkbench } from "./workbench-fixture.mjs";

const base = process.env.CAGE_UI_URL || "http://127.0.0.1:5178";
const shots = process.env.CAGE_SHOTS || "";
const { browser, page, state, errors } = await createWorkbench({ url: base });

const idA = "a".repeat(24), idB = "b".repeat(24);
const desktopA = "d".repeat(24), desktopB = "e".repeat(24);
const original = () => [
  { number: 1, id: idA, source: "managed", label: "工作账号", email: "old@example.test", organization: "org-old", plan: "Pro",
    enabled: true, status: "changed", desktop_instance_id: desktopA, desktop_status: "ready" },
  { number: 2, id: idB, source: "managed", label: "备用账号", email: "spare@example.test", plan: "Max", enabled: true, status: "ready" },
];
let profiles = original();
let instances = [];
const posted = [];

// Every card's action row stays on one line at 1280 px (an empty usage note
// has no height and does not count).
const oneLineRows = async (label) => {
  const wrapped = await page.$$eval(".claude-profile-actions", (rows) => rows.filter((row) => {
    const boxes = [...row.children].map((child) => child.getBoundingClientRect()).filter((box) => box.height > 0);
    const top = Math.min(...boxes.map((box) => box.top));
    return boxes.some((box) => box.top > top + 10);
  }).length);
  assert.equal(wrapped, 0, label + ": an account card's action row wraps");
};

const shot = async (name) => {
  if (!shots) return;
  await page.waitForTimeout(400); // A dialog's entrance ends.
  await page.screenshot({ path: path.join(shots, name + ".png") });
};

try {
  state.status.ready = state.status.vm_running = true;
  state.status.account_desktops_supported = true;
  state.status.desktop_catalog_revision = 1;
  const resetDesktops = () => {
    instances = [{ id: desktopA, account_id: idA, number: 1, label: "工作账号", running: true, dedicated: false, generation: 7 }];
  };
  resetDesktops();

  await page.route("**/api/claude-accounts*", async (route) => {
    const req = route.request();
    const body = req.method() === "POST" ? req.postDataJSON() : undefined;
    if (body?.action) posted.push(body);
    if (body?.action === "preview_rebind") {
      assert.equal(body.id, idA);
      return route.fulfill({ json: { id: idA, identity: "preview-token", email: "new@example.test", organization: "org-new", plan: "Max" } });
    }
    if (body?.action === "rebind") {
      assert.equal(body.identity, "preview-token");
      const a = profiles.find((p) => p.id === idA);
      Object.assign(a, { status: "ready", email: "new@example.test", organization: "org-new", plan: "Max", rebound: true, desktop_status: "identity_conflict" });
    }
    return route.fulfill({ json: { accounts: profiles, scheduling: { mode: "balanced", switch_policy: "ask" }, detection_status: "signed_out" } });
  });
  await page.route("**/api/desktop-instances**", async (route) => {
    const req = route.request();
    const where = new URL(req.url()).pathname.replace("/api", "");
    if (where === "/desktop-instances" && req.method() === "GET") {
      return route.fulfill({ json: { supported: true, accounts: [], instances, redirects: {}, default_removed: false } });
    }
    if (where === "/desktop-instances" && req.method() === "POST") {
      const { account_id } = req.postDataJSON();
      posted.push({ action: "create-desktop", account_id });
      const created = { id: desktopB, account_id, number: 2, label: "备用账号", running: false, dedicated: false };
      instances = [...instances.filter((item) => item.id !== desktopB), created];
      return route.fulfill({ json: created });
    }
    if (where === "/desktop-instances/reopen-imported") {
      posted.push({ action: "reopen", ...req.postDataJSON() });
      const entry = instances.find((item) => item.id === desktopA);
      entry.imported_sessions = 0;
      entry.generation++;
      return route.fulfill({ json: { id: "job-reopen", running: true } });
    }
    const action = where.match(/^\/desktop-instances\/([^/]+)\/(start|stop|vnc-credentials)$/);
    if (action) {
      if (action[2] === "vnc-credentials") return route.fulfill({ json: { password: "fixture1" } });
      posted.push({ action: "desktop-" + action[2], id: action[1] });
      const target = instances.find((item) => item.id === action[1]);
      if (target) target.running = action[2] === "start";
      return route.fulfill({ json: { id: "job-" + action[2], running: false } });
    }
    return route.fallback();
  });
  await page.route("**/api/agent/jobs/**", (route) => route.fulfill({ json: { id: "job-reopen", running: false } }));

  const openAccounts = async () => {
    await page.reload();
    await page.getByRole("button", { name: "Claude 账号管理", exact: true }).click();
    await page.getByRole("main", { name: "Claude 账号管理", exact: true }).waitFor();
  };
  await openAccounts();
  const cardA = page.getByRole("article", { name: "#01 工作账号", exact: true });
  const cardB = page.getByRole("article", { name: "#02 备用账号", exact: true });

  // Both cards have Claude Desktop, beside 账号浏览器, the same kind of button.
  for (const card of [cardA, cardB]) {
    const desktop = card.getByRole("button", { name: "Claude Desktop", exact: true });
    await desktop.waitFor();
    assert.equal(await desktop.getAttribute("class"), await card.getByRole("button", { name: "账号浏览器", exact: true }).getAttribute("class"));
  }
  // A card signed in to another identity says so, with 更换绑定账号.
  await cardA.getByRole("status").filter({ hasText: "登录身份已改变" }).waitFor();
  await cardA.getByRole("button", { name: "重新授权 Code", exact: true }).waitFor();
  // The state is said once: not again in the usage note.
  assert.equal(await cardA.locator(".claude-quota-age").textContent(), "");
  await oneLineRows("zh");
  await shot("01-cards-zh");

  // Claude Desktop on a card without a Desktop: made for the account, then started.
  await cardB.getByRole("button", { name: "Claude Desktop", exact: true }).click();
  for (let i = 0; i < 50 && !posted.some((p) => p.action === "desktop-start" && p.id === desktopB); i++) await page.waitForTimeout(100);
  assert.deepEqual(posted.filter((p) => p.action === "create-desktop"), [{ action: "create-desktop", account_id: idB }]);
  assert.ok(posted.some((p) => p.action === "desktop-start" && p.id === desktopB), "the new Desktop did not start");

  // 更换绑定账号: confirmed under the button, the import on.
  await openAccounts();
  const rebindButton = cardA.getByRole("button", { name: "更换绑定账号", exact: true });
  await rebindButton.click();
  const dialog = page.getByRole("dialog", { name: "更换「工作账号」的绑定账号？" });
  await dialog.getByText("此账号卡片将从 old@example.test 换到 new@example.test，继续旧会话时对话历史将发给 new@example.test。").waitFor();
  const importSwitch = dialog.getByRole("switch");
  assert.equal(await importSwitch.isChecked(), true);
  await dialog.getByText("导入原 Desktop 的本地 Code 会话").waitFor();
  const below = await rebindButton.boundingBox(), box = await dialog.boundingBox();
  assert.ok(box.y >= below.y + below.height - 1, "the confirmation does not float under its button");
  await shot("02-rebind-dialog-zh");
  await dialog.getByRole("button", { name: "取消", exact: true }).click();
  await dialog.waitFor({ state: "hidden" });
  assert.equal(posted.filter((p) => p.action === "rebind").length, 0);

  await rebindButton.click();
  await dialog.getByRole("button", { name: "更换", exact: true }).click();
  await dialog.waitFor({ state: "hidden" });
  const rebind = posted.find((p) => p.action === "rebind");
  assert.deepEqual(rebind, { action: "rebind", id: idA, identity: "preview-token", import_desktop_history: true });
  // The new identity's quota is read once.
  for (let i = 0; i < 30 && !posted.some((p) => p.action === "refresh" && p.id === idA); i++) await page.waitForTimeout(100);
  assert.ok(posted.some((p) => p.action === "refresh" && p.id === idA));
  // The Desktop still has the earlier login: what to do, in three parts,
  // with the card's own Claude Desktop as the tool.
  const conflict = cardA.getByRole("alert").filter({ hasText: "绑定 Desktop 登录失败" });
  await conflict.waitFor();
  assert.equal(await conflict.locator(".failure-card-lead").textContent(), "绑定 Desktop 登录失败，原因是 Desktop 登录的不是换绑后的账号");
  assert.equal(await conflict.locator(".failure-card-next").textContent(), "解决建议：在 Desktop 中退出登录，再登录 new@example.test");
  await conflict.getByRole("button", { name: "打开 Claude Desktop", exact: true }).waitFor();
  assert.equal(await cardA.getByRole("button", { name: "更换绑定账号", exact: true }).count(), 0);
  await shot("03-after-rebind-zh");

  // The import that did not run.
  profiles.find((p) => p.id === idA).desktop_import_failure = "owner";
  await openAccounts();
  const importFailure = cardA.getByRole("alert").filter({ hasText: "导入 Desktop 本地会话失败" });
  assert.equal(await importFailure.locator(".failure-card-lead").textContent(), "导入 Desktop 本地会话失败，原因是认不出换绑前 Desktop 登录的账号，原会话没有改动");
  assert.equal(await importFailure.locator(".failure-card-next").textContent(), "解决建议：在 Desktop 中先登录一次换绑前的账号，再登录 new@example.test");
  // The Desktop tool is offered once, under the first failure.
  assert.equal(await importFailure.getByRole("button").count(), 0);
  await shot("04-import-failed-zh");

  // Imported after the window listed its sessions: 重新打开 Desktop, confirmed under the button.
  Object.assign(profiles.find((p) => p.id === idA), { desktop_import_failure: undefined, desktop_status: "ready" });
  instances.find((item) => item.id === desktopA).imported_sessions = 3;
  state.status.desktop_catalog_revision++;
  await openAccounts();
  await cardA.getByRole("status").filter({ hasText: "已导入 3 条本地 Code 会话" }).waitFor();
  await cardA.getByRole("button", { name: "重新打开 Desktop", exact: true }).click();
  const reopen = page.getByRole("dialog", { name: "重新打开 Desktop？" });
  await reopen.getByText("Claude Desktop 将重新打开，未保存的工作将丢失，请确认你的工作已保存。").waitFor();
  await shot("05-reopen-zh");
  await reopen.getByRole("button", { name: "重新打开", exact: true }).click();
  await reopen.waitFor({ state: "hidden" });
  assert.deepEqual(posted.find((p) => p.action === "reopen"), { action: "reopen", id: desktopA, account_id: idA, generation: 7 });

  // English.
  profiles = original();
  resetDesktops();
  state.language = { language: "en", active: "en", system: "zh-CN" };
  await page.reload();
  await page.getByRole("button", { name: "Claude accounts", exact: true }).click();
  const cardEnA = page.getByRole("article", { name: "#01 工作账号", exact: true });
  await cardEnA.getByRole("button", { name: "Claude Desktop", exact: true }).waitFor();
  await cardEnA.getByRole("status").filter({ hasText: "Sign-in identity changed" }).waitFor();
  await oneLineRows("en");
  await shot("01-cards-en");
  await cardEnA.getByRole("button", { name: "Change bound account", exact: true }).click();
  const dialogEn = page.getByRole("dialog", { name: "Change the bound account of \"工作账号\"?" });
  await dialogEn.getByText("Import the original Desktop's local Code sessions").waitFor();
  await shot("02-rebind-dialog-en");
  await dialogEn.getByRole("button", { name: "Change", exact: true }).click();
  await dialogEn.waitFor({ state: "hidden" });
  const conflictEn = cardEnA.getByRole("alert").filter({ hasText: "Couldn't bind the Desktop sign-in" });
  assert.equal(await conflictEn.locator(".failure-card-next").textContent(), "Suggestion: Sign out in Desktop, then sign in to new@example.test");
  await shot("03-after-rebind-en");
  profiles.find((p) => p.id === idA).desktop_import_failure = "login";
  await page.reload();
  await page.getByRole("button", { name: "Claude accounts", exact: true }).click();
  await cardEnA.getByRole("alert").filter({ hasText: "Couldn't import the Desktop's local sessions" }).waitFor();
  await shot("04-import-failed-en");
  Object.assign(profiles.find((p) => p.id === idA), { desktop_import_failure: undefined, desktop_status: "ready" });
  instances.find((item) => item.id === desktopA).imported_sessions = 3;
  state.status.desktop_catalog_revision++;
  await page.reload();
  await page.getByRole("button", { name: "Claude accounts", exact: true }).click();
  await cardEnA.getByRole("status").filter({ hasText: "3 local Code sessions imported" }).waitFor();
  await cardEnA.getByRole("button", { name: "Reopen Desktop", exact: true }).click();
  await page.getByRole("dialog", { name: "Reopen Desktop?" }).waitFor();
  await shot("05-reopen-en");

  assert.deepEqual(errors, []);
  console.log("PASS: account card Claude Desktop, 更换绑定账号 with the Desktop session import, 重新打开 Desktop (zh, en)");
} finally {
  await browser.close();
}
