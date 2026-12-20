import vm from "node:vm";
import test from "node:test";
import assert from "node:assert/strict";
import { auditBrowser, classifyAuditFailure, retryLeftovers, settingsReadTimeout, waitUntilTabOpenSettles } from "./browser-audit.mjs";

function browser(failMethod, failStage = "network", excluded = new Set()) {
  const contexts = new Set(), pages = new Map(), calls = [];
  let unsafeDisposal = false, stage = "settings";
  const observation = { timezone: "UTC", language: "ja-JP", platform: "Linux" };
  const cdp = async (method, params, sessionId) => {
    if (method === "Target.createBrowserContext") stage = "network";
    calls.push(method);
    if (method === failMethod && stage === failStage && !params?.expression?.includes("document.readyState"))
      throw new Error("injected failure");
    switch (method) {
      case "Target.createBrowserContext":
        contexts.add("audit-context");
        return { browserContextId: "audit-context" };
      case "Target.createTarget": {
        assert.equal(params.hidden, params.browserContextId ? true : undefined);
        assert.equal(params.background, true);
        assert.ok(excluded.has(params.browserContextId || params.url));
        const targetId = params.browserContextId ? "network-page" : "settings-page";
        pages.set(targetId, params.browserContextId || params.url);
        return { targetId };
      }
      case "Target.attachToTarget":
        return { sessionId: params.targetId + "-session" };
      case "Page.navigate":
        assert.equal(sessionId, "network-page-session", "only isolated pages navigate");
        return {};
      case "Runtime.evaluate":
        if (params.expression.includes("document.readyState")) return { result: { value: true } };
        if (sessionId === "network-page-session") {
          assert.ok(!params.expression.includes("navigator.language"));
          return { result: { value: { network: { status: 200 } } } };
        }
        assert.equal(sessionId, "settings-page-session");
        assert.ok(!params.expression.includes("document.cookie"));
        assert.ok(!params.expression.includes("collectDeviceObservation"), "routine audits must not probe devices");
        return { result: { value: observation } };
      case "Target.closeTarget":
        // Context disposal must wait for the page close to complete.
        await new Promise(resolve => setImmediate(resolve));
        pages.delete(params.targetId);
        return { success: true };
      case "Target.disposeBrowserContext":
        if ([...pages.values()].includes(params.browserContextId)) {
          unsafeDisposal = true;
          throw new Error("live hidden page references this context");
        }
        contexts.delete(params.browserContextId);
        return {};
      default:
        throw new Error("Unexpected command: " + method);
    }
  };
  return { cdp, excluded, contexts, pages, observation, calls, unsafe: () => unsafeDisposal };
}

test("successful audits close hidden pages before disposing network contexts", async () => {
  for (let i = 0; i < 3; i++) {
    const b = browser();
    assert.deepEqual(await auditBrowser(b.cdp, b.excluded, true, "UTC"), {
      ...b.observation, network: { status: 200 },
    });
    assert.equal(b.unsafe(), false);
    assert.equal(b.pages.size, 0);
    assert.equal(b.contexts.size, 0);
    assert.equal(b.excluded.size, 0);
  }
});

for (const method of ["Target.createTarget", "Target.attachToTarget", "Runtime.evaluate"]) {
  for (const stage of ["settings", "network"]) {
    test(method + " failure in " + stage + " releases its audit resources", async () => {
      const b = browser(method, stage);
      await assert.rejects(auditBrowser(b.cdp, b.excluded, true, "UTC"), /injected failure/);
      assert.equal(b.unsafe(), false);
      assert.equal(b.pages.size, 0);
      assert.equal(b.contexts.size, 0);
      assert.equal(b.excluded.size, 0);
    });
  }
}

test("a failed network page close preserves its context and keeps it excluded", async () => {
  const b = browser("Target.closeTarget");
  await auditBrowser(b.cdp, b.excluded, true, "UTC");
  assert.equal(b.unsafe(), false);
  assert.equal(b.pages.size, 1);
  assert.equal(b.contexts.size, 1);
  assert.equal(b.excluded.size, 1);
});

test("settings-only monitoring reads the normal profile without a network context", async () => {
  const b = browser();
  assert.deepEqual(await auditBrowser(b.cdp, b.excluded, false, "UTC"), b.observation);
  assert.equal(b.calls.includes("Target.createBrowserContext"), false);
  assert.equal(b.calls.includes("Page.navigate"), false);
  assert.equal(b.pages.size, 0);
  assert.equal(b.excluded.size, 0);
});

test("a settings page that cannot close stays excluded", async () => {
  const b = browser("Target.closeTarget", "settings");
  await auditBrowser(b.cdp, b.excluded, false, "UTC");
  assert.equal(b.pages.size, 1);
  assert.ok(b.excluded.has(b.pages.get("settings-page")));
});

test("local browser audit uses a syntactically valid async probe in the regular profile", async () => {
  let closed = false;
  const cdp = async (method, input) => {
    if (method === "Target.createTarget") return { targetId: "probe" };
    if (method === "Target.attachToTarget") return { sessionId: "isolated" };
    if (method === "Runtime.evaluate") {
      new vm.Script(input.expression);
      assert.equal(input.awaitPromise, true);
      assert(input.expression.includes("collectDeviceObservation"));
      return { result: { value: { timezone: "UTC", language: "en-US", platform: "Linux x86_64", device: { webgl: { state: "unavailable" } } } } };
    }
    if (method === "Target.closeTarget") { closed = true; return {}; }
    throw Error(`unexpected probe operation: ${method}`);
  };
  const result = await auditBrowser(cdp, new Set(), false, "UTC", true);
  assert.equal(result.device.webgl.state, "unavailable");
  assert.equal(closed, true);
});

test("settings audit falls back to a minimized window when no normal browser window is open", async () => {
  const excluded = new Set(), createParams = [];
  let closed = false;
  const observation = { timezone: "America/New_York", expected_timezone: "America/New_York", language: "en-US", languages: ["en-US"], platform: "Linux x86_64" };
  const cdp = async (method, params) => {
    if (method === "Target.createTarget") {
      assert.ok(excluded.has(params.url), "audit URL must be excluded before target creation");
      createParams.push(params);
      if (params.newWindow === false) {
        throw new Error("Failed to open new tab - no browser is open");
      }
      return { targetId: "minimized-probe" };
    }
    if (method === "Target.attachToTarget") {
      assert.equal(params.targetId, "minimized-probe");
      return { sessionId: "minimized-session" };
    }
    if (method === "Runtime.evaluate") return { result: { value: observation } };
    if (method === "Target.closeTarget") {
      assert.equal(params.targetId, "minimized-probe");
      closed = true;
      return { success: true };
    }
    throw new Error("Unexpected command: " + method);
  };
  const result = await auditBrowser(cdp, excluded, false, "America/New_York");
  assert.deepEqual(result, observation);
  assert.equal(createParams.length, 2);
  assert.equal(createParams[0].newWindow, false);
  assert.equal(createParams[0].background, true);
  assert.equal(createParams[1].newWindow, true);
  assert.equal(createParams[1].background, true);
  assert.equal(createParams[1].windowState, "minimized");
  assert.equal(createParams[1].url, createParams[0].url);
  assert.equal(closed, true);
  assert.equal(excluded.size, 0);
});

test("settings audit cleans up exclusions if minimized window fallback fails", async () => {
  const excluded = new Set();
  let calls = 0;
  const cdp = async (method, params) => {
    assert.equal(method, "Target.createTarget");
    calls++;
    if (params.newWindow === false) throw new Error("Failed to open new tab - no browser is open");
    throw new Error("window creation failed");
  };
  await assert.rejects(auditBrowser(cdp, excluded, false, "UTC"), /window creation failed/);
  assert.equal(calls, 2);
  assert.equal(excluded.size, 0);
});

test("settings audit does not open a new window on unrelated createTarget errors", async () => {
  const excluded = new Set();
  let calls = 0;
  const cdp = async () => {
    calls++;
    throw new Error("Browser command timed out: Target.createTarget");
  };
  await assert.rejects(auditBrowser(cdp, excluded, false, "UTC"), /timed out/);
  assert.equal(calls, 1);
  // Chromium may still open the page: its URL stays out of the tab strip.
  assert.equal(excluded.size, 1);
});

// #1722: a settings page whose creation timed out can open later, with no
// reply naming it. It stays out of the tab strip, and a later audit finds it
// by its URL and closes it; only then does the URL leave the exclusions.
function lateSettingsPage() {
  const excluded = new Set(), opened = new Map(), closed = [], calls = [];
  let url, listing = "answers";
  const healthy = browser(undefined, undefined, excluded);
  const cdp = async (method, params, sessionId, timeout) => {
    calls.push(method);
    if (method === "Target.createTarget" && !url) {
      url = params.url;
      throw new Error("Browser command timed out: Target.createTarget");
    }
    if (method === "Target.getTargets") {
      assert.equal(timeout, 1500, "retries use a short limit");
      if (listing === "fails") throw new Error("Browser command timed out: Target.getTargets");
      return { targetInfos: [...opened].map(([targetId, at]) => ({ targetId, type: "page", url: at })) };
    }
    if (method === "Target.closeTarget" && opened.has(params.targetId)) {
      opened.delete(params.targetId);
      closed.push(params.targetId);
      return { success: true };
    }
    return healthy.cdp(method, params, sessionId);
  };
  return {
    cdp, excluded, closed, calls, healthy,
    url: () => url,
    open: () => opened.set("late-settings-page", url),
    listingFails: () => { listing = "fails"; },
    listingAnswers: () => { listing = "answers"; },
  };
}

test("a settings page whose creation timed out stays excluded until a later audit closes it by URL", async () => {
  const b = lateSettingsPage();
  await assert.rejects(auditBrowser(b.cdp, b.excluded, false, "UTC"), /timed out/);
  assert.match(b.url(), /^about:blank#cage-settings-/);
  assert.deepEqual([...b.excluded], [b.url()]);

  b.open(); // Chromium carries out the creation after all
  assert.deepEqual(await auditBrowser(b.cdp, b.excluded, false, "UTC"), b.healthy.observation);
  await retryLeftovers(b.cdp, b.excluded);
  assert.deepEqual(b.closed, ["late-settings-page"]);
  assert.equal(b.excluded.size, 0);
  assert.equal(b.healthy.pages.size, 0);
});

test("a timed-out settings page that has not appeared keeps its URL excluded", async () => {
  const b = lateSettingsPage();
  await assert.rejects(auditBrowser(b.cdp, b.excluded, false, "UTC"), /timed out/);
  await retryLeftovers(b.cdp, b.excluded);
  assert.equal(b.calls.filter((method) => method === "Target.getTargets").length, 1);
  assert.deepEqual([...b.excluded], [b.url()], "no page yet: the URL stays excluded");

  b.listingFails(); // a hung browser does not list its targets either
  b.open();
  await retryLeftovers(b.cdp, b.excluded);
  assert.deepEqual(b.closed, []);
  assert.deepEqual([...b.excluded], [b.url()]);

  b.listingAnswers();
  await retryLeftovers(b.cdp, b.excluded);
  assert.deepEqual(b.closed, ["late-settings-page"]);
  assert.equal(b.excluded.size, 0);
});

test("a late settings page Chromium closed by itself is dropped", async () => {
  const b = lateSettingsPage();
  await assert.rejects(auditBrowser(b.cdp, b.excluded, false, "UTC"), /timed out/);
  b.open();
  const cdp = (method, params, ...rest) => method === "Target.closeTarget" && params.targetId === "late-settings-page"
    ? Promise.reject(new Error("No target with given id found"))
    : b.cdp(method, params, ...rest);
  await retryLeftovers(cdp, b.excluded);
  assert.equal(b.excluded.size, 0);
});

// #956: a page or context whose close failed is closed by the next audit,
// so a long-running browser does not collect hidden diagnostic pages.
test("the next audit closes what an earlier audit could not", async () => {
  const b = browser("Target.closeTarget", "settings");
  await auditBrowser(b.cdp, b.excluded, false, "UTC");
  assert.equal(b.pages.size, 1);
  const healthy = browser(undefined, undefined, b.excluded);
  const cdp = (method, params, sessionId) =>
    method === "Target.closeTarget" && params.targetId === "settings-page" && b.pages.has("settings-page")
      ? (b.pages.delete("settings-page"), Promise.resolve({ success: true }))
      : healthy.cdp(method, params, sessionId);
  await auditBrowser(cdp, b.excluded, false, "UTC");
  await retryLeftovers(cdp, b.excluded);
  assert.equal(b.pages.size, 0);
  assert.equal(b.excluded.size, 0);

  const n = browser("Target.closeTarget");
  await auditBrowser(n.cdp, n.excluded, true, "UTC");
  assert.equal(n.contexts.size, 1);
  // The network page is closed, then its context disposed.
  const retry = browser(undefined, undefined, n.excluded);
  retry.pages.set("network-page", "audit-context");
  retry.contexts.add("audit-context");
  await auditBrowser(retry.cdp, n.excluded, true, "UTC");
  await retryLeftovers(retry.cdp, n.excluded);
  assert.equal(retry.unsafe(), false);
  assert.equal(n.excluded.size, 0);
});

test("a leftover the browser no longer has is dropped", async () => {
  const b = browser("Target.closeTarget", "settings");
  await auditBrowser(b.cdp, b.excluded, false, "UTC");
  const fresh = browser(undefined, undefined, b.excluded);
  let restarted = true; // the old page went with an earlier browser
  const cdp = (method, params, sessionId) => {
    if (method === "Target.closeTarget" && restarted) {
      restarted = false;
      return Promise.reject(new Error("No target with given id found"));
    }
    return fresh.cdp(method, params, sessionId);
  };
  await auditBrowser(cdp, b.excluded, false, "UTC");
  await retryLeftovers(cdp, b.excluded);
  assert.equal(b.excluded.size, 0);
});

// A hung browser does not answer the retry either; the audit must not wait
// for it (review R12), and a timeout keeps the record for the next audit.
test("a retry that never returns does not hold up the audit", async () => {
  const b = browser("Target.closeTarget", "settings");
  await auditBrowser(b.cdp, b.excluded, false, "UTC");
  const fresh = browser(undefined, undefined, b.excluded);
  let hung = true;
  const cdp = (method, params, sessionId, timeout) => {
    if (method === "Target.closeTarget" && hung) {
      hung = false;
      assert.equal(timeout, 1500, "retries use a short limit");
      return new Promise(() => {});
    }
    return fresh.cdp(method, params, sessionId);
  };
  const started = Date.now();
  assert.deepEqual(await auditBrowser(cdp, b.excluded, false, "UTC"), fresh.observation);
  assert.ok(Date.now() - started < 1000, "the audit waited for the retry");
  assert.equal(b.excluded.size, 1, "the unanswered page stays excluded");
});

test("only Chromium's own answers count as a page that is gone", async () => {
  for (const [message, dropped] of [
    ["Browser command timed out: Target.closeTarget", false],
    ["Browser stopped", false],
    ["Failed to find browser context with id AB12", true],
  ]) {
    const b = browser("Target.closeTarget", "settings");
    await auditBrowser(b.cdp, b.excluded, false, "UTC");
    const fresh = browser(undefined, undefined, b.excluded);
    let first = true;
    const cdp = (method, params, sessionId) => {
      if (method === "Target.closeTarget" && first) {
        first = false;
        return Promise.reject(new Error(message));
      }
      return fresh.cdp(method, params, sessionId);
    };
    const retry = retryLeftovers(cdp, b.excluded); // the one the audit starts
    await auditBrowser(cdp, b.excluded, false, "UTC");
    await retry;
    assert.equal(b.excluded.size, dropped ? 0 : 1, message);
  }
});

// #1571 / #1580 (open upstream PRs #1645, #1641): the settings sample waits
// longer than the command default, and a failed audit answers fixed words.
test("the settings sample gives its browser commands the longer limit", async () => {
  const b = browser();
  const limits = new Map();
  const cdp = (method, params, sessionId, timeout) => {
    if (!limits.has(method)) limits.set(method, timeout);
    return b.cdp(method, params, sessionId);
  };
  await auditBrowser(cdp, b.excluded, false, "UTC");
  for (const method of ["Target.createTarget", "Target.attachToTarget", "Runtime.evaluate"])
    assert.equal(limits.get(method), settingsReadTimeout, method);
});

test("audit failures keep a fixed stage and code and never echo the exception", () => {
  assert.deepEqual(classifyAuditFailure(new Error("Browser command timed out: Target.createTarget")),
    { status: 503, stage: "create_target", code: "cdp_timeout", error: "Browser command timed out" });
  assert.equal(classifyAuditFailure(new Error("Browser command timed out: Browser.setWindowBounds")).stage, "window");
  assert.equal(classifyAuditFailure(new Error("Browser command timed out: Page.navigate at example.com")).code, "internal");
  const leaked = classifyAuditFailure(new Error("open /home/secret/profile failed token=abc"));
  assert.deepEqual(leaked, { status: 500, stage: "audit", code: "internal", error: "浏览器检测未能完成" });
  assert.deepEqual(classifyAuditFailure({ code: "browser_busy" }),
    { status: 503, stage: "tab_open", code: "browser_busy", error: "Browser is opening a tab" });
  assert.equal(classifyAuditFailure(new Error("Browser is starting")).code, "not_ready");
  assert.equal(classifyAuditFailure(new Error("Failed to open new tab - no browser is open")).code, "browser_unavailable");
  assert.equal(classifyAuditFailure(new Error("诊断时区无效")).status, 400);
  assert.deepEqual(classifyAuditFailure(new Error("浏览器配置诊断未完成")),
    { status: 500, stage: "read_settings", code: "incomplete", error: "浏览器配置诊断未完成" });
});

test("a settings sample waits out a tab that is opening, at most the limit", async () => {
  let opening = true, waits = 0;
  const busy = await waitUntilTabOpenSettles(() => opening, async () => {
    waits++;
    if (waits === 2) opening = false;
  }, 1000);
  assert.equal(busy, false);
  assert.equal(waits, 2);
  assert.equal(await waitUntilTabOpenSettles(() => true, async () => {}, 0), true);
  assert.equal(await waitUntilTabOpenSettles(() => false, async () => { throw new Error("no wait"); }), false);
});

test("non-timeout CDP errors identify the settings operation without disclosing page text", async () => {
  for (const [method, stage] of [["Target.createTarget", "create_target"], ["Target.attachToTarget", "attach_target"], ["Runtime.evaluate", "read_settings"]]) {
    const b = browser(method, "settings");
    await assert.rejects(auditBrowser(b.cdp, b.excluded, false, "UTC"), error => {
      assert.deepEqual(classifyAuditFailure(error), {
        status: 500, stage, code: "internal", error: "浏览器检测未能完成",
      });
      return true;
    });
    assert.equal(b.pages.size, 0);
    assert.equal(b.excluded.size, 0);
  }
});

test("unavailable, unparsed and unrecognized failures do not reflect the raw message", () => {
  const closed = classifyAuditFailure(new Error("no browser is open /home/private token=secret"));
  assert.equal(closed.status, 503);
  assert.doesNotMatch(JSON.stringify(closed), /private|secret/);
  let parse;
  try { JSON.parse('{"timezone":"secret'); } catch (error) { parse = error; }
  for (const error of [parse, new Error("Request too large")]) {
    const failure = classifyAuditFailure(error);
    assert.deepEqual(failure, { status: 400, stage: "request", code: "invalid_request", error: "浏览器检测请求无效" });
  }
  for (const name of ["constructor", "__proto__", "toString"]) {
    assert.equal(classifyAuditFailure(new Error(name)).code, "internal");
  }
});

test("an invalid timezone is a bad request, not a renderer failure", async () => {
  const b = browser();
  const cdp = async (method, params, ...args) => {
    if (method !== "Runtime.evaluate") return b.cdp(method, params, ...args);
    try {
      return { result: { value: await vm.runInNewContext(params.expression) } };
    } catch {
      return { exceptionDetails: {} };
    }
  };
  await assert.rejects(auditBrowser(cdp, b.excluded, false, "Invalid/Zone"), error => {
    assert.deepEqual(classifyAuditFailure(error), {
      status: 400, stage: "request", code: "invalid_timezone", error: "诊断时区无效",
    });
    return true;
  });
  assert.equal(b.pages.size, 0);
  assert.equal(b.excluded.size, 0);
});
