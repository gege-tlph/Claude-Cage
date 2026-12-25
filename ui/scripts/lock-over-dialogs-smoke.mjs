import assert from "node:assert/strict";
import { createWorkbench, openSettings } from "./workbench-fixture.mjs";

// The lock comes while a dialog, settings or a menu is open: another window,
// the command line or a restarted backend locked it. The lock takes the
// password and every key; what is under it stays as it was and is there
// after unlocking. An approval question over an SSH dialog can be answered.
// Every check runs; the failed ones are listed at the end. With CAGE_SHOTS set
// to a folder, images are saved there (CAGE_SHOTS_THEME, _LANGUAGE, _WIDTH).
const shots = process.env.CAGE_SHOTS || "";
const theme = process.env.CAGE_SHOTS_THEME || "light";
const language = process.env.CAGE_SHOTS_LANGUAGE || "zh-CN";
const width = Number(process.env.CAGE_SHOTS_WIDTH) || 1280;
const only = process.env.CAGE_LOCK_ONLY || "";
const password = "fixture-password";
const saved = { id: "11111111-1111-4111-8111-111111111111", name: "东京开发机", host: "10.0.0.8", port: 22, user: "cage", platform: "linux", auth: { kind: "agent" }, executable: "cage", config_path: "" };
const second = { ...saved, id: "22222222-2222-4222-8222-222222222222", name: "大阪测试机", host: "10.0.0.9" };
const failures = [];
// The lock's controls after the password and its eye, in the order of Tab.
const leaving = ["忘记密码？", "退出应用，后台继续运行"];

async function open({ mode = "local", nativeBridge = true } = {}) {
  const context = {
    desktop_gateway: true, mode, connection_id: "view-1", client_platform: "windows", server_platform: mode === "local" ? "windows" : "linux",
    connection: { state: "connected", ...(mode === "remote" ? { host_id: saved.id } : {}) },
    ...(mode === "remote" ? { host_id: saved.id, name: saved.name, instance_id: "a".repeat(64) } : {}),
  };
  const answers = [], hostWrites = [], native = [];
  const fixture = await createWorkbench({
    viewport: { width, height: 800 },
    waitForReady: false,
    nativeBridge,
    clientContext: context,
    nativeRequest: async (body) => { native.push(body.action); return null; },
    beforeNavigate: async (page, state) => {
      page.setDefaultTimeout(10000);
      Object.assign(state.status, { ready: true, vm_running: true, local_vm_storage: true });
      state.account.recovery_ready = true;
      if (language !== "zh-CN") state.language = { ...state.language, language, active: language };
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript(() => {
        const streams = window.__streams = [];
        window.EventSource = class {
          constructor(url) { this.url = String(url); this.handlers = {}; streams.push(this); }
          addEventListener(name, handler) { (this.handlers[name] ||= []).push(handler); }
          close() { this.closed = true; }
          emit(name, data) { for (const handler of this.handlers[name] || []) handler({ data: JSON.stringify(data) }); }
        };
      });
      const locked = (route) => route.fulfill({ status: 423, contentType: "text/plain; charset=utf-8", body: "请先解锁 Cage lite" });
      await page.route("**/api/client/hosts**", (route) => {
        if (route.request().method() === "GET") return route.fulfill({ json: { hosts: [saved, second] } });
        hostWrites.push(route.request().postDataJSON());
        // As the backend while the workbench on screen is locked.
        return state.account.unlocked ? route.fulfill({ json: { ...saved, ...route.request().postDataJSON() } }) : locked(route);
      });
      await page.route("**/api/client/ssh-config", (route) => route.fulfill({ json: { revision: "r1", hosts: [saved, second], skipped: [] } }));
      await page.route("**/api/client/local-status", (route) => route.fulfill({ json: { available: true, known: true, service_running: true, running: true, live_terminals: 2, controller_id: "c".repeat(64) } }));
      await page.route("**/api/client/candidate", (route) => {
        context.candidate = { id: "candidate-1", mode: "remote", connection: { state: "connected", connection_id: "candidate-1", host_id: second.id } };
        return route.fulfill({ status: 202, json: context.candidate });
      });
      await page.route("**/api/client/cancel", (route) => { delete context.candidate; return route.fulfill({ json: context }); });
      await page.route("**/api/client/approvals/**", (route) => {
        answers.push({ id: route.request().url().split("/").at(-1), ...route.request().postDataJSON() });
        return route.fulfill({ json: { ok: true } });
      });
    },
  });
  const { page, state } = fixture;
  const veil = page.locator(".account-veil:not(.lifting)");
  const field = veil.locator("input").first();
  await page.locator(".startup-splash").waitFor({ state: "detached", timeout: 30000 });
  await page.locator(".app").waitFor();
  await page.waitForTimeout(400);
  const focus = () => page.evaluate(() => {
    const e = document.activeElement;
    return e === document.body ? "body" : e?.getAttribute("aria-label") || e?.labels?.[0]?.innerText.trim() || e?.innerText?.trim().split("\n")[0] || e?.tagName || "";
  });
  return {
    ...fixture, context, answers, hostWrites, native, veil, field, focus,
    dialog: page.locator('[role="dialog"]'),
    // As it comes from elsewhere: the next request the workbench makes is
    // refused. The password typed at the lock is right in the end.
    lock: async () => {
      state.account.unlocked = false;
      state.account.require_authentication = true;
      await veil.waitFor();
      await page.waitForTimeout(300);
    },
    unlock: async () => {
      await field.click();
      await field.fill("");
      await page.keyboard.type(password);
      await page.keyboard.press("Enter");
      await veil.waitFor({ state: "detached" });
      await page.waitForTimeout(300);
    },
    question: (id) => page.evaluate((id) => {
      for (const stream of window.__streams.filter((s) => !s.closed && s.url.includes("/client/approvals/events"))) stream.emit("request", {
        id, kind: "command", target: "local", project_name: "app", dir: "C:\\app", shell: "powershell", command: "npm test",
        permissions: ["commands"], timeout_sec: 120, expires_at: Date.now() + 110000,
      });
    }, id),
    shot: async (name) => {
      if (!shots) return;
      await page.waitForTimeout(450);
      await page.screenshot({ path: `${shots}/lock-${name}-${language === "en" ? "en" : "zh"}-${theme}-${width}.png` });
    },
  };
}

async function run(name, options, check) {
  if (only && !name.includes(only)) return;
  const at = Date.now();
  const fixture = await open(options);
  try {
    await check(fixture);
    assert.deepEqual(fixture.errors, []);
    console.log(`PASS: ${name} (${Math.round((Date.now() - at) / 1000)} s)`);
  } catch (error) {
    failures.push(name);
    console.log(`FAIL: ${name}: ${error.message.split("\n").slice(0, 8).join(" | ")}`);
  } finally { await fixture.browser.close(); }
}

const values = (dialog) => dialog.locator("input:visible, textarea:visible").evaluateAll((fields) => fields.map((field) => field.type === "checkbox" ? field.checked : field.value));
const sidebar = (page) => page.getByRole("complementary", { name: "SSH 主机", exact: true });
const openHosts = async (page) => { await page.locator(".ssh-navigation").first().click(); await sidebar(page).waitFor(); };

const dialogs = [
  { name: "添加远程主机", go: async ({ page }) => {
    await openHosts(page);
    await page.getByRole("button", { name: "添加远程主机" }).first().click();
    const form = page.getByRole("dialog", { name: "添加远程主机" });
    await form.getByLabel("主机名称", { exact: true }).fill("新主机");
    await form.getByLabel("服务器地址", { exact: true }).fill("10.1.1.1");
    await form.getByLabel("本机私钥文件", { exact: true }).fill("C:\\keys\\id");
    // The user name is where the lock's password field lies over the form.
    await form.getByLabel("SSH 用户名", { exact: true }).fill("root");
  } },
  { name: "导入本机 SSH 配置", go: async ({ page }) => {
    await openHosts(page);
    await page.getByRole("button", { name: "导入本机 SSH 配置" }).click();
    await page.getByRole("dialog").getByRole("checkbox").first().uncheck();
  } },
  { name: "移除 SSH 主机", go: async ({ page }) => {
    await openHosts(page);
    await page.getByRole("button", { name: "移除连接" }).click();
  } },
  { name: "切换到 SSH 主机", go: async ({ page }) => {
    await openHosts(page);
    await page.locator(".ssh-host-row", { hasText: second.name }).click();
    await page.getByRole("button", { name: "连接此主机" }).click();
  } },
  { name: "停止本机环境？", mode: "remote", go: async ({ page }) => { await page.getByRole("button", { name: "停止本机环境" }).click(); } },
];

if (language !== "zh-CN") {
  // Only the images: the buttons have other names.
  const fixture = await open();
  await fixture.page.locator(".ssh-navigation").first().click();
  await fixture.page.locator(".ssh-list-heading button").last().click();
  await fixture.dialog.locator("input").first().fill("Tokyo");
  await fixture.question("over-form");
  await fixture.shot("approval-over-form");
  await fixture.page.keyboard.press("Escape");
  await fixture.lock();
  await fixture.shot("over-form");
  await fixture.page.route("**/api/**", (route) => route.abort());
  await fixture.page.locator(".account-lock .account-error").waitFor();
  await fixture.shot("disconnected");
  await fixture.browser.close();
  process.exit(0);
}

for (const { name, mode, go } of dialogs) await run(`the lock over 「${name}」`, { mode }, async (fixture) => {
  const { page, veil, field, focus, lock, unlock, question, answers, hostWrites, shot } = fixture;
  const dialog = page.getByRole("dialog", { name, exact: true });
  await go(fixture);
  await dialog.waitFor();

  // A question that comes over it is on top and can be answered.
  await question("over");
  const asked = page.getByRole("dialog", { name: "允许 Claude 在这台电脑上运行命令？" });
  await asked.waitFor();
  await page.waitForTimeout(650);
  if (mode !== "remote") await shot(`approval-over-${dialogs.findIndex((d) => d.name === name)}`);
  await asked.getByRole("button", { name: "允许一次" }).click({ timeout: 3000 });
  await asked.waitFor({ state: "detached" });
  assert.deepEqual(answers, [{ id: "over", scope: "once" }]);
  assert.equal(await dialog.count(), 1, "the answer closed the dialog");

  const before = await values(dialog);
  await lock();
  await shot(`over-${dialogs.findIndex((d) => d.name === name)}`);
  assert.equal(await focus(), "账户密码", "the password field has no focus");
  await field.click({ timeout: 3000 });
  await page.keyboard.type(password);
  assert.equal(await field.inputValue(), password, "the password went elsewhere");
  assert.deepEqual(await values(dialog), before, "the password went into the form under the lock");
  await page.keyboard.press("Escape");
  await page.waitForTimeout(150);
  assert.equal(await dialog.count(), 1, "Escape closed the dialog under the lock");
  await field.fill("");
  const order = [];
  const controls = ["显示账户密码", ...(mode === "remote" ? [] : ["记住我"]), ...leaving];
  for (const _ of controls) { await page.keyboard.press("Tab"); order.push(await focus()); }
  assert.deepEqual(order, controls);
  // Every part of the lock takes the mouse.
  await veil.getByRole("button", { name: "显示账户密码" }).click({ timeout: 3000 });
  await veil.getByRole("button", { name: "忘记密码？" }).click({ timeout: 3000 });
  await veil.getByRole("button", { name: "返回" }).click({ timeout: 3000 });
  await unlock();

  assert.deepEqual(hostWrites, [], "a host was saved from under the lock");
  assert.deepEqual(await values(dialog), before, "what was typed is gone after unlocking");
  // It works again, by mouse and by keyboard.
  await page.keyboard.press("Tab");
  assert.equal(await dialog.evaluate((node) => node.contains(document.activeElement)), true, "Tab does not reach the dialog after unlocking");
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "detached" });
});

await run("a question open when the lock comes shows again after unlocking, never on the lock", {}, async (fixture) => {
  const { page, focus, field, lock, unlock, question, answers } = fixture;
  await dialogs[0].go(fixture);
  await question("kept");
  const asked = page.getByRole("dialog", { name: "允许 Claude 在这台电脑上运行命令？" });
  await asked.waitFor();
  await lock();
  assert.equal(await asked.count(), 0, "the question shows on the lock");
  assert.equal(await focus(), "账户密码", "the question kept the focus from the lock");
  await field.fill(" ");
  await page.keyboard.press("Space");
  await page.keyboard.press("Escape");
  await question("kept"); // The host sends its open one again.
  await page.waitForTimeout(300);
  assert.equal(await asked.count(), 0, "the question came over the lock");
  assert.equal(await focus(), "账户密码");
  await unlock();
  // The streams the lock refused are asked for again.
  assert.ok(await page.evaluate(() => window.__streams.filter((s) => !s.closed && s.url.includes("/host-tools/approvals/events")).length) === 1);
  await question("kept");
  await asked.waitFor();
  assert.deepEqual(answers, []);
  await page.waitForTimeout(650);
  await asked.getByRole("button", { name: "允许一次" }).click();
  await asked.waitFor({ state: "detached" });
  assert.deepEqual(answers, [{ id: "kept", scope: "once" }]);
});

await run("keys on the lock do not reach settings, its dialog or a menu", {}, async (fixture) => {
  const { page, dialog, focus, field, lock, unlock } = fixture;
  await openSettings(page);
  await page.locator(".settings-sidebar nav button", { hasText: "网络与代理" }).first().click();
  await page.getByRole("tab", { name: "订阅", exact: true }).click();
  await page.getByRole("button", { name: "添加订阅" }).first().click();
  await dialog.locator("input").first().fill("我的订阅");
  await lock();
  for (const key of ["Escape", "Escape", "Control+w", "Escape"]) { await page.keyboard.press(key); await page.waitForTimeout(80); }
  assert.equal(await dialog.count(), 1, "a key closed the dialog under the lock");
  assert.equal(await page.locator(".settings-page").count(), 1, "a key closed settings under the lock");
  await page.keyboard.press("Tab");
  assert.equal(await focus(), "显示账户密码", "Tab does not move on the lock");
  await page.keyboard.press("Shift+Tab");
  assert.equal(await focus(), "账户密码");
  await unlock();
  assert.equal(await dialog.locator("input").first().inputValue(), "我的订阅");
  await page.keyboard.press("Escape");
  await page.waitForTimeout(200);
  if (await dialog.count()) await page.getByRole("button", { name: /放弃/ }).first().click().catch(() => {});
  await page.locator(".settings-page").waitFor();

  // A menu: the arrows and Home, which move in it, stay with the password.
  await page.locator("#settings-back").click();
  await page.locator(".settings-page").waitFor({ state: "detached" });
  await page.locator(".project-more-button").first().focus();
  await page.keyboard.press("Enter");
  const menu = page.locator(".project-action-menu");
  await menu.waitFor();
  await lock();
  await field.fill("ab");
  await page.keyboard.press("Home");
  await page.keyboard.type("x");
  assert.equal(await field.inputValue(), "xab", "Home went to the menu under the lock");
  await page.keyboard.press("ArrowDown");
  await page.keyboard.press("Escape");
  await page.waitForTimeout(100);
  assert.equal(await focus(), "账户密码", "a key moved into the menu under the lock");
  assert.equal(await menu.count(), 1, "Escape closed the menu under the lock");
  const order = [];
  const controls = ["显示账户密码", "解锁 Cage lite", "记住我", ...leaving, "body", "账户密码"];
  for (const _ of controls) { await page.keyboard.press("Tab"); order.push(await focus()); }
  assert.deepEqual(order, controls, "Tab left the lock");
  // An open list is drawn over every page: not over the lock.
  await unlock();
  await page.keyboard.press("Escape");
  await dialogs[0].go(fixture);
  await page.getByRole("combobox", { name: "SSH 登录方式" }).click();
  await page.getByRole("listbox").waitFor();
  await lock();
  assert.equal(await page.locator(".inline-select-list").isVisible(), false, "an open list shows over the lock");
});

await run("keys on a new recovery key do not reach what is under it; quitting asks over it", {}, async (fixture) => {
  const { page, veil, focus, question, answers, native, shot } = fixture;
  await openSettings(page);
  await page.locator(".settings-sidebar nav button", { hasText: "账户" }).first().click();
  await page.getByRole("button", { name: "重新生成", exact: true }).first().click();
  await page.locator('[role="dialog"] input[type="password"]').first().fill(password);
  await page.locator('[role="dialog"]').getByRole("button", { name: "重新生成", exact: true }).click();
  await veil.getByText("保存恢复密钥", { exact: true }).waitFor();
  await page.waitForTimeout(400);
  const settings = page.locator(".settings-page");
  for (const key of ["Escape", "Control+w", "Control+,", "Control+t", "Escape"]) { await page.keyboard.press(key); await page.waitForTimeout(80); }
  assert.equal(await settings.count(), 1, "a key closed settings under the recovery key");
  assert.equal(await veil.count(), 1);
  const order = [];
  for (let i = 0; i < 3; i++) { await page.keyboard.press("Tab"); order.push(await focus()); }
  assert.deepEqual(order, ["复制", "下载", "我已保存恢复密钥"], "Tab does not go through the recovery key's page");
  // Unlocked, a question is asked over it; the focus comes back.
  await question("over-key");
  const asked = page.getByRole("dialog", { name: "允许 Claude 在这台电脑上运行命令？" });
  await asked.waitFor();
  await page.waitForTimeout(650);
  await shot("approval-over-key");
  await asked.getByRole("button", { name: "允许一次" }).click({ timeout: 3000 });
  await asked.waitFor({ state: "detached" });
  assert.deepEqual(answers, [{ id: "over-key", scope: "once" }]);
  await page.waitForTimeout(100);
  assert.equal(await focus(), "我已保存恢复密钥");
  // The window's close button: the question is not beneath the key.
  await page.evaluate(() => { void window.cageNativeAction("quit"); });
  const quit = page.getByRole("dialog", { name: "退出 Cage lite" });
  await quit.waitFor();
  await page.waitForTimeout(300);
  await shot("quit-over-key");
  await quit.getByRole("button", { name: "取消" }).click({ timeout: 3000 });
  await quit.waitFor({ state: "detached" });
  assert.equal(native.includes("quitNow"), false);
  await veil.getByRole("checkbox").check();
  await veil.getByRole("button", { name: "继续使用 Cage lite" }).click();
  await veil.waitFor({ state: "detached" });
  assert.equal(await settings.count(), 1);
  await page.keyboard.press("Escape");
  await settings.waitFor({ state: "detached" });
});

for (const nativeBridge of [true, false]) await run(`重新连接 is on the lock when the backend is gone (${nativeBridge ? "app" : "browser"})`, { nativeBridge }, async (fixture) => {
  const { page, veil, field, focus, lock, native, shot } = fixture;
  await lock();
  assert.equal(await veil.getByRole("button", { name: "重新连接" }).count(), 0);
  let down = true;
  await page.route("**/api/**", (route) => down ? route.abort() : route.fallback());
  await field.fill(password);
  await page.keyboard.press("Enter");
  const reconnect = veil.getByRole("button", { name: "重新连接" });
  await reconnect.waitFor();
  await shot("disconnected");
  assert.match(await veil.getByRole("alert").innerText(), /连接已中断/);
  assert.equal(await field.inputValue(), password, "the password typed was cleared");
  // It alone says so: no bar above the page, at its next look either (2 s).
  await page.waitForTimeout(2300);
  assert.equal(await page.locator(".client-error").count(), 0);
  const order = [];
  await field.focus();
  const controls = ["显示账户密码", "解锁 Cage lite", "重新连接", "记住我", ...(nativeBridge ? leaving : leaving.slice(0, 1))];
  for (const _ of controls) { await page.keyboard.press("Tab"); order.push(await focus()); }
  assert.deepEqual(order, controls);
  await reconnect.click({ timeout: 3000 });
  if (nativeBridge) { await page.waitForTimeout(200); assert.equal(native.filter((action) => action === "reconnect").length, 1); }
  // The steps of 忘记密码 say it as well.
  await veil.getByRole("button", { name: "忘记密码？" }).click();
  await reconnect.waitFor();
  await veil.getByRole("button", { name: "返回" }).click();
  down = false;
  // The account is read again by itself as well, which may come first.
  if (!nativeBridge) await reconnect.click({ timeout: 1000 }).catch(() => {});
  await reconnect.waitFor({ state: "detached" });
  assert.equal(await veil.locator(".account-error").count(), 0, "the failure stays once the backend is back");
  await field.fill(password);
  await page.keyboard.press("Enter");
  await veil.waitFor({ state: "detached" });
});

// Only the unlock itself meets the gap: the account is read before and after.
for (const [gap, answer] of [["cut off", (route) => route.abort()], ["answered by the gateway", (route) => route.fulfill({ status: 502, contentType: "text/plain; charset=utf-8", body: "本机后台没有响应" })]])
  await run(`an unlock ${gap} stops saying so once the backend answers`, {}, async ({ page, veil, field, lock, unlock }) => {
    await lock();
    let down = true;
    await page.route("**/api/account/unlock", (route) => down ? answer(route) : route.fallback());
    await field.fill(password);
    await page.keyboard.press("Enter");
    const failure = veil.locator(".account-error");
    await failure.waitFor();
    assert.equal(await veil.getByRole("button", { name: "重新连接" }).count(), 1);
    down = false;
    await failure.waitFor({ state: "detached", timeout: 6000 });
    assert.equal(await veil.getByRole("button", { name: "重新连接" }).count(), 0);
    assert.equal(await field.inputValue(), password, "the password typed was cleared");
    await unlock();
  });

await run("the question before quitting waits under the lock", {}, async ({ page, state, field, lock, unlock, shot }) => {
  await page.evaluate(() => { void window.cageNativeAction("quit"); });
  const quit = page.getByRole("dialog", { name: "退出 Cage lite", includeHidden: true });
  await quit.waitFor();
  await lock();
  await shot("quit-asked-before");
  const box = await field.boundingBox();
  assert.equal(await field.evaluate((input, [x, y]) => document.elementFromPoint(x, y) === input, [box.x + box.width / 2, box.y + box.height / 2]), true, "the question lies over the password");
  await assert.rejects(quit.getByRole("button", { name: "停止环境并退出", includeHidden: true }).click({ timeout: 800 }));
  const sent = state.requests.length;
  await unlock();
  await page.waitForTimeout(800);
  assert.equal(state.requests.slice(sent).some((request) => request.path === "/stop"), false);
  await quit.getByRole("button", { name: "取消" }).click({ timeout: 3000 });
  await quit.waitFor({ state: "detached" });
});

if (failures.length) { console.log(`${failures.length} failed`); process.exit(1); }
console.log("PASS: the lock over open dialogs");
