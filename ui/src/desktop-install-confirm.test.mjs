import assert from "node:assert/strict";
import test from "node:test";
import { CLAUDE_DESKTOP_UPDATE_CONFIRM } from "./account-desktop-state.mjs";
import { DESKTOP_INSTALL_NOTICE, claudeDesktopConfirm, desktopInstallConfirm } from "./desktop-install-confirm.mjs";

test("an install or repair is confirmed with one sentence, the button named after the action", () => {
  assert.equal(DESKTOP_INSTALL_NOTICE, "安装过程中部分功能将暂时不可用。");
  assert.deepEqual(desktopInstallConfirm(false), { title: "安装 Claude Desktop？", body: DESKTOP_INSTALL_NOTICE, confirm: "下载并安装" });
  assert.deepEqual(desktopInstallConfirm(true), { title: "修复安装 Claude Desktop？", body: DESKTOP_INSTALL_NOTICE, confirm: "修复安装" });
  assert.deepEqual(desktopInstallConfirm(undefined), { title: "安装 Claude Desktop？", body: DESKTOP_INSTALL_NOTICE, confirm: "继续" });
  for (const installed of [true, false, undefined]) {
    const { body } = desktopInstallConfirm(installed);
    assert.equal(typeof body, "string", "one sentence, no list");
    assert.equal(body.includes("请确认你的工作已保存"), false, "installing loses nothing");
  }
});

test("管理 asks one sentence for 修复, 更新 and 卸载, and nothing for the rest", () => {
  assert.deepEqual(claudeDesktopConfirm("repair"), { title: "修复 Claude Desktop？", body: "Claude Desktop 将重新安装，数据保留。", confirm: "修复" });
  // An instance running: the repair closes and reopens it, as an update does.
  assert.deepEqual(claudeDesktopConfirm("repair", true), { title: "修复 Claude Desktop？", body: "Claude Desktop 将关闭并重新安装，完成后自动重新打开，请确认应用内的工作已保存。", confirm: "修复" });
  // Another account's instance running: the update closes and reopens it.
  assert.equal(claudeDesktopConfirm("update", true), CLAUDE_DESKTOP_UPDATE_CONFIRM);
  assert.deepEqual(claudeDesktopConfirm("update", false), { title: "更新 Claude Desktop？", body: DESKTOP_INSTALL_NOTICE, confirm: "更新应用" });
  assert.deepEqual(claudeDesktopConfirm("remove"), { title: "卸载 Claude Desktop？", body: "账号管理里的实例也将无法打开。", confirm: "卸载应用" });
  assert.equal(claudeDesktopConfirm("start"), null);
  assert.equal(claudeDesktopConfirm("install"), null);
});
