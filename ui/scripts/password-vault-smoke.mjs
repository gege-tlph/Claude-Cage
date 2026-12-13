import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { createWorkbench, openSettings } from "./workbench-fixture.mjs";
const output = (process.env.CAGE_VAULT_CAPTURE || fileURLToPath(new URL("../../docs/test-reports/2026-11-05-password-vault/", import.meta.url))).replace(/[\\/]?$/, "/");
await fs.mkdir(output, { recursive: true });
let clipboard = "";
// The system's sign-in: each verification takes the next answer (default: verified).
const systemAnswers = [];
const { browser, page, state, errors } = await createWorkbench({ nativeRequest: async ({ action, text, operation }) => {
  if (action === "clipboardWrite") { clipboard = text; return true; }
  if (action === "verifySystemAccount") return operation === "status" ? { available: true } : systemAnswers.shift() || { verified: true, proof: "fixture-system-proof" };
  return null;
} });
let entries = [], blocked = [], candidate = null, filled = null, sequence = 0, fillFailure = "";
// The backend's reveal: the account password or a system proof, then a
// grace for a minute; "forget" ends it (vault_http.go).
const reveals = [], forgotten = [];
let grace = "", graces = 0;
await page.route("**/api/vault**", async route => {
  const req = route.request(), input = req.method() === "POST" ? req.postDataJSON() : {};
  if (!state.account.unlocked) return route.fulfill({ status: 423, contentType: "text/plain; charset=utf-8", body: "Cage lite 已锁定" });
  const redacted = value => { const { password, ...rest } = value; return rest; };
  const refuse = body => route.fulfill({ status: 400, contentType: "text/plain; charset=utf-8", body });
  if (new URL(req.url()).pathname === "/api/vault/browser") {
    if (input.action === "status") return route.fulfill({ json: {
      available: true, origin: "https://mail.example.test", document: "fixture-document",
      entries: entries.filter(e => e.origin === "https://mail.example.test").map(redacted),
      candidates: candidate ? [{ ...redacted(candidate), update: entries.some(e => e.origin === candidate.origin && e.username === candidate.username) }] : [],
    } });
    if (input.action === "fill") {
      if (fillFailure) return refuse(fillFailure);
      assert.equal(input.document, "fixture-document"); filled = input.id;
    }
    if (input.action === "save") {
      const existing = entries.find(e => e.origin === candidate.origin && e.username === candidate.username);
      if (existing) existing.password = candidate.password;
      else entries.push({ ...candidate, id: `saved-${++sequence}` });
      candidate = null;
    }
    if (input.action === "never") { blocked.push(candidate.origin); candidate = null; }
    if (input.action === "dismiss") candidate = null;
    return route.fulfill({ json: { ok: true } });
  }
  if (req.method() === "GET") return route.fulfill({ json: { entries: entries.map(redacted), blocked } });
  if (input.action === "save") {
    const entry = input.entry;
    if (entries.some(e => e.origin === entry.origin && e.username === entry.username && e.id !== entry.id)) return refuse("此网站已有同名账号");
    const existing = entries.find(e => e.id === entry.id);
    if (existing) Object.assign(existing, entry, { password: entry.password || existing.password });
    else entries.push({ ...entry, id: `saved-${++sequence}` });
  }
  if (input.action === "forget") { forgotten.push(input.grace); if (input.grace === grace) grace = ""; }
  if (input.action === "reveal") {
    reveals.push(input);
    const password = entries.find(e => e.id === input.id).password;
    if (input.grace) return input.grace === grace ? route.fulfill({ json: { password } }) : refuse("免验证时间已结束，请重新验证");
    if (input.system_proof && input.system_proof !== "fixture-system-proof") return refuse("系统账户验证已失效，请重新验证");
    if (!input.system_proof && input.account_password !== state.accountPassword) return refuse("密码不正确");
    grace = `fixture-grace-${++graces}`;
    return route.fulfill({ json: { password, grace, grace_seconds: 60 } });
  }
  if (input.action === "delete") entries = entries.filter(e => e.id !== input.id);
  if (input.action === "unblock") blocked = blocked.filter(e => e !== input.origin);
  return route.fulfill({ json: { ok: true } });
});
const settings = async () => {
  await openSettings(page);
  await page.getByRole("navigation", { name: "设置分组" }).getByRole("button", { name: "密码保险箱", exact: true }).click();
  await page.getByRole("heading", { name: "密码保险箱", exact: true }).waitFor();
};
const shot = async (name, theme = "light") => {
  await page.emulateMedia({ colorScheme: theme });
  await page.waitForTimeout(250);
  // Not in the middle of a shake.
  await page.waitForFunction(() => document.getAnimations().every(animation => animation.playState !== "running" || animation.effect?.getComputedTiming().iterations === Infinity));
  await page.screenshot({ path: output + `${name}-${theme}.png` });
};
const row = () => page.locator(".vault-row").filter({ hasText: "https://mail.example.test" });
const blur = () => page.evaluate(() => window.dispatchEvent(new Event("blur")));
// A fill, a save or another answer to the prompt gives the keyboard back to
// the page's screen, not to the document's body (live test B3-2, 12-14).
const focusOnPage = async what => {
  const there = await page.waitForFunction(() => Boolean(document.activeElement?.closest(".remote-view")), null, { timeout: 2000 })
    .then(() => true, () => false);
  if (!there) assert.fail(`${what}: the focus is on ${await page.evaluate(() => {
    const el = document.activeElement;
    return el ? `${el.tagName}${el.className ? "." + String(el.className).split(" ").join(".") : ""}` : "nothing";
  })}, not the page`);
};
try {
  await settings();
  // No description line, and no search before there is a record (V1, V11).
  await page.getByText("无密码记录", { exact: true }).waitFor();
  assert.equal(await page.locator(".vault-note").count(), 0);
  assert.equal(await page.getByRole("searchbox").count(), 0);
  // 添加密码: a dialog; something typed, Escape asks before it goes (4.1).
  await page.getByRole("button", { name: "添加密码", exact: true }).click();
  const add = page.getByRole("dialog", { name: "添加密码", exact: true });
  await add.getByLabel("网站地址", { exact: true }).fill("https://mail.example.test");
  await add.getByLabel("账号或邮箱").fill("alice@example.test");
  await add.getByLabel("网站密码", { exact: true }).fill("fixture-mail-secret");
  await page.keyboard.press("Escape");
  const discard = page.getByRole("dialog", { name: "放弃尚未保存的修改？", exact: true });
  await discard.getByText("填写的内容将丢失。", { exact: true }).waitFor();
  await discard.getByRole("button", { name: "取消", exact: true }).click();
  assert.equal(await add.getByLabel("网站地址", { exact: true }).inputValue(), "https://mail.example.test");
  await shot("vault-add-dialog");
  await add.getByRole("button", { name: "保存", exact: true }).click();
  await add.waitFor({ state: "hidden" });
  assert.equal(entries.length, 1);
  // The row is the answer: no status line at the top of the page (V9).
  await row().waitFor();
  assert.equal(await page.getByRole("status").filter({ hasText: /密码记录已保存/ }).count(), 0);
  assert.equal(await page.getByText("fixture-mail-secret", { exact: true }).count(), 0);
  // The same site and account again: the dialog says why, its button 失败 (V13).
  // A bare host goes as an HTTPS site; 保存 waits for the site and a password,
  // with no bubble of the browser's own (UI scan 12-14).
  await page.getByRole("button", { name: "添加密码", exact: true }).click();
  const saveAdd = add.getByRole("button", { name: "保存", exact: true });
  assert.ok(await saveAdd.isDisabled(), "保存 with nothing typed");
  await add.getByLabel("网站地址", { exact: true }).fill("mail.example.test");
  await add.getByLabel("账号或邮箱").fill("alice@example.test");
  assert.ok(await saveAdd.isDisabled(), "保存 without a password");
  await add.getByLabel("网站密码", { exact: true }).fill("other-secret");
  await add.getByRole("button", { name: "保存", exact: true }).click();
  await add.getByRole("alert").filter({ hasText: "保存密码记录失败，原因是此网站已有同名账号" }).waitFor();
  await add.getByRole("button", { name: "失败" }).waitFor();
  await page.keyboard.press("Escape");
  await discard.getByRole("button", { name: "放弃修改", exact: true }).click();
  await add.waitFor({ state: "hidden" });
  assert.equal(entries.length, 1);

  // 查看密码: the dialog names the record; a wrong password empties the field,
  // which says so itself, with no line of its own (V2, V3).
  await row().getByRole("button", { name: "查看密码", exact: true }).click();
  const view = page.getByRole("dialog", { name: "查看密码", exact: true });
  await view.getByText("https://mail.example.test · alice@example.test", { exact: true }).waitFor();
  const accountPassword = view.getByLabel("账户密码", { exact: true });
  await accountPassword.fill("wrong-password");
  await view.getByRole("button", { name: "查看", exact: true }).click();
  await view.getByRole("alert").filter({ hasText: "密码不正确" }).waitFor();
  assert.equal(await accountPassword.inputValue(), "");
  assert.equal(await accountPassword.getAttribute("placeholder"), "密码不正确");
  assert.equal(await view.locator(".account-error").count(), 0, "a wrong password took a line of its own");
  assert.equal(await page.getByLabel("已保存的网站密码").count(), 0);
  await accountPassword.fill(state.accountPassword);
  await view.getByRole("button", { name: "查看", exact: true }).click();
  await view.waitFor({ state: "hidden" });
  assert.equal(await row().getByLabel("已保存的网站密码").textContent(), "fixture-mail-secret");
  await shot("vault-page");
  await shot("vault-page", "dark");
  await page.emulateMedia({ colorScheme: "light" });
  await row().getByRole("button", { name: "隐藏密码", exact: true }).click();
  await row().getByLabel("已保存的网站密码").waitFor({ state: "hidden" });

  // A minute without asking again, in this window (D1): 复制密码 copies at once.
  const asked = reveals.length;
  await row().getByRole("button", { name: "复制密码", exact: true }).click();
  await row().getByRole("button", { name: "已复制", exact: true }).waitFor();
  assert.equal(clipboard, "fixture-mail-secret");
  assert.equal(reveals.length, asked + 1);
  assert.equal(reveals.at(-1).grace, "fixture-grace-1");
  assert.equal(await page.getByRole("dialog").count(), 0);
  await row().getByRole("button", { name: "复制密码", exact: true }).waitFor();
  // The window loses the focus: the grace ends here and on the backend.
  await blur();
  await page.waitForFunction(() => true);
  for (let i = 0; i < 40 && !forgotten.includes("fixture-grace-1"); i++) await page.waitForTimeout(50);
  assert.deepEqual(forgotten, ["fixture-grace-1"]);
  clipboard = "";

  // 复制密码 again asks: 忘记密码？ gives the system's sign-in. A cancel shows in
  // the button (red shield), which stays clickable: 重新验证 under the pointer,
  // and a click retries; verified, it copies at once (4.3).
  await row().getByRole("button", { name: "复制密码", exact: true }).click();
  const copy = page.getByRole("dialog", { name: "复制密码", exact: true });
  await copy.getByRole("button", { name: "忘记密码？", exact: true }).click();
  systemAnswers.push({ verified: false, cancelled: true });
  await copy.getByRole("button", { name: /^验证 (Windows|Mac) 账户$/ }).click();
  const retry = copy.getByRole("button", { name: "已取消验证，重新验证", exact: true });
  await retry.waitFor();
  await copy.getByRole("alert").filter({ hasText: "已取消验证" }).waitFor();
  assert.equal((await retry.innerText()).trim(), "已取消验证");
  assert.equal(await copy.locator(".account-error").count(), 0, "a cancel took a line of its own");
  await retry.hover();
  await page.mouse.move(5, 5);
  await retry.hover({ position: { x: 20, y: 10 } });
  await page.waitForFunction(() => document.querySelector(".verify-button")?.textContent.trim() === "重新验证");
  await page.mouse.move(5, 5);
  // No reason from the launcher: 验证未通过.
  systemAnswers.push({ verified: false });
  await retry.click();
  await copy.getByRole("button", { name: "验证未通过，重新验证", exact: true }).waitFor();
  await page.mouse.move(5, 5);
  await shot("vault-verify-failed");
  await shot("vault-verify-failed", "dark");
  await page.emulateMedia({ colorScheme: "light" });
  await copy.getByRole("button", { name: "验证未通过，重新验证", exact: true }).click();
  await copy.waitFor({ state: "hidden" });
  assert.equal(clipboard, "fixture-mail-secret");
  assert.equal(reveals.at(-1).system_proof, "fixture-system-proof");
  await blur();

  // A proof the backend refuses (used, or too old): the button says 验证已失效.
  await row().getByRole("button", { name: "查看密码", exact: true }).click();
  await view.getByRole("button", { name: "忘记密码？", exact: true }).click();
  systemAnswers.push({ verified: true, proof: "stale-proof" });
  await view.getByRole("button", { name: /^验证 (Windows|Mac) 账户$/ }).click();
  await view.getByRole("button", { name: "验证已失效，重新验证", exact: true }).waitFor();
  assert.equal(await view.locator(".account-error").count(), 0);
  await view.getByRole("button", { name: "验证已失效，重新验证", exact: true }).click();
  await view.waitFor({ state: "hidden" });
  await row().getByLabel("已保存的网站密码").waitFor();
  await blur();
  await row().getByLabel("已保存的网站密码").waitFor({ state: "hidden" });

  // 编辑 and 删除 under 更多, a menu that floats under its button (V8).
  const list = page.locator(".vault-list");
  const listBefore = await list.boundingBox();
  await row().getByRole("button", { name: "更多", exact: true }).click();
  const moreMenu = page.getByRole("menu", { name: "更多" });
  await moreMenu.waitFor();
  assert.deepEqual(await list.boundingBox(), listBefore, "the menu pushed the list");
  await moreMenu.getByRole("menuitem", { name: "编辑", exact: true }).click();
  const edit = page.getByRole("dialog", { name: "编辑密码", exact: true });
  assert.equal(await edit.getByLabel("网站密码", { exact: true }).getAttribute("placeholder"), "不修改");
  await edit.getByLabel("账号或邮箱").fill("work@example.test");
  await edit.getByRole("button", { name: "保存", exact: true }).click();
  await edit.waitFor({ state: "hidden" });
  assert.equal(entries[0].password, "fixture-mail-secret");
  assert.equal(entries[0].username, "work@example.test");
  await page.getByRole("searchbox", { name: "搜索" }).fill("missing");
  await page.getByText("无匹配的记录", { exact: true }).waitFor();
  await page.getByRole("searchbox", { name: "搜索" }).fill("");
  await page.screenshot({ path: output + "vault-settings.png" });
  await page.setViewportSize({ width: 820, height: 558 });
  await page.screenshot({ path: output + "vault-settings-small.png" });
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);
  await page.getByRole("button", { name: "返回", exact: true }).click();
  state.status.ready = true; state.status.vm_running = true;
  state.tabs = [{ id: "web-vault", title: "邮箱", kind: "web", url: "https://mail.example.test/login" }]; state.active = "web-vault";
  await page.reload();
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  // The key at the end of the address bar (user 12-13): shown while the site
  // has accounts; its panel floats under the bar, never pushing the header.
  const chrome = page.locator(".browser-chrome");
  const key = chrome.getByRole("button", { name: "密码", exact: true });
  const panel = page.getByRole("dialog", { name: /^(密码|保存密码|更新密码)$/ });
  await key.waitFor();
  const before = await chrome.boundingBox();
  await key.click();
  await panel.getByText("密码", { exact: true }).waitFor();
  assert.deepEqual(await chrome.boundingBox(), before, "the passwords panel pushed the browser header");
  assert.equal(await page.locator(".address-bar:focus-within").count(), 0, "the panel's focus lit the address bar up");
  // The focus is on the first account; Enter fills it and the panel goes: the page shows it filled.
  const account = panel.getByRole("button", { name: /work@example.test/ });
  assert.equal(await account.evaluate(el => el === document.activeElement), true);
  await page.keyboard.press("Enter");
  await panel.waitFor({ state: "hidden" });
  assert.equal(filled, entries[0].id);
  await focusOnPage("fill by Enter");
  assert.equal(await page.getByText(/已填写/).count(), 0);
  // A fill that fails says why on its row; the panel stays.
  fillFailure = "未找到登录表单";
  await key.click();
  await account.click();
  await account.getByText("未找到登录表单", { exact: true }).waitFor();
  fillFailure = "";
  await account.click();
  await panel.waitFor({ state: "hidden" });
  await focusOnPage("fill by click");
  await key.click();
  await page.keyboard.press("Escape");
  await panel.waitFor({ state: "hidden" });
  await page.waitForFunction(() => document.activeElement?.getAttribute("aria-label") === "密码");
  // The ⋯ menu keeps one 密码 item, the count at its end; it opens the same panel.
  await page.getByRole("button", { name: "浏览器菜单", exact: true }).click();
  const item = page.getByRole("menuitem", { name: /^密码/ });
  assert.match(await item.textContent(), /1 个账号$/);
  await item.click();
  await panel.waitFor();
  await page.getByRole("menu", { name: "浏览器菜单", exact: true }).waitFor({ state: "hidden" });
  await page.keyboard.press("Escape");
  await panel.waitFor({ state: "hidden" });
  // After a sign-in the prompt opens by itself, once, and leaves the focus where it was.
  await page.getByRole("textbox", { name: "网页地址或搜索" }).focus();
  candidate = { id: "pending", tab: "web-vault", origin: "https://mail.example.test", username: "work@example.test", password: "new-fixture-secret" };
  await panel.getByText("更新密码", { exact: true }).waitFor();
  assert.equal(await page.evaluate(() => document.activeElement?.getAttribute("aria-label")), "网页地址或搜索");
  await page.screenshot({ path: output + "vault-save-prompt.png" });
  // Closed, the key keeps a dot and the prompt does not come back by itself.
  await page.mouse.click(500, 450);
  await panel.waitFor({ state: "hidden" });
  assert.equal(await key.evaluate(el => el.classList.contains("pending")), true);
  await page.waitForTimeout(2600);
  assert.equal(await panel.count(), 0, "the save prompt came back by itself");
  assert.equal(await page.locator(".browser-passwords-item .vault-menu-dot").count(), 1);
  await key.click();
  await panel.getByRole("button", { name: "更新", exact: true }).click();
  await panel.waitFor({ state: "hidden" });
  assert.equal(entries[0].password, "new-fixture-secret");
  await focusOnPage("更新");
  await page.waitForFunction(() => !document.querySelector(".vault-key.pending"));
  // A new account: 保存, the same way back to the page.
  candidate = { id: "new", tab: "web-vault", origin: "https://mail.example.test", username: "new@example.test", password: "another-secret" };
  await panel.getByText("保存密码", { exact: true }).waitFor();
  await panel.getByRole("button", { name: "保存", exact: true }).click();
  await panel.waitFor({ state: "hidden" });
  assert.ok(entries.some(e => e.username === "new@example.test"));
  await focusOnPage("保存");
  // One record for the settings steps below.
  entries = entries.filter(e => e.username !== "new@example.test");
  candidate = { id: "ignored", tab: "web-vault", origin: "https://mail.example.test", username: "other", password: "ignored" };
  await panel.getByText("保存密码", { exact: true }).waitFor();
  await panel.getByRole("button", { name: "此网站不再提示", exact: true }).click();
  await panel.waitFor({ state: "hidden" });
  assert.ok(blocked.includes("https://mail.example.test"));
  await focusOnPage("此网站不再提示");
  await settings();
  // 恢复提示: its row goes, nothing is said (3.1).
  const blockedRow = page.locator(".vault-blocked .settings-row").filter({ hasText: "https://mail.example.test" });
  await blockedRow.getByRole("button", { name: "恢复提示", exact: true }).click();
  await blockedRow.waitFor({ state: "detached" });
  assert.deepEqual(blocked, []);
  assert.equal(await page.locator(".vault-blocked").count(), 0);
  // 删除: one sentence, what will happen (V10).
  await row().getByRole("button", { name: "更多", exact: true }).click();
  await page.getByRole("menu", { name: "更多" }).getByRole("menuitem", { name: "删除", exact: true }).click();
  const confirm = page.getByRole("dialog", { name: "删除密码记录？", exact: true });
  await confirm.getByText("https://mail.example.test 的账号 work@example.test 的密码将从密码保险箱删除，无法恢复。", { exact: true }).waitFor();
  await confirm.getByRole("button", { name: "删除", exact: true }).click();
  await page.getByText("无密码记录", { exact: true }).waitFor();
  await page.getByRole("button", { name: "返回", exact: true }).click();
  await page.getByRole("button", { name: /^账户菜单，/ }).click();
  await page.getByRole("menuitem", { name: /锁定 Cage/ }).click();
  await page.getByRole("region", { name: "解锁 Cage lite", exact: true }).waitFor();
  // The lock is a veil over the workbench, which stays on the page beneath it, inert (2cea4ddd):
  // no vault control is reachable outside it.
  assert.equal(await page.locator(".account-workbench[inert] .app").count(), 1);
  assert.equal(await page.evaluate(() => [...document.querySelectorAll(".vault-key, .vault-key-panel")].filter(el => !el.closest("[inert]")).length), 0);
  assert.deepEqual(errors, []);
  console.log("PASS: vault dialogs (add, discard, duplicate, edit), in-field wrong password, grace and its end on blur, system sign-in (cancel, failure, retry, expired proof), search, delete, address bar key + panel (fill, failure, ⋯ menu item, save prompt once, dot), save/update/never, lock and small viewport");
} finally { await browser.close(); }

// An account without a password (受信任的本机): in this computer's window
// the system's sign-in alone (D3); from elsewhere, 仅限在本机操作.
for (const mode of ["local", "remote"]) {
  const trusted = await createWorkbench({
    clientContext: { mode, connection_id: mode, client_platform: "windows", server_platform: "windows", connection: { state: "connected" } },
    nativeRequest: async ({ action, text, operation }) => {
      if (action === "clipboardWrite") { clipboard = text; return true; }
      if (action === "verifySystemAccount") return operation === "status" ? { available: true } : { verified: true, proof: "fixture-system-proof" };
      return null;
    },
  });
  try {
    Object.assign(trusted.state.account, { trusted_local: true });
    const records = [{ id: "t1", origin: "https://example.test", username: "lin", password: "trusted-secret" }];
    const sent = [];
    await trusted.page.route("**/api/vault", route => {
      const input = route.request().method() === "POST" ? route.request().postDataJSON() : null;
      if (!input) return route.fulfill({ json: { entries: records.map(({ password, ...rest }) => rest), blocked: [] } });
      sent.push(input);
      if (input.action === "reveal") return input.system_proof === "fixture-system-proof"
        ? route.fulfill({ json: { password: "trusted-secret", grace: "g", grace_seconds: 60 } })
        : route.fulfill({ status: 400, contentType: "text/plain; charset=utf-8", body: "仅限在本机的 Cage lite 窗口操作" });
      return route.fulfill({ json: { ok: true } });
    });
    await trusted.page.reload();
    await openSettings(trusted.page);
    await trusted.page.getByRole("navigation", { name: "设置分组" }).getByRole("button", { name: "密码保险箱", exact: true }).click();
    const reveal = trusted.page.getByRole("button", { name: "查看密码", exact: true });
    await reveal.waitFor();
    if (mode === "remote") {
      assert.ok(await reveal.isDisabled(), "查看密码 from elsewhere");
      assert.ok(await trusted.page.getByRole("button", { name: "复制密码", exact: true }).isDisabled());
      assert.equal(await reveal.getAttribute("title"), "仅限在本机操作");
    } else {
      assert.ok(await reveal.isEnabled(), "查看密码 in this computer's window");
      await reveal.click();
      const dialog = trusted.page.getByRole("dialog", { name: "查看密码", exact: true });
      // No password to ask for: only the system's sign-in, which shows at once.
      assert.equal(await dialog.getByLabel("账户密码").count(), 0);
      await dialog.getByRole("button", { name: "验证 Windows 账户", exact: true }).click();
      await dialog.waitFor({ state: "hidden" });
      assert.equal(await trusted.page.getByLabel("已保存的网站密码").textContent(), "trusted-secret");
      assert.equal(sent.find(input => input.action === "reveal").system_proof, "fixture-system-proof");
    }
    assert.deepEqual(trusted.errors, []);
    console.log(`PASS trusted-local ${mode}: ${mode === "local" ? "the system's sign-in shows the password" : "仅限在本机操作"}`);
  } finally { await trusted.browser.close(); }
}
