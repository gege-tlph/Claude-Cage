import { localizeBackendMessage } from "./backend-message.mjs";
import { pageJob } from "./desktop-install-job.mjs";
import { failureFromText } from "./failure-text.mjs";
import { clockTime, promptTools } from "./network-pause.mjs";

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

// Why the network closed, for the status bar's popup: the first reason, or
// what the gate was closed for last. short is what the popup says, full its
// tooltip; 网络检查, a step below, says it whole.
export function outageReason(status, tr) {
  const reason = status.network_interruption?.reason || status.safety?.gate?.reason || status.network_interruption?.last_error;
  if (!reason) return { short: tr("首次关闭原因未记录"), full: "" };
  return { short: reasonSummary(reason, tr), full: localizeBackendMessage(reason, tr) };
}

// The first clause, without what stands in brackets after it. A comma inside
// a name (「…」, "…") or a bracket ends nothing.
function firstClause(text) {
  const clause = /^(?:「[^」]*」|"[^"]*"|（[^）]*）|\([^)]*\)|[^，。；：「"（(,.;:]|[,.;:](?!\s|$)|[「"（(])+/u.exec(text)?.[0] || text;
  return clause.replace(/\s*(?:（[^）]*）|\([^)]*\))$/u, "").trim() || text;
}

// reasonSummary is a backend reason in a few words. 「联网检查未通过，原因是…」
// keeps what failed. 「宿主出口采样失败：…」, a step of the check's own, and
// 「原因是…」 keep the cause. The advice (解决建议) goes.
export function reasonSummary(reason, tr) {
  const sentence = reason.trim().split("。")[0].replace(/^宿主出口采样失败[^：]*：/u, "");
  const cause = /(?:^|：)原因是\s?(.+)$/su.exec(sentence)?.[1];
  const part = cause || sentence.split("，原因是")[0];
  // A cause is translated with its 「原因是」 as a rule. What has no translation
  // of its own is cut from that of the whole.
  for (const text of [part, "原因是" + part, reason]) {
    const said = localizeBackendMessage(text, tr);
    if (said !== text) return firstClause(said).replace(/^\p{Ll}/u, (letter) => letter.toUpperCase());
  }
  return firstClause(part);
}

// What becomes of an outage: a recheck that runs, the clock time of the next
// one, or what that one waits for. "" when none is on its way.
export function recheckLine(status, network, { clock12Hour = false, tr }) {
  if (network.rechecking) return tr("正在重检");
  const { next, recovery_status: waits } = status.network_interruption || {};
  if (Date.parse(next) > 0) return tr("下次重检：{0}", clockTime(new Date(next), clock12Hour));
  return waits ? localizeBackendMessage(waits, tr) : "";
}

// The line under the welcome title while a job runs or networking is not
// open, as SafetyMessage props: source is the backend text a translated
// message stands for. Outside a job, and while an outage is checked again, it
// is a state's name only, with no checklist link: the sentence and the tools
// are on the home's notice card (welcomeNotice).
export function welcomeStatus(status, busy, network, tr) {
  if (busy) return { message: localizeBackendMessage(status.job.message, tr), source: status.job.message };
  if (network.rechecking) return { message: tr("正在检查网络"), source: "" };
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
// An outage's card stays from the closure to the reopening, through every
// recheck: failure, how the last one ended (outageRecheck), adds its reason,
// its suggestion and its tools.
export function welcomeNotice(status, busy, network, tr, { failure = null, clock12Hour = false } = {}) {
  if (!status?.vm_running || (busy && !network.rechecking)) return null;
  if (!status.ready) {
    const note = status.environment_update_error || "";
    if (status.environment_update_required) return { level: "warn", lead: "环境组件需要更新", note, tools: ["settings:about"] };
    return note ? { level: "warn", lead: "浏览器连接暂时不可用", note, tools: [] } : null;
  }
  // The company moved the exit, and the check that found it ended before Cage
  // was opened: the gate still has its sentence.
  if (!network.outage && status.ferry_exit_moved && network.mode === "closed") return failureFromText(status.safety?.gate?.reason, ["settings:network"]);
  if (!network.outage) return null;
  const first = status.network_interruption?.reason;
  const tools = failure ? promptTools(failure.tools) : ["recheck"];
  // The company moved the exit: it is taken on the Ferry card.
  if (status.ferry_exit_moved && !tools.includes("settings:network")) tools.unshift("settings:network");
  if (isSafetyCheckMessage(first) && !tools.includes("checklist")) tools[failure ? "push" : "unshift"]("checklist");
  return {
    level: "error", lead: network.label, ...(failure && { reason: failure.reason, subject: failure.subject, next: failure.next }),
    ...(failure?.raw && { raw: localizeBackendMessage(failure.raw, tr) }),
    // That the first reason is not known is worth saying only on its own.
    note: [(first || !(failure?.reason || failure?.raw)) && interruptionReason(status.network_interruption || {}, tr), recheckLine(status, network, { clock12Hour, tr })].filter(Boolean).join(" · "),
    tools,
  };
}

// The pause that comes with being signed out of Ferry (status.network_hold,
// internal/workbench/ferry_use.go): the exit is Ferry's, and nothing else may
// take its place by itself. It ends with a sign-in, never with a check: no
// 恢复外网 for it. own: signed out here (退出 Ferry), else from another computer
// or by Ferry.
export function ferryPause(status) {
  if (!status?.network_hold) return null;
  const own = status.network_hold === "ferry_signed_out";
  return { own, label: own ? "已退出 Ferry · 外网已暂停" : "这台电脑已被注销 · 外网已暂停", at: status.ferry_signed_out_at || "" };
}

// The user's pause, which only the user ends (恢复外网), as opposed to a
// closure of its own (外网已关闭). pausedAt is "" for one whose time is not
// known. Stopping the environment records a pause too, without a time: while
// the stop runs that one is no state to name.
function networkPause(status) {
  const ferry = ferryPause(status);
  if (ferry) return { mode: "paused", label: ferry.label, paused: true, pausedAt: "", ferry };
  if (!status.network_paused) return null;
  const pausedAt = status.network_paused_at || "";
  if (!pausedAt && status.job?.running && status.job.kind === "stop") return null;
  return { mode: "paused", label: "外网已暂停", paused: true, pausedAt };
}

// The jobs that check a closed network again: asked for, or by itself.
// proxy-network first applies the node in use again, for another network
// adapter or a core that does not answer; only the backend starts it
// (internal/workbench proxy_interface.go, proxy_core_restart.go,
// bind_relay.go). A node the user applies is no recheck.
const AUTOMATIC = new Set(["network-recovery", "proxy-network"]);
const RECHECKS = new Set(["safety", ...AUTOMATIC]);
export const automaticRecheck = (job) => AUTOMATIC.has(job?.kind);

// An outage: the network closed by itself and is to open again. The backend
// tells of one in network_interruption, which it has only for a network that
// was open, or that it checks again by itself (internal/workbench
// network_interruption.go). So a check with one is a recheck: the outage goes
// on through it, and its look with it. Closed while another job runs, the
// network waits for that job.
function networkOutage(status) {
  const job = status.job?.running && !pageJob(status.job) ? status.job : null;
  if (status.network_paused || (!status.network_interruption && job?.kind !== "network-recovery")) return null;
  if (!job) return { outage: true };
  return RECHECKS.has(job.kind) ? { outage: true, rechecking: true } : null;
}

// outageRecheck: job is a recheck of the outage there is, running or ended
// without opening the network. The outage's own card and mark speak for it.
// An automatic one says nothing either once the user paused the network or
// the environment stopped.
export function outageRecheck(status, job) {
  if (!job || !RECHECKS.has(job.kind)) return false;
  if (networkState(status).outage) return true;
  if (job.kind === "network-recovery") return !status.vm_running || Boolean(status.network_paused);
  // proxy-network also runs without an outage: of a stopped environment's
  // core, or while the network is paused.
  return job.kind === "proxy-network" && Boolean(status.network_paused) && !job.running;
}

// recheckResult is how a recheck failed, for the outage's own card
// (welcomeNotice): in three parts, read from its text when the backend gives
// no more, or the text as raw. null when it did not fail.
export function recheckResult(job) {
  if (!job?.error) return null;
  // The node was applied before by the user: that it is saved is no news.
  const text = job.error.replace(/^代理节点已保存，外网尚未恢复；请重新检查联网条件：/, "");
  return job.failure || failureFromText(text) || { raw: text };
}

export function networkState(status, now = Date.now()) {
  // Stopped, the pause is still there for the next start: the home card says it.
  if (!status?.vm_running) return { mode: "stopped", label: "环境已停止", ...(ferryPause(status) && { ferry: ferryPause(status) }) };
  const gate = status.safety?.gate, pause = networkPause(status);
  if (pause?.ferry) return pause;
  if (!gate) return pause || { mode: "unknown", label: "外网状态待确认" };
  const until = Date.parse(gate.until);
  // Guest DNS failing leaves the exit open, with a warning. The gate keeps
  // the outcome of the newest query that reached an endpoint (internal/cage
  // gate.go ExchangeDNS), so the warning goes once one is answered.
  if (gate.mode === "open" && Number.isFinite(until) && until > now)
    return gate.dns_unavailable ? { mode: "open", label: "加密 DNS 不可用", warning: true } : { mode: "open", label: "外网已放行" };
  const outage = networkOutage(status);
  if (gate.mode === "checking" && Number.isFinite(until) && until > now)
    return outage?.rechecking ? { mode: "checking", label: "外网已关闭", ...outage } : { mode: "checking", label: "正在检查" };
  if (pause) return pause;
  if (gate.mode === "closed" || (Number.isFinite(until) && until <= now))
    return { mode: "closed", label: "外网已关闭", ...outage };
  return { mode: "unknown", label: "外网状态待确认" };
}

// The status dot's class (style.css .status-dot) for a network state.
export const networkDot = (network) => (network.outage ? "outage" : network.warning || network.paused ? "warning" : network.mode);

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
