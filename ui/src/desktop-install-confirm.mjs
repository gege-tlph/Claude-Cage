import { CLAUDE_DESKTOP_UPDATE_CONFIRM } from "./account-desktop-state.mjs";

// Before a Claude Desktop install or repair starts: one sentence
// on what waits meanwhile. Nothing of the user's is lost, so no
// 请确认你的工作已保存. The button names the action: 下载并安装 for a first
// install, 修复安装 for an installed one (a failure's tool runs the install again), 继续 where
// it cannot be told which. An update has its own confirmation
// (CLAUDE_DESKTOP_UPDATE_CONFIRM) and none of this.
export const DESKTOP_INSTALL_NOTICE = "安装过程中部分功能将暂时不可用。";

// installed: true for a repair, false for a first install, undefined when
// the Desktop's state could not be read.
export function desktopInstallConfirm(installed) {
  if (installed === true) return { title: "修复安装 Claude Desktop？", body: DESKTOP_INSTALL_NOTICE, confirm: "修复安装" };
  return { title: "安装 Claude Desktop？", body: DESKTOP_INSTALL_NOTICE, confirm: installed === false ? "下载并安装" : "继续" };
}

// 管理's questions (修复, 更新 and 卸载), one sentence each. An update or a
// repair while an instance runs closes it and opens it again.
export function claudeDesktopConfirm(action, anyRunning = false) {
  switch (action) {
    case "repair":
      return anyRunning
        ? { title: "修复 Claude Desktop？", body: "Claude Desktop 将关闭并重新安装，完成后自动重新打开，请确认应用内的工作已保存。", confirm: "修复" }
        : { title: "修复 Claude Desktop？", body: "Claude Desktop 将重新安装，数据保留。", confirm: "修复" };
    case "update":
      return anyRunning ? CLAUDE_DESKTOP_UPDATE_CONFIRM : { title: "更新 Claude Desktop？", body: DESKTOP_INSTALL_NOTICE, confirm: "更新应用" };
    case "remove":
      return { title: "卸载 Claude Desktop？", body: "账号管理里的实例也将无法打开。", confirm: "卸载应用" };
  }
  return null;
}
