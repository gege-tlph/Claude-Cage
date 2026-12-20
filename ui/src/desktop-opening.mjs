// Opening an account's browser or a numbered Desktop. Its page shows at once,
// waiting under the veil; the picture or the failure then takes the same
// place. This is the record of the windows being opened and of those that did
// not open, by their display's id, and what a window's page and row show of
// it. Pure, so it can be tested without React; account-desktops.jsx uses it.

// An opening: { attempt, kind: "browser" | "desktop", phase: "opening" |
// "failed", account, failure, work, back }. work sends the request that opens
// it, again for 重新打开; null where it cannot be sent twice. back is where the
// user was before it opened: { home, desktopOpen, managementPage, panes }.
// crash: the window had opened and ended by itself, and the run that was it
// (window-failure.mjs withCrashes).

// A window whose display is not known yet (a new Desktop, an account's first
// browser) has an id of the workbench's until the controller names it.
const PROVISIONAL = "opening-";
export const provisionalID = (number) => PROVISIONAL + number;
export const isProvisional = (id) => String(id || "").startsWith(PROVISIONAL);

let attempts = 0;

// beginOpening: the window id is being opened, also once more after a failure.
// It then keeps the page the user first came from.
export function beginOpening(openings, id, { kind, account, back = null, work = null }) {
  const previous = openings[id];
  return { ...openings, [id]: { attempt: ++attempts, kind, phase: "opening", account, failure: null, work, back: previous?.back || back } };
}

// The attempt an opening is at: what ends later than a newer one, or than the
// environment, changes nothing.
export const openingAttempt = (openings, id) => openings[id]?.attempt || 0;
const current = (openings, id, attempt) => Boolean(openings[id]) && (!attempt || openings[id].attempt === attempt);

export function failOpening(openings, id, failure, attempt = 0) {
  if (!current(openings, id, attempt)) return openings;
  return { ...openings, [id]: { ...openings[id], phase: "failed", failure } };
}

export function endOpening(openings, id, attempt = 0) {
  if (!current(openings, id, attempt)) return openings;
  const { [id]: _, ...rest } = openings;
  return rest;
}

// moveOpening: the controller named the display of the window from.
export function moveOpening(openings, from, account) {
  if (!openings[from] || from === account.id) return openings;
  const { [from]: opening, ...rest } = openings;
  return { ...rest, [account.id]: { ...opening, account } };
}

export const anyOpening = (openings) => Object.values(openings).some((item) => item.phase === "opening");

// isAccountBrowser: the window is an account's browser, listed under 浏览器: an
// account's display running its browser only (upstream 3fef1ebc), or that
// browser being opened. Stopped, or once its Desktop starts, the display is a
// Desktop. One of the browser alone (browser_standalone, upstream b1b9c671) is
// never a Desktop: stopped, it has no row.
export function isAccountBrowser(a, opening = null) {
  if (!a || a.id === "default") return false;
  const runsBrowser = Boolean(a.running && (a.browser_only || a.browser_standalone));
  if (opening && (opening.phase === "opening" || !a.running)) return opening.kind === "browser" && (runsBrowser || !a.running);
  return runsBrowser;
}

// windowState is what a window's page shows. screen: its picture. waiting: the
// veil while it opens. failed: the veil with the failure's card. stopped: 未启动
// and 打开. card: the failure over a picture that still runs, at the top of the
// page. A Desktop started on a display that runs the browser only takes the
// browser's place: its page waits from the start.
export function windowState(a, opening = null, environment = true) {
  const running = Boolean(a?.running) && environment;
  const waits = opening?.phase === "opening" && (!running || opening.kind === "desktop" && Boolean(a.browser_only));
  const failed = opening?.phase === "failed";
  return {
    show: waits ? "waiting" : running ? "screen" : failed ? "failed" : "stopped",
    card: failed && running,
    // Which window 未启动 and 打开 are about.
    browser: opening ? opening.kind === "browser" : Boolean(a?.browser_standalone),
  };
}

// catalogWithOpenings adds the windows being opened that the catalog does not
// have yet, and shows a browser's own display as a Desktop while one is opened
// on it, so each has its row.
export function catalogWithOpenings(catalog, openings) {
  const ids = Object.keys(openings);
  if (!ids.length || !Array.isArray(catalog?.instances)) return catalog;
  const known = new Set(catalog.instances.map((item) => item.id));
  const asDesktop = (item) => item.browser_standalone && openings[item.id]?.kind === "desktop" && (openings[item.id].phase === "opening" || !item.running);
  return { ...catalog, instances: [
    ...catalog.instances.map((item) => asDesktop(item) ? { ...item, browser_standalone: false } : item),
    ...ids.filter((id) => !known.has(id)).map((id) => ({ ...openings[id].account, id, running: false, browser_standalone: openings[id].kind === "browser" })),
  ] };
}

// keptPanes: the panes of windows the catalog does not have yet stay.
export const keepsPane = (openings) => (id) => Boolean(openings[id]);

// panesAfterClose: 关闭 on a browser that did not open puts back what its page
// had before it; one that is not shown changes nothing.
export function panesAfterClose(panes, id, back, openings = {}) {
  if (!panes.some((pane) => pane.id === id)) return panes;
  return (back?.panes || []).filter((pane) => !isProvisional(pane.id) || openings[pane.id]);
}

// catalogWindow is the catalog's display of an account a failure names: by its
// number, or the plain terminals' browser, which has none without a card.
export function catalogWindow(catalog, account, kind = "browser") {
  if (!account) return undefined;
  const instances = (catalog?.instances || []).filter((item) => item.id !== "default" && (kind === "desktop" ? !item.browser_standalone : item.browser_profile));
  return account.number
    ? instances.find((item) => item.number === account.number && (!item.terminal_browser || !instances.some((other) => other !== item && other.number === account.number)))
    : instances.find((item) => item.terminal_browser && !item.number);
}
