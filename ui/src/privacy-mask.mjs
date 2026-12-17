import { useSyncExternalStore } from "react";
import { clientStorageKey } from "./client-context.mjs";

// Privacy mask (#804, #836): one switch hides what a screenshot or a shared
// screen should not carry — the exit address (not its place, 12-08), and the email and
// organization of Claude accounts. Masked values never reach the page, so
// screen readers and copied text miss them too. Saved per client.
const KEY = "cage-privacy-mask";
const listeners = new Set();
let fallback = false;

function storage() {
  try {
    return globalThis.localStorage;
  } catch {
    return undefined;
  }
}

export function privacyMasked() {
  try {
    const saved = storage()?.getItem(clientStorageKey(KEY));
    return saved === null || saved === undefined ? fallback : JSON.parse(saved) === true;
  } catch {
    return fallback;
  }
}

export function setPrivacyMasked(value) {
  fallback = value === true;
  try {
    storage()?.setItem(clientStorageKey(KEY), JSON.stringify(fallback));
  } catch {
    // Without storage the mask still applies until the page reloads.
  }
  for (const listener of listeners) listener();
}

function subscribe(listener) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export function usePrivacyMask() {
  return useSyncExternalStore(subscribe, privacyMasked, () => false);
}

// Shown in place of a hidden account name, in every language.
export const MASKED_NAME = "••••••";

// The name shown for a Claude account. While masked, an email, given as the
// label or the address, never reaches the page; a name the user gave the
// account stays. Lists keep their #NN numbers, so accounts stay apart.
export function accountName(account, masked) {
  const label = String(account?.label || "").trim();
  const email = String(account?.email || "").trim();
  if (!masked) return label || email;
  if (label && label !== email && !label.includes("@")) return label;
  return MASKED_NAME;
}

// The name of an account in a sentence, such as the title of 撤销添加: an
// account with neither a name nor an email (one added by 账号浏览器 that has
// not signed in) is named by its list number, 「#01」, as its card and its
// pane are. Nothing is hidden then, masked or not.
export function accountNameOrNumber(account, masked) {
  const named = String(account?.label || "").trim() || String(account?.email || "").trim();
  if (!named && account?.number) return "#" + String(account.number).padStart(2, "0");
  return accountName(account, masked);
}

// The account's Claude email as its settings show it: MASKED_NAME while
// masked, "" when it has none.
export function accountEmail(account, masked) {
  const email = String(account?.email || "").trim();
  return masked && email ? MASKED_NAME : email;
}

// The text the note editor starts with: the note the user gave, not the
// email. While masked, a note with an address in it is not shown there
// either (accountName shows it as MASKED_NAME).
export function noteDraft(account, masked) {
  const label = String(account?.label || "");
  if (!label || label === account?.email) return "";
  return masked && label.includes("@") ? "" : label;
}

// A Desktop's name can be an account's email, and its rename box shows the
// name in its input: while masked the box does not open, and one already
// open closes. The caller checks this while rendering too, so the render
// that turns the mask on never shows the box.
export const renameUnderMask = (rename, masked) => masked && rename?.desktop ? null : rename;

// A confirm dialog that names an account carries privateTitle, and
// privateBody when its body names it too. They are chosen while rendering,
// so a dialog opened before the mask turned on follows it.
export const dialogTitle = (dialog, masked) => masked && dialog?.privateTitle ? dialog.privateTitle : dialog?.title;
export const dialogBody = (dialog, masked) => masked && dialog?.privateBody ? dialog.privateBody : dialog?.body;

const EMAIL = /[\p{L}\p{N}._%+-]+@[\p{L}\p{N}-]+(?:\.[\p{L}\p{N}-]+)+/gu;
const escapePattern = (text) => text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");

// Text from the controller, the environment or the network can name an
// account. While masked, any email address in it, and the email and
// organization of every known account, read as MASKED_NAME; names the user
// gave stay. Unmasked, the text is returned as it is.
export function accountRedactor({ accounts, detected } = {}, masked) {
  if (!masked) return (text) => text;
  const known = new Set();
  for (const account of [...(accounts || []), detected]) {
    for (const value of [account?.email, account?.organization]) {
      const text = typeof value === "string" ? value.trim() : "";
      if (text) known.add(text);
    }
  }
  // Whole addresses first, longest names next, in one pass over the text: a
  // short name never breaks up an address or a longer name.
  const names = [...known].sort((a, b) => b.length - a.length)
    .map((name) => /^\w+$/.test(name) ? `\\b${name}\\b` : escapePattern(name));
  const pattern = new RegExp([EMAIL.source, ...names].join("|"), "gu");
  return (text) => text === undefined || text === null || text === "" ? text : String(text).replace(pattern, MASKED_NAME);
}

// An account named only by a label from the controller (a session's account,
// a hand-over target): masked when the label is an address.
export const labelName = (label, masked) => masked && String(label || "").includes("@") ? MASKED_NAME : label;
