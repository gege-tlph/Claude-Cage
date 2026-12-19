import test from "node:test";
import assert from "node:assert/strict";
import { udpStateLabel, udpStateReason } from "./udp-state.mjs";
import { settingChanged, pendingSummary } from "./settings-pending.mjs";

const tr = (text) => text;

test("the UDP state names what the environment uses now", () => {
  assert.equal(udpStateLabel({ state: "open" }, tr), "已启用");
  assert.equal(udpStateLabel({ state: "checking" }, tr), "检测中");
  assert.equal(udpStateLabel({ state: "tcp_only", reason: "no_reply" }, tr), "当前只使用 TCP");
  assert.equal(udpStateLabel({ state: "restart" }, tr), "重启环境后生效");
  for (const udp of [undefined, null, { state: "off" }]) assert.equal(udpStateLabel(udp, tr), "");
});

test("only a network on TCP alone has a reason", () => {
  assert.equal(udpStateReason({ state: "tcp_only", reason: "other_exit" }, tr), "无法确认 UDP 由出口节点发出");
  assert.equal(udpStateReason({ state: "tcp_only", reason: "new" }, tr), "");
  assert.equal(udpStateReason({ state: "open", reason: "no_reply" }, tr), "");
  assert.equal(udpStateReason(undefined, tr), "");
});

test("the switch is a change by its own name, and none when it is back on", () => {
  assert.equal(pendingSummary({ udp_off: true }, {}, null), "为支持的出口节点启用 UDP");
  assert.equal(settingChanged("udp_off", { udp_off: false }, {}), false);
});
