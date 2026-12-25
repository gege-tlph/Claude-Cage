import assert from "node:assert/strict";
import test from "node:test";
import { pasteNotice } from "./paste-notice.mjs";

function paste() {
  const said = [];
  let due = null, wait = 0;
  const say = (text, tone, more) => {
    said.push([text, tone, ...(more ? [more] : [])]);
    return () => said.push("withdrawn");
  };
  const done = pasteNotice(say, { setTimer: (fn, ms) => { due = fn; wait = ms; return 1; }, clearTimer: () => { due = null; } });
  return { said, done, late: () => { assert.equal(wait, 1000); due?.(); } };
}

test("a paste that worked at once is only heard", () => {
  const { said, done, late } = paste();
  done("已粘贴");
  late();
  assert.deepEqual(said, [["已粘贴", "quiet"]]);
});

test("after a second it says so, until it ends", () => {
  const { said, done, late } = paste();
  late();
  assert.deepEqual(said, [["正在粘贴…", "busy", { stays: true }]]);
  done("附件已保存到 Cage lite，路径已插入终端", "success");
  assert.deepEqual(said.slice(1), [["附件已保存到 Cage lite，路径已插入终端", "success"], "withdrawn"]);
});

test("a failure is said at once, and a paste given up leaves no card", () => {
  const failed = paste();
  failed.done("终端已切换或断开，请重新粘贴", "error");
  assert.deepEqual(failed.said, [["终端已切换或断开，请重新粘贴", "error"]]);
  const left = paste();
  left.late();
  left.done();
  assert.deepEqual(left.said.slice(1), ["withdrawn"]);
});
