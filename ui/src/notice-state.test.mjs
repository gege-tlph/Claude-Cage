import assert from "node:assert/strict";
import test from "node:test";
import { nextNotice, noticeParts, noticeState, noticeTime } from "./notice-state.mjs";

test("a failure stays longest, and a success is gone soonest", () => {
  assert.deepEqual(["fail", "done", "busy", "info"].map((state) => noticeTime(state)), [10_000, 2500, 4500, 4500]);
  assert.equal(noticeTime("info", { label: "恢复" }), 10_000, "a step back needs time to be taken");
});

test("a failure gives way to another failure only", () => {
  const card = (state, more) => ({ state, ...more });
  const failed = card("fail");
  for (const state of ["done", "info", "busy"]) {
    assert.equal(nextNotice(failed, card(state)), failed, state);
    assert.deepEqual(nextNotice(card(state), failed), failed);
    assert.deepEqual(nextNotice(card("busy"), card(state)), card(state));
  }
  const again = card("fail", { text: "again" });
  assert.equal(nextNotice(failed, again), again);
  // On its way out it is over.
  assert.deepEqual(nextNotice(card("fail", { leaving: true }), card("done")), card("done"));
});

test("what is only heard changes no card", () => {
  const busy = { state: "busy" };
  assert.equal(nextNotice(busy, { state: "quiet" }), busy);
  assert.equal(nextNotice(null, { state: "quiet" }), null);
});

test("the sender's tone decides, and otherwise the text does", () => {
  assert.equal(noticeState("已复制到本机", "error"), "fail");
  assert.equal(noticeState("anything", "success"), "done");
  assert.equal(noticeState("保存失败", "info"), "info");
  for (const [text, state] of [
    ["已粘贴", "done"], ["项目文件已刷新", "done"], ["编辑器已恢复", "done"], ["已传递到当前输入位置", "done"],
    ["“报告.pdf”已保存到下载暂存目录", "done"], ["Copied to this computer", "done"],
    ["正在粘贴…", "busy"], ["正在下载“报告.pdf”", "busy"],
    ["粘贴连接未就绪，请重新连接画面后重试", "fail"], ["无法写入本机剪贴板", "fail"], ["剪贴板中没有可粘贴的图片或文本", "fail"],
    ["未能保存界面偏好，请检查本地存储空间。", "fail"], ["Couldn't save the file", "fail"],
    // A failure that also says what was kept is still one.
    ["复制未完成，已保存原内容", "fail"],
    ["请先完成关键检查，再访问外部网站。", "info"],
  ]) assert.equal(noticeState(text), state, text);
});

test("the first line is the title, and the rest goes under it", () => {
  assert.deepEqual(noticeParts("粘贴失败\n图片超过 20 MB，请缩小后重新复制"), { title: "粘贴失败", body: "图片超过 20 MB，请缩小后重新复制" });
  assert.deepEqual(noticeParts("已粘贴"), { title: "已粘贴", body: "" });
});
