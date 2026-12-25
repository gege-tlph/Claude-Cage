import assert from "node:assert/strict";
import test from "node:test";
import { appInstallProgress, desktopInstallProgress, environmentVeil, veilWaits, vmEndReason } from "./environment-veil.mjs";
import { networkState } from "./safety-state.mjs";

const open = { gate: { mode: "open", until: new Date(Date.now() + 60000).toISOString() } };
const checking = { gate: { mode: "checking", until: new Date(Date.now() + 60000).toISOString() } };
const veil = (status, options) => environmentVeil(status, networkState(status), options);

test("a running environment with the network open shows the page", () => {
  assert.equal(veil({ vm_running: true, ready: true, safety: open }), "");
  assert.equal(veil({ vm_running: true, ready: true, safety: open }, { browser: true }), "");
});

test("the four states of the environment", () => {
  assert.equal(veil({ vm_running: true, ready: true, safety: open, job: { kind: "stop", running: true } }), "stopping");
  assert.equal(veil({ vm_running: false, ready: false }), "stopped");
  assert.equal(veil({ vm_running: false, ready: false, job: { kind: "start", running: true } }), "starting");
  assert.equal(veil({ vm_running: true, ready: false, job: { kind: "start", running: true } }), "starting");
  assert.equal(veil({ vm_running: true, ready: true, safety: checking, job: { kind: "start", running: true } }), "checking");
  // The start goes on after the grant (the tabs reload): still checking.
  assert.equal(veil({ vm_running: true, ready: true, safety: open, job: { kind: "start", running: true } }), "checking");
  assert.equal(veil({ vm_running: true, ready: true, safety: checking, job: { kind: "safety", running: true } }), "checking");
  assert.equal(veil({ vm_running: true, ready: true, safety: checking }), "checking");
});

test("a restart says starting from the stop on", () => {
  assert.equal(veil({ vm_running: true, ready: true, safety: open, job: { kind: "restart", running: true } }), "starting");
  assert.equal(veil({ vm_running: false, ready: false, job: { kind: "resources", running: true } }), "starting");
});

test("jobs that leave the environment as it is show the page", () => {
  for (const kind of ["proxy-update", "claude-desktop-install", "environment-tools", "settings"])
    assert.equal(veil({ vm_running: true, ready: true, safety: open, job: { kind, running: true } }, { browser: true }), "", kind);
  // A stopped environment stays stopped under such a job.
  assert.equal(veil({ vm_running: false, ready: false, job: { kind: "proxy-update", running: true } }), "stopped");
});

test("the browser waits for its tabs and its connection; the Desktop does not", () => {
  const reloading = { vm_running: true, ready: true, safety: open, browser_reloading: true };
  assert.equal(veil(reloading, { browser: true }), "checking");
  assert.equal(veil(reloading), "");
  assert.equal(veil({ vm_running: true, ready: false }, { browser: true }), "lost");
  assert.equal(veil({ vm_running: true, ready: false }), "");
});

test("a start that failed without its browser veils the Desktop too", () => {
  const lost = { vm_running: true, ready: false };
  assert.equal(veil(lost, { failed: true }), "lost");
  assert.equal(veil(lost, { browser: true, failed: true }), "lost");
  assert.equal(veil({ ...lost, job: { kind: "proxy-update", running: true } }, { failed: true }), "", "not while a job runs");
  assert.equal(veil({ vm_running: false }, { failed: true }), "stopped");
  assert.equal(veil({ vm_running: true, ready: true, safety: open }, { failed: true }), "");
});

test("no veil without a status, while disconnected or with storage to recover", () => {
  assert.equal(veil(null), "");
  assert.equal(veil({ vm_running: false }, { disconnected: true }), "");
  assert.equal(veil({ vm_running: false, storage_recovery: { required: true } }), "");
});

test("only the waits play the animation", () => {
  assert.deepEqual(["stopping", "stopped", "starting", "checking", "lost"].filter(veilWaits), ["stopping", "starting", "checking"]);
});

test("the Desktop install bar reads the job's thousandths", () => {
  const job = { kind: "claude-desktop-install", running: true, setup_progress: { phase: "desktop", label: "正在安装依赖", received: 250, total: 1000 } };
  assert.deepEqual(desktopInstallProgress(job), { fraction: 0.25, label: "正在安装依赖" });
  assert.equal(desktopInstallProgress({ ...job, running: false }), null);
  assert.equal(desktopInstallProgress({ ...job, kind: "start" }), null);
  assert.equal(desktopInstallProgress({ ...job, setup_progress: { phase: "image", received: 1, total: 2 } }), null);
  assert.equal(desktopInstallProgress({ kind: "claude-desktop-install", running: true }), null);
});

test("an application's install or update shows its bar on its own page only", () => {
  const key = "antigravity-app/antigravity";
  const progress = { phase: "desktop-app", received: 495, total: 1000, label: "正在下载并安装最新版本" };
  const job = { kind: "desktop-app-update", target: key, running: true, setup_progress: progress };
  assert.deepEqual(appInstallProgress(job, key), { fraction: 0.495, label: "正在下载并安装最新版本" });
  assert.equal(appInstallProgress({ ...job, kind: "desktop-app-install" }, key)?.fraction, 0.495);
  assert.equal(appInstallProgress(job, "codex-app/codex"), null);
  assert.equal(appInstallProgress({ ...job, running: false }, key), null);
  assert.equal(appInstallProgress({ ...job, kind: "desktop-app-remove" }, key), null);
  assert.equal(appInstallProgress({ ...job, setup_progress: { ...progress, phase: "desktop" } }, key), null);
  // The Desktop's bar takes no application's progress.
  assert.equal(desktopInstallProgress({ ...job, kind: "claude-desktop-install" }), null);
});

test("a stopped environment names how it ended by itself", () => {
  const tr = (text, ...values) => text.replace(/\{(\d+)\}/g, (_, i) => values[i]);
  assert.equal(vmEndReason(null, tr), "");
  assert.equal(vmEndReason(undefined, tr), "");
  assert.equal(vmEndReason({ kind: "reboot", code: 0 }, tr), "环境内部重启");
  assert.equal(vmEndReason({ kind: "reboot", code: 0, reboots: 4 }, tr), "环境内部重启（10 分钟内 4 次）");
  // Ended with the session of Windows: nothing to explain.
  assert.equal(vmEndReason({ kind: "host", code: 0x40010004 }, tr), "");
  assert.equal(vmEndReason({ kind: "poweroff", code: 0 }, tr), "环境内部关机");
  assert.equal(vmEndReason({ kind: "panic", code: 0 }, tr), "环境内核崩溃");
  assert.equal(vmEndReason({ kind: "crash", code: 0xC0000409 }, tr), "虚拟机进程崩溃（0xC0000409）");
  assert.equal(vmEndReason({ kind: "crash", code: 0x80000003 }, tr), "虚拟机进程崩溃（0x80000003）");
  assert.equal(vmEndReason({ kind: "exit", code: 1 }, tr), "虚拟机进程退出（退出码 1）");
});
