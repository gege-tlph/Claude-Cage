import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { createWorkbench } from "./workbench-fixture.mjs";

const output = process.env.CAGE_REMEMBER_CAPTURE
  ? new URL(`file:///${process.env.CAGE_REMEMBER_CAPTURE.replace(/\\/g, "/").replace(/^\/+/, "").replace(/\/?$/, "/")}`)
  : new URL("../../docs/test-reports/2026-11-08-remember-device/", import.meta.url);
await fs.mkdir(output, { recursive: true });

for (const platform of ["windows", "darwin", "linux"]) {
  let fixture, failTrust = false;
  const actions = [], bodies = [];
  const clientContext = { mode: "local", desktop_gateway: true, connection_id: "local", client_platform: platform, server_platform: platform, connection: { state: "connected" } };
  fixture = await createWorkbench({
    clientContext,
    // Automatic trust must work without the macOS-only Keychain bridge.
    // The system's sign-in: Windows Hello / Touch ID; none on Linux.
    nativeRequest: async ({ action, operation }) => action === "accountDevice" ? { supported: false }
      : action === "verifySystemAccount" ? (operation === "status" ? { available: platform !== "linux" } : { verified: true, proof: "fixture-system-proof" })
        : null,
    clientRequest: async (route, path, body) => {
      if (path === "/client/context") return route.fulfill({ json: clientContext });
      if (path !== "/client/trusted-login") return route.fulfill({ json: {} });
      const a = fixture.state.account;
      actions.push(body.action);
      bodies.push(body);
      if (failTrust) return route.fulfill({ status: 409, contentType: "text/plain; charset=utf-8", body: "测试：无法保存本机信任凭据" });
      if (body.action === "enable") {
        if (body.system_proof) assert.equal(body.system_proof, "fixture-system-proof");
        else if (body.password !== fixture.state.accountPassword) return route.fulfill({ status: 400, contentType: "text/plain; charset=utf-8", body: "密码不正确" });
        a.trusted_login = true;
        delete (a.devices ||= {}).automatic;
      } else if (body.action === "disable") {
        a.trusted_login = false;
        delete (a.devices ||= {}).automatic;
      } else if (body.action === "resume") {
        assert.equal(a.require_authentication, false, "automatic login bypassed manual lock");
        assert.equal(a.trusted_login, true);
        a.unlocked = true;
      } else throw Error(`Unexpected trust action: ${body.action}`);
      return route.fulfill({ json: { ok: true } });
    },
  });
  const { browser, page, state, errors } = fixture;
  const workbenchURL = page.url();
  const reopenLocked = async () => {
    await page.goto("about:blank");
    state.account.unlocked = false;
    await page.goto(workbenchURL);
  };
  const menu = () => page.getByRole("button", { name: /^账户菜单，/ });
  const remember = () => page.getByRole("switch", { name: /^记住我/ });
  const trustReply = () => page.waitForResponse(response => response.url().endsWith("/api/client/trusted-login"));
  const login = async (password = "fixture-password") => {
    await page.getByLabel("账户密码", { exact: true }).fill(password);
    const saved = password === "fixture-password" ? trustReply() : null;
    await page.getByRole("button", { name: "解锁 Cage lite", exact: true }).click();
    if (saved) await (await saved).finished();
  };
  // 设置 › 账户: the avatar menu's 账户 (its 设置 opens 通用 since 695d9f45).
  const settings = async () => {
    await menu().click();
    await page.getByRole("menuitem", { name: "账户", exact: true }).click();
  };
  try {
    Object.assign(state.account, { unlocked: false, require_authentication: false });
    await page.reload();
    await remember().waitFor();
    assert.equal(await remember().isChecked(), false, "existing account was opted in without consent");
    await remember().check();
    await login("incorrect-password");
    await page.getByRole("alert").filter({ hasText: "密码不正确" }).waitFor();
    assert.deepEqual(actions, []);
    await page.screenshot({ path: fileURLToPath(new URL(`${platform}-login.png`, output)) });
    await login();
    assert.equal(state.account.trusted_login, true);
    await menu().waitFor();
    await reopenLocked();
    await menu().waitFor();
    assert.equal(actions.filter(a => a === "resume").length, 1);

    await menu().click();
    await page.getByRole("menuitem", { name: /锁定 Cage/ }).click();
    await page.getByRole("region", { name: "解锁 Cage lite", exact: true }).waitFor();
    await page.reload();
    await remember().waitFor();
    assert.equal(await remember().isChecked(), true);
    assert.equal(actions.filter(a => a === "resume").length, 1);
    await remember().uncheck();
    assert.equal(await remember().isChecked(), false);
    await login();
    assert.equal(state.account.trusted_login, false);
    await reopenLocked();
    await remember().waitFor();
    assert.equal(await remember().isChecked(), false);
    assert.equal(actions.filter(a => a === "resume").length, 1);
    await login();
    await settings();
    // 记住我 in 设置 › 账户: a switch; on asks in a dialog, off is at once
    // (user 12-13, D2).
    const rememberSwitch = page.getByRole("switch", { name: "记住我", exact: true });
    const rememberDialog = page.getByRole("dialog", { name: "开启记住我", exact: true });
    const accountPassword = rememberDialog.getByLabel("账户密码", { exact: true });
    const turnedTo = (on) => page.waitForFunction((on) => [...document.querySelectorAll('input[role="switch"]')]
      .some((input) => input.closest("label")?.querySelector("strong")?.textContent.trim() === "记住我" && input.checked === on), on);
    await rememberSwitch.waitFor();
    assert.equal(await rememberSwitch.isChecked(), false);
    await rememberSwitch.click();
    await accountPassword.fill("wrong-password");
    await rememberDialog.getByRole("button", { name: "开启", exact: true }).click();
    // A wrong password: the field says it, no line of its own.
    await rememberDialog.getByRole("alert").filter({ hasText: "密码不正确" }).waitFor();
    assert.equal(await accountPassword.inputValue(), "");
    assert.equal(await accountPassword.getAttribute("placeholder"), "密码不正确");
    assert.equal(await rememberDialog.locator(".account-error").count(), 0);
    // Linux has no system sign-in, and 记住我 takes no account name: no 忘记密码？.
    assert.equal(await rememberDialog.getByRole("button", { name: "忘记密码？" }).count(), platform === "linux" ? 0 : 1);
    await accountPassword.fill("fixture-password");
    if (platform === "windows") {
      for (const theme of ["light", "dark"]) {
        await page.emulateMedia({ colorScheme: theme });
        await page.waitForTimeout(250);
        await page.screenshot({ path: fileURLToPath(new URL(`${platform}-remember-dialog-${theme}.png`, output)) });
      }
      await page.emulateMedia({ colorScheme: "light" });
    }
    await rememberDialog.getByRole("button", { name: "开启", exact: true }).click();
    await rememberDialog.waitFor({ state: "hidden" });
    await turnedTo(true);
    assert.equal(state.account.trusted_login, true);
    if (platform === "windows") {
      for (const theme of ["light", "dark"]) {
        await page.emulateMedia({ colorScheme: theme });
        await page.waitForTimeout(250);
        await page.screenshot({ path: fileURLToPath(new URL(`${platform}-remember-row-${theme}.png`, output)) });
      }
      await page.emulateMedia({ colorScheme: "light" });
    }
    await page.screenshot({ path: fileURLToPath(new URL(`${platform}-settings.png`, output)) });
    await rememberSwitch.click();
    await turnedTo(false);
    assert.equal(state.account.trusted_login, false);
    assert.equal(await rememberDialog.count(), 0, "turning it off asked");
    // The system's sign-in instead of the password (D3, 4.6.3).
    if (platform !== "linux") {
      await rememberSwitch.click();
      await rememberDialog.getByRole("button", { name: "忘记密码？", exact: true }).click();
      await rememberDialog.getByRole("button", { name: /^验证 (Windows|Mac) 账户$/ }).click();
      await rememberDialog.getByRole("button", { name: /^已验证 (Windows|Mac) 账户$/ }).waitFor();
      await rememberDialog.getByRole("button", { name: "开启", exact: true }).click();
      await rememberDialog.waitFor({ state: "hidden" });
      await turnedTo(true);
      assert.equal(bodies.at(-1).system_proof, "fixture-system-proof");
      assert.equal(bodies.at(-1).password, undefined);
      await rememberSwitch.click();
      await turnedTo(false);
    }
    // Another failure: the dialog closes, the switch goes back, the reason under its name.
    failTrust = true;
    await rememberSwitch.click();
    await accountPassword.fill("fixture-password");
    await rememberDialog.getByRole("button", { name: "开启", exact: true }).click();
    await rememberDialog.waitFor({ state: "hidden" });
    await page.locator("small.account-row-error").filter({ hasText: "测试：无法保存本机信任凭据" }).waitFor();
    await turnedTo(false);
    failTrust = false;

    // Existing macOS grants share the same opt-out control.
    state.account.devices = { automatic: "legacy-keychain", biometric: "touch-id" };
    await page.reload();
    await settings();
    await turnedTo(true);
    await rememberSwitch.click();
    await turnedTo(false);
    assert.deepEqual(state.account.devices, { biometric: "touch-id" });

    // A trust-storage failure must not undo a successful password login.
    await reopenLocked();
    await remember().check();
    failTrust = true;
    await login();
    await menu().waitFor();
    await settings();
    // The status bar also reads the notice aloud in a hidden live region; check the visible one.
    await page.getByRole("paragraph").filter({ hasText: /已登录，记住我未能开启/ }).waitFor();
    assert.equal(Boolean(state.account.trusted_login), false);
    failTrust = false;

    Object.assign(state.account, { exists: false, unlocked: false, username: "", devices: {}, require_authentication: false });
    await page.reload();
    await page.getByRole("button", { name: "从 Cage 配置" }).click();
    await page.getByRole("heading", { name: "创建本地账户", exact: true }).waitFor();
    await remember().waitFor();
    assert.equal(await remember().isChecked(), true);
    await page.getByLabel("用户名", { exact: true }).fill("测试工作区");
    await page.getByLabel("设置密码", { exact: true }).fill("fixture-password");
    await page.getByLabel("确认密码", { exact: true }).fill("fixture-password");
    const createdTrust = trustReply();
    await page.getByRole("button", { name: "创建本地账户", exact: true }).click();
    await (await createdTrust).finished();
    assert.equal(state.account.trusted_login, true);
    assert.deepEqual(errors, []);
    console.log(`PASS ${platform}: create, password login, remember, reopen, manual lock, opt-out, legacy migration, settings and storage failure`);
  } catch (error) {
    await page.screenshot({ path: fileURLToPath(new URL(`${platform}-failure.png`, output)) });
    console.error(await page.locator("body").innerText());
    console.error({ actions, account: state.account });
    throw error;
  } finally { await browser.close(); }
}

const remote = await createWorkbench({
  clientContext: { mode: "remote", desktop_gateway: true, connection_id: "remote", client_platform: "windows", server_platform: "linux", connection: { state: "connected" } },
  nativeRequest: async ({ action }) => action === "accountDevice" ? { supported: false } : null,
});
try {
  remote.state.account.unlocked = false;
  await remote.page.reload();
  await remote.page.getByLabel("账户密码", { exact: true }).waitFor();
  assert.equal(await remote.page.getByRole("switch", { name: /^记住我/ }).count(), 0);
  assert.deepEqual(remote.errors, []);
  console.log("PASS remote: local computer trust is unavailable for a remote host");
} finally { await remote.browser.close(); }
