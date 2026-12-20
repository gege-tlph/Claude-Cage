export function readLocal(key, fallback) {
  try {
    return JSON.parse(localStorage.getItem(key)) ?? fallback;
  } catch {
    return fallback;
  }
}

// orderedTabs: pinned first, then the saved order; a tab without a place
// goes last, unless a page opened it (opener, from a link or window.open):
// then it goes right after that page and the tabs it opened before, as
// Chrome places them. main.jsx saves that place the first time it shows, so
// the tab stays there once its opener closes.
export function orderedTabs(tabs, saved) {
  const order = saved.order || [];
  const sorted = [...tabs].sort((a, b) => {
    const pinned =
      Number(Boolean(saved[b.id]?.pinned)) -
      Number(Boolean(saved[a.id]?.pinned));
    if (pinned) return pinned;
    const index = (id) =>
      order.includes(id) ? order.indexOf(id) : order.length;
    return index(a.id) - index(b.id);
  });
  const ids = new Set(tabs.map((tab) => tab.id));
  const opened = (tab) => tab.opener && tab.opener !== tab.id && ids.has(tab.opener) &&
    !order.includes(tab.id) && !saved[tab.id]?.pinned;
  const placed = sorted.filter((tab) => !opened(tab));
  for (const tab of sorted.filter(opened)) {
    let at = placed.findIndex((item) => item.id === tab.opener);
    if (at < 0) {
      placed.push(tab);
      continue;
    }
    while (at + 1 < placed.length && placed[at + 1].opener === tab.opener) at++;
    placed.splice(at + 1, 0, tab);
  }
  return placed;
}

// unplacedOpened: whether a tab a page opened shows without a saved place.
export function unplacedOpened(tabs, saved) {
  const order = saved.order || [];
  return tabs.some((tab) => tab.opener && !order.includes(tab.id));
}

export function moveItem(items, from, to, after) {
  const source = items.indexOf(from);
  const target = items.indexOf(to);
  if (source < 0 || target < 0 || source === target) return items;
  const position = target - Number(source < target) + Number(after);
  if (position === source) return items;
  const order = [...items];
  order.splice(source, 1);
  order.splice(position, 0, from);
  return order;
}

export function dropAfter(row, clientY) {
  const { top, height } = row.getBoundingClientRect();
  return clientY > top + height / 2;
}

// A remote Cage lite before 0.2.9 mounts under /run/cage-client-projects.
const clientMount = /^\/run\/(?:cage-)?client-projects\/[0-9a-f]{32}$/;
const folderName = (path) => path?.split(/[\\/]/).filter(Boolean).at(-1);

export function isClientProjectPath(path) {
  return clientMount.test(path || "");
}

export function orderedProjects(projects = [], projectOrder = [], pinnedProjects = []) {
  const pinned = new Set(pinnedProjects || []);
  const ranks = new Map((projectOrder || []).map((path, index) => [path, index]));
  const rank = (path) => ranks.get(path) ?? ranks.size;
  return [...projects].sort((a, b) => {
    const pinDiff = Number(pinned.has(b)) - Number(pinned.has(a));
    if (pinDiff) return pinDiff;
    return rank(a) - rank(b);
  });
}

export function togglePinnedProject(pinnedProjects = [], path) {
  const current = Array.isArray(pinnedProjects) ? pinnedProjects : [];
  if (!path) return current;
  return current.includes(path)
    ? current.filter((item) => item !== path)
    : [...current, path];
}

// Sidebar-only project markers. Stored values are matched against these fixed
// ids and never used as CSS, HTML or paths; anything else means "default".
export const PROJECT_COLORS = ["blue", "green", "yellow", "red", "purple"];
export const PROJECT_ICONS = ["code", "star", "book", "spark"];

export function projectAppearance(saved, path) {
  const entry = saved && typeof saved === "object" && Object.hasOwn(saved, path) ? saved[path] : null;
  return {
    color: PROJECT_COLORS.includes(entry?.color) ? entry.color : "",
    icon: PROJECT_ICONS.includes(entry?.icon) ? entry.icon : "",
  };
}

export function setProjectAppearance(saved, path, { color = "", icon = "" } = {}) {
  const next = saved && typeof saved === "object" && !Array.isArray(saved) ? { ...saved } : {};
  if (typeof path !== "string" || !path || path === "__proto__") return next;
  const value = projectAppearance({ [path]: { color, icon } }, path);
  if (!value.color && !value.icon) delete next[path];
  else next[path] = Object.fromEntries(Object.entries(value).filter(([, item]) => item));
  return next;
}

function appearanceJSON(raw) {
  try { return JSON.parse(raw); }
  catch { return null; }
}

export function readProjectAppearances(key, storage = globalThis.localStorage) {
  const legacy = appearanceJSON(storage.getItem(key));
  const result = legacy && typeof legacy === "object" && !Array.isArray(legacy) ? legacy : {};
  const prefix = key + "/";
  for (let i = 0; i < storage.length; i++) {
    const entryKey = storage.key(i);
    if (!entryKey?.startsWith(prefix)) continue;
    const pair = appearanceJSON(entryKey.slice(prefix.length));
    if (!Array.isArray(pair) || pair.length !== 2) continue;
    const [scope, path] = pair;
    if (typeof scope !== "string" || scope === "__proto__" || typeof path !== "string") continue;
    const value = appearanceJSON(storage.getItem(entryKey));
    result[scope] = setProjectAppearance(result[scope], path, value || {});
  }
  return result;
}

// Separate storage entries let independent windows save different projects
// without replacing each other's edits. The old scope map stays readable.
export function persistProjectAppearance(key, scope, path, value, storage = globalThis.localStorage) {
  if (typeof scope !== "string" || !scope || scope === "__proto__" ||
      typeof path !== "string" || !path || path === "__proto__") return;
  const entryKey = key + "/" + JSON.stringify([scope, path]);
  const entry = setProjectAppearance({}, path, value)[path];
  if (entry) {
    storage.setItem(entryKey, JSON.stringify(entry));
  } else {
    const legacy = appearanceJSON(storage.getItem(key));
    // A reset must also override any color or icon saved in the old map.
    if (Object.hasOwn(legacy?.[scope] || {}, path)) storage.setItem(entryKey, "null");
    else storage.removeItem(entryKey);
  }
}

// /projects/save already connects every folder; opening after a sidebar edit
// would only switch the active project away from the user's current work.
export function projectSaveOpens(mode, editing) {
  return !(mode === "edit" && editing);
}

export function rememberClientProjectName(share) {
  if (!clientMount.test(share.guest_path)) return;
  try { sessionStorage.setItem(share.guest_path, folderName(share.path)); }
  catch { /* The mount is usable without browser storage. */ }
}

export function projectGroups(status) {
  return status?.project_groups || (status?.projects || []).map(path => ({ workspace: path, name: projectName(path), folders: [path] }));
}

export function projectName(path, groups = [], fallback = "新项目") {
  if (clientMount.test(path)) {
    try { return sessionStorage.getItem(path) || "本机共享项目"; }
    catch { return "本机共享项目"; }
  }
  const group = groups.find(item => item.workspace === path || item.folders.includes(path));
  if (group?.name) return group.name;
  return folderName(path) || fallback;
}

export function tabName(tab, saved, project, localize = value => value) {
  const name = saved[tab.id]?.title || (tab.kind === "editor"
    ? `${localize("文件")} · ${tab.workspace ? localize(projectName(tab.workspace)) : project}`
    : tab.title) || localize("新标签页");
  return tab.incognito ? `${localize("无痕")} · ${name}` : name;
}

// The focused tab and its neighbour retain their screen positions on focus changes.
export function focusTab(layout, id) {
  if (layout.active === id) return layout;
  if (!id) return { active: "" };
  if (layout.other === id)
    return { active: id, other: layout.active, side: layout.side === "left" ? "right" : "left" };
  if (layout.other && id.startsWith("terminal:") !== layout.active.startsWith("terminal:") &&
      id.startsWith("terminal:") === layout.other.startsWith("terminal:"))
    return { ...focusTab(layout, layout.other), active: id };
  return { ...layout, active: id };
}

// Where a dragged tab goes on a terminal pane. The middle of
// the pane changes nothing: the side already shown stays, and with none shown
// there is none. Elsewhere the nearest edge wins, but the side shown stays
// until another edge is nearer by a clear margin, so the hint does not
// flicker where two edges' areas meet. across/down: 0..1 within the pane.
export const DROP_MIDDLE = 0.2;
export const DROP_MARGIN = 0.08;
export function paneDropSide(across, down, shown = null) {
  if (Math.abs(across - 0.5) < DROP_MIDDLE && Math.abs(down - 0.5) < DROP_MIDDLE) return shown;
  const distance = { left: across, right: 1 - across, top: down, bottom: 1 - down };
  const nearest = Object.keys(distance).reduce((a, b) => distance[b] < distance[a] ? b : a);
  return shown in distance && distance[shown] - distance[nearest] < DROP_MARGIN ? shown : nearest;
}

// Left or right half of the workbench; near the line between them the side
// shown stays, and with none shown there is none. line: 0..1 across.
export function halfDropSide(across, line = 0.5, shown = null) {
  if (Math.abs(across - line) < DROP_MARGIN) return shown === "left" || shown === "right" ? shown : null;
  return across < line ? "left" : "right";
}

// shown: the tab ids on screen now. The other half is one of them, never a
// tab the screen does not show: dragging the only terminal beside itself
// pulled the hidden browser tab in.
export function splitTab(layout, shown, id, side) {
  const opposite = layout.side === side ? layout.other : layout.active;
  const other = [opposite, layout.other, layout.active, ...shown]
    .find(candidate => candidate && candidate !== id && shown.includes(candidate));
  return other ? { active: id, other, side } : layout;
}

export function sameState(a, b) {
  if (Object.is(a, b)) return true;
  if (!a || !b || typeof a !== "object" || typeof b !== "object") return false;
  if (Array.isArray(a) || Array.isArray(b)) {
    if (!Array.isArray(a) || !Array.isArray(b) || a.length !== b.length) return false;
    for (let i = 0; i < a.length; i++) if (!sameState(a[i], b[i])) return false;
    return true;
  }
  const keysA = Object.keys(a);
  const keysB = Object.keys(b);
  if (keysA.length !== keysB.length) return false;
  for (const key of keysA) {
    if (!Object.prototype.hasOwnProperty.call(b, key) || !sameState(a[key], b[key])) return false;
  }
  return true;
}

export function mergeTabs(previous, incoming) {
  const map = new Map(incoming.map((item) => [item.id, item]));
  const seen = new Set();
  const next = [];
  let changed = false;
  for (const item of previous) {
    const updated = map.get(item.id);
    if (!updated) {
      changed = true;
      continue;
    }
    seen.add(item.id);
    if (sameState(item, updated)) next.push(item);
    else {
      changed = true;
      next.push(updated);
    }
  }
  for (const item of incoming) {
    if (!seen.has(item.id)) {
      changed = true;
      next.push(item);
    }
  }
  return changed ? next : previous;
}

// Older controllers can finish activating a download popup after closing
// it. Keep the live page and accept the download update without stealing focus.
export function liveBrowserSnapshot(snapshot, previousActive) {
  if (!snapshot.active || snapshot.tabs.some(tab => tab.id === snapshot.active)) return snapshot;
  const previous = snapshot.tabs.find(tab => tab.id === previousActive);
  return { ...snapshot, active: previous?.id || snapshot.tabs[0]?.id || "", focus: false };
}

// How long after the browser answered a page choice its states may still name
// the page before it; the state that confirms the choice normally ends it.
export const TAB_CHOICE_SETTLE = 2000;

// Whether a browser state is older than choice, the page chosen last in this
// window ({ id, until }): it names another page that the window already knew.
// A page that just opened or asks for focus, and the loss of the chosen page,
// are news and are followed.
export function precedesTabChoice(snapshot, choice, known, now = Date.now()) {
  return Boolean(choice && snapshot.active && snapshot.active !== choice.id && !snapshot.focus &&
    now <= choice.until && known.has(snapshot.active) && snapshot.tabs.some(tab => tab.id === choice.id));
}

export function mergeBrowserTabs(previous, browserTabs) {
  const map = new Map(browserTabs.map((item) => [item.id, item]));
  const seen = new Set();
  const next = [];
  let changed = false;
  for (const item of previous) {
    if (item.kind === "terminal") {
      seen.add(item.id);
      next.push(item);
      continue;
    }
    const updated = map.get(item.id);
    if (!updated) {
      changed = true;
      continue;
    }
    seen.add(item.id);
    if (sameState(item, updated)) next.push(item);
    else {
      changed = true;
      next.push(updated);
    }
  }
  for (const item of browserTabs) {
    if (!seen.has(item.id)) {
      changed = true;
      next.push(item);
    }
  }
  return changed ? next : previous;
}

export function shouldShowBrowserError({
  browserError,
  browserVisible,
  managementPage,
  running,
  connectionError,
}) {
  return Boolean(
    browserError && browserVisible && !managementPage && running && !connectionError,
  );
}

// The browser tab menu's batch rows: 其他, and the tabs before or after this
// one (左侧/右侧; 上方/下方 when the tabs stand in a column). Pinned tabs are
// never closed by them, nor the tab the menu is on; a row with nothing to
// close stays, greyed. [key, label, tabs to close].
export function batchCloseRows(tabs, tab, saved, vertical = false) {
  const at = tabs.findIndex(item => item.id === tab.id);
  const open = (list) => list.filter(item => item.id !== tab.id && !saved?.[item.id]?.pinned);
  return [
    ["others", "关闭其他标签", open(tabs)],
    vertical ? ["above", "关闭上方标签", at < 0 ? [] : open(tabs.slice(0, at))]
      : ["before", "关闭左侧标签", at < 0 ? [] : open(tabs.slice(0, at))],
    vertical ? ["below", "关闭下方标签", at < 0 ? [] : open(tabs.slice(at + 1))]
      : ["after", "关闭右侧标签", at < 0 ? [] : open(tabs.slice(at + 1))],
  ];
}
