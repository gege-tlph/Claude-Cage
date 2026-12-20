import { randomUUID } from "node:crypto";
import { collectDeviceObservation } from "./device-observation.mjs";

// Pages and contexts whose close failed stay excluded from the tab strip.
// Each audit starts closing them again, so a browser agent that runs for days
// does not pile up hidden diagnostic pages (#956). Keyed by the caller's
// exclusion set (browser-agent.mjs keeps one for the agent process; after a
// browser restart the old IDs are gone and get dropped).
//
// A close fails mostly while the browser hangs, so the retry runs beside the
// audit with a short limit per command: waiting for it would push the audit
// past the host's limit and leave more pages behind (review R12).
//
// A settings page whose creation timed out has no ID: Chromium can still open
// it afterwards (#1722). Its URL stays excluded, and the retries look the page
// up by that URL and close it; until then the URL stays excluded, also when
// the page has not appeared yet.
const leftoversFor = new WeakMap();
const retries = new WeakMap();
const retryLimit = 1500;

function leftovers(exclusions) {
  let list = leftoversFor.get(exclusions);
  if (!list) leftoversFor.set(exclusions, (list = new Map()));
  return list;
}

// Chromium's answers for a target or context it no longer has. A stopped
// browser or a timeout does not match: those keep the record.
const gone = (error) => /^No target with given id found|^Failed to find browser context with id/.test(error?.message || "");

// A command the browser did not answer in time, which it may still carry out.
const timedOut = (error) => commandTimeout.test(error?.message || "") || error?.code === "cdp_timeout";

// A close returns false when there was nothing to close yet: the record stays.
async function closeLeftovers(cdp, exclusions) {
  const list = leftovers(exclusions);
  // One target list per retry, for the pages known only by their URL.
  let listed;
  const pages = () => (listed ??= cdp("Target.getTargets", {}, undefined, retryLimit)
    .then(({ targetInfos }) => targetInfos || []));
  for (const [key, close] of [...list]) {
    try {
      if ((await close(cdp, pages)) === false) continue;
    } catch (error) {
      if (!gone(error)) continue;
    }
    list.delete(key);
    exclusions.delete(key);
  }
}

// closePageAt closes the pages open at url, a settings page that opened after
// its creation timed out.
const closePageAt = (url) => async (cdp, pages) => {
  const found = (await pages()).filter((target) => target.url === url);
  for (const { targetId } of found) {
    try {
      await cdp("Target.closeTarget", { targetId }, undefined, retryLimit);
    } catch (error) {
      if (!gone(error)) throw error;
    }
  }
  return found.length > 0;
};

// retryLeftovers starts one retry at a time and returns it, for tests.
export function retryLeftovers(cdp, exclusions) {
  if (!retries.has(exclusions) && leftovers(exclusions).size) {
    retries.set(exclusions, closeLeftovers(cdp, exclusions).finally(() => retries.delete(exclusions)));
  }
  return retries.get(exclusions) ?? Promise.resolve();
}

// A settings sample shares Chromium with tab creation. It gets longer than the
// 4.5 s command default, so a tab that has just opened does not time the
// sample out, and still ends inside the host's limit for the audit (#1571;
// open upstream PR #1645).
export const settingsReadTimeout = 8000;

async function openSettingsTarget(cdp, url) {
  try {
    return await cdp("Target.createTarget", {
      url, background: true, newWindow: false,
    }, undefined, settingsReadTimeout);
  } catch (error) {
    if (!/no browser is open/i.test(error?.message || "")) throw error;
    // When all normal tabs are closed (or only private/login windows remain),
    // open a minimized default-profile window so Chromium still applies the
    // profile's renderer preferences without flashing over the workspace.
    return cdp("Target.createTarget", {
      url, background: true, newWindow: true, windowState: "minimized",
    }, undefined, settingsReadTimeout);
  }
}

// Read settings in a background blank page in the user profile, excluded from
// Cage's tab strip. Chromium's hidden-target path skips the profile's renderer
// preferences and reads UI-locale defaults even in the default context.
async function readBrowserSettings(cdp, exclusions, expectedTimezone, device) {
  const url = `about:blank#cage-settings-${randomUUID()}`;
  // Target events can arrive before the createTarget reply.
  exclusions.add(url);
  let targetId, late = false;
  try {
    ({ targetId } = await openSettingsTarget(cdp, url).catch((error) => {
      late = timedOut(error);
      throw error;
    }));
    const { sessionId } = await cdp("Target.attachToTarget", { targetId, flatten: true }, undefined, settingsReadTimeout);
    const response = await cdp("Runtime.evaluate", {
      expression: `(async () => {
        let expected_timezone;
        try {
          expected_timezone = new Intl.DateTimeFormat('en', {timeZone:${JSON.stringify(expectedTimezone)}}).resolvedOptions().timeZone;
        } catch (error) {
          if (error instanceof RangeError) return {invalidTimezone: true};
          throw error;
        }
        return {timezone: Intl.DateTimeFormat().resolvedOptions().timeZone, expected_timezone,
          language: navigator.language, languages: [...navigator.languages], platform: navigator.platform
          ${device ? `, device: await (${collectDeviceObservation.toString()})()` : ""}};
      })()`,
      awaitPromise: true, returnByValue: true,
    }, sessionId, settingsReadTimeout);
    if (response.exceptionDetails || !response.result?.value)
      throw new Error("浏览器配置诊断未完成");
    if (response.result.value.invalidTimezone) throw new Error("诊断时区无效");
    return response.result.value;
  } finally {
    if (targetId) {
      try {
        await cdp("Target.closeTarget", { targetId });
        exclusions.delete(url);
      } catch {
        // Keep a page whose close failed excluded; the next audit retries.
        leftovers(exclusions).set(url, (cdp) => cdp("Target.closeTarget", { targetId }, undefined, retryLimit));
      }
    } else if (late) leftovers(exclusions).set(url, closePageAt(url));
    else exclusions.delete(url);
  }
}

// Network probes retain a disposable context with no account cookies.
// The failing command is recorded where it is called: Chromium's error text
// can hold a URL or a local path and is never used as the stage.
class AuditCommandError extends Error {
  constructor(method, cause) {
    super(cause?.message, { cause });
    this.stage = commandTimeoutStage(method);
    this.code = cause?.code;
  }
}

export async function auditBrowser(
  command,
  exclusions,
  network,
  expectedTimezone,
  device = false,
) {
  const cdp = async (method, ...args) => {
    try { return await command(method, ...args); }
    catch (error) { throw new AuditCommandError(method, error); }
  };
  void retryLeftovers(cdp, exclusions);
  const settings = await readBrowserSettings(cdp, exclusions, expectedTimezone, device);
  if (!network) return settings;
  const { browserContextId } = await cdp("Target.createBrowserContext", {
    disposeOnDetach: true,
  });
  exclusions.add(browserContextId);
  let targetId;
  try {
    ({ targetId } = await cdp("Target.createTarget", {
      url: "about:blank",
      browserContextId,
      background: true,
      hidden: true,
    }));
    const { sessionId } = await cdp("Target.attachToTarget", {
      targetId,
      flatten: true,
    });
    if (network) {
      const navigation = await cdp(
        "Page.navigate",
        { url: "http://198.18.0.254/" },
        sessionId,
        15000,
      );
      if (navigation.errorText) throw new Error("诊断页面无法连接");
      let loaded = false;
      const deadline = Date.now() + 3000;
      while (Date.now() < deadline) {
        try {
          const state = await cdp(
            "Runtime.evaluate",
            {
              expression:
                "location.hostname === '198.18.0.254' && document.readyState === 'complete'",
              returnByValue: true,
            },
            sessionId,
            500,
          );
          if (state.result?.value === true) {
            loaded = true;
            break;
          }
        } catch {
          /* A navigation may replace the initial execution context. */
        }
        await new Promise((resolve) => setTimeout(resolve, 25));
      }
      if (!loaded) throw new Error("诊断页面尚未就绪");
    }
    const expression = `(async () => {
      const result = {};
      if (${network ? "true" : "false"}) {
        if (location.hostname !== '198.18.0.254') throw new Error('diagnostic navigation incomplete');
        try {
          const response = await fetch('/egress', {cache:'no-store', credentials:'omit', signal:AbortSignal.timeout(14000)});
          result.network = {status:response.status, ...await response.json()};
        } catch { result.network = {status:0, error:'probe_unavailable'}; }
      }
      return result;
    })()`;
    const response = await cdp(
      "Runtime.evaluate",
      { expression, awaitPromise: true, returnByValue: true },
      sessionId,
      16000,
    );
    if (response.exceptionDetails || !response.result?.value)
      throw new Error("浏览器诊断未完成");
    return { ...settings, ...response.result.value };
  } finally {
    try {
      // Hidden targets are owned by the CDP connection, not the context's tab
      // windows. Chromium 156 crashes after its 60s disposal timeout if a
      // hidden page still references the context. Close it before disposal.
      if (targetId) await cdp("Target.closeTarget", { targetId });
      await cdp("Target.disposeBrowserContext", { browserContextId });
      exclusions.delete(browserContextId);
    } catch {
      // If closing the page fails, leave its context alive and excluded from
      // user tabs. Disposing it anyway would recreate the browser crash. The
      // next audit retries, page first.
      leftovers(exclusions).set(browserContextId, async (cdp) => {
        if (targetId) {
          try {
            await cdp("Target.closeTarget", { targetId }, undefined, retryLimit);
          } catch (error) {
            if (!gone(error)) throw error;
          }
        }
        await cdp("Target.disposeBrowserContext", { browserContextId }, undefined, retryLimit);
      });
    }
  }
}

const commandTimeout = /^Browser command timed out: ([A-Za-z][A-Za-z0-9]*\.[A-Za-z][A-Za-z0-9]*)$/;

// Fixed stage names only. A CDP method outside this list is "command", so the
// host never records anything a page could put into the text (#1580).
export function commandTimeoutStage(method) {
  switch (method) {
    case "Target.createTarget": return "create_target";
    case "Target.attachToTarget": return "attach_target";
    case "Target.activateTarget": return "activate_target";
    case "Target.createBrowserContext": return "create_context";
    case "Runtime.evaluate": return "read_settings";
    case "Page.navigate": return "navigate";
    default:
      return typeof method === "string" && method.startsWith("Browser.") ? "window" : "command";
  }
}

// classifyAuditFailure turns a failed audit, or a browser command that timed
// out on another route, into a fixed HTTP status, stage and code (#1580; open
// upstream PRs #1645, #1641). The text is one of the controller's own
// sentences the workbench already knows; anything else is "internal" and its
// original text, which can hold a page address or a path, is dropped.
export function classifyAuditFailure(error) {
  const message = String(error?.message || "");
  const stage = error instanceof AuditCommandError ? error.stage : "";
  const timed = message.match(commandTimeout);
  if (timed || error?.code === "cdp_timeout")
    return { status: 503, stage: stage || commandTimeoutStage(timed?.[1] || ""), code: "cdp_timeout", error: "Browser command timed out" };
  if (error?.code === "browser_busy")
    return { status: 503, stage: "tab_open", code: "browser_busy", error: "Browser is opening a tab" };
  if (message === "Browser is starting")
    return { status: 503, stage: "readiness", code: "not_ready", error: message };
  if (/no browser is open/i.test(message))
    return { status: 503, stage: "create_target", code: "browser_unavailable", error: "Failed to open new tab - no browser is open" };
  // Any other failed browser command keeps its stage, not its text.
  if (stage) return { status: 500, stage, code: "internal", error: "浏览器检测未能完成" };
  // Only the request parser reports a bad request; its text can quote the body.
  if (error instanceof SyntaxError || message === "Request too large")
    return { status: 400, stage: "request", code: "invalid_request", error: "浏览器检测请求无效" };
  const known = {
    "诊断时区无效": [400, "request", "invalid_timezone"],
    "诊断页面无法连接": [503, "navigate", "unreachable"],
    "诊断页面尚未就绪": [503, "read_network", "not_ready"],
    "浏览器配置诊断未完成": [500, "read_settings", "incomplete"],
    "浏览器诊断未完成": [500, "read_network", "incomplete"],
  };
  if (Object.hasOwn(known, message)) {
    const [status, stage, code] = known[message];
    return { status, stage, code, error: message };
  }
  return { status: 500, stage: "audit", code: "internal", error: "浏览器检测未能完成" };
}

// A settings sample started while a tab is being created times out on the
// same Chromium target calls. Wait for the open, bounded, and report a browser
// still busy instead of racing it. It returns whether the open is still going.
export async function waitUntilTabOpenSettles(opening, wait, limitMs = 8000) {
  const started = Date.now();
  while (opening() && Date.now() - started < limitMs) await wait(50);
  return Boolean(opening());
}
