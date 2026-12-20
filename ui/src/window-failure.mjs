import { desktopTitle } from "./account-desktop-state.mjs";
import { runFailure, runID } from "./app-page-failure.mjs";
import { translate } from "./message-catalog.mjs";

// An account browser, its sign-in page or a numbered Desktop that did not
// open: its own page shows why in a FailureCard (desktop-opening.mjs). The
// controller names it in three parts (internal/workbench account_browser.go,
// account_desktop_failure.go); an error without them, as when the controller
// is out of reach, is quoted.
const BROWSER = "打开账号浏览器失败";
const RESUME = "返回授权页失败";
const DESKTOP = "打开 Claude Desktop 失败";
// One that had opened and ended by itself (runFailure's words).
const BROWSER_EXIT = "账号浏览器意外退出";
const BROWSER_MEMORY = "账号浏览器已被系统关闭";
const DESKTOP_EXIT = "Claude Desktop 意外退出";
const DESKTOP_MEMORY = "Claude Desktop 已被系统关闭";
// The tool that opens it again (failure-card.jsx).
const REOPEN = { browser: "reopen-browser", desktop: "reopen-instance" };

// isBrowserFailure: error is one of an action that opens an account browser on
// its way, such as a terminal whose account signs in first.
export const isBrowserFailure = (error) => [BROWSER, RESUME].includes(error?.failure?.lead);

// isReopen: the tool opens a window again.
export const isReopen = (name) => Object.values(REOPEN).includes(name);

// windowFailure is the card's failure for a window of kind "browser" or
// "desktop". retry: it can be opened again, as a 重新打开 button, first where
// the suggestion says so. account: whose window it is, for an error that does
// not say.
export function windowFailure(error, kind, retry = false, account = null) {
  const label = account && (account.label || account.email);
  const failure = error?.failure?.lead ? error.failure : {
    level: "error", lead: kind === "desktop" ? DESKTOP : BROWSER, reason: "原因未识别", raw: error?.message || "",
    next: "重新打开；仍失败时导出诊断包", tools: ["diagnostics", "log"],
    ...(label || account?.number ? { account: { number: account.number, label } } : {}),
  };
  if (!retry) return failure;
  const tools = failure.tools || [];
  const at = failure.next?.startsWith("重新打开") ? 0 : 1;
  return { ...failure, tools: [...tools.slice(0, at), REOPEN[kind] || REOPEN.browser, ...tools.slice(at)] };
}

// crashFailure is the card's failure for the window of account that ended by
// itself (the catalog's crash, internal/workbench desktop_registry.go).
function crashFailure(account) {
  const { crash } = account;
  const tools = { start: crash.browser ? REOPEN.browser : REOPEN.desktop, repair: "log" };
  const failure = runFailure(crash, "", tools);
  const memory = crash.failure_reason === "oom-kill";
  const label = account.label || account.email;
  return {
    ...failure,
    lead: crash.browser ? (memory ? BROWSER_MEMORY : BROWSER_EXIT) : memory ? DESKTOP_MEMORY : DESKTOP_EXIT,
    ...(memory ? {} : { next: "重新打开；仍失败时导出诊断包", tools: [tools.start, "diagnostics", "log"] }),
    ...(label || account.number ? { account: { number: account.number, label } } : {}),
  };
}

// withCrashes adds to the openings (desktop-opening.mjs) the windows that
// ended by themselves, each as one that did not open until it is opened again
// or its card is closed. closed(id): the run whose card the user closed.
export function withCrashes(openings, catalog, closed = () => "") {
  const crashed = (catalog?.instances || []).filter((item) =>
    item.crash && !item.running && !openings[item.id] && runID(item.crash) !== closed(item.id));
  if (!crashed.length) return openings;
  return { ...openings, ...Object.fromEntries(crashed.map((item) => [item.id, {
    attempt: 0, kind: item.crash.browser ? "browser" : "desktop", phase: "failed", account: item,
    failure: crashFailure(item), work: null, back: null, crash: runID(item.crash),
  }])) };
}

// failureLead is the first words of a failure's card. A window's has the
// account in them, under the name of its row in the sidebar: 「打开「#02 工作」
// 的账号浏览器失败」. masked: the privacy mask hides an email there, as in the
// sidebar.
export function failureLead(failure, masked, tr = translate) {
  const name = failure.account && desktopTitle(failure.account, masked);
  if (!name) return "";
  if (failure.lead === BROWSER) return tr("打开「{0}」的账号浏览器失败", name);
  if (failure.lead === RESUME) return tr("返回「{0}」的授权页失败", name);
  if (failure.lead === DESKTOP) return tr("打开「{0}」的 Claude Desktop 失败", name);
  if (failure.lead === BROWSER_EXIT) return tr("「{0}」的账号浏览器意外退出", name);
  if (failure.lead === BROWSER_MEMORY) return tr("「{0}」的账号浏览器已被系统关闭", name);
  if (failure.lead === DESKTOP_EXIT) return tr("「{0}」的 Claude Desktop 意外退出", name);
  if (failure.lead === DESKTOP_MEMORY) return tr("「{0}」的 Claude Desktop 已被系统关闭", name);
  return "";
}
