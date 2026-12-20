import test from "node:test";
import assert from "node:assert/strict";
import { anthropicLabel, anthropicReason } from "./anthropic-state.mjs";

const tr = (text) => text;

test("the line to Anthropic has a name for each state, and none when unknown", () => {
  assert.equal(anthropicLabel({ state: "checking" }, tr), "检测中");
  assert.equal(anthropicLabel({ state: "reached" }, tr), "已连通");
  assert.equal(anthropicLabel({ state: "unreachable", reason: "cut" }, tr), "未连通");
  for (const line of [undefined, null, {}, { state: "new" }]) assert.equal(anthropicLabel(line, tr), "");
});

test("only a line that failed has a reason", () => {
  assert.equal(anthropicReason({ state: "unreachable", reason: "cut" }, tr), "连接建立后被断开");
  assert.equal(anthropicReason({ state: "unreachable", reason: "new" }, tr), "");
  assert.equal(anthropicReason({ state: "reached", reason: "cut" }, tr), "");
  assert.equal(anthropicReason(undefined, tr), "");
});
