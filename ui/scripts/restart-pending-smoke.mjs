// Settings the running environment reads only at its next start (design
// 2026-12-07): the settings page offers 应用并重启 or 下次启动生效 and marks no
// setting; nothing asks when they become pending; the status bar's 待重启
// lists them and offers 立即重启, which sends one restart, or 放弃修改. A
// setting set back to what the environment runs with is saved without a
// restart (user 12-10).
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const lang = process.env.SMOKE_LANG || "zh-CN";
const en = lang === "en";
const t = en
  ? { title: "Restart to apply changes", confirmTitle: "Apply settings and restart the environment?", confirm: "Save and restart", now: "Restart now", pending: "Restart pending", settings: "Settings", general: "General", later: "Apply at next start", apply: "Apply & restart", applyOnly: "Apply", discard: "Discard changes", smooth: "Prefer smoothness", cache: "Project file cache", memory: "Memory limit" }
  : { title: "重启环境以应用更改", confirmTitle: "应用设置并重启环境？", confirm: "保存并重启", now: "立即重启", pending: "待重启", settings: "设置", general: "通用", later: "下次启动生效", apply: "应用并重启", applyOnly: "应用", discard: "放弃修改", smooth: "优先流畅", cache: "项目文件缓存", memory: "内存上限" };
const restarts = [], discards = [];
const { browser, page, state, errors } = await createWorkbench({
  waitForReady: false,
  beforeNavigate: async page => {
    if (en) await page.route("**/api/client/language", route => route.fulfill({ json: { language: lang, active: lang, system: lang } }));
    await page.route("**/api/host-tools", route => route.fulfill({ json: { plugins: [] } }));
    await page.route("**/api/environment/restart", route => {
      restarts.push(route.request().method());
      state.status.job = { id: "restart-" + restarts.length, kind: "restart", running: false, error: "", message: "" };
      state.status.restart_pending = [];
      return route.fulfill({ json: state.status.job });
    });
    await page.route("**/api/environment/restart/discard", route => {
      discards.push(route.request().method());
      state.status.restart_pending = [];
      return route.fulfill({ json: { restart_pending: [] } });
    });
  },
});
const settle = async (check, message) => {
  for (let i = 0; i < 60 && !check(); i++) await page.waitForTimeout(100);
  assert.ok(check(), message);
};
try {
  Object.assign(state.status, { vm_running: true, ready: true, restart_pending: [] });
  Object.assign(state.settings, { balanced_display: false, project_file_cache: true });
  const dialog = page.getByRole("dialog");
  const statusItem = page.locator(".status-bar").getByRole("button", { name: t.pending });
  await page.locator(".status-bar").waitFor();
  // Pending settings (here saved by an agent) ask nothing; the status bar
  // carries them.
  state.status.restart_pending = ["memory"];
  await statusItem.waitFor();
  await page.waitForTimeout(2500);
  assert.equal(await dialog.count(), 0, "a restart was asked for without a click");

  // Settings marks no setting; a restart-time setting offers both ways.
  await page.getByRole("button", { name: t.settings, exact: true }).click();
  await page.getByRole("navigation").getByRole("button", { name: t.general, exact: true }).click();
  const row = page.locator(".settings-row").filter({ hasText: t.smooth });
  await row.waitFor();
  assert.equal(await page.locator(".restart-tag").count(), 0, "a setting is marked 待重启");
  const bar = page.locator(".settings-submit-bar");
  await row.getByRole("switch").click();
  await bar.getByRole("button", { name: t.later, exact: true }).click();
  await settle(() => state.saves.some(save => save.balanced_display === true), "下次启动生效 saved nothing");
  await page.waitForTimeout(800);
  assert.equal(restarts.length, 0, "下次启动生效 restarted the environment");
  assert.equal(await dialog.count(), 0, "下次启动生效 asked");

  // Set back while still pending: the environment runs with that value, so
  // it is saved with 应用 and nothing restarts or asks.
  state.status.restart_pending = ["balanced_display"];
  await statusItem.waitFor();
  const saves = state.saves.length;
  await row.getByRole("switch").click();
  await bar.getByRole("button", { name: t.applyOnly, exact: true }).waitFor();
  assert.equal(await bar.getByRole("button", { name: t.later, exact: true }).count(), 0, "a setting set back offers 下次启动生效");
  await bar.getByRole("button", { name: t.applyOnly, exact: true }).click();
  await settle(() => state.saves.length > saves && state.saves.at(-1).balanced_display === false, "应用 saved nothing");
  await page.waitForTimeout(500);
  assert.equal(restarts.length, 0, "a setting set back restarted the environment");
  assert.equal(await dialog.count(), 0, "a setting set back asked");
  state.status.restart_pending = [];

  // 应用并重启 asks once, saves, then restarts.
  await page.locator(".settings-row").filter({ hasText: t.cache }).getByRole("switch").click();
  await bar.getByRole("button", { name: t.apply, exact: true }).click();
  await dialog.getByRole("heading", { name: t.confirmTitle, exact: true }).waitFor();
  await dialog.getByRole("button", { name: t.confirm, exact: true }).click();
  await settle(() => restarts.length === 1, "应用并重启 sent no restart");
  assert.ok(state.saves.some(save => save.project_file_cache === false), "应用并重启 saved nothing");
  await page.keyboard.press("Escape");

  // 放弃修改 in 待重启: the settings go back, nothing restarts or asks.
  state.status.restart_pending = ["balanced_display", "memory"];
  await statusItem.click();
  await page.locator(".status-restart-menu").getByRole("button", { name: t.discard, exact: true }).click();
  await statusItem.waitFor({ state: "detached", timeout: 10000 });
  assert.equal(discards.length, 1);
  assert.equal(restarts.length, 1, "放弃修改 restarted the environment");
  assert.equal(await dialog.count(), 0, "放弃修改 asked");

  // The status bar's 待重启 lists what waits; 立即重启 asks, then restarts once.
  state.status.restart_pending = ["balanced_display", "memory"];
  await statusItem.click();
  const menu = page.locator(".status-restart-menu");
  await menu.getByText(t.smooth, { exact: true }).waitFor();
  await menu.getByText(t.memory, { exact: true }).waitFor();
  await menu.getByRole("button", { name: t.now, exact: true }).click();
  await dialog.getByRole("heading", { name: t.title, exact: true }).waitFor();
  await dialog.getByRole("button", { name: t.now, exact: true }).click();
  await statusItem.waitFor({ state: "detached", timeout: 10000 });
  assert.equal(restarts.length, 2);
  assert.deepEqual(errors, []);
  console.log(`[${lang}] restart pending: no question, no setting marked, 下次启动生效 saves only, 应用并重启 restarts, set back saves only, 放弃修改 discards, 待重启 lists and restarts once.`);
} finally {
  await browser.close();
}
