// 设置 → 通知: the card at the top says 已关闭, not that notifications are
// ready, while both of them are off; and nothing about them while the saved
// choice cannot be read.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const shots = process.env.CAGE_SMOKE_SHOTS;
let saved = { turn_completion: "off", approval: "off", sound: true }, fails = false;

async function open(permission) {
  const workbench = await createWorkbench({
    viewport: { width: 1280, height: 760 },
    nativeRequest: async body => body?.action === "notificationStatus" ? { supported: true, permission, canOpenSettings: true, sound: false }
      : body?.action === "workbenchReady" ? true : null,
    beforeNavigate: page => page.route("**/api/client/notifications", route => {
      if (fails) return route.fulfill({ status: 500, body: "failed" });
      if (route.request().method() === "POST") saved = route.request().postDataJSON();
      return route.fulfill({ json: saved });
    }),
  });
  const { page } = workbench;
  page.setDefaultTimeout(10_000);
  await page.locator(".account-trigger").click();
  await page.getByRole("menuitem", { name: /^设置/ }).click();
  await page.getByRole("button", { name: "通知", exact: true }).click();
  return { ...workbench, card: page.locator(".notification-permission-card") };
}

const windows = await open("authorized");
try {
  const { page, card, errors } = windows;
  await card.waitFor();
  assert.equal((await card.innerText()).trim(), "已关闭");
  assert.equal(await card.locator(".lucide-bell-off").count(), 1, "a tick for notifications that are off");
  if (shots) await card.screenshot({ path: `${shots}/ask-notifications-off.png` });
  const choose = async (name, value) => {
    await page.getByRole("combobox", { name, exact: true }).click();
    await page.getByRole("option", { name: value, exact: true }).click();
  };
  await choose("等待确认通知", "始终");
  await card.getByText("系统通知已就绪", { exact: true }).waitFor();
  assert.equal(saved.approval, "always");
  await choose("等待确认通知", "关闭");
  await card.getByText("已关闭", { exact: true }).waitFor();
  assert.deepEqual(errors, []);
} finally { await windows.browser.close(); }

// What the system refuses is still said, with its way out.
const denied = await open("denied");
try {
  await denied.card.getByText("系统通知权限已关闭", { exact: true }).waitFor();
  await denied.card.getByRole("button", { name: "打开系统设置" }).waitFor();
} finally { await denied.browser.close(); }

fails = true;
const unread = await open("authorized");
try {
  await unread.page.locator(".notification-settings .error-message").waitFor();
  assert.equal(await unread.card.getByText("已关闭", { exact: true }).count(), 0, "a choice that was not read is called off");
} finally { await unread.browser.close(); }
console.log("notification settings smoke passed");
