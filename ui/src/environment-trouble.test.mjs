import assert from "node:assert/strict";
import test from "node:test";
import { NOTHING_SEEN, endFailure, environmentTrouble, seeStatus } from "./environment-trouble.mjs";

const tr = (text, ...values) => text.replace(/\{(\d+)\}/g, (_, i) => values[i]);
const at = (minute) => `2026-12-24T03:${String(minute).padStart(2, "0")}:00.123456789+08:00`;
const crash = (minute) => ({ kind: "crash", code: 0xC0000005, time: at(minute) });
const started = { id: "s1", kind: "start", running: false };
const up = { vm_running: true, ready: true, job: started };
const down = { vm_running: false, ready: false, job: started };
// What the window shows after these statuses, one read after the other.
const after = (...statuses) => {
  const seen = statuses.reduce(seeStatus, NOTHING_SEEN);
  const status = statuses.at(-1);
  return environmentTrouble({ status, job: status.job, seen, tr });
};

test("an end this window saw makes a card, named by its time", () => {
  assert.deepEqual(after(up, { ...down, vm_end: crash(1) }), {
    id: "end:" + at(1), ended: true,
    failure: { level: "error", lead: "环境意外停止", reason: "原因是虚拟机进程崩溃（0xC0000005）", next: "启动环境", tools: ["start", "diagnostics"] },
  });
  // The machine is gone a moment before its record is there.
  assert.equal(after(up, down), null);
  assert.equal(after(up, down, { ...down, vm_end: crash(1) })?.id, "end:" + at(1));
  // Read again and again it is the same one; after another start, another.
  const again = after(up, { ...down, vm_end: crash(1) }, { ...down, job: { id: "s2", kind: "start", running: true } },
    { ...up, job: { id: "s2", kind: "start" } }, { ...down, job: { id: "s2", kind: "start" }, vm_end: crash(5) });
  assert.equal(again.id, "end:" + at(5));
});

test("an end that was only read makes none", () => {
  // Cage opened after Windows shut down with the environment running.
  assert.equal(after({ ...down, vm_end: crash(1) }), null);
  assert.equal(after({ ...down, vm_end: crash(1) }, { ...down, vm_end: crash(1) }), null);
  assert.equal(after(null, { ...down, vm_end: crash(1) }), null);
});

test("nor one that was asked for, or that has no fault to report", () => {
  for (const end of [{ kind: "host", code: 0x40010004 }, { kind: "poweroff", code: 0 }, { kind: "reboot", code: 0 }])
    assert.equal(after(up, { ...down, vm_end: { ...end, time: at(1) } }), null, end.kind);
  const stopping = { ...up, ready: false, job: { id: "x", kind: "stop", running: true } };
  assert.equal(after(up, stopping, { ...down, job: { id: "x", kind: "stop" }, vm_end: { kind: "exit", code: 1, time: at(1) } }), null, "a stop that had to kill it");
  // The whole stop between two reads of a window in the background.
  assert.equal(after(up, { ...down, job: { id: "x", kind: "stop" }, vm_end: { kind: "exit", code: 1, time: at(1) } }), null);
});

test("a guest that keeps rebooting is named once Cage leaves it stopped", () => {
  const reboot = { kind: "reboot", code: 0, time: at(1) };
  assert.equal(after(up, { ...down, vm_end: reboot }), null);
  assert.equal(after(up, { ...down, vm_end: reboot }, { ...down, vm_end: { ...reboot, reboots: 4 } })?.failure.reason,
    "原因是环境内部反复重启（10 分钟内 4 次），没有再自动启动");
  assert.equal(endFailure({ ...reboot, reboots: 4 }, tr).lead, "环境已停止");
  assert.equal(endFailure(null, tr), null);
});

const failure = { level: "error", lead: "启动环境失败", reason: "卡在启动虚拟机，原因未识别", next: "重试启动", tools: ["start"] };
const failed = { id: "s2", kind: "start", running: false, error: "启动环境失败", failure };
test("a start that failed is the card until a job runs or the browser answers", () => {
  assert.deepEqual(after(down, { ...down, job: failed }), { id: "s2", failure });
  // Its virtual machine runs, the browser does not answer.
  assert.equal(after(down, { vm_running: true, ready: false, job: failed })?.id, "s2");
  assert.equal(after({ ...down, job: { ...failed, running: true } }), null);
  assert.equal(after({ ...down, job: { ...failed, canceled: true } }), null);
  // Not a job that leaves the environment as it is.
  assert.equal(after({ ...down, job: { ...failed, kind: "proxy-update" } }), null);
  // Answered after all, a later break is no failed start.
  assert.equal(after({ vm_running: true, ready: false, job: failed }, { ...up, job: failed }), null);
  assert.equal(after({ vm_running: true, ready: false, job: failed }, { ...up, job: failed }, { vm_running: true, ready: false, job: failed }), null);
});

test("a crash while a start boots is that start's failure; one later is its own", () => {
  const booting = { vm_running: true, ready: false, job: { id: "s2", kind: "start", running: true } };
  assert.equal(after(up, booting, { ...down, job: failed, vm_end: crash(1) })?.id, "s2");
  // The start came and went between two reads.
  assert.equal(after(up, { ...down, job: failed, vm_end: crash(1) })?.id, "s2");
  // It failed without its browser; the machine crashed after that.
  assert.equal(after(booting, { vm_running: true, ready: false, job: failed }, { ...down, job: failed, vm_end: crash(2) })?.id, "end:" + at(2));
});

test("a start that failed with only its text shows that", () => {
  const text = "启动环境失败：虚拟机未能启动。QEMU 启动失败：WHPX: hr=80370302。";
  assert.deepEqual(after({ ...down, job: { ...failed, failure: undefined, error: text, message: "启动环境失败" } }).failure,
    { level: "error", lead: "启动环境失败", note: text, tools: ["start", "log", "diagnostics"] });
  assert.equal(after({ ...down, job: { ...failed, failure: undefined, error: "启动环境失败，原因是找不到 QEMU。解决建议：重新安装。" } }).failure.reason, "原因是找不到 QEMU");
});

test("an unchanged environment keeps the same object", () => {
  const seen = seeStatus(NOTHING_SEEN, up);
  assert.equal(seeStatus(seen, { ...up }), seen);
  const over = seeStatus(seen, { ...down, vm_end: crash(1) });
  assert.equal(seeStatus(over, { ...down, vm_end: crash(1) }), over);
});
