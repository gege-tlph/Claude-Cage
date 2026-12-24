import test from "node:test";
import assert from "node:assert/strict";
import { ENVIRONMENT_TOOLS_CONFIRM, FERRY_LOCAL_ROUTE_REMOVED_CONFIRM, FERRY_ROUTE_REMOVED_CONFIRM, LOCAL_ROUTE_REMOVED_CONFIRM, ROUTE_REMOVED_CONFIRM, TOOL_CANCELED, confirmRouteRemoved, patient, reapplyNode, refreshSource, restartEnvironment, runFerryJob, settleJob, updateEnvironmentTools, waitForJob } from "./failure-flows.mjs";

// A fake /status that runs job "r1" for a given number of reads.
function backend(reads) {
  const calls = [];
  const api = async (path) => {
    calls.push(path);
    if (path !== "/status") throw new Error(path);
    reads -= 1;
    return { job: { id: "r1", running: reads > 0, error: "" } };
  };
  return { api, calls };
}

test("settleJob waits for the running job to end", async () => {
  const { api, calls } = backend(3);
  const job = await settleJob(api, 0);
  assert.equal(job?.id, "r1");
  assert.equal(job.running, false);
  assert.ok(calls.length >= 3);
});

test("settleJob returns at once when nothing runs", async () => {
  const { api, calls } = backend(0);
  assert.equal(await settleJob(api), null);
  assert.deepEqual(calls, ["/status"]);
});

// A fake backend for 更新环境工具: POST /environment/tools starts job "t1",
// which ends as ended says.
function toolsBackend(ended) {
  const calls = [];
  const api = async (path, body) => {
    calls.push(path);
    if (path === "/environment/tools") { assert.deepEqual(body, {}); return { id: "t1" }; }
    if (path === "/status") return { job: { id: "t1", running: false, ...ended } };
    throw new Error(path);
  };
  return { api, calls };
}

test("updateEnvironmentTools asks first, then waits for the update to end", async () => {
  const asked = [];
  const { api, calls } = toolsBackend({ error: "" });
  const job = await updateEnvironmentTools(api, async (options) => { asked.push(options); return true; });
  assert.equal(job.id, "t1");
  assert.deepEqual(asked, [ENVIRONMENT_TOOLS_CONFIRM]);
  assert.deepEqual(calls, ["/environment/tools", "/status"]);
});

test("updateEnvironmentTools does nothing when the user declines", async () => {
  const { api, calls } = toolsBackend({ error: "" });
  assert.equal(await updateEnvironmentTools(api, async () => false), TOOL_CANCELED);
  assert.deepEqual(calls, []);
});

test("updateEnvironmentTools throws the update's own failure", async () => {
  const failure = { lead: "更新环境工具失败", reason: "原因未识别" };
  const { api } = toolsBackend({ error: "更新环境工具失败，原因未识别。", failure });
  await assert.rejects(updateEnvironmentTools(api, async () => true), (error) => error.failure === failure && error.jobEnded);
});

// A fake backend for reapplyNode: GET /proxy returns proxy, POST /proxy/route
// records its body and starts job "a1", which has ended.
function proxyBackend(proxy) {
  const posted = [];
  const api = async (path, body) => {
    if (path === "/proxy") return proxy;
    if (path === "/proxy/route") { posted.push(body); return { id: "a1" }; }
    if (path === "/status") return { job: { id: "a1", running: false, error: "" } };
    throw new Error(path);
  };
  return { api, posted };
}

test("reapplyNode sends a fixed chain as node IDs", async () => {
  const { api, posted } = proxyBackend({ route: ["relay", "exit"], port: 7890 });
  await reapplyNode(api);
  assert.deepEqual(posted, [{ node_ids: ["relay", "exit"], port: 7890 }]);
});

test("reapplyNode sends a chain with an auto 前置 as hops, not the group's name", async () => {
  const { api, posted } = proxyBackend({
    route: ["CAGE-RELAY-0", "exit"],
    route_hops: [{ relay: { strategy: "url-test", source_id: "air" } }, { node_id: "exit" }],
    port: 7890,
  });
  await reapplyNode(api);
  assert.deepEqual(posted, [{ hops: [{ relay: { strategy: "url-test", source_id: "air" } }, { node_id: "exit" }], port: 7890 }]);
});

test("reapplyNode falls back to the selected node", async () => {
  const { api, posted } = proxyBackend({ selected: "exit", port: 7890 });
  await reapplyNode(api);
  assert.deepEqual(posted, [{ node_ids: ["exit"], port: 7890 }]);
});

// A fake backend for refreshSource: the first update drops a node of the
// applied route (recovery proxy-route-removed); confirming it with
// confirm_refresh succeeds.
function refreshBackend() {
  const posted = [];
  let last = null;
  const api = async (path, body) => {
    if (path === "/proxy/refresh") {
      posted.push(body);
      last = body.confirm_refresh
        ? { id: "u" + posted.length, running: false, error: "" }
        : { id: "u" + posted.length, running: false, error: "更新订阅失败", recovery: "proxy-route-removed" };
      return { id: last.id };
    }
    if (path === "/status") return { job: last };
    throw new Error(path);
  };
  return { api, posted };
}

test("refreshSource asks before an update that drops the applied route, then disconnects", async () => {
  const { api, posted } = refreshBackend();
  const asked = [];
  const job = await refreshSource(api, "air", false, false, async (options) => { asked.push(options); return true; });
  assert.deepEqual(asked, [ROUTE_REMOVED_CONFIRM]);
  assert.deepEqual(posted, [
    { id: "air", host_download: false, via_node: false },
    { id: "air", confirm_refresh: "u1" },
  ]);
  assert.equal(job.error, "");
  assert.equal(job.routeDropped, true);
});

test("refreshSource keeps the route when the user declines", async () => {
  const { api, posted } = refreshBackend();
  assert.equal(await refreshSource(api, "air", true, false, async () => false), TOOL_CANCELED);
  assert.deepEqual(posted, [{ id: "air", host_download: true, via_node: false }]);
});

test("refreshSource without a confirmation keeps the update refused", async () => {
  const { api, posted } = refreshBackend();
  await assert.rejects(refreshSource(api, "air"), (error) => error.jobEnded === true);
  assert.equal(posted.length, 1);
});

// A fake backend with a Ferry chain (a 前置 node, then a Ferry exit) whose
// 前置 node the airport subscription dropped. vmRunning: the environment
// runs but is not ready (an install that failed after the VM started).
function ferryBackend({ vmRunning = false, known = {} } = {}) {
  // A relay in the exit's region is kept at once (applyWorkingChain).
  const relays = [{ id: "au", name: "🇦🇺 AU 01" }, { id: "jp", name: "🇯🇵 JP" }];
  const proxy = {
    running: true, selected: "ss", route: ["gone", "ss"],
    sources: [
      { id: "air", name: "前置订阅", remote: true, nodes: relays },
      { id: "f", name: "Ferry", remote: true, nodes: [{ id: "ss", name: "🇦🇺 AU" }] },
    ],
  };
  const posted = [];
  let last = null, id = 0;
  const api = async (path, body) => {
    if (path === "/proxy") return proxy;
    if (path === "/ferry") return { source: "f", exits: [{ name: "🇦🇺 AU", region: "AU" }], ...known };
    if (path === "/proxy/delay") {
      const delay = (id) => ({ au: 80, jp: 120 })[id] || 200;
      return body.node_ids ? { results: body.node_ids.map((id) => ({ node_id: id, delay: delay(id) })) } : { delay: delay(body.node_id) };
    }
    if (path === "/status") return { job: last, vm_running: vmRunning, ready: false };
    if (path === "/proxy/refresh" || path === "/proxy/route" || path === "/start" || path === "/safety/check") {
      posted.push([path, body]);
      if (path === "/proxy/route") { proxy.route = body.node_ids; proxy.selected = body.node_ids.at(-1); }
      id += 1;
      last = path === "/proxy/refresh" && !body.confirm_refresh
        ? { id: "j" + id, running: false, error: "更新订阅失败", recovery: "proxy-route-removed" }
        : { id: "j" + id, running: false, error: "" };
      return { id: last.id };
    }
    throw new Error(path);
  };
  const paths = () => posted.map(([path, body]) => path + " " + (body?.confirm_refresh || (body?.node_ids || []).join(">") || body?.id || ""));
  return { api, paths };
}

// The confirmation says the chain is paired again, and after the update it
// is, from the updated nodes (restoreFerry).
test("refreshSource pairs a Ferry chain again after the confirmed update", async () => {
  const { api, paths } = ferryBackend();
  const asked = [];
  const job = await refreshSource(api, "air", false, false, async (options) => { asked.push(options); return true; });
  assert.deepEqual(asked, [FERRY_ROUTE_REMOVED_CONFIRM]);
  assert.deepEqual(paths(), ["/proxy/refresh air", "/proxy/refresh j1", "/proxy/route au>ss"]);
  assert.equal(job.ferryRepaired, true);
  assert.equal(job.routeDropped, undefined);
});

// In the first-run wizard (recheck false) the chain is paired again only:
// a running environment that is not ready is not started (cage-4d).
test("refreshSource in the wizard pairs the Ferry chain again without starting the environment", async () => {
  const wizard = ferryBackend({ vmRunning: true });
  await refreshSource(wizard.api, "air", false, false, async () => true, { recheck: false });
  assert.deepEqual(wizard.paths(), ["/proxy/refresh air", "/proxy/refresh j1", "/proxy/route au>ss"]);
  // Elsewhere the network is checked again after the repair.
  const workbench = ferryBackend({ vmRunning: true });
  await refreshSource(workbench.api, "air", false, false, async () => true);
  assert.equal(workbench.paths().at(-1), "/start ");
});

// An account Ferry no longer serves is not a chain to pair again: the plain
// confirmation, and the route stays dropped.
test("refreshSource keeps the plain confirmation when Ferry no longer serves the account", async () => {
  for (const known of [{ account_off: "disabled" }, { revoked: 1 }, { subscription_off: true }]) {
    const { api, paths } = ferryBackend({ known });
    const asked = [];
    const job = await refreshSource(api, "air", false, false, async (options) => { asked.push(options); return true; });
    assert.deepEqual(asked, [ROUTE_REMOVED_CONFIRM], JSON.stringify(known));
    assert.equal(job.routeDropped, true);
    assert.deepEqual(paths(), ["/proxy/refresh air", "/proxy/refresh j1"]);
  }
});

// A backend where job "f1" was replaced by "f2": /agent/jobs/f1 has how it
// ended, or answers 410 once it is no longer known (audit 12-12 UI L6).
function replacedBackend(before) {
  return async (path) => {
    if (path === "/status") return { job: { id: "f2", running: true } };
    if (path === "/agent/jobs/f1") {
      if (!before) throw Object.assign(new Error("Original job no longer available"), { status: 410 });
      return before;
    }
    throw new Error(path);
  };
}

test("waitForJob reads how a replaced job ended", async () => {
  const done = { id: "f1", running: false, error: "" };
  assert.deepEqual(await waitForJob(replacedBackend(done), "f1", 0), done);
  assert.equal(await waitForJob(replacedBackend(null), "f1", 0), null);
});

test("runFerryJob takes a replaced job by how it ended, never as applied when unknown", async () => {
  const applied = { id: "f1", running: false, error: "" };
  assert.deepEqual(await runFerryJob(replacedBackend(applied), { id: "f1" }, { interval: 0 }), applied);
  const failed = { id: "f1", running: false, error: "更新失败", recovery: "proxy-route-removed", failure: { title: "x" } };
  await assert.rejects(runFerryJob(replacedBackend(failed), { id: "f1" }, { interval: 0 }), (e) => e.jobEnded && e.recovery === "proxy-route-removed" && e.failure?.title === "x");
  await assert.rejects(runFerryJob(replacedBackend(null), { id: "f1" }, { interval: 0 }), /操作已被其他任务替代/);
  await assert.rejects(runFerryJob(replacedBackend({ id: "f1", running: false, canceled: true }), { id: "f1" }, { interval: 0 }), /已取消/);
  await assert.rejects(runFerryJob(replacedBackend(null), {}, { interval: 0 }), /操作未返回任务编号/);
});

test("a local import asks about the new configuration, not the subscription", async () => {
  for (const [ferry, expected] of [[false, LOCAL_ROUTE_REMOVED_CONFIRM], [true, FERRY_LOCAL_ROUTE_REMOVED_CONFIRM]]) {
    const proxy = ferry
      ? { sources: [{ id: "ferry", name: "Ferry", remote: true, nodes: [{ id: "exit" }] }], selected: "exit", route: ["relay", "exit"] }
      : {};
    const asked = [];
    const api = async (path) => path === "/proxy" ? proxy : {};
    await confirmRouteRemoved(api, async (question) => { asked.push(question); return false; }, { local: true });
    assert.equal(asked.length, 1);
    assert.doesNotMatch(asked[0].title + asked[0].body + asked[0].confirm, /订阅/);
    assert.deepEqual(asked, [expected]);
  }
});

// A backend with the environment running and one job slot: refusals answers
// that many restarts with 409, stops ends the environment meanwhile.
function restartBackend({ refusals = 0, running = true, ended = {} } = {}) {
  const calls = [];
  let job = { id: "route", running: false };
  const api = async (path, body) => {
    if (body !== undefined) calls.push(path);
    if (path === "/status") return { vm_running: running, job };
    if (path === "/environment/restart") {
      if (refusals-- > 0) throw Object.assign(new Error("另一个操作仍在进行，请稍候"), { status: 409 });
      job = { id: "r1", running: false, ...ended };
      return { id: "r1" };
    }
    throw new Error(path);
  };
  return { api, calls };
}

test("restartEnvironment is one job, waited for to its end", async () => {
  const { api, calls } = restartBackend();
  assert.equal((await restartEnvironment(api, 0)).id, "r1");
  assert.deepEqual(calls, ["/environment/restart"]);
  await assert.rejects(restartEnvironment(restartBackend({ ended: { error: "虚拟机没有启动" } }).api, 0), (e) => e.jobEnded && e.message === "虚拟机没有启动");
  await assert.rejects(restartEnvironment(restartBackend({ ended: { canceled: true } }).api, 0), (e) => e.canceled);
});

test("restartEnvironment waits for a job that came first, and leaves a stopped environment stopped", async () => {
  const busy = restartBackend({ refusals: 1 });
  assert.equal((await restartEnvironment(busy.api, 0)).id, "r1");
  assert.equal(busy.calls.length, 2);
  const stuck = restartBackend({ refusals: 9 });
  await assert.rejects(restartEnvironment(stuck.api, 0), /另一个操作仍在进行/);
  assert.equal(stuck.calls.length, 3);
  const stopped = restartBackend({ running: false });
  assert.equal(await restartEnvironment(stopped.api, 0), null);
  assert.deepEqual(stopped.calls, []);
});

test("patient asks a read again while the backend is out of reach, never a request", async () => {
  let away = 2;
  const calls = [];
  const api = async (path, body) => {
    calls.push([path, body]);
    if (away-- > 0) throw Object.assign(new Error("连接中断"), { unreachable: true });
    return "ok";
  };
  assert.equal(await patient(api, 0)("/status"), "ok");
  assert.equal(calls.length, 3);
  away = 1;
  await assert.rejects(patient(api, 0)("/environment/restart", {}), /连接中断/);
  await assert.rejects(patient(async () => { throw Object.assign(new Error("无效"), { status: 400 }); }, 0)("/status"), /无效/);
});
