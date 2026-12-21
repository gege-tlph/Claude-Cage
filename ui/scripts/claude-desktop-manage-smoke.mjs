// Claude Desktop's 管理 on its page, with the app installed and closed:
// 打开 and 管理 only; 管理 holds 修复, 检查更新 (更新 once one is known),
// 数据管理 and 卸载; 有新版本 shows under the title and asks before the update; 修复
// asks one sentence and sends /repair, named 正在修复 while it runs; 卸载
// asks what of the default instance's data goes, nothing unless ticked;
// 数据管理 exports and clears the default instance's sets. A stand-in
// backend; nothing here reaches a running Cage. With CAGE_SMOKE_SHOTS set to
// a folder, the menu and the badge are saved there.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

// 有新版本 in the line under the title of 未启动: below the title, above 打开,
// centred on the title.
async function assertUnderTitle(veil, badge) {
  const [title, shown, open] = await Promise.all([veil.locator("h2"), badge, veil.locator("button.primary")]
    .map((item) => item.boundingBox()));
  assert.ok(shown.y >= title.y + title.height && shown.y + shown.height <= open.y, "有新版本 between the title and 打开");
  assert.ok(Math.abs(shown.x + shown.width / 2 - (title.x + title.width / 2)) < 1, "有新版本 centred under the title");
}

const desktop = { installed: true, running: false, managed: true, version: "1.0.0" };
const posts = [];
const bodies = {};
const saves = [];
let updateReads = 0;
let offered = "1.0.0";
const { page, browser, state, errors } = await createWorkbench({
  nativeRequest: (body) => {
    if (body?.action !== "saveBrowserDownload") return null;
    saves.push(body);
    return { path: "D:\\Backup\\" + body.name };
  },
  beforeNavigate: async (page, state) => {
    Object.assign(state.status, { ready: true, vm_running: true, account_desktops_supported: true, desktop_catalog_revision: 1 });
    await page.route("**/api/claude-desktop**", async (route) => {
      const url = new URL(route.request().url()).pathname.replace("/api", "");
      if (url.endsWith("/data")) return route.fulfill({ json: { data_bytes: 734003200, records_bytes: 52428800 } });
      if (url.endsWith("/update")) {
        updateReads++;
        return route.fulfill({ json: updateReads === 1 ? { checking: true } : { version: "1.0.0", latest: offered, update: offered !== "1.0.0" } });
      }
      if (route.request().method() === "GET") return route.fulfill({ json: desktop });
      posts.push(url);
      bodies[url] = route.request().postDataJSON();
      if (url.endsWith("/check")) {
        offered = "1.1.0";
        await new Promise((done) => setTimeout(done, 300));
        return route.fulfill({ json: { version: "1.0.0", latest: "1.1.0", update: true } });
      }
      if (url.endsWith("/export")) return route.fulfill({ json: { id: "5b7e0c1a-2d3f-4a5b-8c9d-0e1f2a3b4c5d", name: "Claude Desktop-数据-20261215.tar.gz", bytes: 734003200 } });
      const action = url.split("/").at(-1);
      const kind = "claude-desktop-" + action;
      // 修复 runs until the test ends it.
      const job = { id: "desktop-" + posts.length, kind, running: action === "repair", message: action === "repair" ? "正在修复 Claude Desktop…" : "已完成" };
      state.status = { ...state.status, job };
      return route.fulfill({ json: job });
    });
  },
});
page.setDefaultTimeout(10000);
const shot = async (name) => {
  if (process.env.CAGE_SMOKE_SHOTS) await page.screenshot({ path: `${process.env.CAGE_SMOKE_SHOTS}/${name}.png` });
};

try {
  const sidebar = page.locator(".workspace-sidebar");
  await sidebar.getByRole("button", { name: "Claude Desktop", exact: true }).click();
  const veil = page.locator(".claude-desktop-view .desktop-not-started");
  await veil.getByRole("heading", { name: "Claude Desktop 未启动", exact: true }).waitFor();
  const manage = veil.getByRole("button", { name: "管理", exact: true });
  await manage.waitFor();
  assert.deepEqual((await veil.getByRole("button").allInnerTexts()).map((text) => text.trim()), ["打开", "管理"], "打开 and 管理 only");
  // The lazy read: being checked first, read again until it answers.
  for (let i = 0; i < 80 && updateReads < 2; i++) await page.waitForTimeout(100);
  assert.ok(updateReads >= 2, "the update is read again while it is checked");
  const menu = page.getByRole("menu", { name: "Claude Desktop 管理", exact: true });
  await manage.click();
  assert.deepEqual((await menu.getByRole("menuitem").allInnerTexts()).map((text) => text.trim().split("\n")[0]), ["修复", "检查更新", "数据管理", "卸载"]);

  // 卸载: one sentence, and the default instance's data goes only if ticked.
  await menu.getByRole("menuitem", { name: "卸载" }).click();
  const removeDialog = page.getByRole("dialog", { name: "卸载 Claude Desktop？", exact: true });
  assert.equal((await removeDialog.locator(".modal-body > p").innerText()).trim(), "账号管理里的实例也将无法打开。");
  assert.equal(await removeDialog.getByRole("checkbox", { name: "删除应用数据" }).isChecked(), false);
  assert.equal(await removeDialog.getByRole("checkbox", { name: "删除会话记录与登录" }).isChecked(), false);
  assert.match(await removeDialog.locator(".modal-checks").innerText(), /700 MB[\s\S]*50 MB/);
  await removeDialog.getByRole("button", { name: "取消", exact: true }).click();
  assert.deepEqual(posts, [], "取消 sends nothing");

  // 检查更新 asks at once and turns into 更新 with the version; 有新版本 shows
  // under the title, centred on it, above 打开 and 管理, and asks before the update.
  await manage.click();
  await menu.getByRole("menuitem", { name: /检查更新/ }).click();
  await menu.getByRole("menuitem", { name: /^更新/ }).waitFor();
  assert.match(await menu.getByRole("menuitem", { name: /^更新/ }).innerText(), /1\.1\.0/);
  const badge = page.locator(".claude-desktop-view .app-update-badge");
  assert.equal((await badge.innerText()).trim(), "有新版本 1.1.0");
  await assertUnderTitle(veil, badge);
  await shot("desktop-manage-menu");
  await page.keyboard.press("Escape");
  await menu.waitFor({ state: "detached" });
  await shot("desktop-update-badge");
  await badge.click();
  const updateDialog = page.getByRole("dialog", { name: "更新 Claude Desktop？", exact: true });
  await updateDialog.getByRole("button", { name: "取消", exact: true }).click();
  assert.deepEqual(posts, ["/claude-desktop/check"], "取消 sends no update");

  // 数据管理: the default instance's two sets; 导出 saves the file the reply
  // names; 清除 asks first.
  await manage.click();
  await menu.getByRole("menuitem", { name: "数据管理" }).click();
  const dataMenu = page.getByRole("dialog", { name: "Claude Desktop 数据管理", exact: true });
  await dataMenu.waitFor();
  // The sizes come with the menu's own read (AppDataMenu), a spinner until then.
  await dataMenu.locator(".app-data-size .spin").first().waitFor({ state: "detached" });
  assert.match(await dataMenu.innerText(), /700 MB[\s\S]*50 MB/);
  await dataMenu.getByRole("button", { name: "导出", exact: true }).click();
  await page.getByText("已导出到 D:\\Backup\\Claude Desktop-数据-20261215.tar.gz").waitFor();
  assert.deepEqual(bodies["/claude-desktop/export"], { data: true, records: false });
  assert.equal(saves.length, 1);
  await manage.click();
  await menu.getByRole("menuitem", { name: "数据管理" }).click();
  await dataMenu.getByRole("button", { name: "清除", exact: true }).click();
  const clearDialog = page.getByRole("dialog", { name: "清除 Claude Desktop 的数据？", exact: true });
  await clearDialog.getByRole("button", { name: "取消", exact: true }).click();
  assert.ok(!posts.includes("/claude-desktop/clear"), "取消 sends nothing");

  // 修复: one sentence, then /repair, named 正在修复 while it runs.
  await clearDialog.waitFor({ state: "detached" });
  await page.keyboard.press("Escape");
  await manage.click();
  await menu.getByRole("menuitem", { name: "修复" }).click();
  const repairDialog = page.getByRole("dialog", { name: "修复 Claude Desktop？", exact: true });
  assert.equal((await repairDialog.locator(".modal-body").innerText()).trim(), "Claude Desktop 将重新安装，数据保留。");
  await repairDialog.getByRole("button", { name: "修复", exact: true }).click();
  await page.locator(".claude-desktop-view").getByRole("heading", { name: "正在修复 Claude Desktop", exact: true }).waitFor();
  assert.ok(posts.includes("/claude-desktop/repair"), posts.join(","));
  // Ended, it goes on to open the app, as an install does.
  state.status = { ...state.status, job: { ...state.status.job, running: false, message: "已完成" } };
  for (let i = 0; i < 60 && !posts.includes("/claude-desktop/start"); i++) await page.waitForTimeout(100);
  assert.equal(posts.at(-1), "/claude-desktop/start", posts.join(","));

  assert.deepEqual(errors, []);
  console.log("PASS: Claude Desktop shows 打开 and 管理; 管理 holds 修复, 检查更新 / 更新, 数据管理 and 卸载; 有新版本 asks before the update; 卸载 deletes data only if ticked; 数据管理 exports and asks before 清除; 修复 sends /repair, shows 正在修复 and then opens the app.");
} catch (error) {
  console.error(JSON.stringify({ posts, errors, body: await page.locator("body").innerText().catch(() => "") }));
  throw error;
} finally {
  await browser.close();
}
