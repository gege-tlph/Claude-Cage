// 设置 › 公司 (internal/workbench/ferry_company.go) as the page reads it.

import { seenAt } from "./ferry-devices.mjs";

// trafficText is 本月流量: [text, ...values], with the quota when there is one.
export function trafficText(company) {
  const used = (company?.used || []).reduce((sum, bytes) => sum + (Number(bytes) || 0), 0);
  const gb = (bytes) => `${(bytes / 1024 ** 3).toFixed(bytes < 10 * 1024 ** 3 ? 1 : 0)} GB`;
  return company?.quota > 0 ? `${gb(used)} / ${gb(company.quota)}` : gb(used);
}

// expiryText is 到期时间; nothing says when an account never ends.
export function expiryText(company, now = new Date()) {
  if (!(company?.expire_at > 0)) return ["永久"];
  const d = new Date(company.expire_at * 1000);
  const date = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
  return d <= now ? ["{0} 已到期", date] : [date];
}

// exitInUse is the company's exit the route ends at, null for another one.
export function exitInUse(known, proxy) {
  const source = (proxy?.sources || []).find((item) => item.id && item.id === known?.source);
  return source?.nodes?.find((node) => node.id === proxy?.selected) || null;
}

// helpView is a request's line: the state circle, its word and the time.
export function helpView(request, now = new Date()) {
  return { state: request.state === "done" ? "done" : "info", label: request.state === "done" ? "已处理" : "待处理", at: seenAt(request.at, now) };
}
