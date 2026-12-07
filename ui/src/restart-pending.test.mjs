import assert from "node:assert/strict";
import test from "node:test";
import { restartDialog } from "./restart-pending.mjs";

test("the restart dialog names every pending setting", () => {
  const dialog = restartDialog(["balanced_display", "memory", "unknown"], (text) => `<${text}>`);
  assert.equal(dialog.title, "重启环境以应用更改");
  assert.deepEqual(dialog.body, ["<优先流畅> · <内存上限> · <unknown>", "终端会话会结束，文件会保留。"]);
  assert.equal(dialog.confirm, "立即重启");
  assert.equal(dialog.cancel, undefined);
});
