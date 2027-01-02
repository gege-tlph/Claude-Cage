// Production UI/controller with a newly created temporary profile. No VM starts,
// no native trust is enrolled, and no personal configuration is opened.
//
//   node scripts/account-recovery-live-smoke.mjs <absolute path to cage>
//
// The account screens of 12-11: the recovery key saved after registration,
// one made later for an account without one, 忘记密码 with the key (a wrong
// key first), and the keyless reset and account deletion refused here: this
// browser is not the Cage lite window on this computer, so the backend must
// refuse them even with a proof the launcher minted. Those two, and the
// system verification itself, are live tests in the app.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import { execFile, spawn } from "node:child_process";
import { promisify } from "node:util";
import { createRequire } from "node:module";

const cage = process.argv[2];
assert.ok(path.isAbsolute(cage || ""), "Supply an absolute Cage helper path");
const run = promisify(execFile);
const root = await fs.mkdtemp(path.join(os.tmpdir(), "account-recovery-live-"));
const profile = path.join(root, "profile");
await fs.mkdir(profile, { mode: 0o700 });
// This scenario exercises account settings without provisioning a VM. Seed only
// the completed-onboarding marker; account, vault and recovery use real APIs.
await fs.writeFile(path.join(profile, "initialization.json"), JSON.stringify({ version: 1, completed: true }), { mode: 0o600 });
const env = { ...process.env, CLAUDE_CAGE_CONFIG: path.join(profile, "config.json") };
const require = createRequire(import.meta.url);
const engines = require(process.env.CAGE_PLAYWRIGHT_MODULE || "playwright");
const engine = engines[process.env.CAGE_TEST_BROWSER || "chromium"];
const browser = await engine.launch({ headless: true, executablePath: process.env.CAGE_TEST_BROWSER_PATH });
let context, page, service;
const errors = [];
const output = process.env.CAGE_RECOVERY_OUTPUT;
if (output) await fs.mkdir(output, { recursive: true });
const command = async (...args) => JSON.parse((await run(cage, args, { env, timeout: 60000 })).stdout);
const restart = async () => {
  await context?.close();
  await command("prepare-update", "--json");
  service = spawn(cage, ["serve"], { env, stdio: "ignore" });
  let entry;
  for (let attempt = 0; attempt < 100; attempt++) {
    try { entry = await command("server-entry", "--json"); break; }
    catch { if (service.exitCode !== null) throw new Error("Isolated controller exited before readiness"); }
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
  assert.ok(entry, "Isolated controller did not become ready");
  context = await browser.newContext({ acceptDownloads: true });
  page = await context.newPage();
  page.on("pageerror", (e) => errors.push(e.message));
  await page.goto(`${entry.origin}/#${entry.ticket}`);
};
const menu = () => page.getByRole("button", { name: /^账户菜单，/ });
const call = (endpoint, body) => page.evaluate(async ({ endpoint, body }) => {
  const response = await fetch("/api" + endpoint, { method: body ? "POST" : "GET", headers: body ? { "Content-Type": "application/json" } : {}, body: body ? JSON.stringify(body) : undefined });
  const text = await response.text();
  let value;
  try { value = JSON.parse(text); } catch { value = text; }
  return { status: response.status, value };
}, { endpoint, body });
const KEY = /^(?:[A-F0-9]{8}-){7}[A-F0-9]{8}$/;
// The first run's welcome (FirstRunWelcome): the key read, downloaded, then
// confirmed twice.
const saveFirstKey = async (username) => {
  const region = page.getByRole("region", { name: "保存恢复密钥", exact: true });
  await region.getByRole("heading", { name: `欢迎，${username}`, exact: true }).waitFor();
  const field = region.getByLabel("恢复密钥", { exact: true });
  if (output) await page.screenshot({ path: path.join(output, "first-key.png"), mask: [field] });
  const code = (await field.innerText()).trim().split(/\s+/).join("-");
  assert.match(code, KEY);
  const downloadEvent = page.waitForEvent("download");
  await region.getByRole("button", { name: "下载", exact: true }).click();
  const file = path.join(root, "recovery-download.txt");
  await (await downloadEvent).saveAs(file);
  assert.equal((await fs.readFile(file, "utf8")).trim(), code, "download is not the whole key");
  await fs.rm(file);
  const proceed = region.getByRole("button", { name: "下一步", exact: true });
  const tick = region.getByRole("checkbox", { name: "我已保存恢复密钥" });
  await tick.click();
  await page.getByRole("button", { name: "取消", exact: true }).click();
  assert.equal(await proceed.isDisabled(), true, "取消 counted as saved");
  await tick.click();
  await page.getByRole("button", { name: "确定", exact: true }).click();
  await proceed.click();
  assert.equal(await region.count(), 0);
  return code;
};
// A later new key on its own screen (RecoveryKeyScreen): read, copied, saved
// through the native contract (cancel, failure, success) and the browser
// download, then confirmed.
const saveKey = async (reset = false) => {
  const region = page.getByRole("region", { name: "保存恢复密钥", exact: true });
  await region.waitFor();
  await region.getByRole("heading", { name: reset ? "密码已重置" : "保存恢复密钥", exact: true }).waitFor();
  if (output) await page.screenshot({ path: path.join(output, reset ? "reset-key.png" : "save-key.png"), mask: [region.getByLabel("恢复密钥", { exact: true })] });
  const code = (await region.getByLabel("恢复密钥", { exact: true }).innerText()).trim().split(/\s+/).join("-");
  assert.match(code, KEY);
  const proceed = region.getByRole("button", { name: reset ? "返回登录" : "继续使用 Cage lite", exact: true });
  assert.equal(await proceed.isDisabled(), true);
  await page.evaluate(() => {
    window.recoverySaveMode = "cancel";
    window.cageNativeBridge = { async postMessage(request) {
      const shown = document.querySelector('code[aria-label="恢复密钥"]').innerText.trim().split(/\s+/).join("-");
      if (request.action === "saveRecoveryKey") {
        if (request.key !== shown) throw new Error("保存内容不完整");
        if (window.recoverySaveMode === "fail") throw new Error("模拟保存位置不可写");
        return window.recoverySaveMode === "save";
      }
      if (request.action === "clipboardWrite") {
        if (request.text !== shown) throw new Error("复制内容不完整");
        return true;
      }
      return false;
    } };
  });
  const note = region.locator(".account-step-note");
  const save = region.getByRole("button", { name: "下载", exact: true });
  await save.click();
  assert.equal(await note.innerText(), "仅显示一次", "a cancelled save said something");
  await page.evaluate(() => { window.recoverySaveMode = "fail"; });
  await save.click();
  await note.filter({ hasText: "未能保存文件" }).waitFor();
  await page.evaluate(() => { window.recoverySaveMode = "save"; });
  await save.click();
  await note.filter({ hasText: "恢复密钥文件已保存" }).waitFor();
  await region.getByRole("button", { name: "复制", exact: true }).click();
  await note.filter({ hasText: "恢复密钥已复制" }).waitFor();
  await page.evaluate(() => { delete window.cageNativeBridge; delete window.recoverySaveMode; });
  const downloadEvent = page.waitForEvent("download");
  await save.click();
  const download = await downloadEvent;
  const file = path.join(root, "recovery-download.txt");
  await download.saveAs(file);
  assert.equal((await fs.readFile(file, "utf8")).trim(), code, "download is not the whole key");
  await fs.rm(file);
  await region.getByRole("checkbox", { name: "我已保存恢复密钥" }).focus();
  await page.keyboard.press("Space");
  await proceed.click();
  assert.equal(await region.count(), 0);
  return code;
};
const unlock = async (password) => {
  await page.getByLabel("账户密码", { exact: true }).fill(password);
  await page.getByRole("button", { name: "解锁 Cage lite", exact: true }).click();
  await menu().waitFor();
};
const lock = async () => {
  await menu().click();
  await page.getByRole("menuitem", { name: /锁定 Cage/ }).click();
  await page.getByRole("button", { name: "解锁 Cage lite", exact: true }).waitFor();
};
const steps = () => page.getByRole("region", { name: "重置密码", exact: true });
// 忘记密码 › 输入恢复密钥 › 设置新密码, from the lock screen.
const resetWithKey = async (key, password, { wrongFirst = false } = {}) => {
  await page.getByRole("button", { name: "忘记密码？", exact: true }).click();
  const flow = steps();
  await flow.getByRole("heading", { name: "输入恢复密钥", exact: true }).waitFor();
  const field = flow.getByLabel("恢复密钥", { exact: true });
  if (wrongFirst) {
    await field.fill("0".repeat(64));
    await flow.getByRole("button", { name: "继续", exact: true }).click();
    await flow.getByRole("alert").filter({ hasText: "恢复密钥不正确" }).waitFor();
    assert.equal(await field.inputValue(), Array(8).fill("00000000").join("-"), "the wrong key was not kept to correct");
    // A wrong key waits as unlocking does.
    await page.waitForTimeout(1100);
  }
  // Pasting is shaped into groups, any case.
  await field.fill(key.toLowerCase().replaceAll("-", " "));
  assert.equal(await field.inputValue(), key);
  await flow.getByRole("button", { name: "继续", exact: true }).click();
  await flow.getByRole("heading", { name: "设置新密码", exact: true }).waitFor();
  const first = flow.getByLabel("新密码", { exact: true });
  const second = flow.getByLabel("确认新密码", { exact: true });
  await first.fill(password);
  await second.fill(password + "-mismatch");
  await flow.getByRole("button", { name: "重置密码", exact: true }).click();
  await flow.getByRole("alert").filter({ hasText: "两次密码不一致" }).waitFor();
  await second.fill(password);
  await flow.getByRole("button", { name: "重置密码", exact: true }).click();
  return saveKey(true);
};
// 设置 › 账户: the avatar menu's 账户 (its 设置 opens 通用 since 695d9f45).
const settings = async () => {
  await menu().click();
  await page.getByRole("menuitem", { name: "账户", exact: true }).click();
  return page.locator('[aria-label="账户恢复"]');
};
try {
  await restart();
  await page.getByRole("button", { name: "从 Cage 配置" }).click();
  await page.getByLabel("用户名", { exact: true }).fill("recovery_live_qa");
  await page.getByLabel("设置密码", { exact: true }).fill("original-test-password");
  await page.getByLabel("确认密码", { exact: true }).fill("original-test-password");
  await page.getByRole("button", { name: "创建本地账户", exact: true }).click();
  const registrationKey = await saveFirstKey("recovery_live_qa");
  await menu().waitFor();
  assert.equal((await call("/account")).value.recovery_ready, true);
  assert.equal((await call("/account")).value.recovery_key, undefined);
  assert.equal((await call("/vault", { action: "save", entry: { origin: "https://example.com", username: "recovery-live", password: "existing-login-secret" } })).status, 200);
  const vaultPath = path.join(profile, "password-vault.json");
  const vaultBefore = await fs.readFile(vaultPath);
  const sentinel = path.join(profile, "personal-disk.fixture");
  await fs.writeFile(sentinel, "original personal data and login state");

  // An account from before recovery keys: 忘记密码 goes straight to the
  // keyless reset, which this browser cannot do.
  await context.close(); context = null;
  await command("prepare-update", "--json");
  const accountPath = path.join(profile, "account.json");
  const legacy = JSON.parse(await fs.readFile(accountPath, "utf8"));
  delete legacy.recovery;
  await fs.writeFile(accountPath, JSON.stringify(legacy), { mode: 0o600 });
  await restart();
  await page.getByRole("button", { name: "忘记密码？", exact: true }).click();
  await steps().getByRole("heading", { name: "没有恢复密钥", exact: true }).waitFor();
  await steps().getByText("仅限在本机操作", { exact: true }).waitFor();
  assert.equal(await steps().getByRole("button", { name: /验证 (Windows|Mac) 账户/ }).count(), 0);
  await steps().getByRole("button", { name: "返回" }).click();
  await unlock("original-test-password");
  // 设置 › 账户 › 恢复密钥 › 生成, confirmed by the password.
  let row = await settings();
  await row.getByText("未生成", { exact: true }).waitFor();
  await row.getByRole("button", { name: "生成", exact: true }).click();
  let dialog = page.getByRole("dialog", { name: "生成恢复密钥" });
  await dialog.getByLabel("账户密码", { exact: true }).fill("wrong-test-password");
  await dialog.getByRole("button", { name: "生成", exact: true }).click();
  await dialog.getByRole("alert").waitFor();
  await page.waitForTimeout(1100);
  await dialog.getByLabel("账户密码", { exact: true }).fill("original-test-password");
  await dialog.getByRole("button", { name: "生成", exact: true }).click();
  const enrolledKey = await saveKey();
  assert.notEqual(enrolledKey, registrationKey);
  await menu().waitFor();
  await page.reload();
  await menu().waitFor();

  // The keyless reset and deletion are refused here, even with a proof the
  // launcher minted for the window.
  const minted = await command("account-proof", "--json");
  assert.match(minted.proof || "", /^[0-9a-f]{64}$/);
  for (const [endpoint, body] of [
    ["/account/forgot-reset", { password: "stolen-test-password", confirm_password: "stolen-test-password", system_proof: minted.proof }],
    ["/account/delete", { scope: "all", system_proof: minted.proof }],
    ["/account/delete", { scope: "account", password: "original-test-password" }],
  ]) {
    const refused = await call(endpoint, body);
    assert.equal(refused.status, 403, `${endpoint} from a browser: ${refused.status} ${JSON.stringify(refused.value)}`);
  }
  assert.equal((await call("/account")).value.exists, true);
  assert.deepEqual(await fs.readFile(vaultPath), vaultBefore);
  assert.equal((await call("/account/logout", {})).status, 404, "logout is gone");

  // 忘记密码 with the key: a wrong key first, then the right one; the vault
  // and everything else stay.
  await lock();
  const replacementKey = await resetWithKey(enrolledKey, "recovered-test-password", { wrongFirst: true });
  assert.notEqual(replacementKey, enrolledKey);
  assert.equal((await call("/account")).value.unlocked, false);
  await unlock("recovered-test-password");
  const vault = (await call("/vault")).value;
  const revealed = await call("/vault", { action: "reveal", id: vault.entries[0].id, account_password: "recovered-test-password" });
  assert.equal(revealed.value.password, "existing-login-secret");
  assert.deepEqual(await fs.readFile(vaultPath), vaultBefore);
  assert.equal(await fs.readFile(sentinel, "utf8"), "original personal data and login state");
  const disk = await fs.readFile(accountPath, "utf8");
  for (const code of [registrationKey, enrolledKey, replacementKey]) assert.ok(!disk.includes(code));
  const storage = await page.evaluate(() => JSON.stringify([Object.entries(localStorage), Object.entries(sessionStorage)]));
  for (const code of [registrationKey, enrolledKey, replacementKey]) assert.ok(!storage.includes(code));
  // The old key no longer opens anything.
  await lock();
  await page.getByRole("button", { name: "忘记密码？", exact: true }).click();
  await steps().getByLabel("恢复密钥", { exact: true }).fill(enrolledKey);
  await steps().getByRole("button", { name: "继续", exact: true }).click();
  await steps().getByRole("alert").filter({ hasText: "恢复密钥不正确" }).waitFor();
  await steps().getByRole("button", { name: "返回" }).click();
  await page.waitForTimeout(1100);

  // After a restart: the replacement key still works, on a narrow screen.
  await restart();
  await unlock("recovered-test-password");
  assert.equal((await call("/account")).value.recovery_ready, true);
  row = await settings();
  await row.getByRole("button", { name: "重新生成", exact: true }).click();
  dialog = page.getByRole("dialog", { name: "重新生成恢复密钥" });
  await dialog.getByText("旧恢复密钥将失效", { exact: true }).waitFor();
  await dialog.getByRole("button", { name: "取消", exact: true }).click();
  await lock();
  await page.setViewportSize({ width: 390, height: 700 });
  await resetWithKey(replacementKey, "final-test-password");
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);
  await unlock("final-test-password");
  assert.deepEqual(errors, []);
  console.log("PASS: production UI/controller registration key (native save cancel/failure/success, copy, download), legacy account without a key (keyless reset local-only), key made in settings (wrong password refused), keyless reset and deletion refused from a browser even with a minted proof, logout gone, reset with the key (wrong key kept and refused, mismatch), old key refused, replacement after restart, narrow layout, unchanged vault and personal data");
} catch (error) {
  if (output && page && !page.isClosed()) {
    await page.screenshot({ path: path.join(output, "failure.png"), mask: [page.locator("input,textarea,code")] }).catch(() => {});
    console.error((await page.locator("body").innerText()).replace(/(?:[A-Fa-f0-9]{8}[-\s]){7}[A-Fa-f0-9]{8}/g, "[recovery secret]"));
  }
  throw error;
} finally {
  await browser.close();
  try { await command("prepare-update", "--json"); }
  finally { service?.kill(); await fs.rm(root, { recursive: true, force: true }); }
}
