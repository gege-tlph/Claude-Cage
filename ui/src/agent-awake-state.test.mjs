import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { agentAwakeState } from "./agent-awake-state.mjs";
import { setMessages, translate } from "./message-catalog.mjs";

const at = "2026-12-22T06:32:10Z", clock = () => "14:32";
const view = (reason, change) => ({ enabled: true, active: true, reason, expiresAt: at, ...change });

test("the line under the switch names what the agents do and until when it holds", () => {
  const tr = (text, ...values) => text.replace(/\{(\d)\}/g, (_, i) => values[i]);
  const state = (...args) => agentAwakeState(view(...args), tr, clock);
  assert.equal(state("running"), "Agent 运行中 · 主机保持唤醒中");
  assert.equal(state("approval"), "等待审批 · 主机保持唤醒中");
  assert.equal(state("cooldown"), "任务已结束 · 保持唤醒到 14:32");
  assert.equal(state("unknown"), "状态未知 · 保持唤醒到 14:32");
  // Nothing holds: the state alone.
  const off = { active: false, expiresAt: undefined };
  assert.equal(state("idle", off), "没有 Agent 在运行");
  assert.equal(state("unknown", off), "状态未知");
  assert.equal(state("lowBattery", off), "电量低于 20%，已暂停");
  assert.equal(state("approval", off), "等待审批超过 10 分钟，不再保持唤醒");
  // macOS refused the request: it is not said to hold.
  assert.equal(state("running", { active: false }), "Agent 运行中");
});

test("a switch that is off, or not answered yet, has no line", () => {
  for (const value of [null, view("disabled", { enabled: false }), view(""), view("toString")]) {
    assert.equal(agentAwakeState(value, (text) => text, clock), "");
  }
});

test("every state reads in English", () => {
  setMessages(JSON.parse(readFileSync(new URL("./locales/en.json", import.meta.url), "utf8")));
  try {
    for (const reason of ["running", "approval", "cooldown", "idle", "lowBattery", "unknown"]) {
      for (const change of [{}, { active: false, expiresAt: undefined }]) {
        const line = agentAwakeState(view(reason, change), translate, clock);
        assert.ok(line && !/\p{Script=Han}/u.test(line), `${reason}: ${line}`);
      }
    }
  } finally {
    setMessages({});
  }
});
