import assert from "node:assert/strict";
import test from "node:test";
import { desktopInstallJob, desktopPageJob, lockBusy, pageJob, sharedLockJob, windowPageJob } from "./desktop-install-job.mjs";

test("the Claude Desktop install, update and repair are the Desktop page's own", () => {
  for (const kind of ["claude-desktop-install", "claude-desktop-update", "claude-desktop-repair"]) {
    assert.equal(desktopInstallJob({ kind, running: true }), true, kind);
    assert.equal(desktopInstallJob({ kind, running: false, error: "x" }), true, kind + " failed");
  }
});

test("every other job, the Desktop's opening and closing included, is no install", () => {
  for (const kind of ["claude-desktop-start", "claude-desktop-stop", "desktop-instance-start", "start", "stop", "setup",
    "guest-install", "environment-update", "environment-tools", "restart", "settings", "project", "proxy", ""])
    assert.equal(desktopInstallJob({ kind, running: true }), false, kind);
  assert.equal(desktopInstallJob(null), false);
  assert.equal(desktopInstallJob(undefined), false);
  assert.equal(desktopInstallJob({ running: true }), false);
});

test("opening the default Desktop is the Desktop page's too; closing it and numbered Desktops are not", () => {
  assert.equal(desktopPageJob({ kind: "claude-desktop-start", running: true }), true);
  for (const kind of ["claude-desktop-install", "claude-desktop-update", "claude-desktop-repair"])
    assert.equal(desktopPageJob({ kind, running: true }), true, kind);
  for (const kind of ["claude-desktop-stop", "desktop-instance-start", "start", "stop", "setup", ""])
    assert.equal(desktopPageJob({ kind, running: true }), false, kind);
  assert.equal(desktopPageJob(null), false);
  // The bar is the install's alone.
  assert.equal(desktopInstallJob({ kind: "claude-desktop-start", running: true }), false);
});

test("opening a numbered Desktop or an account's browser is its own page's; closing one is not", () => {
  for (const kind of ["desktop-instance-start", "desktop-instance-browser", "desktop-instance-browser-ip", "desktop-instance-browser-claude", "desktop-instance-browser-resume"]) {
    assert.equal(windowPageJob({ kind, running: true }), true, kind);
    assert.equal(pageJob({ kind, error: "x" }), true, kind + " failed");
  }
  for (const kind of ["desktop-instance-stop", "desktop-instance-reopen", "claude-desktop-start", "start", ""])
    assert.equal(windowPageJob({ kind, running: true }), false, kind);
  assert.equal(windowPageJob(null), false);
});

test("only the running install lets terminals, projects and the editor run (lockBusy)", () => {
  assert.equal(lockBusy({ kind: "claude-desktop-install", running: true }), false);
  assert.equal(sharedLockJob({ kind: "claude-desktop-install", running: true }), true);
  // A repair closes every instance as an update does: it holds the lock alone.
  for (const kind of ["claude-desktop-update", "claude-desktop-repair", "claude-desktop-start", "claude-desktop-stop", "start", "stop", "setup", "settings", "project", ""]) {
    assert.equal(lockBusy({ kind, running: true }), true, kind);
    assert.equal(sharedLockJob({ kind, running: true }), false, kind);
  }
  for (const job of [null, undefined, { running: false }, { kind: "claude-desktop-install", running: false }, { kind: "start", running: false }]) {
    assert.equal(lockBusy(job), false);
    assert.equal(sharedLockJob(job), false);
  }
});
