// The 下载 lists as Chrome's: a file deleted from this computer shows
// 已删除, greyed, with 从列表移除 only; 从列表移除 takes one finished row
// off, 清空列表 every finished one (已保存, 失败, 已取消, 已删除), what runs
// stays; neither deletes a file, and what was taken off stays off after a
// reload. The browser's list and each Desktop's are cleared apart.
import assert from "node:assert/strict";
import { createWorkbench, revealDesktopTitleBar, splitDesktopRight } from "./workbench-fixture.mjs";

const uuid = (n) => `5b1f3c2a-9d4e-4f6a-8b7c-0000000000${String(n).padStart(2, "0")}`;
const instanceA = "b".repeat(24);
const accounts = [{ id: "a".repeat(24), account_id: "a".repeat(24), number: 1, label: "工作账号", running: true, dedicated: false }];
const instances = [
  { id: "default", number: 0, label: "默认 Desktop", running: true, dedicated: false },
  { id: instanceA, account_id: accounts[0].id, number: 1, label: "工作账号", running: true, dedicated: false },
];
const old = new Date(0).toISOString();
const staged = (name) => `/Users/test/Cage/Downloads/${name}`;
// The browser's downloads (the environment's list) and the files saved on
// this computer (the controller's records, one no longer on disk).
const browserList = [
  { id: uuid(1), name: "报告.pdf", state: "saved", path: staged("报告.pdf") },
  { id: uuid(2), name: "已删文件.zip", state: "saved", path: staged("已删文件.zip") },
  { id: uuid(3), name: "失败.zip", state: "failed", retryable: true, error: "保存失败，请检查连接后重试。" },
  { id: uuid(4), name: "取消.dmg", state: "canceled" },
  { id: uuid(5), name: "进行中.mp4", state: "downloading", receivedBytes: 1, totalBytes: 4 },
];
// Claude Desktop's: the default Desktop's and the instance's.
const desktopList = [
  { id: uuid(11), name: "默认导出.pdf", state: "saved", target: "desktop", desktop: "default", startedAt: old, path: staged("默认导出.pdf") },
  { id: uuid(12), name: "失败桌面.zip", state: "failed", retryable: true, error: "共享目录暂时不可写", target: "desktop", desktop: "default", startedAt: old },
  { id: uuid(13), name: "进行中桌面.mp4", state: "downloading", target: "desktop", desktop: "default", startedAt: old, receivedBytes: 1, totalBytes: 4 },
  { id: uuid(14), name: "实例导出.pdf", state: "saved", target: "desktop", desktop: instanceA, startedAt: old, path: staged("实例导出.pdf") },
];
let records = [
  { id: uuid(1), name: "报告.pdf", path: staged("报告.pdf"), target: "browser" },
  { id: uuid(2), name: "已删文件.zip", path: staged("已删文件.zip"), target: "browser", missing: true },
  { id: uuid(6), name: "历史.txt", path: staged("历史.txt"), target: "browser" },
  { id: uuid(11), name: "默认导出.pdf", path: staged("默认导出.pdf"), target: "desktop", desktop: "default" },
  { id: uuid(14), name: "实例导出.pdf", path: staged("实例导出.pdf"), target: "desktop", desktop: instanceA },
  { id: uuid(15), name: "实例历史.csv", path: staged("实例历史.csv"), target: "desktop", desktop: instanceA },
];
// The controller's list of what was taken off, as /browser/files/remove
// keeps it: a record of that list goes with it.
const removed = { browser: [], desktop: [] };
const removals = [];
const calls = [];
const { browser, page, errors } = await createWorkbench({
  nativeRequest: async (body) => {
    calls.push(body);
    return body.action === "saveBrowserDownload" ? { canceled: true } : { ok: true };
  },
  beforeNavigate: async (page, fixture) => {
    Object.assign(fixture.status, { ready: true, vm_running: true, account_desktops_supported: true, desktop_catalog_revision: 1 });
    await page.routeWebSocket((url) => url.pathname.endsWith("/vnc"), (socket) => socket.close());
    await page.route("**/api/claude-desktop**", (route) => {
      const path = new URL(route.request().url()).pathname;
      if (path.endsWith("/vnc-credentials")) return route.fulfill({ json: { password: "fixture1" } });
      if (route.request().method() !== "GET") return route.fulfill({ json: { id: "job-default", running: false } });
      return route.fulfill({ json: { installed: true, running: true, version: "1.0.0", failed: false } });
    });
    await page.route("**/api/desktop-instances**", (route) => {
      const path = new URL(route.request().url()).pathname.replace("/api", "");
      if (path === "/desktop-instances") return route.fulfill({ json: { supported: true, accounts, instances, redirects: {} } });
      if (path.endsWith("/vnc-credentials")) return route.fulfill({ json: { password: "fixture1" } });
      return route.fulfill({ json: { id: "job-instance", running: false } });
    });
    await page.route("**/api/browser/tabs", (route) => route.fulfill({ json: { tabs: fixture.tabs, active: fixture.active, downloads: browserList } }));
    await page.route("**/api/input/files/desktop/requests", (route) => route.fulfill({ json: { uploads: [], downloads: desktopList } }));
    await page.route("**/api/browser/files/saved", (route) => route.fulfill({ json: records }));
    await page.route("**/api/browser/files/removed", (route) => route.fulfill({ json: removed }));
    await page.route("**/api/browser/files/remove", (route) => {
      const { target, ids } = route.request().postDataJSON();
      removals.push({ target, ids: [...ids].sort() });
      for (const id of ids) if (!removed[target].includes(id)) removed[target].push(id);
      records = records.filter((record) => !(record.target === target && ids.includes(record.id)));
      return route.fulfill({ json: removed });
    });
  },
});
const panel = page.getByRole("dialog", { name: "下载文件" });
const rows = panel.locator(".browser-download-item");
const row = (name) => panel.locator(".browser-download-item", { hasText: name });
const listed = async () => (await panel.locator(".browser-download-item > .browser-download-content strong").allTextContents()).sort();
const clear = panel.getByRole("button", { name: "清空列表", exact: true });
const removeRow = (name) => row(name).getByRole("button", { name: "从列表移除", exact: true });
const defaultPane = page.locator("#desktop-pane-default");
const instancePane = page.locator(`#desktop-pane-${instanceA}`);
const closePanel = async () => {
  if (!(await panel.count())) return;
  await panel.getByRole("button", { name: "关闭面板", exact: true }).click();
  await panel.waitFor({ state: "hidden" });
};
const openBrowserPanel = async () => {
  await closePanel();
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  await page.getByRole("button", { name: "浏览器菜单", exact: true }).click();
  await page.getByRole("menuitem", { name: "浏览器下载", exact: true }).click();
  await panel.waitFor();
};
const openDesktopPanel = async (pane) => {
  await closePanel();
  await revealDesktopTitleBar(page, pane);
  await pane.locator('.browser-download-button[aria-label="Desktop 下载"]').click();
  await panel.waitFor();
};
const showDesktops = async () => {
  await closePanel();
  const defaultRow = page.locator(".account-desktop-row").first();
  if (!(await defaultRow.isVisible())) await page.getByRole("button", { name: "Claude Desktop", exact: true }).click();
  await defaultRow.getByRole("button").first().click();
  await defaultPane.waitFor();
  if (!(await instancePane.count())) await splitDesktopRight(page, defaultPane, "#01 工作账号 · 运行中");
  await instancePane.waitFor();
};
// Waits for the rows a list should hold, then compares them.
// The focus moves on the frame after the row goes (focusAfterRemoval).
const expectFocus = async (check, arg, what) => {
  await page.waitForFunction(check, arg, { timeout: 2000 })
    .catch(async () => assert.fail(`${what}: the focus is on ${await page.evaluate(() => document.activeElement?.outerHTML.slice(0, 80))}`));
};
const expectListed = async (names, what) => {
  for (let tries = 0; tries < 60 && JSON.stringify(await listed()) !== JSON.stringify([...names].sort()); tries++) await page.waitForTimeout(50);
  assert.deepEqual(await listed(), [...names].sort(), what);
};
try {
  // The browser's list: a deleted file shows 已删除, greyed, with
  // 从列表移除 only; a download under way has no 从列表移除.
  await openBrowserPanel();
  await expectListed(["报告.pdf", "已删文件.zip", "失败.zip", "取消.dmg", "进行中.mp4", "历史.txt"], "the browser's list");
  const deleted = row("已删文件.zip");
  await deleted.getByText("已删除", { exact: true }).waitFor();
  assert.equal(await deleted.getAttribute("data-missing"), "");
  for (const name of ["另存为…", "在文件夹中显示", "重试保存"])
    assert.equal(await deleted.getByRole("button", { name, exact: true }).count(), 0, `${name} on a deleted file`);
  assert.equal(await deleted.locator(".download-open").count(), 0, "a deleted file opens on a click");
  assert.equal(await removeRow("已删文件.zip").count(), 1);
  const nameColor = (name) => row(name).locator(".browser-download-content strong").evaluate((node) => getComputedStyle(node).color);
  assert.notEqual(await nameColor("已删文件.zip"), await nameColor("报告.pdf"), "a deleted file's name is not greyed");
  assert.equal(await removeRow("进行中.mp4").count(), 0, "从列表移除 on a download under way");
  for (const name of ["报告.pdf", "失败.zip", "取消.dmg", "历史.txt"]) assert.equal(await removeRow(name).count(), 1, `no 从列表移除 on ${name}`);
  assert.equal(await clear.isEnabled(), true);
  if (process.env.CAGE_TEST_CAPTURE) await page.screenshot({ path: `${process.env.CAGE_TEST_CAPTURE}/download-list-remove.png` });

  // 从列表移除: the row goes, the file stays (no file action), the focus
  // moves to the next row's 从列表移除; a reload does not bring it back.
  await removeRow("报告.pdf").click();
  await expectListed(["已删文件.zip", "失败.zip", "取消.dmg", "进行中.mp4", "历史.txt"], "从列表移除 left the row");
  assert.deepEqual(removals.at(-1), { target: "browser", ids: [uuid(1)] });
  await expectFocus(() => document.activeElement?.classList.contains("download-remove"), null, "the focus left the list");
  const fileCalls = () => calls.filter((call) => ["browserDownloadAction", "saveBrowserDownload"].includes(call.action));
  assert.deepEqual(fileCalls(), [], "从列表移除 reached a file");
  await page.reload();
  await openBrowserPanel();
  await expectListed(["已删文件.zip", "失败.zip", "取消.dmg", "进行中.mp4", "历史.txt"], "a reload brought a removed row back");

  // A Desktop's list: 从列表移除 and 清空列表 take this Desktop's rows only;
  // the browser's list and the other Desktop's stay.
  await showDesktops();
  await openDesktopPanel(defaultPane);
  await expectListed(["默认导出.pdf", "失败桌面.zip", "进行中桌面.mp4"], "the default Desktop's list");
  await removeRow("默认导出.pdf").click();
  await expectListed(["失败桌面.zip", "进行中桌面.mp4"], "从列表移除 on a Desktop");
  assert.deepEqual(removals.at(-1), { target: "desktop", ids: [uuid(11)] });
  await clear.click();
  await expectListed(["进行中桌面.mp4"], "清空列表 kept a finished row or took one under way");
  assert.deepEqual(removals.at(-1), { target: "desktop", ids: [uuid(12)] });
  assert.equal(await clear.isDisabled(), true, "清空列表 with nothing to clear");
  assert.equal(await clear.count(), 1, "清空列表 went with nothing to clear");
  await openDesktopPanel(instancePane);
  await expectListed(["实例导出.pdf", "实例历史.csv"], "the other Desktop's list changed");
  await openBrowserPanel();
  await expectListed(["已删文件.zip", "失败.zip", "取消.dmg", "进行中.mp4", "历史.txt"], "a Desktop's 清空列表 reached the browser's list");

  // The browser's 清空列表: only the download under way is left, and the
  // Desktops' lists stay.
  await clear.click();
  await expectListed(["进行中.mp4"], "the browser's 清空列表");
  assert.deepEqual(removals.at(-1), { target: "browser", ids: [uuid(2), uuid(3), uuid(4), uuid(6)].sort() });
  assert.equal(await clear.isDisabled(), true);
  await expectFocus(() => document.activeElement?.getAttribute("aria-label") === "关闭面板", null, "the focus left the panel");
  await showDesktops();
  await openDesktopPanel(instancePane);
  await expectListed(["实例导出.pdf", "实例历史.csv"], "the browser's 清空列表 reached a Desktop's list");
  await clear.click();
  await panel.getByText("暂无下载", { exact: true }).waitFor();
  assert.equal(await clear.isDisabled(), true);

  // After a reload all of it stays as it was left.
  await page.reload();
  await openBrowserPanel();
  await expectListed(["进行中.mp4"], "the browser's list after a reload");
  await showDesktops();
  await openDesktopPanel(defaultPane);
  await expectListed(["进行中桌面.mp4"], "the default Desktop's list after a reload");
  await openDesktopPanel(instancePane);
  await panel.getByText("暂无下载", { exact: true }).waitFor();
  assert.equal(await rows.count(), 0);
  assert.deepEqual(fileCalls(), [], "清空列表 reached a file");
  assert.deepEqual(errors, []);
  console.log("PASS: 已删除 (greyed, 从列表移除 only), 从列表移除 per finished row (not under way, focus to the next row, kept off after reload), 清空列表 leaves only what runs and greys out, the browser's list and each Desktop's cleared apart, no file touched");
} finally {
  await browser.close();
}
