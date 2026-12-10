import { accountName } from "./privacy-mask.mjs";
import { translate } from "./message-catalog.mjs";

// The controller names instances nobody named in Chinese; they are shown in
// the interface language. Names the user gave stay as they are.
const generatedLabels = new Set(["默认 Desktop", "待登录 Desktop"]);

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

export function visibleDesktopCount(catalog) {
  const instances = catalog?.instances ?? catalog?.accounts ?? [];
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
  const instances = catalog?.instances ?? catalog?.accounts ?? [];
  if (hasDefaultDesktop(catalog)) {
    return instances.find((item) => item.id === "default") || { id: "default", number: 0, label: "" };
  }
  return instances.find((item) => item.id !== "default") || null;
}

export function flatDesktopTooltip(instance, defaultLabel = "默认 Desktop") {
  if (!instance) return "Claude Desktop";
  const label = (instance.label || "").trim();
  const hasDetail = Boolean(instance.number > 0 || (label && label !== defaultLabel && label !== "默认 Desktop"));
  return hasDetail ? `Claude Desktop · ${desktopTitle(instance)}` : "Claude Desktop";
}

export function mergedDefaultInstance(catalog) {
  const target = catalog?.redirects?.default;
  if (!target || !Array.isArray(catalog?.instances)) return null;
  return catalog.instances.find((item) => item.id === target) || null;
}

export function fallbackDesktopInstance(catalog) {
  const merged = mergedDefaultInstance(catalog);
  if (merged) return merged;
  if (!catalog?.default_removed || !Array.isArray(catalog?.instances)) return null;
  const others = catalog.instances.filter((item) => item.id !== "default");
  return others.find((item) => item.running) || others[0] || null;
}

export function reconcileAccountDesktopPanes(oldPanes, catalog, viewingDefault = false) {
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
    const item = catalog.instances.find((a) => a.id === id) || (pane.id === id && id === "default" ? pane : null);
    if (!item || seen.has(id)) continue;
    seen.add(id);
    updated.push(item);
  }
  return updated;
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
  body: "请先保存应用内的工作。更新会关闭 Claude Desktop，从官方软件源安装可用版本，再重新打开；登录资料继续保留。",
  confirm: "更新应用",
};

export function claudeDesktopUpdateEventAction({ job, dialogOpen, prompting }) {
  if (prompting || dialogOpen) return "ignore";
  if (job?.running) {
    if (job.kind === "claude-desktop-update" || job.kind === "claude-desktop-install") {
      return "ignore";
    }
    return "busy";
  }
  return "prompt";
}

// #1529: a numbered Desktop pane's account toolbar can be collapsed to give
// the remote display its height. The choice is a per-instance viewer
// preference: expanded unless this client stored "collapsed" for the id.
const desktopToolbarPrefix = "cage.desktop-toolbar-collapsed:";
export const desktopToolbarStorageKey = (id, scope = (key) => key) => scope(desktopToolbarPrefix + id);

export function readDesktopToolbarCollapsed(key, storage) {
  try {
    return (storage ?? globalThis.localStorage)?.getItem(key) === "1";
  } catch {
    return false;
  }
}

export function saveDesktopToolbarCollapsed(key, collapsed, storage) {
  try {
    const target = storage ?? globalThis.localStorage;
    if (collapsed) target?.setItem(key, "1");
    else target?.removeItem(key);
  } catch { /* The toolbar stays usable without storage; it just is not remembered. */ }
}

export function desktopMergeNoticeTarget(previousRedirect, catalog) {
  const nextRedirect = catalog?.redirects?.default || "";
  if (!nextRedirect || nextRedirect === previousRedirect) return null;
  return mergedDefaultInstance(catalog);
}
