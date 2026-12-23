import { localizeBackendMessage } from "./backend-message.mjs";

// Why the workbench closed networking until the checks run again, as the
// backend writes it (internal/workbench closeProxyGate, CloseObserved and the
// network error). The reason shows on its own, after 「首次关闭原因：」, after
// the restart hint for an old host agent, or as the reason of a failure.
export const gateCloseReasons = [
  "网络恢复意图无法保存",
  "控制服务正在退出",
  "内置代理已停止",
  "内置代理未就绪",
  "代理配置无法读取",
  "本机中转已撤销",
  "环境组件清单缺失或上次更新中断",
  "环境组件需要更新",
  "已保存待验证的静态 IP 基准",
  "检测未启动",
  "联网检查尚未完成，还没有取得全部检测结果",
  "旧代理核心尚未停止，请迁移到远程节点后重新应用",
  "尚未配置有效节点",
];

// A whole reason only: 「环境组件需要更新，请先保存…」 is an update notice.
const gateCloseReason = new RegExp(`(?:^|[：。])(?:${gateCloseReasons.map(reason => reason.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join("|")})(?:$|[。；])`);

// 「外网保持关闭」 is the old wording: a host agent started by 0.2.6 or earlier
// can outlive an update and still reports it.
export function isSafetyCheckMessage(message) {
  return typeof message === "string" && (gateCloseReason.test(message) ||
    /关键(?:检查|检测)(?:尚未|未|失败|证据不完整)|完成关键检查|外网(?:未放行|保持关闭)|浏览器配置检查未通过/.test(message));
}

export function interruptionReason(interruption, tr) {
  return interruption.reason
    ? tr("首次关闭原因：{0}", localizeBackendMessage(interruption.reason, tr))
    : tr("首次关闭原因未记录");
}

// The line under the welcome title while a job runs or networking is not
// open, as SafetyMessage props: source is the backend text a translated
// message stands for. Outside a job it is a state's name only, with no
// checklist link: the sentence and the tools are on the home's notice card
// (welcomeNotice).
export function welcomeStatus(status, busy, network, tr) {
  if (busy) return { message: localizeBackendMessage(status.job.message, tr), source: status.job.message };
  if (!status.ready) return { message: status.environment_update_required ? "环境组件需要更新" : "浏览器连接暂时不可用", source: "" };
  const interruption = status.network_interruption;
  if (interruption && !status.network_paused) return { message: tr(network.label), source: "" };
  return { message: tr(network.label), source: network.label };
}

// The sentence behind the state welcomeStatus names, as a FailureCard
// notice under the home's environment card: the update the running
// environment needs (查看并更新), a broken browser connection, or why
// networking was closed (查看检查清单 for a check's reason, 重新检测).
// null while a job runs, the environment is stopped or nothing is wrong.
export function welcomeNotice(status, busy, network, tr) {
  if (busy || !status?.vm_running) return null;
  if (!status.ready) {
    const note = status.environment_update_error || "";
    if (status.environment_update_required) return { level: "warn", lead: "环境组件需要更新", note, tools: ["settings:about"] };
    return note ? { level: "warn", lead: "浏览器连接暂时不可用", note, tools: [] } : null;
  }
  const interruption = status.network_interruption;
  if (!interruption || status.network_paused || network.mode === "open") return null;
  return {
    level: "warn", lead: network.label, note: interruptionReason(interruption, tr),
    tools: [...(isSafetyCheckMessage(interruption.reason) ? ["checklist"] : []), "recheck"],
  };
}

// The user's pause, which only the user ends (恢复外网), as opposed to a
// closure of its own (外网已关闭). pausedAt is "" for one whose time is not
// known. Stopping the environment records a pause too, without a time: while
// the stop runs that one is no state to name.
function networkPause(status) {
  if (!status.network_paused) return null;
  const pausedAt = status.network_paused_at || "";
  if (!pausedAt && status.job?.running && status.job.kind === "stop") return null;
  return { mode: "paused", label: "外网已暂停", paused: true, pausedAt };
}

export function networkState(status, now = Date.now()) {
  if (!status?.vm_running) return { mode: "stopped", label: "环境已停止" };
  const gate = status.safety?.gate, pause = networkPause(status);
  if (!gate) return pause || { mode: "unknown", label: "外网状态待确认" };
  const until = Date.parse(gate.until);
  // Guest DNS failing leaves the exit open, with a warning. The gate keeps
  // the outcome of the newest query that reached an endpoint (internal/cage
  // gate.go ExchangeDNS), so the warning goes once one is answered.
  if (gate.mode === "open" && Number.isFinite(until) && until > now)
    return gate.dns_unavailable ? { mode: "open", label: "加密 DNS 不可用", warning: true } : { mode: "open", label: "外网已放行" };
  if (gate.mode === "checking" && Number.isFinite(until) && until > now)
    return { mode: "checking", label: "正在检查" };
  if (pause) return pause;
  if (gate.mode === "closed" || (Number.isFinite(until) && until <= now))
    return { mode: "closed", label: "外网已关闭" };
  return { mode: "unknown", label: "外网状态待确认" };
}

// The status dot's class (style.css .status-dot) for a network state.
export const networkDot = (network) => (network.warning || network.paused ? "warning" : network.mode);

// The shield's check: the environment is ready and the network open and well.
export const networkHealthy = (network, ready) => Boolean(ready && network.mode === "open" && !network.warning);

// Each endpoint's reason under 加密 DNS 不可用 (gate dns_failures,
// internal/cage egress.go DNSEndpointFailure), with the endpoints in {0}.
const DNS_FAILURE_FACTS = {
  timeout: "查询超时（{0}）",
  tls_handshake: "TLS 握手失败（{0}）",
  eof: "连接被中断（{0}）",
  transport: "连接失败（{0}）",
  incomplete_body: "响应不完整（{0}）",
  invalid_wire: "响应无法解析（{0}）",
  mismatched_reply: "响应无法解析（{0}）",
};

function dnsFact(reason, hosts, tr) {
  const http = /^http_(\d+)$/.exec(reason);
  if (http) return tr("返回 HTTP {0}（{1}）", http[1], hosts);
  const rcode = /^dns_rcode_(\w+)$/.exec(reason);
  if (rcode) return tr("返回 {0}（{1}）", rcode[1], hosts);
  if (!reason) return tr("未查询（{0}）", hosts);
  return tr(DNS_FAILURE_FACTS[reason] || "查询失败（{0}）", hosts);
}

// dnsFailure is the checklist's failure under 加密 DNS 不可用: the endpoints
// grouped by reason in their order (「原因是查询超时（1.1.1.1、8.8.8.8）」)
// and the suggestion, both translated. reason is "" when the gate names no
// endpoints (an older host agent).
export function dnsFailure(gate, tr) {
  const groups = new Map();
  for (const { host, reason = "" } of gate?.dns_failures || []) groups.set(reason, [...(groups.get(reason) || []), host]);
  const facts = [...groups].map(([reason, hosts]) => dnsFact(reason, hosts.join(tr("、")), tr)).join(tr("，"));
  return {
    reason: facts ? tr(/^[A-Za-z0-9]/.test(facts) ? "原因是 {0}" : "原因是{0}", facts) : "",
    next: tr("检查加密 DNS 后改用可用的端点"),
  };
}

export function canonicalExitPolicy(value = {}) {
  return {
    mode: value.mode || "dynamic",
    scope: value.scope || "country",
    ip: (value.ip || "").trim(),
    country_code: (value.country_code || "").trim().toUpperCase(),
    region: (value.region || "").trim().replace(/\s+/g, " "),
    city: (value.city || "").trim().replace(/\s+/g, " "),
  };
}

// A check outside 关键检查 with a result (浏览器语言): shown as its state,
// the evidence (与出口国家不一致), never as 未通过. One without a result
// (地区语言建议, 第三方 IP 信誉) is advice.
export const stateCheck = (check) => !check.critical && (check.state === "passed" || check.state === "failed");

export function reportForSharing(report) {
  return {
    policy: report.policy,
    created_at: report.created_at,
    checks: report.checks,
    scope: "采样与运行时策略检查；不代表平台账号资格或完整虚拟化审计",
  };
}

export function isGuestLocalURL(value) {
  if (value === "about:blank") return true;
  try {
    const url = new URL(value);
    return (
      ["http:", "https:"].includes(url.protocol) &&
      ["localhost", "127.0.0.1", "[::1]"].includes(url.hostname)
    );
  } catch {
    return false;
  }
}
