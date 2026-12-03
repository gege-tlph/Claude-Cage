import { translate } from "./message-catalog.mjs";

// Reason codes from device_reset.py's restore.
const restoreReasons = {
  busy: "共用历史仍在使用",
  exists: "原位置又写入了新数据",
  unsafe: "路径不安全",
  permission: "没有权限",
  no_space: "磁盘空间不足",
  io: "读写出错",
};

// What to do next, for the first reason that has a fix of its own.
function restoreAdvice(reasons) {
  if (reasons.includes("no_space")) return "清理磁盘空间后，再点恢复此批资料";
  if (reasons.includes("busy") || reasons.includes("exists")) return "关闭 Claude 终端和 Desktop 后，再点恢复此批资料";
  return "稍后再点恢复此批资料；仍未恢复时导出诊断包";
}

// What an archive holds, by name. An incomplete one can only be deleted and
// may hold the old environment's only VM disk, so its delete names them
// (审查 N4). Empty when nothing it holds is known.
export function archiveContents(archive) {
  const names = [];
  if (archive?.has_instance) names.push("虚拟机磁盘");
  if (archive?.has_base_template) names.push("基础模板");
  if (archive?.has_base_version || archive?.has_base_built_by) names.push("模板标记");
  if (archive?.has_guest_profile) names.push("设备配置");
  if (archive?.container_archive_id) names.push("容器");
  return names.map((name) => translate(name)).join(translate("、"));
}

// A batch restore swaps: what the original places hold now becomes a batch
// of its own. A partial one names each place it left, why, and what to do;
// the batch keeps what was not restored.
export function batchRestoreNotice(res) {
  if (res?.status === "partial") {
    const missed = (res.outcomes || []).filter((o) => o.status !== "restored" && o.path);
    const reasons = missed.map((o) => o.reason);
    const advice = translate("解决建议：{0}。", translate(restoreAdvice(reasons)));
    if (!missed.length) return translate("部分资料未恢复。") + advice;
    const list = missed
      .map((o) => translate("{0}（{1}）", o.path, translate(restoreReasons[o.reason] || restoreReasons.io)))
      .join(translate("、"));
    return translate("部分资料未恢复，原因是 {0}。", list) + advice;
  }
  return res?.replaced_batch_id ? translate("已恢复；原位置的数据另存为一批恢复前资料。") : translate("已恢复这批重置前的数据。");
}
