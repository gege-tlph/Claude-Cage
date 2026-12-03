import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { archiveContents, batchRestoreNotice } from "./device-reset-restore.mjs";
import { setMessages } from "./message-catalog.mjs";

test("a restore that swapped says where the newer data went", () => {
  assert.equal(batchRestoreNotice({ status: "ok", outcomes: [] }), "已恢复这批重置前的数据。");
  assert.equal(batchRestoreNotice({ status: "ok", replaced_batch_id: "a".repeat(32), outcomes: [{ id: "claude_code", path: "~/.claude", status: "restored", replaced: true }] }),
    "已恢复；原位置的数据另存为一批恢复前资料。");
});

test("a partial restore names each place, why, and what to do", () => {
  const res = {
    status: "partial",
    outcomes: [
      { id: "claude_code", path: "~/.claude", status: "skipped", reason: "busy" },
      { id: "system_traces", path: "~/.bash_history", status: "restored" },
      { id: "browser_profile", path: "/home/robin19/profile", status: "error", reason: "permission" },
    ],
  };
  assert.equal(batchRestoreNotice(res),
    "部分资料未恢复，原因是 ~/.claude（共用历史仍在使用）、/home/robin19/profile（没有权限）。解决建议：关闭 Claude 终端和 Desktop 后，再点恢复此批资料。");
  assert.equal(batchRestoreNotice({ status: "partial", outcomes: [{ path: "~/.claude", status: "error", reason: "no_space" }] }),
    "部分资料未恢复，原因是 ~/.claude（磁盘空间不足）。解决建议：清理磁盘空间后，再点恢复此批资料。");
  // An unknown code reads as a read or write error, never as raw text.
  assert.equal(batchRestoreNotice({ status: "partial", outcomes: [{ path: "~/.claude.json", status: "error", reason: "File exists" }] }),
    "部分资料未恢复，原因是 ~/.claude.json（读写出错）。解决建议：稍后再点恢复此批资料；仍未恢复时导出诊断包。");
  assert.equal(batchRestoreNotice({ status: "partial", outcomes: [] }), "部分资料未恢复。解决建议：稍后再点恢复此批资料；仍未恢复时导出诊断包。");
});

test("the restore notices have English", (t) => {
  t.after(() => setMessages({}));
  setMessages(JSON.parse(readFileSync(new URL("./locales/en.json", import.meta.url), "utf8")));
  assert.equal(batchRestoreNotice({ status: "partial", outcomes: [{ path: "~/.claude", status: "skipped", reason: "busy" }, { path: "~/.claude.json", status: "error", reason: "exists" }] }),
    "Some data was not restored: ~/.claude (shared history still in use), ~/.claude.json (new data was written there again). Next: Close Claude terminals and Desktop, then restore this batch again.");
  assert.equal(batchRestoreNotice({ status: "ok", replaced_batch_id: "b".repeat(32) }),
    "Restored. The data that was in those places is kept as a batch of pre-restore data.");
});

test("an archive's delete names what it holds", (t) => {
  assert.equal(archiveContents({ has_instance: true, has_base_version: true, has_base_built_by: true, has_guest_profile: true }), "虚拟机磁盘、模板标记、设备配置");
  assert.equal(archiveContents({ has_guest_profile: true, container_archive_id: "3a3a3a3a3a3a3a3a" }), "设备配置、容器");
  assert.equal(archiveContents({ has_base_template: true }), "基础模板");
  assert.equal(archiveContents({ state: "incomplete" }), "");
  t.after(() => setMessages({}));
  setMessages(JSON.parse(readFileSync(new URL("./locales/en.json", import.meta.url), "utf8")));
  assert.equal(archiveContents({ has_instance: true, has_guest_profile: true, container_archive_id: "3a3a3a3a3a3a3a3a" }), "VM disk, Device profile, Container");
});
