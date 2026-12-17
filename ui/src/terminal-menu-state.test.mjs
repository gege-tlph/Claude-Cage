import test from "node:test";
import assert from "node:assert/strict";
import {
  autoSelectionUnavailable,
  browserSignIn,
  defaultTerminalAccount,
  reconcileTerminalAccount,
  terminalWorktreeNameProblem,
  terminalWorktreeNameValid,
  terminalWorktreeRequest,
  windowsProjectPath,
} from "./terminal-menu-state.mjs";

test("worktree option sends one typed field and accepts only plain local names", () => {
  assert.equal(terminalWorktreeRequest(false, "feature-a"), undefined);
  assert.equal(terminalWorktreeRequest(true, ""), "");
  assert.equal(terminalWorktreeRequest(true, "  feature-a  "), "feature-a");
  for (const name of ["", "   ", "feature-a", "Fix_42", "x".repeat(64)]) {
    assert.equal(terminalWorktreeNameValid(name), true, name);
  }
  for (const name of ["-x", "--help", "#12", "12", "https://github.com/o/r/pull/1", "a/b", "a\\b", "../x", "..", "a.b",
    "a b", "a;b", "$(id)", "`id`", "a'b", "ünicode", "x".repeat(65)]) {
    assert.equal(terminalWorktreeNameValid(name), false, name);
  }
});

test("a Windows device name cannot name a worktree in a Windows project folder", () => {
  assert.equal(windowsProjectPath("C:\\Users\\me\\project"), true);
  assert.equal(windowsProjectPath("d:/work/project"), true);
  assert.equal(windowsProjectPath("\\\\server\\share\\project"), true);
  assert.equal(windowsProjectPath("/Users/me/project"), false);
  assert.equal(windowsProjectPath("/run/client-projects/0123456789abcdef0123456789abcdef"), false);
  assert.equal(windowsProjectPath(undefined), false);
  for (const name of ["CON", "con", "Prn", "AUX", "nul", "COM1", "com9", "LPT1", "lpt9", " NUL "]) {
    assert.equal(terminalWorktreeNameProblem(name, "C:\\Users\\me\\project"), "reserved", name);
    assert.equal(terminalWorktreeNameProblem(name, "/Users/me/project"), "", name);
  }
  for (const name of ["", "console", "COM10", "COM0", "nulls", "aux-1"]) {
    assert.equal(terminalWorktreeNameProblem(name, "C:\\Users\\me\\project"), "", name);
  }
  assert.equal(terminalWorktreeNameProblem("a.b", "C:\\Users\\me\\project"), "invalid");
  assert.equal(terminalWorktreeNameProblem("12", "/Users/me/project"), "invalid");
});

test("defaultTerminalAccount switches away from auto when refreshed accounts have no assignable candidates", () => {
  assert.equal(defaultTerminalAccount(null), "auto");
  assert.equal(autoSelectionUnavailable(null), false);

  const changedOnly = [{ id: "acc-1", enabled: false, status: "changed" }];
  assert.equal(defaultTerminalAccount(changedOnly), "login");
  assert.equal(autoSelectionUnavailable(changedOnly), true);

  const readyNotEnabled = [{ id: "acc-2", enabled: false, status: "ready" }];
  assert.equal(defaultTerminalAccount(readyNotEnabled), "acc-2");
  assert.equal(autoSelectionUnavailable(readyNotEnabled), true);

  const eligible = [{ id: "acc-3", enabled: true, status: "ready" }];
  assert.equal(defaultTerminalAccount(eligible), "auto");
  assert.equal(autoSelectionUnavailable(eligible), false);
});

test("reconcileTerminalAccount updates untouched auto default after async load or stale cache refresh", () => {
  // Opened while accounts were still null -> refreshed to only a changed account.
  assert.equal(
    reconcileTerminalAccount({
      account: "auto",
      accounts: [{ id: "acc-1", enabled: false, status: "changed" }],
      manual: false,
    }),
    "login",
  );

  // Opened with stale ready+enabled cache -> refreshed to ready-but-disabled account.
  assert.equal(
    reconcileTerminalAccount({
      account: "auto",
      accounts: [{ id: "acc-2", enabled: false, status: "ready" }],
      manual: false,
    }),
    "acc-2",
  );

  // Opened with no accounts -> refreshed to a newly ready+enabled account.
  assert.equal(
    reconcileTerminalAccount({
      account: "login",
      accounts: [{ id: "acc-3", enabled: true, status: "ready" }],
      manual: false,
    }),
    "auto",
  );
});

test("reconcileTerminalAccount preserves user manual account choice across refreshes", () => {
  const refreshed = [
    { id: "acc-1", enabled: false, status: "changed" },
    { id: "acc-2", enabled: true, status: "ready" },
  ];
  assert.equal(
    reconcileTerminalAccount({ account: "acc-1", accounts: refreshed, manual: true }),
    "acc-1",
  );
  assert.equal(
    reconcileTerminalAccount({ account: "login", accounts: refreshed, manual: true }),
    "login",
  );
  // If a manually selected account no longer exists, fall back cleanly.
  assert.equal(
    reconcileTerminalAccount({ account: "removed", accounts: refreshed, manual: true }),
    "auto",
  );
  // If manual "auto" loses all assignable accounts after refresh, fall back instead of submitting 400.
  assert.equal(
    reconcileTerminalAccount({
      account: "auto",
      accounts: [{ id: "acc-1", enabled: false, status: "changed" }],
      manual: true,
    }),
    "login",
  );
});

test("browserSignIn: an account with its own browser that is not signed in for Code", () => {
  assert.equal(browserSignIn({ browser_profile: true, status: "pending" }), true);
  assert.equal(browserSignIn({ browser_profile: true, status: "ready", code_unlinked: true }), true);
  assert.equal(browserSignIn({ browser_profile: true, status: "ready" }), false);
  assert.equal(browserSignIn({ status: "pending" }), false);
  assert.equal(browserSignIn(undefined), false);
});
