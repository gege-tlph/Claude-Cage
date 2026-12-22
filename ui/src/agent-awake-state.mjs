// What the backend says of the agents in the environment (GET /api/agent-awake).
const STATES = {
  running: "Agent 运行中",
  approval: "等待审批",
  cooldown: "任务已结束",
  idle: "没有 Agent 在运行",
  lowBattery: "电量低于 20%，已暂停",
  unknown: "状态未知",
};

// agentAwakeState is the line under the switch: what the agents do, and
// whether that keeps the Mac awake now. "" when there is nothing to say: the
// switch is off, or the environment was not looked at yet. clock formats the
// time a hold ends.
export function agentAwakeState(view, tr, clock) {
  if (!view?.enabled || !Object.hasOwn(STATES, view.reason)) return "";
  if (view.reason === "approval" && !view.expiresAt) return tr("等待审批超过 10 分钟，不再保持唤醒");
  const state = tr(STATES[view.reason]);
  if (!view.active || !view.expiresAt) return state;
  // The hold of a task that runs or waits is renewed all the time: its end is
  // none to show.
  return `${state} · ${["running", "approval"].includes(view.reason) ? tr("主机保持唤醒中") : tr("保持唤醒到 {0}", clock(view.expiresAt))}`;
}
