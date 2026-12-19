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
// 重新打开 button, first where the suggestion says so.
export function browserFailure(error, retry = false) {
  const failure = error?.failure?.lead ? error.failure : {
    level: "error", lead: OPEN, reason: "原因未识别", raw: error?.message || "",
    next: "重新打开；仍失败时导出诊断包", tools: ["diagnostics", "log"],
  };
  if (!retry) return failure;
  const tools = failure.tools || [];
  const at = failure.next?.startsWith("重新打开") ? 0 : 1;
  return { ...failure, tools: [...tools.slice(0, at), "reopen-browser", ...tools.slice(at)] };
}
