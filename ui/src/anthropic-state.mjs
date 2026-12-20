// The environment's line to Anthropic as the status reports it
// (safety.anthropic), only while the network is open.

const REASONS = {
  no_address: "域名解析失败",
  no_connect: "代理拒绝了连接",
  cut: "连接建立后被断开",
  no_reply: "连接超时",
  certificate: "证书验证未通过",
};

export function anthropicLabel(line, tr) {
  switch (line?.state) {
    case "checking": return tr("检测中");
    case "reached": return tr("已连通");
    case "unreachable": return tr("未连通");
    default: return "";
  }
}

// anthropicReason says at which step the line failed.
export function anthropicReason(line, tr) {
  return line?.state === "unreachable" && REASONS[line.reason] ? tr(REASONS[line.reason]) : "";
}
