import test from "node:test";
import assert from "node:assert/strict";
import { measureNearExits } from "./ferry-chain.mjs";
import { loadNodes, measureNodes, noWorkingNode, TEST_LIMIT_MS } from "./node-delays.mjs";
import { nearestFirst } from "./relay-pick.mjs";

const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

// answers: node id → milliseconds (works), null (does not work), "core" (the
// core went before it was measured), "hangs" (never answers), or the error
// the whole request fails with. fits: how many nodes the backend starts
// within one request. old: a backend that does not know the bounds.
function backend(answers, { fits = Infinity, old = false } = {}) {
  const calls = [], asked = [];
  let running = 0;
  const api = async (path, body, method, headers, { signal } = {}) => {
    assert.equal(path, "/proxy/delay");
    const { node_ids, ...bounds } = body;
    calls.push(node_ids);
    asked.push(bounds);
    running += 1;
    api.most = Math.max(api.most, running);
    try {
      await wait(5);
      if (old && Object.keys(bounds).length) throw Object.assign(new Error("请求格式无效：不支持字段 within_ms"), { status: 400 });
      const started = node_ids.slice(0, fits), all = started.map((id) => answers[id]);
      const refused = all.find((answer) => answer instanceof Error);
      if (refused) throw refused;
      if (all.includes("hangs")) {
        const worked = all.some((answer) => answer > 0);
        const ms = Math.min(bounds.by_ms || Infinity, worked && bounds.settle_ms || Infinity);
        await new Promise((resolve, reject) => {
          const timer = ms < Infinity && setTimeout(resolve, ms);
          signal.addEventListener("abort", () => { clearTimeout(timer); api.cancelled += 1; reject(signal.reason); });
        });
      }
      return { results: started.filter((id) => answers[id] !== "hangs").map((node_id) => {
        const answer = answers[node_id];
        if (answer === null) return { node_id, error: "测速超时：5 秒内没有响应", failure: "timeout" };
        if (answer === "core") return { node_id, error: "代理核心未运行或无法连接", failure: "core" };
        return { node_id, delay: answer };
      }) };
    } finally {
      running -= 1;
    }
  };
  return Object.assign(api, { calls, asked, most: 0, cancelled: 0 });
}
const nodes = (count, answer) => Object.fromEntries(Array.from({ length: count }, (_, i) => ["n" + i, answer]));

test("many nodes that time out do not hide the one that works", async () => {
  const answers = nodes(42, null);
  answers.n33 = 120;
  const api = backend(answers, { fits: 10 });
  const shown = [];
  const { results, best } = await measureNodes(api, Object.keys(answers), { onResult: (r) => shown.push([r.node_id, r.failure]) });
  assert.equal(best, "n33");
  // One request after the other: more at once would leave the page none of
  // its connections for anything else. Each names all that is left.
  assert.equal(api.most, 1);
  assert.deepEqual(api.calls.map((ids) => ids.length), [42, 32, 22, 12, 2]);
  assert.equal(results.filter((r) => r.error).length, 41);
  assert.deepEqual(shown.slice(0, 2), [["n0", "timeout"], ["n1", "timeout"]]);
});

test("the backend is told when to reply, the first time soon", async () => {
  const api = backend(nodes(12, 50), { fits: 4 });
  const told = [];
  await measureNodes(api, Object.keys(nodes(12)), { settle: 0, limit: 0, onResult: () => told.push(api.calls.length) });
  assert.deepEqual(told, [1, 1, 1, 1, 2, 2, 2, 2, 3, 3, 3, 3]);
  assert.deepEqual(api.asked, [{ by_ms: 3000 }, { within_ms: 10_000 }, { within_ms: 10_000 }]);
  const all = backend(nodes(350, 50));
  await measureNodes(all, Object.keys(nodes(350)), { settle: 0, limit: 0 });
  assert.deepEqual(all.calls.map((ids) => ids.length), [300, 50]);
  const few = backend(nodes(4, 50));
  await measureNodes(few, Object.keys(nodes(4)), { settle: 0, limit: 0 });
  assert.deepEqual(few.asked, [{ within_ms: 10_000 }]);
  const bounded = backend({ a: null, b: 60, c: 70, d: 70, e: 70 }, { fits: 2 });
  await measureNodes(bounded, ["a", "b", "c", "d", "e"], { settle: 4000, limit: 9000 });
  assert.deepEqual(bounded.asked[0], { settle_ms: 4000, by_ms: 3000 });
  // One worked: what is left of its time bounds the next request.
  assert.deepEqual(Object.keys(bounded.asked[1]), ["within_ms", "by_ms"]);
  assert.ok(bounded.asked[1].by_ms > 3800 && bounded.asked[1].by_ms <= 4060);
});

test("soon after the first node that works, the fastest so far is taken", async () => {
  const api = backend({ a: 3, b: 1, c: null, d: "hangs", e: 2, f: 1 }, { fits: 5 });
  const shown = [];
  const { results, best } = await measureNodes(api, ["a", "b", "c", "d", "e", "f"], { settle: 60, onResult: (r) => shown.push(r.node_id) });
  // The one that hangs costs neither the others' results nor another request.
  assert.equal(best, "b");
  assert.deepEqual(results.map((r) => r.node_id), ["a", "b", "c", "e"]);
  assert.deepEqual(shown, ["a", "b", "c", "e"]);
  assert.equal(api.cancelled, 0);
});

test("a node that had not answered at the first reply is measured again, after the others", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const calls = [];
  const api = async (path, { node_ids, ...bounds }) => {
    calls.push([node_ids, bounds]);
    // The first time a and c hang; e had no turn yet.
    return { results: (calls.length === 1 ? ["b", "d"] : node_ids).map((node_id) => ({ node_id, delay: 50 })) };
  };
  const { results } = await measureNodes(api, ["a", "b", "c", "d", "e"], { settle: 0, limit: 0 });
  assert.deepEqual(calls, [[["a", "b", "c", "d", "e"], { by_ms: 3000 }], [["e", "a", "c"], { within_ms: 10_000 }]]);
  assert.deepEqual(results.map((r) => r.node_id), ["b", "d", "e", "a", "c"]);
  // Nothing at all in the first three seconds is not the end; nothing in a
  // later request is.
  const silent = [];
  await measureNodes(async (path, body) => { silent.push(body.node_ids.length); return { results: [] }; }, ["a", "b", "c", "d", "e"], { settle: 0, limit: 0 });
  assert.deepEqual(silent, [5, 5]);
});

test("a time limit ends a test in which nothing works", async () => {
  const api = backend({ a: null, b: null, c: null, d: null, e: "hangs" });
  const { results, best } = await measureNodes(api, ["a", "b", "c", "d", "e"], { limit: 60 });
  assert.equal(best, "");
  assert.deepEqual(results.map((r) => r.node_id), ["a", "b", "c", "d"]);
  assert.deepEqual([api.calls.length, api.cancelled], [1, 0]);
});

test("a test in which nothing works has a time limit of its own", async (t) => {
  // A backend that does not reply in time is given up a little later.
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const api = (path, body, method, headers, { signal }) => new Promise((_, reject) => signal.addEventListener("abort", () => reject(signal.reason)));
  let done = null;
  const run = measureNodes(api, Object.keys(nodes(300))).then((found) => { done = found; });
  const turns = () => new Promise((resolve) => setImmediate(resolve));
  await turns();
  t.mock.timers.tick(TEST_LIMIT_MS + 1999);
  await turns();
  assert.equal(done, null);
  t.mock.timers.tick(1);
  await run;
  assert.equal(done.best, "");
});

test("a backend that does not know the bounds is asked for four at a time", async () => {
  const api = backend(nodes(10, 50), { old: true });
  const { results } = await measureNodes(api, Object.keys(nodes(10)), { settle: 0, limit: 0 });
  assert.equal(results.length, 10);
  assert.deepEqual(api.calls.map((ids) => ids.length), [10, 4, 4, 2]);
  assert.deepEqual(api.asked, [{ by_ms: 3000 }, {}, {}, {}]);
});

test("the failure says how many nodes were tested when the rest were not", () => {
  assert.equal(noWorkingNode(46, 46), "前置订阅没有可用节点");
  assert.equal(noWorkingNode(48, 300), "前置订阅没有可用节点（已测 48/300 个）");
});

test("the computer's network or the core is not a node that does not work", async () => {
  const network = Object.assign(new Error("没有可用的物理网卡"), { status: 409 });
  const api = backend({ a: null, b: null, c: null, d: null, e: network, f: null, g: null, h: null, i: null });
  await assert.rejects(measureNodes(api, ["a", "b", "c", "d", "e", "f", "g", "h", "i"]), (error) => error === network);
  assert.equal(api.calls.length, 1);
});

test("a core that goes during a request is not the nodes' failure", async () => {
  const api = backend({ a: 90, b: "core", c: null, d: "core", e: 1 }, { fits: 4 });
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
  assert.equal(api.calls.length, 1);
  // No status at all: the backend could not be reached.
  await assert.rejects(measureNodes(backend({ a: new Error("连接已中断") }), ["a"]), /连接已中断/);
  // A node that worked before it can still be used, and the failure is told.
  const later = backend({ a: 50, b: null, c: null, d: null, e: gone }, { fits: 4 });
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
  assert.deepEqual(api.calls, [["a", "gone", "c", "d", "e"], ["a", "gone", "c", "d"], ["a"], ["gone"], ["c"], ["d"], ["e"]]);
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
