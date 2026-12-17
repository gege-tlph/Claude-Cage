export function eligibleAutoAccounts(accounts) {
  return Array.isArray(accounts)
    ? accounts.filter((account) => account.enabled && account.status === "ready")
    : [];
}

export function autoSelectionUnavailable(accounts) {
  return Array.isArray(accounts) && eligibleAutoAccounts(accounts).length === 0;
}

export function defaultTerminalAccount(accounts) {
  if (!Array.isArray(accounts)) return "auto";
  if (eligibleAutoAccounts(accounts).length > 0) return "auto";
  return accounts.find((account) => account.status === "ready")?.id || "login";
}

// Mirrors the host rule for `claude --worktree <name>`
// (internal/workbench/terminal_worktree.go): a plain local name, never a
// PR/MR URL, #number, option, path, dot, whitespace or shell syntax.
const WORKTREE_NAME = /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/;

// Blank is accepted: the host generates a name.
export function terminalWorktreeNameValid(name) {
  const value = String(name ?? "").trim();
  return value === "" || WORKTREE_NAME.test(value) && !/^[0-9]+$/.test(value);
}

// Names Windows keeps for devices: a project folder on a Windows computer
// cannot hold a worktree of such a name (terminal_worktree.go).
const WINDOWS_DEVICE = /^(con|prn|aux|nul|com[1-9]|lpt[1-9])$/i;

// A project folder of a Windows computer: C:\… or \\server\share.
export const windowsProjectPath = (path) => /^[A-Za-z]:[\\/]|^\\\\/.test(String(path ?? ""));

// What keeps a worktree name from being used in the project at path: "" for
// none, "invalid" against the rule above, "reserved" for a Windows device
// name in a Windows project folder.
export function terminalWorktreeNameProblem(name, path) {
  if (!terminalWorktreeNameValid(name)) return "invalid";
  return windowsProjectPath(path) && WINDOWS_DEVICE.test(String(name ?? "").trim()) ? "reserved" : "";
}

// The request's worktree field: absent when the option is off, "" for a
// generated name.
export function terminalWorktreeRequest(enabled, name) {
  if (!enabled) return undefined;
  return String(name ?? "").trim();
}

export function reconcileTerminalAccount({ account, accounts, manual }) {
  if (!Array.isArray(accounts)) return account;
  if (!manual) return defaultTerminalAccount(accounts);
  if (account === "login") return "login";
  if (account === "auto") {
    return eligibleAutoAccounts(accounts).length > 0
      ? "auto"
      : defaultTerminalAccount(accounts);
  }
  return accounts.some((item) => item.id === account)
    ? account
    : defaultTerminalAccount(accounts);
}

// An account with its own browser that is not signed in: choosing it starts
// its sign-in, which rewrites the Desktop's files and so waits for a Claude
// Desktop install (the backend admits it only exclusively, op_shared.go).
export function browserSignIn(account) {
  return Boolean(account?.browser_profile) && (account.status !== "ready" || Boolean(account.code_unlinked));
}
