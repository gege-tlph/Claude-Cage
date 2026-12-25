import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { applyInProgress, draftOf, runApply, showApply, stepFailure, useUnseenFailure } from "./settings-apply.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { setMessages } from "./message-catalog.mjs";

// The failure the workbench shows for an apply left behind, if any.
const unseen = () => {
  let value = null;
  const Probe = () => { value = useUnseenFailure({}); return null; };
  renderToStaticMarkup(React.createElement(Probe));
  return value;
};
const later = () => {
  let settle;
  const promise = new Promise((resolve) => { settle = resolve; });
  return { promise, settle };
};

test("an apply goes on without its page, and a page opened meanwhile hears its end", async () => {
  const heard = [];
  const first = showApply((...ended) => heard.push(["first", ...ended]));
  const steps = later(), apply = { draft: { a: 1 } };
  const run = runApply(apply, () => steps.promise);
  assert.equal(applyInProgress(), apply);
  first();
  const second = showApply((...ended) => heard.push(["second", ...ended]));
  steps.settle({ ok: true });
  await run;
  assert.equal(applyInProgress(), null);
  assert.deepEqual(heard, [["second", apply, { ok: true }]]);
  assert.equal(unseen(), null);
  second();
});

test("with no page, 保存并启动环境 still starts, only after the settings went in", async () => {
  let started = 0;
  await runApply({ start: () => { started++; } }, async () => ({ ok: true }));
  await runApply({ start: () => { started++; } }, async () => ({ step: "settings", error: Object.assign(new Error("x"), { jobEnded: true }) }));
  assert.equal(started, 1);
});

test("with no page, a failed job speaks for itself, a stopped one says nothing, a refusal is kept", async () => {
  const ended = (error) => runApply({}, async () => ({ step: "restart", error }), async () => ({ id: "j7" }));
  await ended(Object.assign(new Error("虚拟机没有启动"), { jobEnded: true }));
  assert.equal(unseen(), null);
  await ended(Object.assign(new Error("已取消"), { canceled: true }));
  assert.equal(unseen(), null);
  await ended(new Error("另一个操作仍在进行，请稍候"));
  const kept = unseen();
  assert.deepEqual([kept.running, kept.after, kept.stage], [false, "j7", "重启环境失败"]);
  assert.equal(kept.error, "重启环境失败，原因是另一个操作仍在进行，请稍候。解决建议：保存工作后重启环境。");
  assert.deepEqual(kept.failure.tools, ["restart"]);
});

test("the next apply takes away the failure an earlier one left", async () => {
  const refused = () => runApply({}, async () => ({ step: "resources", error: new Error("磁盘空间不足") }));
  await refused();
  assert.equal(unseen().stage, "应用资源配置失败");
  const steps = later();
  const run = runApply({}, () => steps.promise);
  assert.equal(unseen(), null, "gone as the next one begins");
  steps.settle({ ok: true });
  await run;
  assert.equal(unseen(), null, "gone after it went in");
  // A failure still asking which job came before it is no news once another
  // apply has begun.
  const job = later();
  const late = runApply({}, async () => ({ step: "resources", error: new Error("磁盘空间不足") }), () => job.promise);
  await runApply({}, async () => ({ ok: true }));
  job.settle({ id: "j1" });
  await late;
  assert.equal(unseen(), null, "an older failure told late");
});

test("the draft shown during an apply keeps the user's changes over what the backend saved since", () => {
  const rule = (country) => ({ mode: "dynamic", scope: "country", country_code: country });
  const saved = { dns_url: "https://a/dns-query", timezone: "America/Los_Angeles", exit_policy: rule("US") };
  const now = { ...saved, timezone: "Europe/London", exit_policy: rule("GB") };
  assert.deepEqual(draftOf({ draft: saved, saved }, now), now);
  assert.deepEqual(draftOf({ draft: { ...saved, dns_url: "https://b/dns-query" }, saved }, now), { ...now, dns_url: "https://b/dns-query" });
  const edited = { mode: "static", scope: "country", ip: "203.0.113.4" };
  assert.deepEqual(draftOf({ draft: { ...saved, exit_policy: edited }, saved }, now), { ...now, exit_policy: edited });
});

test("a step that throws ends the apply as a failure", async () => {
  const heard = [];
  const leave = showApply((_, result) => heard.push(result));
  await runApply({}, async () => { throw new Error("断开"); });
  leave();
  assert.equal(heard[0].error.message, "断开");
  assert.equal(applyInProgress(), null);
});

test("each step's failure names it, and the backend's own failure wins", () => {
  assert.equal(stepFailure("route", new Error("请求无效。")).reason, "原因是请求无效");
  const own = { level: "warn", lead: "应用代理节点失败", reason: "原因是节点不通" };
  assert.equal(stepFailure("route", Object.assign(new Error("x"), { failure: own })), own);
  assert.equal(stepFailure("route", Object.assign(new Error("x"), { failure: { level: "error", reason: "原因是节点不通" } })).lead, "应用代理节点失败");
  assert.equal(stepFailure("restart", Object.assign(new Error("更新环境失败：工作台与 Cage lite 后台的连接已中断。请点击重新连接"), { unreachable: true })).reason, "原因是工作台连接中断");
});

test("the failures read in English", () => {
  setMessages(JSON.parse(readFileSync(new URL("./locales/en.json", import.meta.url), "utf8")));
  try {
    for (const step of ["resources", "route", "settings", "restart"]) {
      const { lead, reason, next } = stepFailure(step, Object.assign(new Error("Another operation is still running"), { unreachable: step === "restart" }));
      for (const text of [lead, reason, next, `${lead}，${reason}。解决建议：${next}。`]) assert.doesNotMatch(localizeBackendMessage(text), /\p{Script=Han}/u, text);
    }
  } finally { setMessages({}); }
});
