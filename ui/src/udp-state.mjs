// The environment's UDP as the status reports it (safety.udp): open while
// the exit node carries it, TCP only otherwise.

const REASONS = {
  no_reply: "UDP 检测包没有回复",
  large_lost: "1200 字节的 UDP 检测包没有回复",
  other_exit: "无法确认 UDP 由出口节点发出",
  no_entry: "代理核心没有 UDP 入口，重新应用节点后再检测",
  refused: "环境网络层没有接受 UDP 线路",
};

// udpStateLabel is the short state beside the switch, "" when there is none
// to show (the network is closed, or the switch is off).
export function udpStateLabel(udp, tr) {
  switch (udp?.state) {
    case "open": return tr("已启用");
    case "checking": return tr("检测中");
    case "tcp_only": return tr("当前只使用 TCP");
    case "restart": return tr("重启环境后生效");
    default: return "";
  }
}

// udpStateReason says why an open network has TCP only.
export function udpStateReason(udp, tr) {
  return udp?.state === "tcp_only" && REASONS[udp.reason] ? tr(REASONS[udp.reason]) : "";
}
