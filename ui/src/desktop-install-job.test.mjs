import assert from "node:assert/strict";
import test from "node:test";
import { desktopInstallJob } from "./desktop-install-job.mjs";

test("the Claude Desktop install and update are the Desktop page's own", () => {
  // 下载并安装 and 更新 / 修复安装 both run the install; 更新 Claude Desktop the update.
  for (const kind of ["claude-desktop-install", "claude-desktop-update"]) {
    assert.equal(desktopInstallJob({ kind, running: true }), true, kind);
    assert.equal(desktopInstallJob({ kind, running: false, error: "x" }), true, kind + " failed");
  }
});

test("every other job, the Desktop's opening and closing included, stays the workbench's", () => {
  for (const kind of ["claude-desktop-start", "claude-desktop-stop", "desktop-instance-start", "start", "stop", "setup",
    "guest-install", "environment-update", "environment-tools", "restart", "settings", "project", "proxy", ""])
    assert.equal(desktopInstallJob({ kind, running: true }), false, kind);
  assert.equal(desktopInstallJob(null), false);
  assert.equal(desktopInstallJob(undefined), false);
  assert.equal(desktopInstallJob({ running: true }), false);
});
