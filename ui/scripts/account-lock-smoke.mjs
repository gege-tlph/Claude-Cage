import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

// The lock covers the workbench: the workbench stays on the page
// beneath a veil, reads nothing and takes no command while locked, and is
// the same workbench after unlocking. Signing out closes it. With CAGE_SHOTS
// set to a folder, the lock is saved there as images.
const shots = process.env.CAGE_SHOTS || "";
const theme = process.env.CAGE_SHOTS_THEME || "light";
// A session read is still out when the lock comes, and the lock ends it with
// an error, as the backend ends the requests it let in.
let fixture, armed = false, hanging = false, cutShort = false, sessionReads = 0;
const { browser, page, state, errors } = await createWorkbench({
  viewport: { width: 1280, height: 800 },
  nativeRequest: async () => null,
  cliRequest: async (route, path) => {
    if (path === "/cli/sessions") sessionReads++;
    if (path === "/cli/sessions" && armed) {
      armed = false;
      hanging = true;
      while (fixture.account.unlocked) await new Promise((resolve) => setTimeout(resolve, 50));
      cutShort = true;
      return route.fulfill({ status: 500, body: "context canceled" });
    }
    return route.fulfill({ json: { sessions: [], notice: "" } });
  },
  beforeNavigate: async (page, state) => {
    fixture = state;
    Object.assign(state.status, { ready: true, vm_running: true });
    await page.emulateMedia({ colorScheme: theme });
  },
});
const shot = async (name) => {
  if (!shots) return;
  await page.waitForTimeout(400);
  await page.screenshot({ path: `${shots}/lock-${theme}-${name}.png` });
};
const accountMenu = () => page.getByRole("button", { name: /^账户菜单，/ });
const lock = page.getByRole("region", { name: "解锁 Cage lite", exact: true });
const statusReads = () => state.requests.filter((request) => request.path === "/status").length;
try {
  await accountMenu().waitFor();
  await page.getByRole("button", { name: /^在 .* 新建终端$/ }).click();
  await page.getByRole("menuitem", { name: "普通终端", exact: true }).click();
  await page.locator(".terminal-view").first().waitFor();
  // A mark on the workbench: a new workbench would not carry it.
  await page.evaluate(() => { document.querySelector(".app").dataset.lockProbe = "kept"; });

  armed = true;
  await page.evaluate(() => window.dispatchEvent(new Event("cage-cli-sessions-changed")));
  for (let wait = 0; !hanging && wait < 100; wait++) await page.waitForTimeout(50);
  assert.equal(hanging, true, "no session read out before locking");
  await accountMenu().click();
  const lockItem = page.getByRole("menuitem", { name: /锁定 Cage/ });
  assert.equal((await lockItem.innerText()).trim(), "锁定 Cage lite");
  await lockItem.click();
  await lock.waitFor();
  assert.equal(await page.locator(".account-veil").count(), 1);
  assert.equal(await page.locator('.account-workbench[inert] .app[data-lock-probe="kept"]').count(), 1);
  await page.getByText("环境运行中", { exact: true }).waitFor();
  assert.equal(await page.getByText("后台环境仍在运行，任务没有停止").count(), 0);
  // The lock can stay up for hours: nothing on it moves without end, which
  // would keep the page drawing every frame of the screen.
  assert.deepEqual(await lock.evaluate((node) => node.getAnimations({ subtree: true })
    .filter((animation) => animation.effect.getTiming().iterations === Infinity).map((animation) => animation.animationName)), []);
  assert.equal(await page.evaluate(() => document.activeElement?.getAttribute("type")), "password");
  // No workbench commands while locked: the native quit goes straight out.
  assert.equal(await page.evaluate(() => typeof window.cageWorkbenchAction), "undefined");
  // Nothing of the workbench reaches the backend while locked: its requests
  // wait (api.js), so no list turns into an error under the lock (the
  // session list said 会话列表暂未更新 until a poll after unlocking).
  const reads = statusReads();
  await page.waitForTimeout(1000);
  const lockedAt = state.requests.length;
  await page.waitForTimeout(6000);
  const sent = state.requests.slice(lockedAt).map((request) => request.path)
    .filter((path) => !/^\/(account(\/|$)|client\/|session$|appearance)/.test(path));
  assert.deepEqual(sent, [], "the workbench sent requests while locked");
  assert.equal(statusReads(), reads, "the workbench reads its status while locked");
  assert.equal(cutShort, true, "the lock did not cut a session read short");
  assert.equal(await page.locator(".sidebar-session-error").count(), 0, "the session list shows an error under the lock");
  const readsBeforeUnlock = sessionReads;
  await shot("veil");

  // A wrong password shakes the field, cleared and reddened, instead of a
  // message; screen readers still hear it.
  await page.getByLabel("账户密码", { exact: true }).fill("wrong-password");
  await page.getByRole("button", { name: "解锁 Cage lite", exact: true }).click();
  await page.locator(".password-input.wrong").waitFor();
  await page.getByRole("alert").filter({ hasText: "密码不正确" }).waitFor({ state: "attached" });
  assert.equal(await page.locator(".account-lock .account-error").count(), 0, "a wrong password shows a message");
  assert.equal(await page.getByLabel("账户密码", { exact: true }).inputValue(), "");
  assert.equal(await page.getByLabel("账户密码", { exact: true }).getAttribute("placeholder"), "密码不正确");
  assert.equal(await page.evaluate(() => document.activeElement?.getAttribute("type")), "password");
  await shot("error");
  await page.waitForTimeout(2000);
  assert.equal(await page.locator(".password-input.wrong").count(), 1, "the message left before typing");
  await page.keyboard.type("x");
  assert.equal(await page.locator(".password-input.wrong").count(), 0, "typing keeps the field red");
  assert.equal(await page.getByLabel("账户密码", { exact: true }).getAttribute("placeholder"), "账户密码");
  await page.getByLabel("账户密码", { exact: true }).fill("fixture-password");
  await page.keyboard.press("Enter");
  await page.locator(".account-veil").waitFor({ state: "detached" });
  assert.equal(await page.locator(".sidebar-session-error").count(), 0, "the session list shows an error after unlocking");
  for (let wait = 0; sessionReads === readsBeforeUnlock && wait < 40; wait++) await page.waitForTimeout(50);
  assert.ok(sessionReads > readsBeforeUnlock, "the session list was not read again at unlock");
  assert.equal(await page.locator(".sidebar-session-error").count(), 0, "the session list shows an error after reading again");
  assert.equal(await page.locator('.account-workbench:not([inert]) .app[data-lock-probe="kept"]').count(), 1, "the same workbench after unlocking");
  await page.waitForFunction(() => typeof window.cageWorkbenchAction === "function");
  await page.waitForTimeout(1500);
  assert.ok(statusReads() > reads, "reads again after unlocking");

  // Locked from elsewhere with a dialog open: the lock takes the password, and
  // the dialog is there with what was typed (all dialogs:
  // lock-over-dialogs-smoke.mjs).
  await page.route("**/api/client/hosts", (route) => route.fulfill({ json: { hosts: [] } }));
  await page.locator(".ssh-navigation").first().click();
  await page.getByRole("button", { name: "添加远程主机" }).first().click();
  const form = page.getByRole("dialog", { name: "添加远程主机" });
  await form.getByLabel("主机名称", { exact: true }).fill("新主机");
  state.account.unlocked = false;
  await lock.waitFor();
  await page.getByLabel("账户密码", { exact: true }).click();
  await page.keyboard.type("fixture-password");
  await page.keyboard.press("Escape");
  assert.equal(await page.getByLabel("账户密码", { exact: true }).inputValue(), "fixture-password");
  await page.keyboard.press("Enter");
  await page.locator(".account-veil").waitFor({ state: "detached" });
  assert.equal(await form.getByLabel("主机名称", { exact: true }).inputValue(), "新主机");
  assert.equal(await form.getByLabel("SSH 用户名", { exact: true }).inputValue(), "");
  await page.keyboard.press("Escape");
  await form.waitFor({ state: "detached" });
  await page.keyboard.press("Escape");

  // One account per install: the menu locks, it does not sign out.
  await accountMenu().click();
  await page.getByRole("menuitem", { name: "锁定 Cage lite", exact: true }).waitFor();
  assert.equal(await page.getByRole("menuitem", { name: "退出账户", exact: true }).count(), 0, "the account menu still offers 退出账户");
  await page.keyboard.press("Escape");
  assert.deepEqual(errors, []);
  console.log("PASS: lock over the kept workbench, nothing read while locked, same workbench after unlock, no 退出账户");
} finally {
  await browser.close();
}
