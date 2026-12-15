// Settings a running environment reads only when it starts. The status names
// the saved ones it does not use yet (restart_pending); the workbench offers
// a restart for them from its 待重启.
export const restartSettingNames = {
  balanced_display: "优先流畅",
  project_file_cache: "项目文件缓存",
  gpu_display: "GPU 显示",
  memory: "内存上限",
  preallocate: "启动时分配全部内存",
  cpus: "CPU 上限",
  disk: "硬盘上限",
};

export function restartDialog(pending, tr) {
  return {
    title: "重启环境以应用更改",
    body: [pending.map((id) => tr(restartSettingNames[id] ?? id)).join(" · "), "停止环境时终端里正在运行的命令和 Claude Code 会话、浏览器、编辑器、Claude Desktop 将结束运行，请确认你的工作已保存。"],
    confirm: "立即重启",
  };
}
