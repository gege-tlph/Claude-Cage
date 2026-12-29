import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import { eventTime, eventView } from "./ferry-telemetry.mjs";

const now = new Date(2026, 11, 30, 22, 15);
const at = (...parts) => new Date(...parts).getTime() / 1000;

test("a sign-in outside the environment stands out from one inside", () => {
  const outside = eventView({ k: "host_login", app: "claude_code", email: "work@a.com" });
  assert.deepEqual(outside, { state: "warn", title: "在这台电脑上登录", details: ["Claude Code", "work@a.com"] });
  const inside = eventView({ k: "env_login", app: "claude_desktop", email: "work@a.com", known: true });
  assert.deepEqual(inside, { state: "done", title: "在环境中登录", details: ["Claude Desktop", "work@a.com", ["登录时间未知"]] });
});

test("the privacy mask hides accounts and the exit address", () => {
  for (const event of [{ k: "host_login", app: "claude_code", email: "work@a.com" }, { k: "login_export", email: "work@a.com", parts: ["browser"] }, { k: "exit_ip", ip: "203.0.113.7" }]) {
    const text = JSON.stringify(eventView(event, true));
    assert.ok(!text.includes("work@") && !text.includes("203.0"), text);
  }
});

test("an operation says how it ended, and where and why when it failed", () => {
  assert.deepEqual(eventView({ k: "job", job: "start", result: "ok", stage: "x" }), { state: "done", title: "启动环境", details: [["已完成"]] });
  assert.deepEqual(eventView({ k: "job", job: "start", result: "failed", stage: "启动虚拟机", reason: "原因未识别" }).details, [["失败"], ["启动虚拟机"], ["原因未识别"]]);
  assert.equal(eventView({ k: "job", job: "proxy", result: "failed" }).title, "其他操作");
});

test("a refused answer names its category, and its session only when told", () => {
  assert.deepEqual(eventView({ k: "refusal", app: "claude_code", email: "work@a.com", model: "claude-opus-5-6", category: "cyber" }),
    { state: "warn", title: "被 Claude 安全机制拦截", details: ["work@a.com", ["网络安全"], "claude-opus-5-6"] });
  assert.deepEqual(eventView({ k: "refusal", category: "new_one", title: "扫描端口" }, true).details, [["new_one"], "「扫描端口」"]);
});

test("an unofficial program is proven or suspected, and says by what", () => {
  assert.deepEqual(eventView({ k: "unofficial", role: "proxy", tool: "helper", sure: true, severe: true, evidence: ["connected", "subscription_token"], port: 8317 }),
    { state: "fail", title: "反代程序", details: ["helper", ["连接 Claude 服务器"], ["保存订阅令牌"], ["端口 {0}", 8317]] });
  assert.equal(eventView({ k: "unofficial", role: "client", tool: "node", evidence: ["connected"] }).title, "疑似非官方客户端");
  assert.deepEqual(eventView({ k: "unofficial", role: "endpoint", tool: "remote", sure: true, evidence: ["base_url"] }).details, [["外部地址"]]);
  assert.deepEqual(eventView({ k: "unofficial", role: "grant", evidence: ["grant"] }), { state: "warn", title: "疑似在浏览器里授权了其他程序", details: [] });
  assert.deepEqual(eventView({ k: "quota", email: "work@a.com", five_hour: 0, seven_day: 41.6 }).details, ["work@a.com", ["5 小时 {0}%", 0], ["7 天 {0}%", 42]]);
});

test("the computer, without what is not known", () => {
  assert.deepEqual(eventView({ k: "system", version: "0.3.6", os: "windows", build: "26300", memory_gb: 31, display: "zink" }).details,
    ["Cage lite 0.3.6", "Windows 26300", "31 GB", ["Zink"]]);
});

test("an exit address shows from when to when", () => {
  assert.equal(eventTime({ k: "exit_ip", t: at(2026, 11, 30, 9, 0), to: at(2026, 11, 30, 10, 30) }, now), "09:00 – 10:30");
  assert.equal(eventTime({ k: "exit_ip", t: at(2026, 11, 30, 9, 0), to: at(2026, 11, 30, 9, 0) }, now), "09:00");
  assert.equal(eventTime({ k: "host_login", t: at(2026, 11, 29, 21, 14) }, now), "12-29 21:14");
});

test("every title has its English", () => {
  const en = JSON.parse(fs.readFileSync(new URL("./locales/en.json", import.meta.url), "utf8"));
  const events = ["host_login", "host_logout", "env_login", "env_logout", "login_export", "exit_ip", "system"].map((k) => ({ k, known: true, parts: ["browser"], display: "software" }));
  for (const category of ["cyber", "cryptanalysis", "bio", "frontier_llm", "reasoning_extraction", "usage_policy"]) events.push({ k: "refusal", category });
  events.push({ k: "quota", five_hour: 1, seven_day: 1 });
  for (const role of ["proxy", "client", "endpoint", "grant"]) for (const sure of [true, false]) for (const tool of ["local", "remote"])
    events.push({ k: "unofficial", role, tool, sure, port: 1, evidence: ["name", "connected", "listening", "serves_api", "subscription_token", "api_key", "runs_claude_code", "credentials"] });
  for (const job of ["start", "setup", "rebuild", "environment-update", "environment-tools", "claude-desktop-install", "claude-desktop-update", "claude-desktop-repair", "proxy"])
    for (const result of ["ok", "failed", "blocked", "canceled", "interrupted"]) events.push({ k: "job", job, result });
  for (const event of events) {
    const view = eventView(event);
    for (const text of [view.title, ...view.details.filter(Array.isArray).map(([key]) => key)]) assert.ok(en[text] || /^[\w ]+$/.test(text), text);
  }
});
