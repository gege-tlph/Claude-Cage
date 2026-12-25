import { accountName } from "./privacy-mask.mjs";
import { translate } from "./message-catalog.mjs";

// The controller names instances nobody named in Chinese; they are shown in
// the interface language. Names the user gave stay as they are.
const generatedLabels = new Set(["默认 Desktop", "待登录 Desktop", "普通终端"]);

// masked: the privacy mask (#836) hides a label that is an email.
export function desktopLabel(a, masked = false) {
  const label = accountName(a, masked);
  return generatedLabels.has(label) ? translate(label) : label;
}

export const desktopTitle = (a, masked = false) => {
  const label = desktopLabel(a, masked);
  // An account browser not yet signed in has its number only.
  return a.number ? [`#${String(a.number).padStart(2, "0")}`, label].filter(Boolean).join(" ") : label;
};

export function addDesktopBeside(panes, account, defaultEntry) {
  const current = panes.length ? panes : defaultEntry ? [defaultEntry] : [];
  if (current.some((pane) => pane.id === account.id)) return current;
  if (account.id === "default") return [account, ...current.slice(0, 1)];
  return current.length ? [current[0], account] : [account];
}

// removeDesktopPane takes one pane out of a split (upstream #1682). A
// default Desktop left on its own is no split: [] shows it the usual way.
export function removeDesktopPane(panes, id) {
  const next = panes.filter((pane) => pane.id !== id);
  if (next.length === 1 && next[0].id === "default") return [];
  return next;
}

// pasteActiveDesktopPane pastes into the focused pane only, never the other
// half of the split; onUnavailable when that pane cannot take it.
export function pasteActiveDesktopPane({ activePaneID, defaultControl, controls, text, onUnavailable }) {
  const target = activePaneID === "default" ? defaultControl : controls?.get(activePaneID);
  if (target?.pasteText(text)) return true;
  onUnavailable?.();
  return false;
}

export function hasDefaultDesktop(catalog) {
  if (!catalog) return true;
  return !catalog.default_removed && !catalog.redirects?.default;
}

// desktopInstances: the Desktop instances of the catalog, without the
// displays that run an account's browser only (browser_standalone, upstream
// b1b9c671): those are no Desktop until one is opened on them.
export function desktopInstances(catalog) {
  return (catalog?.instances ?? catalog?.accounts ?? []).filter((item) => !item.browser_standalone);
}

// desktopAlone: the Desktop runs and is all its display has, so showing its
// page shows it. An account's browser opens on the display of its Desktop,
// and either window fills it: then opening Desktop brings it to the front.
export const desktopAlone = (a) => Boolean(a?.running && !a.browser_profile && !a.browser_only);

export function visibleDesktopCount(catalog) {
  const instances = desktopInstances(catalog);
  const others = instances.filter((item) => item.id !== "default");
  return (hasDefaultDesktop(catalog) ? 1 : 0) + others.length;
}

export function canDeleteDesktop(catalog) {
  return Boolean(catalog?.supported) && visibleDesktopCount(catalog) > 1;
}

export function isMultiDesktopMode(catalog) {
  return Boolean(catalog?.supported) && visibleDesktopCount(catalog) > 1;
}

export function soleDesktopInstance(catalog) {
  if (isMultiDesktopMode(catalog)) return null;
  const instances = desktopInstances(catalog);
  if (hasDefaultDesktop(catalog)) {
    return instances.find((item) => item.id === "default") || { id: "default", number: 0, label: "" };
  }
  return instances.find((item) => item.id !== "default") || null;
}

export function flatDesktopTooltip(instance, defaultLabel = "默认 Desktop", masked = false) {
  if (!instance) return "Claude Desktop";
  const label = (instance.label || "").trim();
  const hasDetail = Boolean(instance.number > 0 || (label && label !== defaultLabel && label !== "默认 Desktop"));
  return hasDetail ? `Claude Desktop · ${desktopTitle(instance, masked)}` : "Claude Desktop";
}

// The title of a confirm dialog naming a Desktop (template "关闭 {0}？"),
// with privateTitle for the privacy mask (dialogTitle in privacy-mask.mjs).
export const desktopDialogTitles = (template, a, masked = false) => ({
  title: translate(template, desktopTitle(a, masked)),
  privateTitle: translate(template, desktopTitle(a, true)),
});

export function mergedDefaultInstance(catalog) {
  const target = catalog?.redirects?.default;
  if (!target || !Array.isArray(catalog?.instances)) return null;
  return catalog.instances.find((item) => item.id === target) || null;
}

export function fallbackDesktopInstance(catalog) {
  const merged = mergedDefaultInstance(catalog);
  if (merged) return merged;
  if (!catalog?.default_removed || !Array.isArray(catalog?.instances)) return null;
  const others = desktopInstances(catalog).filter((item) => item.id !== "default");
  return others.find((item) => item.running) || others[0] || null;
}

// keeps(id): a window being opened that the catalog does not have yet stays.
export function reconcileAccountDesktopPanes(oldPanes, catalog, viewingDefault = false, keeps = () => false) {
  if (!catalog?.instances) return oldPanes;
  if (!oldPanes.length) {
    if (!viewingDefault) return oldPanes;
    const merged = mergedDefaultInstance(catalog);
    return merged && merged.id !== "default" ? [merged] : oldPanes;
  }
  if (oldPanes.length === 1 && catalog.redirects?.[oldPanes[0].id] === "default") return [];
  const seen = new Set();
  const updated = [];
  for (const pane of oldPanes) {
    const id = catalog.redirects?.[pane.id] || pane.id;
    // A removed default Desktop leaves the split (upstream #1585).
    if (id === "default" && !hasDefaultDesktop(catalog)) continue;
    const item = catalog.instances.find((a) => a.id === id) || (pane.id === id && (id === "default" || keeps(id)) ? pane : null);
    if (!item || seen.has(id)) continue;
    seen.add(id);
    updated.push(item);
  }
  return updated;
}

// The workbench holds one clipboard connection to the guest at a time: a new
// one ends the one before it. A numbered Desktop in front and a plugin desktop
// application's page each connect their own, so the workbench's own connection
// stands down while either shows. Left open, the two end each other in turn,
// and each new connection sends the whole clipboard to the guest again.
export function workbenchClipboardEnabled({ ready, native, viewingAccountDesktop, viewingDesktopApp }) {
  return Boolean(ready && native && !viewingAccountDesktop && !viewingDesktopApp);
}

export function desktopClipboardState({ ready, focused, visible, windowVisible, native }) {
  const connected = Boolean(ready && focused && native);
  return {
    connected,
    pollingVisible: Boolean(connected && visible && windowVisible),
  };
}

// Guest PulseAudio mixes playback and captures microphone input across the
// whole environment (default Desktop, numbered account Desktops, account
// browsers, and plugin desktop apps), so viewing an isolated Desktop pane
// keeps the workbench speaker and microphone bridges active (#1290).
// vm_running is true as soon as QEMU starts, a minute before the guest
// answers SSH: connecting then failed four times and gave up with an error
// toast while the environment was still starting (12-10). Wait for ready.
export function workbenchAudioEnabled({
  running,
  ready,
  storageRecovery,
  environmentUpdateRequired,
  connectionError,
}) {
  return Boolean(
    running && ready && !storageRecovery && !environmentUpdateRequired && !connectionError,
  );
}


export const CLAUDE_DESKTOP_UPDATE_CONFIRM = {
  title: "更新 Claude Desktop？",
  body: "Claude Desktop 将关闭并更新，完成后自动重新打开，请确认应用内的工作已保存。",
  confirm: "更新应用",
};

export function claudeDesktopUpdateEventAction({ job, dialogOpen, prompting }) {
  if (prompting || dialogOpen) return "ignore";
  if (job?.running) {
    if (job.kind === "claude-desktop-update" || job.kind === "claude-desktop-repair" || job.kind === "claude-desktop-install") {
      return "ignore";
    }
    return "busy";
  }
  return "prompt";
}

// Each Desktop pane's title bar hides until the pointer rests at the pane's
// top, unless it is pinned (方案 1; it replaced #1529's collapse,
// whose stored choice is not carried over). Pinning is a per-instance viewer
// preference: unpinned unless this client stored "pinned" for the id.
const desktopToolbarPrefix = "cage.desktop-toolbar-pinned:";
export const desktopToolbarStorageKey = (id, scope = (key) => key) => scope(desktopToolbarPrefix + id);

export function readDesktopToolbarPinned(key, storage) {
  try {
    return (storage ?? globalThis.localStorage)?.getItem(key) === "1";
  } catch {
    return false;
  }
}

export function saveDesktopToolbarPinned(key, pinned, storage) {
  try {
    const target = storage ?? globalThis.localStorage;
    if (pinned) target?.setItem(key, "1");
    else target?.removeItem(key);
  } catch { /* The title bar stays usable without storage; it just is not remembered. */ }
}

export function desktopMergeNoticeTarget(previousRedirect, catalog) {
  const nextRedirect = catalog?.redirects?.default || "";
  if (!nextRedirect || nextRedirect === previousRedirect) return null;
  return mergedDefaultInstance(catalog);
}
