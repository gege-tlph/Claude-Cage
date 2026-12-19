import { desktopTitle } from "./account-desktop-state.mjs";
import { translate } from "./message-catalog.mjs";

// An account browser, or the sign-in page for it, that did not open: the
// browser page shows why in a FailureCard (main.jsx showBrowserFailure). The
// controller names it in three parts (internal/workbench account_browser.go);
// an error without them, as when the controller is out of reach, is quoted.
const OPEN = "打开账号浏览器失败";
const RESUME = "返回授权页失败";

// isBrowserFailure: error is one of an action that opens an account browser on
// its way, such as a terminal whose account signs in first.
export const isBrowserFailure = (error) => [OPEN, RESUME].includes(error?.failure?.lead);

// browserFailure is the card's failure. retry: the action can run again, as a
// 重新打开 button, first where the suggestion says so. account: whose browser
// it is, for an error that does not say.
export function browserFailure(error, retry = false, account = null) {
  const failure = error?.failure?.lead ? error.failure : {
    level: "error", lead: OPEN, reason: "原因未识别", raw: error?.message || "",
    next: "重新打开；仍失败时导出诊断包", tools: ["diagnostics", "log"],
    ...(account && { account: { number: account.number, label: account.label || account.email } }),
  };
  if (!retry) return failure;
  const tools = failure.tools || [];
  const at = failure.next?.startsWith("重新打开") ? 0 : 1;
  return { ...failure, tools: [...tools.slice(0, at), "reopen-browser", ...tools.slice(at)] };
}

// failureLead is the first words of a failure's card. An account browser's
// has the account in them, under the name of its row in the sidebar:
// 「打开「#02 工作」的账号浏览器失败」. masked: the privacy mask hides an
// email there, as in the sidebar.
export function failureLead(failure, masked, tr = translate) {
  const name = failure.account && desktopTitle(failure.account, masked);
  if (name && failure.lead === OPEN) return tr("打开「{0}」的账号浏览器失败", name);
  if (name && failure.lead === RESUME) return tr("返回「{0}」的授权页失败", name);
  return "";
}
