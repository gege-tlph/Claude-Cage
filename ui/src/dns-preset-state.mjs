// Encrypted DNS presets and the check's results (upstream 9920f8b8, in our
// words). A preset only edits the draft; 保存 and 检查加密 DNS stay separate.
// 节点域名解析 is never touched here: it keeps the domestic resolvers of
// 2cf8e05e.

// Cloudflare is the default endpoint (internal/cage config.go), listed so it
// can be chosen again.
export const dnsPresets = [
  ["Cloudflare", "https://1.1.1.1/dns-query"],
  ["Quad9", "https://9.9.9.9/dns-query"],
  ["Quad9", "https://149.112.112.112/dns-query"],
  ["AdGuard DNS", "https://dns.adguard-dns.com/dns-query"],
  ["OpenDNS", "https://doh.opendns.com/dns-query"],
];
const QUAD9 = [dnsPresets[1][1], dnsPresets[2][1]];
const QUAD9_HOSTS = new Set(["9.9.9.9", "149.112.112.112"]);

// internal/cage dns_options.go maxDNSEndpoints.
export const MAX_FALLBACKS = 4;

export const hostOf = (url) => {
  try {
    return new URL(url).host;
  } catch {
    return url;
  }
};

export const fallbackList = (draft) => (draft?.dns_fallback_urls || []).map((line) => line.trim()).filter(Boolean);

export const presetLabel = ([name, url]) => `${name} · ${hostOf(url)}`;

// The draft fields a check depends on: a result shows only while they are
// still what was checked.
// The adapter is part of it: the check runs on the draft's 出口网卡.
export const dnsCheckKey = (draft) =>
  JSON.stringify([(draft?.dns_url || "").trim(), fallbackList(draft), Boolean(draft?.dns_public_fallback), draft?.outbound_interface || ""]);

// One endpoint's result, as its row names it.
export function dnsOutcome(check, tr) {
  if (check.result === "ok") return tr("可用 · {0}", check.address);
  if (check.result === "no_address") return tr("没有地址");
  if (check.result === "response") return tr("返回错误 · {0}", check.detail);
  if (check.interface) return tr("本机网卡无法连接节点");
  if (check.tls === "timeout") return tr("TLS 握手超时");
  if (check.tls) return tr("TLS 握手失败");
  return tr("连接失败");
}

const isQuad9 = (endpoint) => {
  const host = hostOf(endpoint).toLowerCase();
  return QUAD9_HOSTS.has(host) || host === "quad9.net" || host.endsWith(".quad9.net");
};

// Every endpoint's TLS handshake was cut off or stalled until it timed out
// while the node itself answered (no node failure, no refused interface):
// the exit blocks these providers. A timeout counts since upstream a1d7a093
// (#1662): the default single endpoint mostly stalls rather than breaks.
// Upstream's hint sentence becomes a failure in three parts whose tool
// switches to Quad9. Not when Quad9 is among them: it failed as well.
const BLOCKED_HANDSHAKES = new Set(["interrupted", "timeout"]);

export function dnsTLSFailure(result, tr) {
  const checks = result?.endpoints || [];
  if (!checks.length || result.node_failure) return null;
  if (!checks.every((check) => check.result === "connection" && BLOCKED_HANDSHAKES.has(check.tls) && !check.interface)) return null;
  if (checks.some((check) => isQuad9(check.endpoint))) return null;
  const hosts = checks.map((check) => hostOf(check.endpoint)).join(tr("、"));
  const kinds = new Set(checks.map((check) => check.tls));
  const n = checks.length;
  let reason;
  if (kinds.size > 1) reason = `原因是 ${hosts} 的 TLS 握手都没有完成（${n}/${n}）`;
  else if (kinds.has("timeout")) reason = n === 1 ? `原因是 ${hosts} 的 TLS 握手超时` : `原因是 ${hosts} 的 TLS 握手都超时（${n}/${n}）`;
  else reason = n === 1 ? `原因是 ${hosts} 的 TLS 握手被中断` : `原因是 ${hosts} 的 TLS 握手都被中断（${n}/${n}）`;
  return {
    level: "error",
    lead: "检查加密 DNS 失败",
    reason,
    next: "改用 Quad9 后重新检查",
    tools: ["dns-quad9"],
  };
}

// 改用 Quad9: its two addresses take the place of the endpoints that were cut
// off; fallbacks the check did not reach stay after them.
export function quad9Draft(draft, result) {
  const failed = new Set((result?.endpoints || []).map((check) => check.endpoint));
  const rest = fallbackList(draft).filter((url) => !failed.has(url) && !QUAD9.includes(url));
  return { ...draft, dns_url: QUAD9[0], dns_fallback_urls: [QUAD9[1], ...rest].slice(0, MAX_FALLBACKS) };
}
