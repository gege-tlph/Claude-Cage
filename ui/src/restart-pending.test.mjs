import assert from "node:assert/strict";
import test from "node:test";
import { restartDialog } from "./restart-pending.mjs";

test("the restart dialog names every pending setting", () => {
  const dialog = restartDialog(["balanced_display", "memory", "unknown"], (text) => `<${text}>`);
  assert.equal(dialog.title, "重启环境以应用更改");
  assert.deepEqual(dialog.body, ["<优先流畅> · <内存上限> · <unknown>", "停止环境时终端里正在运行的命令和 Claude Code 会话、浏览器、编辑器、Claude Desktop 将结束运行，请确认你的工作已保存。"]);
  assert.equal(dialog.confirm, "立即重启");
  assert.equal(dialog.cancel, undefined);
});
