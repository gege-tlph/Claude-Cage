import assert from "node:assert/strict";
import test from "node:test";
import { DESKTOP_INSTALL_NOTICE, desktopInstallConfirm } from "./desktop-install-confirm.mjs";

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
