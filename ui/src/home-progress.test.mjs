import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { displayRow, installingDisplay, updatePercent, updateRow, updateRunning } from "./home-progress.mjs";

const gpu = (...states) => ["gpu-packages", "gpu-kernel", "gpu-service"].map((key, index) => ({ key, label: key, ...(states[index] ? { state: states[index] } : {}) }));
const job = (fields) => ({ id: "j1", kind: "start", running: true, message: "正在安装显示组件…", ...fields });

test("a start that names the display steps shows them, n/m over a bar", () => {
  assert.deepEqual(displayRow(job({ steps: gpu("done", "running", "") })),
    { key: "display", state: "running", label: ["安装显示组件"], count: "2/3", bar: { done: 1 / 3, current: 1 / 3 } });
  assert.deepEqual(displayRow(job({ steps: gpu("running") })).bar, { done: 0, current: 1 / 3 });
  assert.deepEqual(displayRow(job({ steps: gpu("", "", "") })).bar, { done: 0, current: 0 });
  assert.equal(installingDisplay(job({ steps: gpu("done", "running", "") })), true);
});

test("the row goes with the steps: once the script is through, and when the start ends", () => {
  // gpu-done takes the list away; the start goes on.
  assert.equal(displayRow(job({ steps: undefined, message: "正在启动浏览器与共享文件…" })), null);
  assert.equal(installingDisplay(job({ steps: [] })), false);
  // A start that failed keeps its steps, the running one failed: the failure
  // card says it.
  assert.equal(displayRow(job({ running: false, error: "启动失败", steps: gpu("done", "failed", "") })), null);
});

test("other jobs and their steps are not the display components'", () => {
  const steps = [{ key: "sources", label: "软件源", state: "running" }, { key: "display", label: "显示组件" }];
  assert.equal(displayRow(job({ kind: "environment-tools", steps })), null);
  assert.equal(displayRow(job({ kind: "stop" })), null);
  assert.equal(displayRow(null), null);
  assert.equal(installingDisplay(undefined), false);
});

test("the App's update shows its download percent, then verifying and installing without measure", () => {
  const state = { phase: "downloading", latestVersion: "0.3.3", receivedBytes: 45_500_000, totalBytes: 100_000_000 };
  assert.deepEqual(updateRow(state), { key: "update", state: "running", label: ["正在下载 {0}", "0.3.3"], percent: 45, bar: { done: 0.45, current: 0 } });
  const unsized = updateRow({ ...state, totalBytes: 0 });
  assert.equal(unsized.percent, null);
  assert.equal(unsized.bar.pending, true);
  assert.deepEqual(updateRow({ ...state, phase: "verifying" }).label, ["正在验证 {0}", "0.3.3"]);
  assert.deepEqual(updateRow({ ...state, phase: "downloaded" }).label, ["正在验证 {0}", "0.3.3"]);
  assert.deepEqual(updateRow({ ...state, phase: "installing" }).label, ["正在安装 {0}", "0.3.3"]);
  assert.equal(updatePercent({ receivedBytes: 120, totalBytes: 100 }), 100);
  assert.equal(updatePercent({}), null);
  assert.equal(updateRunning(state), true);
  assert.equal(updateRunning({ phase: "checking" }), false);
});

test("a downloaded update offers its install; a failure shows only after this visit saw the update run", () => {
  assert.deepEqual(updateRow({ phase: "ready", latestVersion: "0.3.3" }), { key: "update", state: "ready", label: ["{0} 已下载", "0.3.3"], action: "安装并重启" });
  const failed = { phase: "failed", latestVersion: "0.3.3", message: "下载更新失败，原因是连接超时（最后一条错误：EOF）。解决建议：检查网络后重试。" };
  assert.equal(updateRow(failed), null);
  assert.deepEqual(updateRow(failed, { watched: true }), {
    key: "update", state: "failed", label: ["更新失败"], reason: failed.message, action: "重试更新", waiting: false,
  });
  const waiting = updateRow(failed, { watched: true, coolingDown: true });
  assert.equal(waiting.action, "等待重试更新");
  assert.equal(waiting.waiting, true);
  assert.equal(updateRow({ ...failed, message: "" }, { watched: true }).reason, "更新未完成");
});

test("a check, a current version and a release to fetch by hand show nothing", () => {
  for (const phase of ["idle", "checking", "current", "available", "manual", "waiting"]) {
    assert.equal(updateRow({ phase, latestVersion: "0.3.3" }, { watched: true }), null, phase);
  }
  assert.equal(updateRow({ phase: "downloading" }), null);
  assert.equal(updateRow(undefined), null);
});

test("every text a row can carry has English", () => {
  const english = JSON.parse(readFileSync(new URL("./locales/en.json", import.meta.url), "utf8"));
  const rows = [
    displayRow(job({ steps: gpu("running") })),
    ...["downloading", "verifying", "installing", "ready"].map((phase) => updateRow({ phase, latestVersion: "0.3.3" })),
    updateRow({ phase: "failed", latestVersion: "0.3.3" }, { watched: true }),
    updateRow({ phase: "failed", latestVersion: "0.3.3" }, { watched: true, coolingDown: true }),
  ];
  const texts = new Set();
  for (const row of rows) {
    texts.add(row.label[0]);
    if (row.action) texts.add(row.action);
    if (row.reason) texts.add(row.reason);
  }
  assert.deepEqual([...texts].filter((text) => !english[text] || /\p{Script=Han}/u.test(english[text])), []);
});
