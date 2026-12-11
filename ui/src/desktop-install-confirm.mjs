// Before a Claude Desktop install or repair starts (user 12-12): one sentence
// on what waits meanwhile. Nothing of the user's is lost, so no
// 请确认你的工作已保存. The button names the action: 下载并安装 for a first
// install, 修复安装 for 更新 / 修复安装 (it runs the install again), 继续 where
// it cannot be told which. An update has its own confirmation
// (CLAUDE_DESKTOP_UPDATE_CONFIRM) and none of this.
export const DESKTOP_INSTALL_NOTICE = "安装过程中部分功能将暂时不可用。";

// installed: true for a repair, false for a first install, undefined when
// the Desktop's state could not be read.
export function desktopInstallConfirm(installed) {
  if (installed === true) return { title: "修复安装 Claude Desktop？", body: DESKTOP_INSTALL_NOTICE, confirm: "修复安装" };
  return { title: "安装 Claude Desktop？", body: DESKTOP_INSTALL_NOTICE, confirm: installed === false ? "下载并安装" : "继续" };
}
