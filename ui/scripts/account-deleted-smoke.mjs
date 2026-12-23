// An account deleted while the window is open: it is read as locked for a
// moment, and the automatic sign-in that follows fails. The first setup then
// starts at its first page, empty and without that failure, whichever of the
// two answers comes first.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const clientContext = { mode: "local", desktop_gateway: true, connection_id: "local", client_platform: "windows", server_platform: "windows", connection: { state: "connected" } };
const refused = "请使用原有账户验证方式";
let resume = null;
let resumes = 0;
const { browser, page, state, errors } = await createWorkbench({
  clientContext,
  nativeRequest: async ({ action }) => action === "accountDevice" ? { supported: false } : null,
  clientRequest: async (route, path, body) => {
    if (path === "/client/context") return route.fulfill({ json: clientContext });
    if (path !== "/client/trusted-login") return route.fulfill({ json: {} });
    if (body.action === "enable") state.account.trusted_login = true;
    if (body.action !== "resume") return route.fulfill({ json: { ok: true } });
    resumes++;
    await resume();
    return route.fulfill({ status: 409, contentType: "text/plain; charset=utf-8", body: refused });
  },
});
const chooser = page.getByRole("button", { name: "从 Cage 配置" });
const alert = page.getByText(refused);
const gone = () => Object.assign(state.account, { exists: false, unlocked: false, trusted_login: false, username: "", devices: {} });
const signIn = () => page.waitForResponse((response) => response.url().endsWith("/api/client/trusted-login"));
const create = async () => {
  await chooser.click();
  await page.getByRole("heading", { name: "创建本地账户", exact: true }).waitFor();
  assert.equal(await alert.count(), 0, "the failure of the deleted account is on the new form");
  const name = page.getByLabel("用户名", { exact: true });
  assert.equal(await name.inputValue(), "", "the deleted account's name is on the new form");
  await name.fill("测试工作区");
  await page.getByLabel("设置密码", { exact: true }).fill("fixture-password");
  await page.getByLabel("确认密码", { exact: true }).fill("fixture-password");
  const remembered = signIn();
  await page.getByRole("button", { name: "创建本地账户", exact: true }).click();
  await remembered;
};
// The next read of the account finds it locked: the page signs in by itself.
const locked = () => Object.assign(state.account, { exists: true, unlocked: false, trusted_login: true, require_authentication: false });

try {
  gone();
  await page.reload();
  await create();

  // The account is read as gone first, and the refusal comes after.
  resume = async () => { gone(); await chooser.waitFor(); };
  locked();
  await signIn();
  await page.waitForTimeout(400);
  await chooser.waitFor();
  await create();

  // The refusal comes first: the read that follows finds the account gone.
  resume = async () => { gone(); };
  locked();
  await signIn();
  await chooser.waitFor();
  await create();

  // An account that is still there says why it was not signed in.
  resume = async () => {};
  locked();
  await alert.waitFor();
  assert.equal(resumes, 3);
  assert.deepEqual(errors, []);
  console.log("PASS a deleted account leaves neither its form nor its failed sign-in to the next first setup");
} catch (error) {
  console.error((await page.locator("body").innerText()).slice(0, 800));
  throw error;
} finally { await browser.close(); }
