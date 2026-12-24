import test from "node:test";
import assert from "node:assert/strict";
import { measureNearExits } from "./ferry-chain.mjs";
import { loadNodes, measureNodes, noWorkingNode, TEST_LIMIT_MS } from "./node-delays.mjs";
import { nearestFirst } from "./relay-pick.mjs";

const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

// answers: node id → milliseconds (works), null (does not work), "core" (the
// core went before it was measured), "hangs" (waits until cancelled), or the
// error the whole request fails with.
function backend(answers) {
  const calls = [];
  let running = 0;
  const api = async (path, body, method, headers, { signal } = {}) => {
    assert.equal(path, "/proxy/delay");
    assert.deepEqual(Object.keys(body), ["node_ids"]);
    calls.push(body.node_ids);
    running += 1;
    api.most = Math.max(api.most, running);
    try {
      const all = body.node_ids.map((id) => answers[id]);
      if (all.includes("hangs")) {
        await new Promise((_, reject) => signal.addEventListener("abort", () => { api.cancelled += 1; reject(signal.reason); }));
      }
      await wait(5);
      const refused = all.find((answer) => answer instanceof Error);
      if (refused) throw refused;
      return { results: body.node_ids.map((node_id) => {
        const answer = answers[node_id];
        if (answer === null) return { node_id, error: "测速超时：5 秒内没有响应", failure: "timeout" };
        if (answer === "core") return { node_id, error: "代理核心未运行或无法连接", failure: "core" };
        return { node_id, delay: answer };
      }) };
    } finally {
      running -= 1;
    }
  };
  return Object.assign(api, { calls, most: 0, cancelled: 0 });
}

test("many nodes that time out do not hide the one that works", async () => {
  const answers = Object.fromEntries(Array.from({ length: 42 }, (_, i) => ["n" + i, null]));
  answers.n33 = 120;
  const api = backend(answers);
  const shown = [];
  const { results, best } = await measureNodes(api, Object.keys(answers), { onResult: (r) => shown.push([r.node_id, r.failure]) });
  assert.equal(best, "n33");
  // Four nodes at most in a request, one request after the other: more at once
  // would leave the page none of its connections for anything else.
  assert.equal(api.most, 1);
  assert.deepEqual(api.calls.map((ids) => ids.length), [...Array(10).fill(4), 2]);
  assert.deepEqual(api.calls.flat(), Object.keys(answers));
  assert.equal(results.filter((r) => r.error).length, 41);
  assert.deepEqual(shown.slice(0, 2), [["n0", "timeout"], ["n1", "timeout"]]);
});

test("each request's nodes are told as it is answered", async () => {
  const api = backend(Object.fromEntries(Array.from({ length: 12 }, (_, i) => ["n" + i, 50 + i])));
  const told = [];
  await measureNodes(api, Array.from({ length: 12 }, (_, i) => "n" + i), { settle: 0, limit: 0, onResult: () => told.push(api.calls.length) });
  assert.deepEqual(told, [1, 1, 1, 1, 2, 2, 2, 2, 3, 3, 3, 3]);
});

test("soon after the first node that works, the fastest so far is taken", async () => {
  const api = backend({ a: 300, b: 80, c: null, d: null, e: "hangs", f: 1, g: 1, h: 1, i: 1 });
  const shown = [];
  const { results, best } = await measureNodes(api, ["a", "b", "c", "d", "e", "f", "g", "h", "i"], { settle: 60, onResult: (r) => shown.push(r.node_id) });
  assert.equal(best, "b");
  // What was not answered is neither a result nor still running.
  assert.deepEqual(results.map((r) => r.node_id), ["a", "b", "c", "d"]);
  assert.deepEqual(shown, ["a", "b", "c", "d"]);
  await wait(20);
  assert.equal(api.cancelled, 1);
  assert.equal(api.calls.length, 2);
});

test("a time limit ends a test in which nothing works", async () => {
  const api = backend({ a: null, b: null, c: null, d: null, e: "hangs" });
  const { results, best } = await measureNodes(api, ["a", "b", "c", "d", "e"], { limit: 60 });
  assert.equal(best, "");
  assert.deepEqual(results.map((r) => r.node_id), ["a", "b", "c", "d"]);
  await wait(10);
  assert.equal(api.cancelled, 1);
});

test("a test in which nothing works has a time limit of its own", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const ids = Array.from({ length: 300 }, (_, i) => "n" + i);
  const api = backend(Object.fromEntries(ids.map((id) => [id, "hangs"])));
  let done = null;
  const run = measureNodes(api, ids).then((found) => { done = found; });
  const turns = () => new Promise((resolve) => setImmediate(resolve));
  await turns();
  t.mock.timers.tick(TEST_LIMIT_MS - 1);
  await turns();
  assert.equal(done, null);
  t.mock.timers.tick(1);
  await run;
  assert.equal(done.best, "");
  assert.equal(api.cancelled, 1);
});

test("the failure says how many nodes were tested when the rest were not", () => {
  assert.equal(noWorkingNode(46, 46), "前置订阅没有可用节点");
  assert.equal(noWorkingNode(48, 300), "前置订阅没有可用节点（已测 48/300 个）");
});

test("the computer's network or the core is not a node that does not work", async () => {
  const network = Object.assign(new Error("没有可用的物理网卡"), { status: 409 });
  const api = backend({ a: null, b: null, c: null, d: null, e: network, f: null, g: null, h: null, i: null });
  await assert.rejects(measureNodes(api, ["a", "b", "c", "d", "e", "f", "g", "h", "i"]), (error) => error === network);
  assert.ok(!api.calls.flat().includes("i"));
});

test("a core that goes during a request is not the nodes' failure", async () => {
  const api = backend({ a: 90, b: "core", c: null, d: "core", e: 1 });
  const { results, best, failure } = await measureNodes(api, ["a", "b", "c", "d", "e"]);
  assert.equal(best, "a");
  assert.deepEqual(results.map((r) => r.node_id), ["a", "c"]);
  assert.match(failure.message, /代理核心未运行/);
  assert.equal(api.calls.length, 1);
});

test("a failure of the backend is not a node that does not work", async () => {
  const gone = Object.assign(new Error("已锁定"), { status: 423 });
  const api = backend({ a: null, b: null, c: null, d: null, e: gone, f: null, g: null, h: null, i: null });
  await assert.rejects(measureNodes(api, ["a", "b", "c", "d", "e", "f", "g", "h", "i"]), (error) => error === gone);
  assert.ok(!api.calls.flat().includes("i"));
  // No status at all: the backend could not be reached.
  await assert.rejects(measureNodes(backend({ a: new Error("连接已中断") }), ["a"]), /连接已中断/);
  // A node that worked before it can still be used, and the failure is told.
  const later = backend({ a: 50, b: null, c: null, d: null, e: gone });
  const found = await measureNodes(later, ["a", "b", "c", "d", "e"]);
  assert.equal(found.best, "a");
  assert.equal(found.failure, gone);
});

test("a node that is gone from the list fails alone, not the others asked with it", async () => {
  const missing = Object.assign(new Error("节点不存在"), { status: 400 });
  const api = backend({ a: 70, gone: missing, c: 60, d: null, e: 90 });
  const { results, best, failure } = await measureNodes(api, ["a", "gone", "c", "d", "e"]);
  assert.equal(best, "c");
  assert.equal(failure, null);
  assert.deepEqual(results.map((r) => [r.node_id, r.delay || r.error]), [["a", 70], ["gone", "节点不存在"], ["c", 60], ["d", "测速超时：5 秒内没有响应"], ["e", 90]]);
  assert.equal(api.most, 1);
});

test("nothing more starts after the page is left, and the request under way ends", async () => {
  let alive = true;
  const api = backend({ a: null, b: null, c: null, d: null, e: null });
  const run = measureNodes(api, ["a", "b", "c", "d", "e"], { alive: () => alive });
  alive = false;
  await run;
  assert.equal(api.calls.length, 1);
  alive = true;
  const slow = backend({ a: "hangs" });
  const left = measureNodes(slow, ["a"], { alive: () => alive });
  await wait(20);
  alive = false;
  const { results, failure } = await left;
  assert.equal(slow.cancelled, 1);
  assert.deepEqual([results, failure], [[], null]);
});

test("loadNodes goes on past a first node that does not work", async () => {
  const proxy = { running: true, selected: "first" };
  const api = async () => proxy;
  const failed = (props) => async () => { throw Object.assign(new Error("外网尚未恢复"), props); };
  assert.equal(await loadNodes(api, async () => {}, "first"), true);
  // Applied, but its network check failed.
  assert.equal(await loadNodes(api, failed({ jobEnded: true }), "first"), false);
  // Not applied, the core not running, or the job never ran: a real failure.
  await assert.rejects(loadNodes(api, failed({ jobEnded: true }), "other"), /外网尚未恢复/);
  proxy.running = false;
  await assert.rejects(loadNodes(api, failed({ jobEnded: true }), "first"), /外网尚未恢复/);
  proxy.running = true;
  await assert.rejects(loadNodes(api, failed({}), "first"), /外网尚未恢复/);
});

test("nearestFirst: the exits' regions first, then the nearest, in turns", () => {
  const nodes = ["🇺🇸 US", "🇯🇵 JP", "无地区", "🇦🇺 AU 1", "🇳🇿 NZ", "🇦🇺 AU 2"].map((name) => ({ id: name, name }));
  const names = (regions) => nearestFirst(regions, nodes).map((node) => node.name);
  assert.deepEqual(names(["AU"]).slice(0, 4), ["🇦🇺 AU 1", "🇦🇺 AU 2", "🇳🇿 NZ", "🇯🇵 JP"]);
  assert.equal(names(["AU"]).at(-1), "无地区");
  assert.deepEqual(names(["US", "AU", "US"]).slice(0, 4), ["🇺🇸 US", "🇦🇺 AU 1", "🇯🇵 JP", "🇦🇺 AU 2"]);
  assert.equal(new Set(names(["US", "AU"])).size, nodes.length);
  // No region known: the order is kept.
  assert.deepEqual(names(["", undefined]), nodes.map((node) => node.name));
  assert.deepEqual(nearestFirst(["AU"], []), []);
});

test("measureNearExits adds the relays near the exits that were not measured", async () => {
  const candidates = [
    { id: "us", name: "🇺🇸 US" }, { id: "jp", name: "🇯🇵 JP" },
    { id: "off", name: "🇦🇺 AU 0", blocked_reason: "已停用" }, { id: "au", name: "🇦🇺 AU 1" },
  ];
  const exits = [{ node: { id: "x", name: "🇦🇺 AU" }, info: { name: "🇦🇺 AU", region: "AU" } }];
  const results = [{ node_id: "us", delay: 60 }];
  const api = backend({ au: 150, jp: 90 });
  const all = await measureNearExits(api, { exits, candidates, results });
  assert.deepEqual(api.calls, [["au", "jp"]]);
  assert.deepEqual(all.map((r) => r.node_id).sort(), ["au", "jp", "us"]);
  // Everything was measured: no request, no wait.
  const done = backend({});
  assert.equal(await measureNearExits(done, { exits, candidates, results: all }), all);
  assert.deepEqual(done.calls, []);
});
