import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";
const id = "34e399c1-78fe-4cf1-93b0-d7fef431b211";
const reportId = "34e399c1-78fe-4cf1-93b0-d7fef431b212";
const installerId = "34e399c1-78fe-4cf1-93b0-d7fef431b213";
const chooser = "61c716bb-5e8f-4a32-b872-cfa099a695ef";
const nativeCalls = [],
  uploads = [];
let saved = [],
  selections = [],
  cancelSave = true;
const download = {
  id,
  name: "video.mp4",
  state: "downloading",
  receivedBytes: 3,
  totalBytes: 100,
};
const downloads = [download];
// Claude Desktop's downloads, one under way and one saved to this computer
// (its record names the Desktop): never in the browser's list.
const desktopDownloads = [
  { id: "34e399c1-78fe-4cf1-93b0-d7fef431b221", name: "桌面导出.pdf", state: "downloading", target: "desktop", desktop: "default", startedAt: new Date(0).toISOString(), receivedBytes: 1, totalBytes: 4 },
  { id: "34e399c1-78fe-4cf1-93b0-d7fef431b222", name: "桌面报告.docx", state: "saved", target: "desktop", desktop: "default", startedAt: new Date(0).toISOString(), path: "/Users/test/Cage/Downloads/桌面报告.docx" },
];
const desktopSaved = [{ id: desktopDownloads[1].id, name: "桌面报告.docx", path: "/Users/test/Cage/Downloads/桌面报告.docx", target: "desktop" }];
let desktopPolls = 0;
const fixture = await createWorkbench({
  nativeRequest: async (body) => {
    if (body.action === "chooseUploadFiles") { nativeCalls.push(body); return { fileSelection: "fixture-selection", count: 2 }; }
    if (body.action === "uploadHostFiles") { nativeCalls.push(body); assert.equal(body.target, "browser"); assert.equal(body.id, chooser); assert.equal(body.selection, "fixture-selection"); return {ok:true}; }
    if (body.action === "saveBrowserDownload") {
      nativeCalls.push(body);
      if (cancelSave) return { canceled: true };
      saved = [
        { id, name: "视频.mp4", path: "/Users/test/Downloads/视频.mp4" },
      ];
      return saved[0];
    }
    if (body.action === "browserDownloadAction") {
      nativeCalls.push(body);
      return { ok: true };
    }
    return null;
  },
});
const { browser, page, state, errors } = fixture;
await page.route("**/api/browser/tabs", (route) =>
  route.fulfill({
    json: {
      tabs: state.tabs,
      active: state.active,
      downloads,
      uploads: selections,
    },
  }),
);
await page.route("**/api/browser/files/saved", (route) =>
  route.fulfill({ json: [...saved, ...desktopSaved] }),
);
await page.route("**/api/input/files/desktop/requests", (route) => {
  desktopPolls++;
  return route.fulfill({ json: { uploads: [], downloads: desktopDownloads } });
});
await page.route("**/api/browser/files/uploads/**", async (route) => {
  uploads.push({
    name: new URL(route.request().url()).searchParams.get("name"),
    bytes: route.request().postDataBuffer(),
  });
  await route.fulfill({ json: { ok: true } });
});
await page.route("**/api/browser/upload-finish", (route) => {
  assert.equal(route.request().postDataJSON().id, chooser);
  selections = [];
  return route.fulfill({ json: { ok: true } });
});
await page.route("**/api/browser/upload-cancel", (route) => {
  selections = [];
  return route.fulfill({ json: { ok: true } });
});
const poll = async (condition) => {
  for (let i = 0; i < 120; i++) {
    if (condition()) return;
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
  throw new Error("UI state timeout");
};
const saves = () => nativeCalls.filter((call) => call.action === "saveBrowserDownload");
// A few reads of the browser's tabs and downloads.
const settle = () => page.waitForTimeout(2500);
const panel = page.getByRole("dialog", { name: "下载文件" });
const promptSwitch = panel.getByRole("switch", { name: "自动另存为", exact: true });
const row = (name) => panel.locator(".browser-download-item", { hasText: name });
const listedNames = () => panel.locator(".browser-download-item > .browser-download-content strong").allTextContents();
const assertNoDesktopFiles = async () => {
  const names = await listedNames();
  for (const item of desktopDownloads)
    assert.ok(!names.includes(item.name), `a Desktop download in the browser's list: ${names}`);
};
// The toolbar's 下载 goes once everything listed was seen; ⋯ › 下载 stays.
const openPanel = async () => {
  if (await panel.count()) return;
  const toolbar = page.getByRole("button", { name: "浏览器下载", exact: true });
  // It can be on its way out as it is looked for.
  if (!await toolbar.count() || !await toolbar.click({ timeout: 1500 }).then(() => true, () => false)) {
    await page.getByRole("button", { name: "浏览器菜单", exact: true }).click();
    await page.getByRole("menuitem", { name: "浏览器下载", exact: true }).click();
  }
  await panel.waitFor();
};
const closePanel = () => panel.getByRole("button", { name: "关闭面板" }).click();
try {
  state.status.ready = true;
  state.status.vm_running = true;
  await page.reload();
  // The Desktop's switch on does not reach the browser's downloads.
  await page.evaluate(() => { localStorage.setItem("cage-download-prompt-desktop", "1"); dispatchEvent(new Event("cage-download-prompt")); });
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  await openPanel();
  // The Desktop's download under way has its own notice, outside the panel.
  await row("video.mp4").getByText("正在下载", { exact: false }).waitFor();
  await poll(() => desktopPolls > 0);
  await settle();
  await assertNoDesktopFiles();
  await panel.getByText("开启后自动另存为安全的文件类型", { exact: true }).waitFor();
  assert.equal(await promptSwitch.isChecked(), false, "自动另存为 is off by default");
  await closePanel();

  // Off: a finished download stays in the list.
  Object.assign(download, { state: "saved", path: "/Users/test/Cage/Downloads/video.mp4" });
  await openPanel();
  await panel.getByText("/Users/test/Cage/Downloads/video.mp4", { exact: true }).waitFor();
  await settle();
  assert.equal(saves().length, 0, "Save As opened with the browser's switch off");

  // On: nothing finished before is asked for.
  await promptSwitch.click();
  assert.equal(await promptSwitch.isChecked(), true);
  assert.equal(await page.evaluate(() => localStorage.getItem("cage-download-prompt-browser")), "1");
  await settle();
  assert.equal(saves().length, 0, "turning the switch on opened Save As for a download finished before");
  if (process.env.CAGE_TEST_CAPTURE) await page.screenshot({ path: `${process.env.CAGE_TEST_CAPTURE}/browser-download-switch.png` });
  // The Desktop's switch off leaves the browser's on.
  await page.evaluate(() => { localStorage.setItem("cage-download-prompt-desktop", "0"); dispatchEvent(new Event("cage-download-prompt")); });
  assert.equal(await promptSwitch.isChecked(), true, "the Desktop's switch moved the browser's");
  // Another window of the app: what it saves reaches this one.
  const other = await page.context().newPage();
  await other.goto(page.url());
  const checked = async (value) => {
    for (let i = 0; i < 60 && (await promptSwitch.isChecked()) !== value; i++) await page.waitForTimeout(50);
    assert.equal(await promptSwitch.isChecked(), value, "another window's switch did not reach this one");
  };
  await other.evaluate(() => localStorage.setItem("cage-download-prompt-browser", "0"));
  await checked(false);
  await other.evaluate(() => localStorage.setItem("cage-download-prompt-browser", "1"));
  await checked(true);
  await other.close();

  // On, while an upload's chooser is up: Save As waits for it, and then
  // opens for the safe file only.
  downloads.push(
    { id: reportId, name: "报告.pdf", state: "downloading", receivedBytes: 1, totalBytes: 10 },
    { id: installerId, name: "setup.exe", state: "downloading", receivedBytes: 1, totalBytes: 10 },
  );
  await row("setup.exe").getByText("正在下载", { exact: false }).waitFor();
  await row("报告.pdf").getByText("正在下载", { exact: false }).waitFor();
  await closePanel();
  selections = [{ id: chooser, tabId: "tab-1", multiple: true }];
  await page.getByRole("dialog", { name: "上传本机文件" }).waitFor();
  Object.assign(downloads[1], { state: "saved", path: "/Users/test/Cage/Downloads/报告.pdf" });
  Object.assign(downloads[2], { state: "saved", path: "/Users/test/Cage/Downloads/setup.exe" });
  await page.waitForTimeout(1500);
  assert.equal(saves().length, 0, "Save As opened while an upload chooser was up");
  await page.getByRole("button", { name: "选择本机文件", exact: true }).click();
  await page.getByRole("dialog", { name: "上传本机文件" }).waitFor({ state: "hidden" });
  assert.ok(nativeCalls.some(call => call.action === "uploadHostFiles"));
  await poll(() => saves().length === 1);
  assert.equal(saves()[0].id, reportId);
  await settle();
  assert.equal(saves().length, 1, "an unsafe type opened Save As");
  assert.equal(saved.length, 0, "cancel must not invent a save destination");
  await openPanel();
  await row("setup.exe").getByText("/Users/test/Cage/Downloads/setup.exe", { exact: true }).waitFor();
  assert.equal(await row("setup.exe").getByRole("button", { name: "另存为…", exact: true }).count(), 1);
  await row("video.mp4").getByText("/Users/test/Cage/Downloads/video.mp4", { exact: true }).waitFor();
  cancelSave = false;
  await row("video.mp4").getByRole("button", { name: "另存为…", exact: true }).click();
  // Saved, the row takes the local copy's name and path.
  await row("视频.mp4")
    .getByText("/Users/test/Downloads/视频.mp4", { exact: true })
    .waitFor();
  await row("视频.mp4").locator(".download-open").click();
  await row("视频.mp4").getByRole("button", { name: "在文件夹中显示", exact: true }).click();
  await poll(
    () =>
      nativeCalls.filter((call) => call.action === "browserDownloadAction")
        .length === 2,
  );
  assert.deepEqual(
    nativeCalls
      .filter((call) => call.action === "browserDownloadAction")
      .map((call) => [call.operation, call.id]),
    [
      ["open", id],
      ["reveal", id],
    ],
  );
  assert.ok(
    nativeCalls.every((call) => !("path" in call)),
    "web UI must not send arbitrary host paths",
  );
  await closePanel();
  selections = [{ id: "a8af5851-5837-45ca-a820-1a2565bc7ec6", tabId: "tab-1", multiple: false }];
  await page
    .getByRole("dialog", { name: "上传本机文件" })
    .getByRole("button", { name: "取消上传" })
    .click();
  await page
    .getByRole("dialog", { name: "上传本机文件" })
    .waitFor({ state: "hidden" });
  await openPanel();
  await row("视频.mp4")
    .getByText("/Users/test/Downloads/视频.mp4", { exact: true })
    .waitFor();
  await row("视频.mp4").locator(".download-open").click();
  await poll(
    () =>
      nativeCalls.filter((call) => call.action === "browserDownloadAction")
        .length === 3,
  );
  assert.deepEqual((await listedNames()).sort(), ["setup.exe", "报告.pdf", "视频.mp4"].sort());
  await assertNoDesktopFiles();
  assert.ok(saves().every((call) => !desktopDownloads.some((item) => item.id === call.id)), "a Desktop download opened Save As");
  assert.deepEqual(errors, []);
  console.log(
    "PASS: workbench native picker with opaque selection handle, multiple files, cancel; the browser's list holds no Desktop download (under way or saved with target desktop); 自动另存为 off by default (finished download stays in the list), apart from the Desktop's and shared with another window; on, Save As waits for the upload chooser and opens once for the safe file only (not .exe, not one finished before); canceled Save As keeps fallback, saved path, Open/Reveal IDs",
  );
} finally {
  await browser.close();
}
