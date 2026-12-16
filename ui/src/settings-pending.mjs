import { canonicalExitPolicy } from "./safety-state.mjs";

// The names the settings pages show for each setting, for the submit bar's
// 「待应用：…」 (settings-submit-bar.jsx).
const NAMES = {
  dns_url: "加密 DNS", dns_fallback_urls: "备用加密 DNS", dns_bootstrap_urls: "节点域名解析",
  dns_public_fallback: "公共 DNS 备用", install_tls12_compat: "安装与工具下载兼容模式", subscriptions_via_node: "经所选节点下载订阅",
  tls_client_hello_split: "TLS ClientHello 分段传输兼容模式", location_ipinfo_fallback: "出口位置查询备用服务 ipinfo.io",
  outbound_interface: "出口网卡",
  exit_policy: "IP 变化规则", direct_lan: "局域网直连",
  timezone: "时区", auto_timezone: "时区", locale: "系统语言", auto_language: "系统语言", browser_language: "网页首选语言",
  clock_12_hour: "时间显示格式", claude_terminal_command: "Claude 终端启动命令", reuse_claude_login: "使用无痕标签页登录 Claude",
  balanced_display: "优先流畅", project_file_cache: "项目文件缓存", gpu_display: "GPU 加速", transfer_allow_unclean: "允许未支持格式原样传递",
  keyboard: "键盘习惯", mobile_relay: "远程连接",
};

// Lists the backend keeps trimmed and without empty entries (cage.cleanList):
// an emptied line, or none at all, is not a change (「待应用：备用加密 DNS」
// after clearing the field, [""] against []).
const LISTS = new Set(["dns_fallback_urls", "dns_bootstrap_urls"]);

// Switches the backend leaves out while they are off (omitempty): off in
// the draft against none saved is not a change (「待应用：GPU 加速」 stayed
// after the switch was turned off and applied).
const OFF_WHEN_MISSING = new Set(["gpu_display"]);

function comparable(key, value) {
  if (key === "exit_policy") return canonicalExitPolicy(value);
  if (OFF_WHEN_MISSING.has(key)) return Boolean(value);
  if (LISTS.has(key) && (value == null || Array.isArray(value))) {
    return (value || []).map((item) => String(item ?? "").trim()).filter(Boolean);
  }
  // The backend leaves an empty string out (omitempty): 出口网卡 back to
  // 自动 saved "" and read back as missing, and stayed 待应用 (12-09).
  return value === "" ? null : value ?? null;
}

// settingChanged tells whether one setting in the draft differs from the saved one.
export function settingChanged(key, draft, current) {
  return JSON.stringify(comparable(key, draft?.[key])) !== JSON.stringify(comparable(key, current?.[key]));
}
const differs = settingChanged;

// Settings saved on their own: browser_home_url from the browser's
// settings, auto_dismiss_host_terminals from the sidebar's terminals menu.
const SAVED_ELSEWHERE = new Set(["browser_home_url", "auto_dismiss_host_terminals"]);

// settingsChanged tells whether the draft has anything to apply.
export function settingsChanged(draft, current) {
  return Object.keys({ ...current, ...draft }).some((key) => !SAVED_ELSEWHERE.has(key) && differs(key, draft, current));
}

// followSaved carries what the backend changed on its own into the draft,
// for each setting the user left as it was saved: a new node's IP change
// rule bound at its first check, the time zone that follows the exit. A
// stale draft showed as a change to apply (2026-11-30: 「待应用：IP 变化规则」
// and 应用并重启 after a node switch, a second restart that would have
// cleared the rule the start had just bound). An edited setting stays.
export function followSaved(draft, previous, current) {
  let next = draft;
  for (const key of Object.keys({ ...previous, ...current })) {
    if (differs(key, draft, previous) || !differs(key, draft, current)) continue;
    if (next === draft) next = { ...draft };
    next[key] = current[key];
  }
  return next;
}

// pendingSummary lists what the submit bar would apply: the node or chain
// first, then each changed setting by its name, at most three and the count
// of the rest. A changed time zone shows the zone itself.
// extra: names of changes held elsewhere on the page (计算资源).
export function pendingSummary(draft, current, proxyPending, tr = (text, ...values) => values.reduce((out, value, i) => out.replace(`{${i}}`, value), text), extra = []) {
  const names = [];
  for (const key of Object.keys({ ...current, ...draft })) {
    if (SAVED_ELSEWHERE.has(key) || !differs(key, draft, current)) continue;
    const name = NAMES[key];
    if (!name) continue;
    const text = name === "时区" && draft.timezone && !draft.auto_timezone ? tr("时区 {0}", draft.timezone) : tr(name);
    if (!names.includes(text)) names.push(text);
  }
  const parts = [proxyPending?.summary, ...extra.map((name) => tr(name)), ...names].filter(Boolean);
  if (parts.length > 3) return parts.slice(0, 3).join(" · ") + " · " + tr("等 {0} 项", parts.length - 3);
  return parts.join(" · ");
}

// GPU 加速 is on where this host can give it: on by default, a host without
// a usable GPU keeps the setting but starts with the software display
// (settings.go settleDisplay), so its switch shows off.
export function gpuDisplayOn(draft, saved) {
  return Boolean(draft.gpu_display) && saved.gpu_display_host === "ready";
}

// 优先流畅 and GPU 加速 are never on together (settings.go settleDisplay).
// The draft after GPU 加速 is switched: on turns 优先流畅 off, off brings back
// the saved choice.
export function withGpuDisplay(draft, saved, on) {
  return { ...draft, gpu_display: on, balanced_display: !on && Boolean(saved.balanced_display) && !saved.gpu_display };
}

// Saved settings the running environment reads only at its next start
// (restart_pending.go): with only these changed, the page may apply them
// now with a restart or leave them for the next start.
export const RESTART_TIME_SETTINGS = ["balanced_display", "project_file_cache", "gpu_display"];

// restartTimeChanges names those the draft sets to something other than what
// the running environment uses. pending is the status's restart_pending: a
// setting in it runs with the other value of its saved one (both are on or
// off), so changing it back needs no restart.
export function restartTimeChanges(draft, current, pending = []) {
  return RESTART_TIME_SETTINGS.filter((key) => {
    if (!settingChanged(key, draft, current)) return false;
    const inUse = pending.includes(key) ? !current?.[key] : Boolean(current?.[key]);
    return Boolean(draft?.[key]) !== inUse;
  });
}

// resourceRestart tells whether a draft differs from what the running
// environment started with (configured_*, the disk as it is, and whether it
// took all its memory at start). The disk changes only at a start; automatic
// leaves it as it is.
export function resourceRestart(draft, data, preallocate) {
  const GiB = 1073741824;
  if (Number(draft.memory_gib) * GiB !== data.configured_memory_bytes) return true;
  if (Number(draft.cpus) !== data.configured_cpus) return true;
  if (data.preallocate_available) {
    const inUse = data.observation ? Boolean(data.observation.preallocated) : Boolean(data.preallocate);
    if (Boolean(preallocate) !== inUse) return true;
  }
  return !draft.automatic && data.configured_disk_bytes > 0 && Number(draft.disk_gib) * GiB !== data.configured_disk_bytes;
}

// resourceRanges are the bounds the 计算资源 fields offer, as their help
// text names them: [min, max], max unset where the backend gives none.
export function resourceRanges(data, preallocate) {
  return {
    cpus: [data.min_cpus || 1, data.max_cpus],
    memory_gib: [Math.max(data.min_memory_gib || 2, preallocate ? data.min_preallocated_gib || 0 : 0), data.max_memory_gib],
    disk_gib: [data.min_disk_gib || 16, data.max_disk_gib || 256],
  };
}

// resourceOutOfRange names the fields of a draft that are empty, not a
// whole number or outside their range: the submit bar waits while any is,
// with no bubble of the browser's own (UI scan 12-14).
export function resourceOutOfRange(draft, data, preallocate) {
  const ranges = resourceRanges(data, preallocate);
  return Object.keys(ranges).filter((key) => {
    const value = draft?.[key];
    const [min, max] = ranges[key];
    if (value === "" || value == null || !Number.isInteger(Number(value))) return true;
    return Number(value) < min || (max != null && Number(value) > max);
  });
}
