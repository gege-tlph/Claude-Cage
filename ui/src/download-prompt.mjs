import { safeDownloadName } from "./download-file-types.mjs";

// Whether a finished download opens Save As: one switch for the browser's
// downloads (the browser's 下载 panel) and one for Claude Desktop's, shared
// by every Desktop instance (a Desktop title bar's 下载 panel). Off unless
// set. The keys are not scoped to a remote host (clientStorageKey): the
// dialog opens on this computer whichever host the download came from.
// localStorage is shared by the app's windows; the storage event carries a
// change to the others, DOWNLOAD_PROMPT_EVENT to the window that made it.
export const DOWNLOAD_PROMPT_KEYS = Object.freeze({
  browser: "cage-download-prompt-browser",
  desktop: "cage-download-prompt-desktop",
});
export const DOWNLOAD_PROMPT_EVENT = "cage-download-prompt";

export function downloadPromptKind(item) {
  return item?.target === "desktop" ? "desktop" : "browser";
}

// savedDownloadListed: whether a file saved on this computer
// (/browser/files/saved) is in a 下载 list besides the downloads given. On
// a Desktop's title bar (desktop: "default" or an instance's id) that
// Desktop's: a record's target and desktop, a Desktop's record without
// desktop being the default Desktop's. On the browser's (no desktop) every
// other: a record without target is the browser's.
export function savedDownloadListed(record, desktop) {
  return desktop
    ? record?.target === "desktop" && (record.desktop || "default") === desktop
    : record?.target !== "desktop";
}

export function readDownloadPrompt(kind, storage = globalThis.localStorage) {
  try {
    return storage?.getItem(DOWNLOAD_PROMPT_KEYS[kind]) === "1";
  } catch {
    return false;
  }
}

// Throws when the storage refuses the write; the switch then keeps showing
// what is stored.
export function writeDownloadPrompt(kind, on, { storage = globalThis.localStorage, target = globalThis } = {}) {
  const key = DOWNLOAD_PROMPT_KEYS[kind];
  if (!key) throw new Error(`unknown download prompt: ${kind}`);
  storage.setItem(key, on ? "1" : "0");
  target?.dispatchEvent?.(new Event(DOWNLOAD_PROMPT_EVENT));
}

export function subscribeDownloadPrompt(listener, target = globalThis) {
  const keys = Object.values(DOWNLOAD_PROMPT_KEYS);
  // key null: another window cleared the storage (删除账户和全部数据).
  const storage = (event) => { if (event.key === null || keys.includes(event.key)) listener(); };
  target.addEventListener("storage", storage);
  target.addEventListener(DOWNLOAD_PROMPT_EVENT, listener);
  return () => {
    target.removeEventListener("storage", storage);
    target.removeEventListener(DOWNLOAD_PROMPT_EVENT, listener);
  };
}

// downloadPromptDecision: what a download the workbench saw start does once
// it is saved. "prompt" opens Save As now; "wait" holds it while an upload's
// file chooser is up; "skip" settles it without a dialog, so turning the
// switch on later does not reach back to it. null: not finished yet.
// Never prompted: autoPrompt false, a file another program wrote into the
// Desktop's download folder (desktop-downloads.py), and an unsafe file type
// (download-file-types.mjs).
export function downloadPromptDecision(item, { prompts, native, uploading }) {
  if (item?.state !== "saved") return null;
  if (item.autoPrompt === false || !native || !prompts?.[downloadPromptKind(item)] || !safeDownloadName(item.name))
    return "skip";
  return uploading ? "wait" : "prompt";
}
