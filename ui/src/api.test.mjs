import test from "node:test";
import assert from "node:assert/strict";
import { normalizeURL } from "./api.js";
test("address input retains loopback inside guest and rejects active schemes", () => {
  assert.equal(normalizeURL("localhost:3000"), "http://localhost:3000/");
  assert.equal(
    normalizeURL("127.0.0.1:18881/test"),
    "http://127.0.0.1:18881/test",
  );
  assert.equal(normalizeURL("example.com"), "https://example.com/");
  assert.equal(
    normalizeURL("hello cage"),
    "https://www.google.com/search?q=hello%20cage",
  );
  assert.throws(() => normalizeURL("javascript:alert(1)"));
  assert.throws(() => normalizeURL("file:///etc/passwd"));
});

import { readFileSync } from "node:fs";
import { api, cliRequest, followConnection, native, nativeAvailable } from "./api.js";
function nativeRuntime(t, fetcher, bridge) {
  const saved = {
    fetch: globalThis.fetch,
    window: globalThis.window,
    location: globalThis.location,
  };
  globalThis.fetch = fetcher;
  globalThis.window = {
    webkit: { messageHandlers: { cage: { postMessage: bridge } } },
  };
  globalThis.location = new URL("http://localhost:17777/");
  t.after(() => {
    for (const [key, value] of Object.entries(saved)) {
      if (value === undefined) delete globalThis[key];
      else globalThis[key] = value;
    }
  });
}
const json = (data, status = 200) =>
  new Response(JSON.stringify(data), { status });
test("aborted session opens preserve their cancellation reason and do not replay", async t => {
  const controller = new AbortController();
  const reason = new Error("打开会话超时");
  let calls = 0;
  nativeRuntime(t, async (_path, options) => {
    calls++;
    assert.equal(options.signal, controller.signal);
    return new Promise((_, reject) => options.signal.addEventListener("abort", () => reject(options.signal.reason), {once:true}));
  }, () => { throw new Error("unexpected renewal"); });
  const pending = api("/cli/sessions/test/open", {}, undefined, {}, {signal:controller.signal});
  controller.abort(reason);
  await assert.rejects(pending, error => error === reason);
  assert.equal(calls,1);
});
test("a host refused for the lock brings the lock up; another environment's lock does not", async t => {
  const events = [], sent = [];
  nativeRuntime(t, async (path) => {
    sent.push(path);
    return new Response("请先解锁 Cage lite", { status: 423, headers: { "Content-Type": "text/plain; charset=utf-8" } });
  }, () => { throw new Error("unexpected renewal"); });
  globalThis.window.dispatchEvent = (event) => events.push(event.type);
  const refused = (path, body, method) => assert.rejects(api(path, body, method), (error) => error.status === 423 && error.message === "请先解锁 Cage lite");
  await refused("/client/hosts", { name: "typed" });
  await refused("/client/hosts/one", undefined, "DELETE");
  await refused("/client/ssh-config", { aliases: [] });
  assert.deepEqual(events, ["cage-account-locked", "cage-account-locked", "cage-account-locked"]);
  // The one behind the window: this computer's, while a remote one is shown.
  await refused("/client/local-stop", {});
  await refused("/client/commit", {});
  assert.equal(events.length, 3);
  assert.equal(sent.length, 5, "a refused change was sent again");
});
test("cancelling while reading a session catalog preserves the reason and sends no diagnostic", async t => {
  const controller = new AbortController();
  const paths = [];
  let reading;
  const started = new Promise(resolve => { reading = resolve; });
  nativeRuntime(t, async (path, { signal }) => {
    paths.push(path);
    if (path !== "/api/cli/sessions") return json({});
    return { ok: true, status: 200, json: () => new Promise((_, reject) => {
      signal.addEventListener("abort", () => reject(signal.reason), { once: true });
      reading();
    }) };
  }, () => { throw new Error("unexpected renewal"); });
  const pending = api("/cli/sessions", undefined, undefined, {}, { signal: controller.signal });
  await started;
  controller.abort();
  await assert.rejects(pending, error => error === controller.signal.reason);
  assert.deepEqual(paths, ["/api/cli/sessions"]);
});
test("Linux native calls survive WebKit's transient messageHandlers objects", async (t) => {
  const calls = [];
  nativeRuntime(t, () => { throw Error("unexpected request"); }, () => {});
  Object.defineProperty(window, "webkit", {
    get: () => ({ messageHandlers: {} }),
  });
  window.cageNativeBridge = {
    postMessage: async (request) => { calls.push(request); return "clipboard text"; },
  };
  assert.equal(nativeAvailable(), true);
  assert.equal(await native("clipboardRead"), "clipboard text");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].action, "clipboardRead");
});
test("expired concurrent requests renew once and accept the rejected stop exactly once", async (t) => {
  let authorized = false,
    renewals = 0,
    stops = 0,
    exchanges = 0,
    release;
  const entry = new Promise((resolve) => {
    release = resolve;
  });
  nativeRuntime(
    t,
    async (path, options) => {
      if (path === "/api/session") {
        assert.equal(JSON.parse(options.body).token, "one-use-test-ticket");
        authorized = true;
        exchanges++;
        return json({});
      }
      if (!authorized) return new Response("expired", { status: 401 });
      if (path === "/api/stop") {
        stops++;
        return json({ id: "requested-stop" });
      }
      return json({ vm_running: true });
    },
    async ({ action }) => {
      assert.equal(action, "refreshSession");
      renewals++;
      return entry;
    },
  );
  const requests = Promise.all([api("/stop", {}), api("/status")]);
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(renewals, 1);
  release({ url: "http://localhost:17777/#one-use-test-ticket" });
  const [stop] = await requests;
  assert.equal(stop.id, "requested-stop");
  assert.equal(stops, 1);
  assert.equal(exchanges, 1);
});
test("non-authentication failures never replay a mutation", async (t) => {
  let calls = 0;
  nativeRuntime(
    t,
    async () => {
      calls++;
      return new Response("operation failed", { status: 500 });
    },
    () => {
      throw Error("unexpected renewal");
    },
  );
  await assert.rejects(api("/stop", {}), { status: 500 });
  assert.equal(calls, 1);
});
test("a rejected renewed session has a bounded retry", async (t) => {
  let attempts = 0,
    renewals = 0;
  nativeRuntime(
    t,
    async (path) => {
      if (path === "/api/session") return json({});
      attempts++;
      return new Response("expired", { status: 401 });
    },
    async () => {
      renewals++;
      return { url: "http://localhost:17777/#test-ticket" };
    },
  );
  await assert.rejects(api("/stop", {}), { status: 401 });
  assert.equal(attempts, 2);
  assert.equal(renewals, 1);
});
test("a new control address reconnects without sending a ticket to the old origin", async (t) => {
  const actions = [];
  nativeRuntime(
    t,
    async (path) => {
      assert.equal(path, "/api/stop");
      return new Response("expired", { status: 401 });
    },
    async ({ action }) => {
      actions.push(action);
      return { url: "http://localhost:17778/#test-ticket" };
    },
  );
  await assert.rejects(api("/stop", {}), /地址已更新/);
  assert.deepEqual(actions, ["refreshSession", "reconnect"]);
});

// back answers what the workbench's connection says of a break.
function followed(t, back, fetcher) {
  const sent = [], asked = [];
  nativeRuntime(t, async (path, options) => {
    // The diagnostics report of a request that did not get through.
    if (path === "/api/diagnostics/events") return json({});
    sent.push(`${options.method} ${path}`);
    return fetcher(path, sent.length);
  }, () => { throw new Error("unexpected renewal"); });
  t.after(followConnection({ back: async (signal) => { asked.push(signal); return back; } }));
  return { sent, asked };
}
const plain = (text, status) => new Response(text + "\n", { status, headers: { "Content-Type": "text/plain; charset=utf-8" } });

test("a read that did not get through waits for the end of the break and is sent once more", async (t) => {
  const gateway = readFileSync(new URL("../../internal/workbench/remote_gateway.go", import.meta.url), "utf8");
  for (const [words, status] of [["与本机后台的连接已中断；已提交的操作请核对后再试", 502], ["远程连接已中断；已提交的操作请重连后核对", 502], ["The backend did not answer in time.", 504], ["", 0]]) {
    assert.ok(gateway.includes(words), "no longer the gateway's words: " + words);
    const { sent, asked } = followed(t, true, (_, turn) => {
      if (turn > 1) return json({ fine: true });
      if (words) return plain(words, status);
      throw new TypeError("Failed to fetch");
    });
    assert.deepEqual(await api("/environment/resources"), { fine: true });
    assert.deepEqual(sent, ["GET /api/environment/resources", "GET /api/environment/resources"]);
    assert.equal(asked.length, 1);
  }
  // A POST that only reads; and one more failure is one.
  const { sent } = followed(t, true, () => plain("与本机后台的连接已中断；已提交的操作请核对后再试", 502));
  await assert.rejects(api("/vault/browser", { action: "status" }, undefined, {}, { read: true }), (error) => error.gateway && !error.lost);
  assert.equal(sent.length, 2);
});

test("a session's account is read again after a break; what is sent there is not", async (t) => {
  const gone = () => plain("与本机后台的连接已中断；已提交的操作请核对后再试", 502);
  const { sent, asked } = followed(t, true, (_, turn) => turn > 1 ? json({ supported: true }) : gone());
  assert.deepEqual(await cliRequest("/sessions/one/account", { body: { action: "inspect" }, read: true }), { supported: true });
  assert.deepEqual([sent, asked.length], [["POST /api/cli/sessions/one/account", "POST /api/cli/sessions/one/account"], 1]);
  const { sent: once } = followed(t, true, gone);
  await assert.rejects(cliRequest("/sessions/one/account", { body: { action: "switch" } }), (error) => error.gateway);
  assert.equal(once.length, 1);
  // The title bar's menu and the dialog make their requests with it.
  for (const [file, name] of [["views.jsx", "terminalAccountRequest"], ["cli-sessions.jsx", "desktopSessionRequest"]])
    assert.ok(readFileSync(new URL(file, import.meta.url), "utf8").includes(`export const ${name} = cliRequest;`), file);
});

test("with the connection lost a read fails, and says the workbench has said so", async (t) => {
  const { sent } = followed(t, false, () => { throw new TypeError("Failed to fetch"); });
  await assert.rejects(api("/environment/resources"), (error) => error.unreachable && error.lost);
  assert.equal(sent.length, 1);
});

test("what the user sends, and what the backend answered itself, fails at once", async (t) => {
  for (const [path, body, options, answer] of [
    ["/terminals", {}, {}, () => { throw new TypeError("Failed to fetch"); }],
    ["/terminals", undefined, { direct: true }, () => { throw new TypeError("Failed to fetch"); }],
    ["/client/context", undefined, {}, () => { throw new TypeError("Failed to fetch"); }],
    ["/account", undefined, {}, () => { throw new TypeError("Failed to fetch"); }],
    ["/host-tools/market", undefined, {}, () => plain("插件市场读取失败", 502)],
    ["/environment/resources", undefined, {}, () => plain("boom", 500)],
  ]) {
    const { sent, asked } = followed(t, true, answer);
    await assert.rejects(api(path, body, undefined, {}, options));
    assert.deepEqual([sent.length, asked.length], [1, 0], path);
  }
});
