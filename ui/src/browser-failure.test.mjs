import assert from "node:assert/strict";
import test from "node:test";
import { browserFailure, isBrowserFailure } from "./browser-failure.mjs";

const failed = (failure) => Object.assign(new Error("joined text"), { failure });
const exit = { level: "error", lead: "打开账号浏览器失败", reason: "原因是账号出口没有通过出口检查",
  next: "在「网络与代理」查看该节点，或在账号设置里换一个出口", tools: ["account-exit", "settings:network", "log"], target: "a".repeat(24) };

test("the controller's three parts reach the card as they are", () => {
  assert.equal(browserFailure(failed(exit)), exit);
  assert.equal(isBrowserFailure(failed(exit)), true);
  assert.equal(isBrowserFailure(failed({ lead: "返回授权页失败" })), true);
  assert.equal(isBrowserFailure(failed({ lead: "打开 Claude Desktop 失败" })), false);
  assert.equal(isBrowserFailure(new Error("x")), false);
  assert.equal(isBrowserFailure(undefined), false);
});

test("an action that can run again adds 重新打开, first where the suggestion says so", () => {
  assert.deepEqual(browserFailure(failed(exit), true).tools, ["account-exit", "reopen-browser", "settings:network", "log"]);
  assert.deepEqual(exit.tools, ["account-exit", "settings:network", "log"]);
  const start = { ...exit, next: "重新打开；仍失败时导出诊断包", tools: ["diagnostics", "log"] };
  assert.deepEqual(browserFailure(failed(start), true).tools, ["reopen-browser", "diagnostics", "log"]);
  const busy = { ...exit, next: "等它结束后重新打开", tools: undefined };
  assert.deepEqual(browserFailure(failed(busy), true).tools, ["reopen-browser"]);
});

test("an error without the parts is quoted, with a suggestion and tools", () => {
  const card = browserFailure(new Error("无法连接 Cage lite"));
  assert.equal(card.lead, "打开账号浏览器失败");
  assert.equal(card.raw, "无法连接 Cage lite");
  assert.ok(card.reason && card.next && card.tools.length);
});
