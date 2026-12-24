import assert from "node:assert/strict";
import test from "node:test";
import {
  addDesktopBeside,
  CLAUDE_DESKTOP_UPDATE_CONFIRM,
  canDeleteDesktop,
  claudeDesktopUpdateEventAction,
  desktopAlone,
  desktopClipboardState,
  desktopDialogTitles,
  desktopInstances,
  desktopMergeNoticeTarget,
  desktopLabel,
  desktopTitle,
  desktopToolbarStorageKey,
  fallbackDesktopInstance,
  flatDesktopTooltip,
  hasDefaultDesktop,
  isMultiDesktopMode,
  mergedDefaultInstance,
  readDesktopToolbarPinned,
  reconcileAccountDesktopPanes,
  saveDesktopToolbarPinned,
  soleDesktopInstance,
  visibleDesktopCount,
  workbenchClipboardEnabled,
  workbenchAudioEnabled,
  pasteActiveDesktopPane,
  removeDesktopPane,
} from "./account-desktop-state.mjs";
import { setMessages } from "./message-catalog.mjs";
import { MASKED_NAME, dialogTitle } from "./privacy-mask.mjs";

const instanceA = { id: "a".repeat(24), number: 1, label: "工作账号", running: true };
const instanceB = { id: "b".repeat(24), number: 2, label: "备用账号", running: true };
const defaultDesktop = { id: "default", label: "默认 Desktop", running: true };

test("default and independent Desktop split left/right from either entry without duplicating an instance", () => {
  assert.deepEqual(addDesktopBeside([], instanceA, defaultDesktop), [defaultDesktop, instanceA]);
  assert.deepEqual(addDesktopBeside([instanceA], defaultDesktop, defaultDesktop), [defaultDesktop, instanceA]);
  assert.deepEqual(addDesktopBeside([defaultDesktop, instanceA], instanceA, defaultDesktop), [defaultDesktop, instanceA]);
  assert.deepEqual(addDesktopBeside([defaultDesktop, instanceA], instanceB, defaultDesktop), [defaultDesktop, instanceB]);
  assert.deepEqual(addDesktopBeside([], instanceA, null), [instanceA]);
});

test("catalog refresh keeps the mixed split, drops a removed default, and merging accounts never shows the same guest twice", () => {
  const mixed = [defaultDesktop, instanceA];
  assert.deepEqual(reconcileAccountDesktopPanes(mixed, { instances: [defaultDesktop, instanceA] }), mixed);
  assert.deepEqual(reconcileAccountDesktopPanes(mixed, { instances: [instanceA] }), mixed);
  assert.deepEqual(reconcileAccountDesktopPanes(mixed, { instances: [instanceA], redirects: { default: instanceA.id } }), [instanceA]);
  assert.deepEqual(reconcileAccountDesktopPanes(mixed, { instances: [instanceA], default_removed: true }), [instanceA]);
  assert.deepEqual(reconcileAccountDesktopPanes(mixed, { instances: [defaultDesktop] }), [defaultDesktop]);
});

test("shared audio and microphone stay enabled while viewing numbered account desktops (#1290)", () => {
  const active = {
    running: true,
    ready: true,
    storageRecovery: false,
    environmentUpdateRequired: false,
    connectionError: "",
  };
  assert.equal(workbenchAudioEnabled(active), true);
  assert.equal(workbenchAudioEnabled({ ...active, accountDesktopShown: true }), true);
  assert.equal(workbenchAudioEnabled({ ...active, running: false }), false);
  // Starting: QEMU runs, the guest does not answer yet (12-10).
  assert.equal(workbenchAudioEnabled({ ...active, ready: false }), false);
  assert.equal(workbenchAudioEnabled({ ...active, storageRecovery: true }), false);
  assert.equal(workbenchAudioEnabled({ ...active, environmentUpdateRequired: true }), false);
  assert.equal(workbenchAudioEnabled({ ...active, connectionError: "连接中断" }), false);
});

test("Desktop title bars default to unpinned and remember pinning per instance", () => {
  const values = new Map();
  const storage = {
    getItem: (key) => (values.has(key) ? values.get(key) : null),
    setItem: (key, value) => values.set(key, String(value)),
    removeItem: (key) => values.delete(key),
  };
  const keyA = desktopToolbarStorageKey(instanceA.id);
  const keyB = desktopToolbarStorageKey(instanceB.id);
  assert.notEqual(keyA, keyB);
  assert.equal(readDesktopToolbarPinned(keyA, storage), false);

  saveDesktopToolbarPinned(keyA, true, storage);
  assert.equal(readDesktopToolbarPinned(keyA, storage), true);
  assert.equal(readDesktopToolbarPinned(keyB, storage), false);

  // Unpinning again forgets the instance instead of storing a default.
  saveDesktopToolbarPinned(keyA, false, storage);
  assert.equal(readDesktopToolbarPinned(keyA, storage), false);
  assert.equal(values.size, 0);

  // Remote viewers keep their own preference through the client storage scope.
  assert.equal(desktopToolbarStorageKey("x", (key) => `${key}:remote:host`), "cage.desktop-toolbar-pinned:x:remote:host");

  // Unavailable storage leaves the title bar unpinned and usable.
  const broken = { getItem() { throw new Error("denied"); }, setItem() { throw new Error("denied"); }, removeItem() { throw new Error("denied"); } };
  assert.equal(readDesktopToolbarPinned(keyA, broken), false);
  assert.doesNotThrow(() => saveDesktopToolbarPinned(keyA, true, broken));
  assert.equal(readDesktopToolbarPinned(keyA, null), false);
  assert.doesNotThrow(() => saveDesktopToolbarPinned(keyA, true, null));
});

test("the workbench's clipboard connection stands down while an isolated screen has its own", () => {
  const on = { ready: true, native: true, viewingAccountDesktop: false, viewingDesktopApp: false };
  assert.equal(workbenchClipboardEnabled(on), true);
  assert.equal(workbenchClipboardEnabled({ ...on, viewingAccountDesktop: true }), false);
  // A plugin desktop application's page connects its own, as a numbered Desktop does.
  assert.equal(workbenchClipboardEnabled({ ...on, viewingDesktopApp: true }), false);
  assert.equal(workbenchClipboardEnabled({ ...on, ready: false }), false);
  assert.equal(workbenchClipboardEnabled({ ...on, native: false }), false);
});

test("isolated desktop clipboard stays connected across window occlusion and pauses polling only", () => {
  const active = desktopClipboardState({
    ready: true,
    focused: true,
    visible: true,
    windowVisible: true,
    native: true,
  });
  assert.deepEqual(active, { connected: true, pollingVisible: true });

  // Switching to another full-screen/occluding macOS window must not tear down the clipboard socket.
  const occluded = desktopClipboardState({
    ready: true,
    focused: true,
    visible: true,
    windowVisible: false,
    native: true,
  });
  assert.deepEqual(occluded, { connected: true, pollingVisible: false });

  // Opening settings pauses polling while keeping the slot warm.
  const settingsOpen = desktopClipboardState({
    ready: true,
    focused: true,
    visible: false,
    windowVisible: true,
    native: true,
  });
  assert.deepEqual(settingsOpen, { connected: true, pollingVisible: false });

  // Losing pane focus or stopping the VM disconnects cleanly.
  assert.deepEqual(
    desktopClipboardState({ ready: true, focused: false, visible: true, windowVisible: true, native: true }),
    { connected: false, pollingVisible: false },
  );
  assert.deepEqual(
    desktopClipboardState({ ready: false, focused: true, visible: true, windowVisible: true, native: true }),
    { connected: false, pollingVisible: false },
  );
});

test("reconcileAccountDesktopPanes switches off retired default Desktop and emits merge notice once", () => {
  const catalog = {
    instances: [instanceA, instanceB],
    redirects: { default: instanceA.id },
  };
  assert.equal(desktopTitle(instanceA), "#01 工作账号");
  assert.deepEqual(mergedDefaultInstance(catalog), instanceA);
  assert.deepEqual(reconcileAccountDesktopPanes([], catalog, true), [instanceA]);
  assert.deepEqual(reconcileAccountDesktopPanes([], catalog, false), []);

  // Redirecting an account pane back to default clears account panes.
  assert.deepEqual(
    reconcileAccountDesktopPanes([instanceB], { instances: [instanceA], redirects: { [instanceB.id]: "default" } }, false),
    [],
  );

  // Merge notice fires only when default redirect changes to a new target.
  assert.deepEqual(desktopMergeNoticeTarget("", catalog), instanceA);
  assert.equal(desktopMergeNoticeTarget(instanceA.id, catalog), null);
});

test("instances nobody named are shown in the interface language, named ones as given", t => {
  t.after(() => setMessages({}));
  setMessages({ "默认 Desktop": "Default Desktop", "待登录 Desktop": "Desktop (not signed in)", "工作账号": "Work" });
  assert.equal(desktopLabel(defaultDesktop), "Default Desktop");
  assert.equal(desktopLabel({ id: "c".repeat(24), label: "待登录 Desktop" }), "Desktop (not signed in)");
  assert.equal(desktopTitle({ ...instanceA, label: "待登录 Desktop" }), "#01 Desktop (not signed in)");
  // A name the user gave is never translated, even when the catalog has it.
  assert.equal(desktopLabel(instanceA), "工作账号");
  setMessages({});
  assert.equal(desktopLabel(defaultDesktop), "默认 Desktop");
});

test("canDeleteDesktop allows deleting any instance including default only while more than one remains", () => {
  const defaultEntry = { id: "default", number: 0, label: "默认 Desktop", running: false };
  const stoppedA = { ...instanceA, running: false };

  // Unloaded or unsupported catalog cannot delete.
  assert.equal(hasDefaultDesktop(null), true);
  assert.equal(visibleDesktopCount(null), 1);
  assert.equal(canDeleteDesktop(null), false);
  assert.equal(canDeleteDesktop({ supported: false, instances: [defaultEntry, instanceA] }), false);

  // Sole remaining default desktop cannot be deleted.
  const onlyDefault = { supported: true, instances: [defaultEntry], redirects: {}, default_removed: false };
  assert.equal(visibleDesktopCount(onlyDefault), 1);
  assert.equal(canDeleteDesktop(onlyDefault), false);
  assert.equal(fallbackDesktopInstance(onlyDefault), null);

  // Default + another desktop: both can be deleted.
  const defaultAndOne = { supported: true, instances: [defaultEntry, instanceA], redirects: {}, default_removed: false };
  assert.equal(visibleDesktopCount(defaultAndOne), 2);
  assert.equal(canDeleteDesktop(defaultAndOne), true);

  // Even before default was ever launched (omitted from instances), default + another = 2 visible.
  const implicitDefaultAndOne = { supported: true, instances: [instanceA], redirects: {} };
  assert.equal(hasDefaultDesktop(implicitDefaultAndOne), true);
  assert.equal(visibleDesktopCount(implicitDefaultAndOne), 2);
  assert.equal(canDeleteDesktop(implicitDefaultAndOne), true);

  // Once default is removed and only one isolated desktop remains, it cannot be deleted.
  const onlyIsolated = { supported: true, instances: [stoppedA], redirects: {}, default_removed: true };
  assert.equal(hasDefaultDesktop(onlyIsolated), false);
  assert.equal(visibleDesktopCount(onlyIsolated), 1);
  assert.equal(canDeleteDesktop(onlyIsolated), false);
  assert.deepEqual(fallbackDesktopInstance(onlyIsolated), stoppedA);

  // With default removed and two isolated desktops, deletion is allowed and fallback prefers running.
  const twoIsolated = { supported: true, instances: [stoppedA, instanceB], redirects: {}, default_removed: true };
  assert.equal(visibleDesktopCount(twoIsolated), 2);
  assert.equal(canDeleteDesktop(twoIsolated), true);
  assert.deepEqual(fallbackDesktopInstance(twoIsolated), instanceB);

  // When default was merged into the sole remaining desktop, deletion is blocked.
  const mergedSole = { supported: true, instances: [instanceA], redirects: { default: instanceA.id } };
  assert.equal(hasDefaultDesktop(mergedSole), false);
  assert.equal(visibleDesktopCount(mergedSole), 1);
  assert.equal(canDeleteDesktop(mergedSole), false);
  assert.deepEqual(fallbackDesktopInstance(mergedSole), instanceA);
});

test("single desktop uses flat mode and switches to tree mode only with multiple instances", () => {
  const defaultEntry = { id: "default", number: 0, label: "默认 Desktop", running: false };
  const boundDefault = { id: "default", number: 2, label: "leexeo-max", running: true };
  const renamedDefault = { id: "default", number: 0, label: "主力桌面", running: false };

  // Unloaded, unsupported, or sole-instance catalogs stay flat.
  assert.equal(isMultiDesktopMode(null), false);
  assert.deepEqual(soleDesktopInstance(null), { id: "default", number: 0, label: "" });

  const onlyDefault = { supported: true, instances: [defaultEntry], redirects: {}, default_removed: false };
  assert.equal(isMultiDesktopMode(onlyDefault), false);
  assert.deepEqual(soleDesktopInstance(onlyDefault), defaultEntry);
  assert.equal(flatDesktopTooltip(defaultEntry), "Claude Desktop");
  assert.equal(flatDesktopTooltip({ id: "default", number: 0, label: "Default Desktop" }, "Default Desktop"), "Claude Desktop");

  const boundOnlyDefault = { supported: true, instances: [boundDefault], redirects: {}, default_removed: false };
  assert.equal(isMultiDesktopMode(boundOnlyDefault), false);
  assert.deepEqual(soleDesktopInstance(boundOnlyDefault), boundDefault);
  assert.equal(flatDesktopTooltip(boundDefault), "Claude Desktop · #02 leexeo-max");
  assert.equal(flatDesktopTooltip(renamedDefault), "Claude Desktop · 主力桌面");

  const mergedSole = { supported: true, instances: [instanceA], redirects: { default: instanceA.id }, default_removed: false };
  assert.equal(isMultiDesktopMode(mergedSole), false);
  assert.deepEqual(soleDesktopInstance(mergedSole), instanceA);
  assert.equal(flatDesktopTooltip(instanceA), "Claude Desktop · #01 工作账号");

  const removedDefaultSole = { supported: true, instances: [instanceB], redirects: {}, default_removed: true };
  assert.equal(isMultiDesktopMode(removedDefaultSole), false);
  assert.deepEqual(soleDesktopInstance(removedDefaultSole), instanceB);

  // Two or more instances use tree mode.
  const twoInstances = { supported: true, instances: [defaultEntry, instanceA], redirects: {}, default_removed: false };
  assert.equal(isMultiDesktopMode(twoInstances), true);
  assert.equal(soleDesktopInstance(twoInstances), null);

  const unsupportedMulti = { supported: false, instances: [defaultEntry, instanceA], redirects: {}, default_removed: false };
  assert.equal(isMultiDesktopMode(unsupportedMulti), false);
  assert.deepEqual(soleDesktopInstance(unsupportedMulti), defaultEntry);
});

test("claudeDesktopUpdateEventAction deduplicates prompts and respects active jobs", () => {
  assert.equal(CLAUDE_DESKTOP_UPDATE_CONFIRM.title, "更新 Claude Desktop？");
  assert.equal(claudeDesktopUpdateEventAction({ job: null, dialogOpen: false, prompting: false }), "prompt");
  assert.equal(claudeDesktopUpdateEventAction({ job: { running: false, kind: "claude-desktop-update" }, dialogOpen: false, prompting: false }), "prompt");
  assert.equal(claudeDesktopUpdateEventAction({ job: null, dialogOpen: true, prompting: false }), "ignore");
  assert.equal(claudeDesktopUpdateEventAction({ job: null, dialogOpen: false, prompting: true }), "ignore");
  assert.equal(claudeDesktopUpdateEventAction({ job: { running: true, kind: "claude-desktop-update" }, dialogOpen: false, prompting: false }), "ignore");
  assert.equal(claudeDesktopUpdateEventAction({ job: { running: true, kind: "claude-desktop-install" }, dialogOpen: false, prompting: false }), "ignore");
  assert.equal(claudeDesktopUpdateEventAction({ job: { running: true, kind: "environment-tools" }, dialogOpen: false, prompting: false }), "busy");
});

test("removeDesktopPane exits split from either pane and normalizes sole default back to []", () => {
  assert.deepEqual(removeDesktopPane([defaultDesktop, instanceA], "default"), [instanceA]);
  assert.deepEqual(removeDesktopPane([defaultDesktop, instanceA], instanceA.id), []);
  assert.deepEqual(removeDesktopPane([instanceA, instanceB], instanceA.id), [instanceB]);
  assert.deepEqual(removeDesktopPane([instanceA, instanceB], instanceB.id), [instanceA]);
  assert.deepEqual(removeDesktopPane([instanceA], instanceA.id), []);
});

test("pasteActiveDesktopPane reports unavailable focused pane without falling back to the other split pane", () => {
  const pasted = [];
  const defaultControl = { pasteText: (text) => { pasted.push(["default", text]); return true; } };
  const connectingA = { pasteText: () => false };
  const readyB = { pasteText: (text) => { pasted.push(["b", text]); return true; } };
  const controls = new Map([[instanceA.id, connectingA], [instanceB.id, readyB]]);

  let unavailable = 0;
  assert.equal(
    pasteActiveDesktopPane({
      activePaneID: instanceA.id,
      defaultControl,
      controls,
      text: "hello",
      onUnavailable: () => { unavailable++; },
    }),
    false,
  );
  assert.equal(unavailable, 1);
  assert.deepEqual(pasted, []);

  // Missing control entry (pane still mounting) also notifies instead of falling back.
  assert.equal(
    pasteActiveDesktopPane({
      activePaneID: "missing-pane",
      defaultControl,
      controls,
      text: "hello",
      onUnavailable: () => { unavailable++; },
    }),
    false,
  );
  assert.equal(unavailable, 2);
  assert.deepEqual(pasted, []);

  // Ready focused pane receives text without triggering unavailable notice.
  assert.equal(
    pasteActiveDesktopPane({
      activePaneID: "default",
      defaultControl,
      controls,
      text: "for-default",
      onUnavailable: () => { unavailable++; },
    }),
    true,
  );
  assert.equal(
    pasteActiveDesktopPane({
      activePaneID: instanceB.id,
      defaultControl,
      controls,
      text: "for-b",
      onUnavailable: () => { unavailable++; },
    }),
    true,
  );
  assert.equal(unavailable, 2);
  assert.deepEqual(pasted, [["default", "for-default"], ["b", "for-b"]]);
});

test("an account browser's own display is no Desktop instance (upstream b1b9c671)", () => {
  const defaultEntry = { id: "default", number: 0, label: "默认 Desktop", running: true };
  const browser = { id: "b".repeat(24), account_id: "b".repeat(24), number: 3, label: "", browser_profile: true, browser_standalone: true, running: true, browser_only: true };
  const catalog = { supported: true, instances: [defaultEntry, browser], redirects: {}, default_removed: false };
  assert.deepEqual(desktopInstances(catalog), [defaultEntry]);
  assert.equal(visibleDesktopCount(catalog), 1);
  assert.equal(isMultiDesktopMode(catalog), false);
  assert.equal(canDeleteDesktop(catalog), false);
  assert.deepEqual(soleDesktopInstance(catalog), defaultEntry);
  // Only a browser's display is left once the default Desktop is gone.
  const removed = { ...catalog, instances: [browser], default_removed: true };
  assert.equal(fallbackDesktopInstance(removed), null);
  // A Desktop opened on the browser's display shares it, and counts.
  const shared = { ...catalog, instances: [defaultEntry, { ...browser, browser_standalone: false }] };
  assert.equal(visibleDesktopCount(shared), 2);
});

test("only a running Desktop without its account's browser is shown by its page alone", () => {
  const entry = { id: "d".repeat(24), number: 4, label: "实验室", running: true };
  assert.equal(desktopAlone(entry), true);
  // Its account's browser opens on the same display and can cover it.
  assert.equal(desktopAlone({ ...entry, browser_profile: true }), false);
  assert.equal(desktopAlone({ ...entry, browser_profile: true, browser_running: true }), false);
  // The browser runs in its place, or nothing does: it has to start.
  assert.equal(desktopAlone({ ...entry, browser_profile: true, browser_only: true }), false);
  assert.equal(desktopAlone({ ...entry, running: false }), false);
  assert.equal(desktopAlone(undefined), false);
});

test("the sole Desktop's tooltip and the Desktop confirm titles follow the privacy mask, numbers kept", () => {
  const email = "lin@example.com";
  const bound = { id: "c".repeat(24), number: 3, label: email, email, running: true };
  assert.equal(flatDesktopTooltip(bound, "默认 Desktop", false), `Claude Desktop · #03 ${email}`);
  assert.equal(flatDesktopTooltip(bound, "默认 Desktop", true), `Claude Desktop · #03 ${MASKED_NAME}`);
  // A name the user gave stays.
  assert.equal(flatDesktopTooltip(instanceA, "默认 Desktop", true), "Claude Desktop · #01 工作账号");
  for (const template of ["关闭 {0}？", "删除 {0}？"]) {
    // Opened unmasked, then masked: the open dialog switches to privateTitle.
    const opened = desktopDialogTitles(template, bound, false);
    assert.ok(opened.title.includes(email));
    assert.ok(!dialogTitle(opened, true).includes(email));
    assert.equal(dialogTitle(opened, true), template.replace("{0}", `#03 ${MASKED_NAME}`));
    assert.equal(dialogTitle(opened, false), opened.title);
    // Opened masked: neither title names the email, unmasked later or not.
    const hidden = desktopDialogTitles(template, bound, true);
    for (const masked of [true, false]) assert.ok(!dialogTitle(hidden, masked).includes(email));
  }
});
