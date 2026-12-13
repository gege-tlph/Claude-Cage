// Claude Desktop's downloads: each Desktop's title bar always has a 下载
// button, with the warning dot while one of its files failed, listing only
// its own (暂无下载 with none); its panel holds 自动另存为, one switch for
// every Desktop, off by default and apart from the browser's. On, a safe
// file the Desktop saved opens Save As once; an unsafe type and a file
// another program wrote (autoPrompt false) stay in the list.
import assert from "node:assert/strict";
import { createWorkbench, revealDesktopTitleBar, splitDesktopRight } from "./workbench-fixture.mjs";

const uuid = (n) => `ef88f909-6ac3-4839-b45d-a9569f34d4a${n}`;
const instanceA = "b".repeat(24);
const accounts = [{ id: "a".repeat(24), account_id: "a".repeat(24), number: 1, label: "工作账号", running: true, dedicated: false }];
const instances = [
  { id: "default", number: 0, label: "默认 Desktop", running: true, dedicated: false },
  { id: instanceA, account_id: accounts[0].id, number: 1, label: "工作账号", running: true, dedicated: false },
];
// startedAt after the page loaded: the workbench saw it start, even when it
// first reads it saved (a tiny export can finish between polls).
const fresh = () => new Date(Date.now() + 5).toISOString();
const staged = (name) => `/Users/test/Cage/Downloads/${name}`;
let downloads = [], saved = [];
const calls = [];
const { browser, page, state, errors } = await createWorkbench({
  nativeRequest: async (body) => {
    if (["saveBrowserDownload", "browserDownloadAction"].includes(body.action)) calls.push(body);
    if (body.action === "saveBrowserDownload") return { canceled: true };
    return { ok: true };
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
    await page.route("**/api/input/files/desktop/requests", (route) => route.fulfill({ json: { uploads: [], downloads } }));
    await page.route("**/api/browser/files/saved", (route) => route.fulfill({ json: saved }));
  },
});
let retries = 0;
await page.route("**/api/input/files/download-retry", async (route) => {
  assert.deepEqual(route.request().postDataJSON(), { id: uuid(1), target: "desktop" });
  retries++;
  await route.fulfill({ json: { ok: true } });
});
const waitFor = async (predicate, what) => {
  for (let count = 0; count < 120; count++) {
    if (await predicate()) return;
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
  throw new Error(`Desktop downloads: ${what}`);
};
// Two polls of the Desktop's file requests (1.5 s apart while one is shown).
const settle = () => page.waitForTimeout(3200);
const saves = () => calls.filter((call) => call.action === "saveBrowserDownload");
const defaultPane = page.locator("#desktop-pane-default");
const instancePane = page.locator(`#desktop-pane-${instanceA}`);
const downloadButton = (pane) => pane.locator('.browser-download-button[aria-label="Desktop 下载"]');
const panel = page.getByRole("dialog", { name: "下载文件" });
const promptSwitch = panel.getByRole("switch", { name: "自动另存为", exact: true });
const openPanel = async (pane) => {
  if (await panel.count()) await panel.getByRole("button", { name: "关闭面板", exact: true }).click();
  await revealDesktopTitleBar(page, pane);
  await downloadButton(pane).click();
  await panel.waitFor();
};
const warning = (pane) => downloadButton(pane).locator(".browser-download-warning");
// A file the browser saved on this computer: never in a Desktop's list.
const browserSaved = { id: uuid(9), name: "网页文件.zip", path: "/Users/test/Downloads/网页文件.zip", target: "browser" };
const listed = async () => (await panel.locator(".browser-download-item > .browser-download-content > strong").allTextContents()).sort();
const openDefault = async () => {
  await page.getByRole("button", { name: "Claude Desktop", exact: true }).click();
  await page.locator(".account-desktop-row").first().getByRole("button").first().click();
  await defaultPane.waitFor();
};
try {
  await openDefault();
  // No download: 下载 is on the title bar all the same; its panel shows
  // 暂无下载 and the switch works.
  saved = [browserSaved];
  await settle();
  assert.equal(await downloadButton(defaultPane).count(), 1, "a Desktop without downloads has no 下载 button");
  assert.equal(await warning(defaultPane).count(), 0);
  // 下载 between the name and 向右拆分; the pin last.
  const order = await defaultPane.locator(":scope > .desktop-title-float > header").evaluate((header) =>
    [...header.querySelectorAll(":scope > button")].map((button) => button.getAttribute("aria-label")));
  assert.deepEqual(order.slice(0, 2), ["Desktop 下载", "向右拆分"], `title bar buttons: ${order}`);
  assert.match(order.at(-1), /^钉住 .+ 的工具栏$/);
  await openPanel(defaultPane);
  await panel.locator(".browser-download-empty").getByText("暂无下载", { exact: true }).waitFor();
  assert.equal(await panel.getByText(browserSaved.name).count(), 0, "a browser file in a Desktop's list");
  assert.equal(await promptSwitch.isChecked(), false);
  await promptSwitch.click();
  assert.equal(await promptSwitch.isChecked(), true);
  assert.equal(await page.evaluate(() => localStorage.getItem("cage-download-prompt-desktop")), "1");
  await promptSwitch.click();
  assert.equal(await promptSwitch.isChecked(), false);
  assert.equal(await page.evaluate(() => localStorage.getItem("cage-download-prompt-desktop")), "0");
  await panel.getByRole("button", { name: "关闭面板", exact: true }).click();
  await panel.waitFor({ state: "hidden" });
  assert.equal(await downloadButton(defaultPane).count(), 1, "下载 went with its panel closed");

  // The browser's switch on does not reach the Desktop's files.
  await page.evaluate(() => { localStorage.setItem("cage-download-prompt-browser", "1"); dispatchEvent(new Event("cage-download-prompt")); });
  const video = { id: uuid(1), name: "桌面视频.mp4", state: "saved", target: "desktop", desktop: "default", startedAt: fresh(), path: staged("桌面视频.mp4") };
  saved = [{ id: video.id, name: video.name, path: video.path, target: "desktop", desktop: "default" }, browserSaved];
  downloads = [video];
  await settle();
  assert.equal(saves().length, 0, "the Desktop's switch is off by default, yet Save As opened");

  await openPanel(defaultPane);
  await panel.getByText(video.path, { exact: true }).waitFor();
  await panel.getByText("开启后自动另存为安全的文件类型", { exact: true }).waitFor();
  assert.equal(await promptSwitch.isChecked(), false);
  await promptSwitch.click();
  assert.equal(await promptSwitch.isChecked(), true);
  assert.equal(await page.evaluate(() => localStorage.getItem("cage-download-prompt-desktop")), "1");
  await settle();
  assert.equal(saves().length, 0, "turning the switch on opened Save As for a download finished before");
  if (process.env.CAGE_TEST_CAPTURE) await page.screenshot({ path: `${process.env.CAGE_TEST_CAPTURE}/desktop-download-switch.png` });
  // The browser's switch keeps its own state.
  assert.equal(await page.evaluate(() => localStorage.getItem("cage-download-prompt-browser")), "1");
  await page.evaluate(() => { localStorage.setItem("cage-download-prompt-browser", "0"); dispatchEvent(new Event("cage-download-prompt")); });
  assert.equal(await promptSwitch.isChecked(), true, "the browser's switch moved the Desktop's");

  // On: a safe file opens Save As once; an unsafe type and a file another
  // program wrote do not, and all stay in the list.
  const report = { id: uuid(2), name: "报告.pdf", state: "saved", target: "desktop", desktop: "default", startedAt: fresh(), path: staged("报告.pdf") };
  downloads = [video, report];
  await waitFor(() => saves().length === 1, "a safe Desktop download did not open Save As");
  assert.equal(saves()[0].id, report.id);
  const written = { id: uuid(3), name: "notes.txt", state: "saved", target: "desktop", desktop: "default", startedAt: fresh(), path: staged("notes.txt"), autoPrompt: false };
  const installer = { id: uuid(4), name: "installer.exe", state: "saved", target: "desktop", desktop: "default", startedAt: fresh(), path: staged("installer.exe") };
  downloads = [video, report, written, installer];
  await panel.getByText(installer.path, { exact: true }).waitFor();
  await settle();
  assert.equal(saves().length, 1, "an unsafe type or a file another program wrote opened Save As");
  assert.deepEqual(await listed(), ["installer.exe", "notes.txt", "报告.pdf", "桌面视频.mp4"].sort());
  const installerRow = panel.locator(".browser-download-item", { hasText: "installer.exe" });
  assert.equal(await installerRow.getByRole("button", { name: "另存为…", exact: true }).count(), 1, "an unsafe type cannot be saved by hand");

  // Side by side: each title bar has its 下载, listing its own Desktop's
  // downloads only.
  await panel.getByRole("button", { name: "关闭面板", exact: true }).click();
  await splitDesktopRight(page, defaultPane, "#01 工作账号 · 运行中");
  await instancePane.waitFor();
  await settle();
  assert.equal(await downloadButton(instancePane).count(), 1, "a Desktop without downloads has no 下载 button");
  assert.equal(await downloadButton(defaultPane).count(), 1, "下载 went with everything seen");
  await openPanel(instancePane);
  await panel.locator(".browser-download-empty").getByText("暂无下载", { exact: true }).waitFor();
  const sheet = { id: uuid(5), name: "instance.csv", state: "downloading", target: "desktop", desktop: instanceA, startedAt: fresh(), receivedBytes: 1, totalBytes: 4 };
  downloads = [video, report, written, installer, sheet];
  await panel.getByText("instance.csv", { exact: true }).waitFor();
  assert.deepEqual(await listed(), ["instance.csv"]);
  // One switch for every Desktop.
  assert.equal(await promptSwitch.isChecked(), true);
  // A failed file puts the warning dot on its own Desktop's 下载 only.
  const broken = { id: uuid(7), name: "broken.zip", state: "failed", retryable: true, error: "共享目录暂时不可写", target: "desktop", desktop: instanceA, startedAt: fresh() };
  downloads = [video, report, written, installer, sheet, broken];
  await warning(instancePane).waitFor({ state: "attached" });
  assert.equal(await warning(defaultPane).count(), 0, "another Desktop's failed download put the dot here");
  downloads = [video, report, written, installer, sheet];
  await warning(instancePane).waitFor({ state: "detached" });
  const second = { id: uuid(6), name: "second.pdf", state: "downloading", target: "desktop", desktop: "default", startedAt: fresh(), receivedBytes: 1, totalBytes: 4 };
  downloads = [video, report, written, installer, sheet, second];
  await openPanel(defaultPane);
  await panel.getByText(video.path, { exact: true }).waitFor();
  await panel.getByText(second.name, { exact: true }).waitFor();
  assert.deepEqual(await listed(), ["installer.exe", "notes.txt", "second.pdf", "报告.pdf", "桌面视频.mp4"].sort());
  // The instance's file saved opens Save As too: the switch is shared.
  downloads = [video, report, written, installer, { ...sheet, state: "saved", path: staged("instance.csv") }, second];
  await waitFor(() => saves().length === 2, "the instance's download did not open Save As");
  assert.equal(saves()[1].id, sheet.id);

  await panel.getByRole("button", { name: "在文件夹中显示", exact: true }).first().click();
  await waitFor(() => calls.some((call) => call.action === "browserDownloadAction"), "reveal did not reach the app");

  // A reload neither asks again for what is there nor forgets the switch.
  await page.reload();
  await openDefault();
  await openPanel(defaultPane);
  await panel.getByText(video.path, { exact: true }).waitFor();
  assert.equal(await promptSwitch.isChecked(), true);
  await settle();
  assert.equal(saves().length, 2, "history reopened a save dialog");

  const openError = "文件打开关联未能完成，请在 Cage 下载列表中打开文件。";
  downloads = [{ ...video, openError }];
  await panel.getByText(openError, { exact: true }).waitFor();
  assert.equal(await downloadButton(defaultPane).getAttribute("title"), "有下载需要处理，点击查看");
  downloads = [video];
  await panel.getByText(openError, { exact: true }).waitFor({ state: "hidden" });

  // The panel reads the files saved to this computer when it opens. A
  // failed file puts the warning dot on its own Desktop's 下载 only.
  saved = [];
  downloads = [{ ...video, state: "failed", retryable: true, path: "", error: "共享目录暂时不可写" }];
  await settle();
  await openPanel(defaultPane);
  assert.equal(await warning(defaultPane).count(), 1, "no warning dot for a failed download");
  await panel.getByText("共享目录暂时不可写", { exact: true }).waitFor();
  await panel.getByRole("button", { name: "重试保存", exact: true }).click();
  await waitFor(() => retries === 1, "重试保存 did not reach the Desktop");
  assert.equal(await panel.getByRole("button", { name: "另存为…", exact: true }).count(), 0);
  assert.equal(saves().length, 2, "a failed download opened Save As");

  // Saved to this computer, a file stays in its own Desktop's list once it
  // left that Desktop's, the environment stopped too: never in the other
  // Desktop's, nor in the browser's. A Desktop's record without desktop is
  // the default Desktop's.
  await panel.getByRole("button", { name: "关闭面板", exact: true }).click();
  const legacy = { id: uuid(8), name: "旧桌面文件.txt", path: staged("旧桌面文件.txt"), target: "desktop" };
  saved = [
    { id: video.id, name: video.name, path: video.path, target: "desktop", desktop: "default" },
    { id: sheet.id, name: sheet.name, path: staged(sheet.name), target: "desktop", desktop: instanceA },
    legacy,
    browserSaved,
  ];
  downloads = [];
  await settle();
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  await page.getByRole("button", { name: "浏览器菜单", exact: true }).click();
  await page.getByRole("menuitem", { name: "浏览器下载", exact: true }).click();
  await panel.getByText(browserSaved.name, { exact: true }).waitFor();
  assert.deepEqual(await listed(), [browserSaved.name], "a Desktop's saved file in the browser's list");
  await page.keyboard.press("Escape");
  await panel.waitFor({ state: "hidden" });
  // Back to the default Desktop: its row, the tree still open.
  const defaultRow = page.locator(".account-desktop-row").first();
  if (!(await defaultRow.isVisible())) await page.getByRole("button", { name: "Claude Desktop", exact: true }).click();
  await defaultRow.getByRole("button").first().click();
  await defaultPane.waitFor();
  await splitDesktopRight(page, defaultPane, "#01 工作账号 · 运行中");
  await instancePane.waitFor();
  const savedIn = async (pane, names) => {
    await openPanel(pane);
    await panel.getByText(names[0], { exact: true }).waitFor();
    assert.deepEqual(await listed(), [...names].sort());
    assert.equal(await panel.getByText("已保存到本机", { exact: true }).count(), names.length);
  };
  await savedIn(defaultPane, [video.name, legacy.name]);
  const videoRow = panel.locator(".browser-download-item", { hasText: video.name });
  for (const name of ["另存为…", "打开文件", "在文件夹中显示"])
    assert.equal(await videoRow.getByRole("button", { name, exact: true }).count(), 1, `${name} on a saved file`);
  await videoRow.getByRole("button", { name: "打开文件", exact: true }).click();
  await waitFor(() => calls.some((call) => call.action === "browserDownloadAction" && call.operation === "open" && call.id === video.id), "打开文件 did not reach the app");
  await savedIn(instancePane, [sheet.name]);
  if (process.env.CAGE_TEST_CAPTURE) await page.screenshot({ path: `${process.env.CAGE_TEST_CAPTURE}/desktop-download-saved.png` });
  // The environment stops with the panel open (the veil covers the
  // Desktops' title bars): the saved file stays listed. Started again with
  // the Desktops' lists empty, each title bar lists its own once more.
  state.status = { ...state.status, vm_running: false, ready: false };
  const veil = page.locator(".desktop-veil").getByRole("heading", { name: "环境已停止", exact: true });
  await veil.waitFor();
  await settle();
  assert.deepEqual(await listed(), [sheet.name], "the environment stopped took a saved file from its Desktop's list");
  await page.keyboard.press("Escape");
  await panel.waitFor({ state: "hidden" });
  state.status = { ...state.status, vm_running: true, ready: true };
  await veil.waitFor({ state: "detached" });
  await savedIn(instancePane, [sheet.name]);
  await savedIn(defaultPane, [video.name, legacy.name]);
  assert.deepEqual(errors, []);
  console.log("PASS: Desktop title-bar 下载 per Desktop (always there, before 向右拆分, 暂无下载 and a working switch without downloads, lists only its own, never the browser's saved files, warning dot on a failed one), 自动另存为 off by default and apart from the browser's, on opens Save As once for a safe file only (not .exe, not autoPrompt false, not files finished before), shared by every Desktop, kept across reload, reveal, open warning, failed export uses Desktop retry; a file saved to this computer stays in its own Desktop's list after leaving it and with the environment stopped (one without desktop in the default's), never in the other Desktop's or the browser's");
} finally { await browser.close(); }
