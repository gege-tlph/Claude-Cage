import test from "node:test";
import assert from "node:assert/strict";
import {
  DOWNLOAD_PROMPT_EVENT,
  DOWNLOAD_PROMPT_KEYS,
  downloadPromptDecision,
  downloadPromptKind,
  readDownloadPrompt,
  savedDownloadListed,
  subscribeDownloadPrompt,
  writeDownloadPrompt,
} from "./download-prompt.mjs";

function memoryStorage() {
  const values = new Map();
  return {
    getItem: (key) => (values.has(key) ? values.get(key) : null),
    setItem: (key, value) => values.set(key, String(value)),
    values,
  };
}

test("both switches are off until set, and each keeps its own key", () => {
  const storage = memoryStorage();
  const target = new EventTarget();
  assert.equal(readDownloadPrompt("browser", storage), false);
  assert.equal(readDownloadPrompt("desktop", storage), false);
  writeDownloadPrompt("desktop", true, { storage, target });
  assert.equal(readDownloadPrompt("desktop", storage), true);
  assert.equal(readDownloadPrompt("browser", storage), false);
  assert.equal(storage.values.get(DOWNLOAD_PROMPT_KEYS.desktop), "1");
  writeDownloadPrompt("desktop", false, { storage, target });
  assert.equal(readDownloadPrompt("desktop", storage), false);
  assert.throws(() => writeDownloadPrompt("other", true, { storage, target }));
});

test("an unreadable or refusing storage reads off and the write throws", () => {
  const broken = { getItem() { throw new Error("denied"); }, setItem() { throw new Error("full"); } };
  assert.equal(readDownloadPrompt("browser", broken), false);
  assert.equal(readDownloadPrompt("browser", undefined), false);
  assert.throws(() => writeDownloadPrompt("browser", true, { storage: broken, target: new EventTarget() }));
});

test("this window hears its own change, other windows through the storage event", () => {
  const target = new EventTarget();
  let heard = 0;
  const stop = subscribeDownloadPrompt(() => heard++, target);
  writeDownloadPrompt("browser", true, { storage: memoryStorage(), target });
  assert.equal(heard, 1);
  const storageEvent = (key) => Object.assign(new Event("storage"), { key });
  target.dispatchEvent(storageEvent(DOWNLOAD_PROMPT_KEYS.desktop));
  target.dispatchEvent(storageEvent(null));
  target.dispatchEvent(storageEvent("cage-log-level"));
  assert.equal(heard, 3);
  stop();
  target.dispatchEvent(new Event(DOWNLOAD_PROMPT_EVENT));
  assert.equal(heard, 3);
});

test("a Desktop's file follows the Desktop switch, everything else the browser's", () => {
  assert.equal(downloadPromptKind({ target: "desktop" }), "desktop");
  assert.equal(downloadPromptKind({ target: "browser" }), "browser");
  assert.equal(downloadPromptKind({}), "browser");
});

test("a saved download prompts only under its own switch, with a safe type", () => {
  const on = { native: true, uploading: false };
  const browser = { name: "报告.pdf", state: "saved" };
  const desktop = { name: "deck.pptx", state: "saved", target: "desktop" };
  assert.equal(downloadPromptDecision(browser, { ...on, prompts: { browser: false, desktop: false } }), "skip");
  assert.equal(downloadPromptDecision(desktop, { ...on, prompts: { browser: false, desktop: false } }), "skip");
  assert.equal(downloadPromptDecision(browser, { ...on, prompts: { browser: true, desktop: false } }), "prompt");
  assert.equal(downloadPromptDecision(desktop, { ...on, prompts: { browser: true, desktop: false } }), "skip");
  assert.equal(downloadPromptDecision(desktop, { ...on, prompts: { browser: false, desktop: true } }), "prompt");
  assert.equal(downloadPromptDecision(browser, { ...on, prompts: { browser: false, desktop: true } }), "skip");
  const all = { ...on, prompts: { browser: true, desktop: true } };
  // Unsafe types and files another program wrote stay in the list.
  assert.equal(downloadPromptDecision({ ...browser, name: "setup.exe" }, all), "skip");
  assert.equal(downloadPromptDecision({ ...desktop, name: "invoice.pdf.EXE" }, all), "skip");
  assert.equal(downloadPromptDecision({ ...desktop, autoPrompt: false }, all), "skip");
  // Without the app's native bridge nothing opens Save As.
  assert.equal(downloadPromptDecision(browser, { ...all, native: false }), "skip");
  // An upload's chooser holds it; a download not saved yet is not decided.
  assert.equal(downloadPromptDecision(browser, { ...all, uploading: true }), "wait");
  for (const state of ["downloading", "saving", "failed", "canceled"])
    assert.equal(downloadPromptDecision({ ...browser, state, retryable: true }, all), null, state);
});

test("a saved file is in its own 下载 list only", () => {
  const instance = "b".repeat(24);
  const records = {
    browser: { id: "1", target: "browser" },
    legacy: { id: "2" },
    defaultDesktop: { id: "3", target: "desktop", desktop: "default" },
    instanceDesktop: { id: "4", target: "desktop", desktop: instance },
    desktopWithoutDesktop: { id: "5", target: "desktop" },
  };
  const listed = (desktop) => Object.entries(records).filter(([, record]) => savedDownloadListed(record, desktop)).map(([name]) => name);
  assert.deepEqual(listed(undefined), ["browser", "legacy"]);
  assert.deepEqual(listed("default"), ["defaultDesktop", "desktopWithoutDesktop"]);
  assert.deepEqual(listed(instance), ["instanceDesktop"]);
  assert.deepEqual(listed("c".repeat(24)), []);
});
