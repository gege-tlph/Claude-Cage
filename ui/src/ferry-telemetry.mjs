// The report to the organisation's Ferry (internal/workbench/ferry_telemetry.go)
// as the employee reads it: one line for each event, with the interface's names.

import { seenAt } from "./ferry-devices.mjs";
import { MASKED_NAME } from "./privacy-mask.mjs";

const APPS = { claude_code: "Claude Code", claude_desktop: "Claude Desktop" };
const PARTS = { browser: "浏览器", claude_code: "Claude Code", desktop: "Claude Desktop" };
const DISPLAYS = { d3d12: "D3D12", zink: "Zink", software: "软件显示" };
// The categories Claude's API documents; a new one shows as it is.
const CATEGORIES = { cyber: "网络安全", cryptanalysis: "密码分析", bio: "生物", frontier_llm: "AI 研发", reasoning_extraction: "提取推理过程", usage_policy: "使用政策" };
const LOGINS = {
  host_login: ["warn", "在这台电脑上登录"],
  host_logout: ["idle", "在这台电脑上退出"],
  env_login: ["done", "在环境中登录"],
  env_logout: ["idle", "在环境中退出"],
};
// What gave an unofficial program away (claude_unofficial.py).
const EVIDENCE = {
  name: "程序名", connected: "连接 Claude 服务器", listening: "开放端口", serves_api: "提供兼容接口", subscription_token: "保存订阅令牌", api_key: "使用 API 密钥",
  runs_claude_code: "调用 Claude Code", credentials: "保存账号授权",
};
const PROGRAMS = {
  proxy: ["反代程序", "疑似反代程序"], client: ["非官方客户端", "疑似非官方客户端"],
  endpoint: ["Claude Code 连接到其他服务"], grant: ["疑似在浏览器里授权了其他程序"],
};
const JOBS = {
  start: "启动环境", setup: "准备环境", rebuild: "重建本机虚拟机", "environment-update": "更新环境组件", "environment-tools": "更新环境工具",
  "claude-desktop-install": "安装 Claude Desktop", "claude-desktop-update": "更新 Claude Desktop", "claude-desktop-repair": "修复 Claude Desktop",
};
const RESULTS = { ok: ["done", "已完成"], failed: ["fail", "失败"], blocked: ["info", "未开始"], canceled: ["idle", "已取消"], interrupted: ["fail", "中断"] };

// eventView is an event's line: the state circle, the title (a text to
// translate) and what goes after it, details as [text, ...values] to
// translate or as plain strings. masked hides the address of an account and
// of the exit (privacy-mask.mjs).
export function eventView(event, masked = false) {
  const email = masked && event.email ? MASKED_NAME : event.email || "";
  if (LOGINS[event.k]) {
    const [state, title] = LOGINS[event.k];
    return { state, title, details: [APPS[event.app] || event.app, email, event.known && ["登录时间未知"]].filter(Boolean) };
  }
  switch (event.k) {
    case "login_export":
      return { state: "warn", title: "导出登录数据", details: [email, ...(event.parts || []).map((part) => [PARTS[part] || part])].filter(Boolean) };
    case "unofficial": {
      const [sure, suspected] = PROGRAMS[event.role] || [event.role || ""];
      const tool = event.role === "endpoint" ? [event.tool === "local" ? "本机地址" : "外部地址"] : event.tool;
      return { state: event.severe ? "fail" : "warn", title: event.sure ? sure : suspected || sure, details: [
        tool, ...(event.evidence || []).filter((name) => EVIDENCE[name]).map((name) => [EVIDENCE[name]]), event.port && ["端口 {0}", event.port],
      ].filter(Boolean) };
    }
    case "quota":
      return { state: "idle", title: "额度读数", details: [
        email, event.five_hour !== undefined && ["5 小时 {0}%", Math.round(event.five_hour)], event.seven_day !== undefined && ["7 天 {0}%", Math.round(event.seven_day)],
      ].filter(Boolean) };
    case "refusal":
      return { state: event.severe ? "fail" : "warn", title: "被 Claude 安全机制拦截", details: [
        email, event.category && [CATEGORIES[event.category] || event.category], event.model, event.title && `「${event.title}」`,
      ].filter(Boolean) };
    case "exit_ip":
      return { state: "idle", title: "出口 IP", details: [masked ? MASKED_NAME : event.ip] };
    case "system":
      return { state: "idle", title: "电脑信息", details: [
        event.version && `Cage lite ${event.version}`,
        event.os === "windows" ? `Windows ${event.build || ""}`.trim() : event.os === "macos" ? "macOS" : event.os,
        event.gpu, event.memory_gb && `${event.memory_gb} GB`, event.display && [DISPLAYS[event.display] || event.display],
      ].filter(Boolean) };
    case "job": {
      const [state, result] = RESULTS[event.result] || ["idle", ""];
      const stage = event.result !== "ok" && event.stage ? [event.stage] : null;
      return { state, title: JOBS[event.job] || "其他操作", details: [result && [result], stage, event.reason && [event.reason]].filter(Boolean) };
    }
  }
  return { state: "idle", title: event.k || "", details: [] };
}

// eventTime is when it happened; an exit address has the time it was used.
export function eventTime(event, now = new Date()) {
  const from = seenAt(event.t, now);
  if (event.k !== "exit_ip" || !(event.to > event.t)) return from;
  const to = seenAt(event.to, now);
  return to === from ? from : `${from} – ${to}`;
}
