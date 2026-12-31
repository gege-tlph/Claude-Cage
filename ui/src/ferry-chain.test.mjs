import test from "node:test";
import assert from "node:assert/strict";
import { RELAY_SOURCE, applyWorkingChain, chainCandidates, chooseFerryManual, exclusiveFerryRun, ferryChainInUse, ferrySkippedExits, ferryStoppedPartWay, ferryUsageExpired, orderedExits, restoreFerryChain, routeIs, savedRoute, startCore, takeFerryExit } from "./ferry-chain.mjs";

// The customer's case (2026-11-29): Ferry lists its VLESS exit first, which
// no paid airport node carries; the Shadowsocks exit works.
const ferryNodes = [
  { id: "vless", name: "🇦🇺 AU", site: "au" },
  { id: "ss", name: "🇦🇺 AU · SS", site: "au" },
  { id: "old", name: "🇯🇵 JP", blocked_reason: "已停用" },
];
const ferryExits = [{ name: "🇦🇺 AU", region: "AU" }, { name: "🇦🇺 AU · SS", region: "AU" }];
const relays = [
  { id: "au", name: "🇦🇺 澳大利亚Y01" },
  { id: "hk", name: "🇭🇰 香港Y02 | IEPL" },
  { id: "jp", name: "🇯🇵 日本Y01 | IEPL" },
  { id: "dead", name: "🇦🇺 澳大利亚Y02" },
];
const results = [
  { node_id: "au", delay: 134 },
  { node_id: "hk", delay: 72 },
  { node_id: "jp", delay: 121 },
  { node_id: "dead", error: "测速超时" },
];

// severalAtOnce answers a test of several nodes (node_ids) with what api
// answers for each of them.
const severalAtOnce = (api) => async (path, body) => {
  if (path !== "/proxy/delay" || !body.node_ids) return api(path, body);
  return { results: await Promise.all(body.node_ids.map((node_id) => api(path, { node_id })
    .then((answer) => ({ node_id, delay: answer.delay }), (error) => ({ node_id, error: error.message })))) };
};

test("the Ferry exits the last update skipped are named once each, with their reasons", () => {
  const source = { skipped: [
    { index: 1, name: "🇦🇺 AU", reason: "节点端口应为 1–65535" },
    { index: 3, name: "", reason: "缺少节点名称" },
    { index: 4, name: "🇦🇺 AU", reason: "节点端口应为 1–65535" },
  ] };
  assert.deepEqual(ferrySkippedExits(source).map((issue) => [issue.name, issue.reason]), [["🇦🇺 AU", "节点端口应为 1–65535"]]);
  assert.deepEqual(ferrySkippedExits({ skipped: [] }), []);
  assert.deepEqual(ferrySkippedExits(null), []);
});

test("exits keep Ferry's order, blocked ones are left out, and the one in use can go first", () => {
  assert.deepEqual(orderedExits(ferryNodes, ferryExits).map((e) => e.node.id), ["vless", "ss"]);
  assert.equal(orderedExits(ferryNodes, ferryExits)[0].info.region, "AU");
  assert.deepEqual(orderedExits(ferryNodes, ferryExits, ferryNodes[1]).map((e) => e.node.id), ["ss", "vless"]);
  assert.deepEqual(orderedExits(ferryNodes, []).map((e) => e.node.id), ["vless", "ss"]);
});

test("pairs go round by round: every exit with its best relay before any second best", () => {
  const pairs = chainCandidates({ exits: orderedExits(ferryNodes, ferryExits), candidates: relays, results });
  assert.deepEqual(pairs.map((p) => `${p.relay.node.id}>${p.exit.id}`), [
    "au>vless", "au>ss", // the same-region relay first
    "hk>vless", "hk>ss", // then the fastest anywhere
    "jp>vless", "jp>ss",
  ]);
  assert.equal(pairs[0].relay.sameRegion, true);
  assert.equal(pairs[2].relay.sameRegion, false);
  assert.equal(chainCandidates({ exits: orderedExits(ferryNodes, ferryExits), candidates: relays, results, maxTries: 3 }).length, 3);
  assert.deepEqual(chainCandidates({ exits: orderedExits(ferryNodes, ferryExits), candidates: relays, results: [] }), []);
});

test("the first pair whose exit answers is kept", async () => {
  const pairs = chainCandidates({ exits: orderedExits(ferryNodes, ferryExits), candidates: relays, results });
  const applied = [];
  const chosen = await applyWorkingChain({
    pairs,
    apply: async ({ relay, exit }) => applied.push(`${relay.node.id}>${exit.id}`),
    probe: async ({ exit }) => { if (exit.id === "vless") throw new Error("测速超时"); },
  });
  assert.deepEqual(applied, ["au>vless", "au>ss"]);
  assert.equal(chosen.relay.node.id, "au");
  assert.equal(chosen.exit.id, "ss");
});

test("no working pair gives null after trying them all; a failed apply stops the search", async () => {
  const pairs = chainCandidates({ exits: orderedExits(ferryNodes, ferryExits), candidates: relays, results });
  let tries = 0;
  assert.equal(await applyWorkingChain({ pairs, apply: async () => tries++, probe: async () => { throw new Error("x"); } }), null);
  assert.equal(tries, pairs.length);
  await assert.rejects(applyWorkingChain({ pairs, apply: async () => { throw new Error("任务被占用"); }, probe: async () => {} }), /任务被占用/);
});

test("an apply job that ran and failed (its network check) is that pair's failure", async () => {
  const pairs = chainCandidates({ exits: orderedExits(ferryNodes, ferryExits), candidates: relays, results });
  const chosen = await applyWorkingChain({
    pairs,
    apply: async ({ exit }) => { if (exit.id === "vless") throw Object.assign(new Error("联网检查未通过"), { jobEnded: true }); },
    probe: async ({ exit }) => { if (exit.id === "vless") throw new Error("REALITY 认证失败"); },
  });
  assert.equal(chosen.exit.id, "ss");
});

// A route job refused before applying (or rolled back) leaves the previous
// route: its exit may answer, but that is not this pair working.
test("a failed apply that left another route in place is not probed", async () => {
  const pairs = chainCandidates({ exits: orderedExits(ferryNodes, ferryExits), candidates: relays, results });
  let route = ["old"];
  const probed = [];
  const chosen = await applyWorkingChain({
    pairs,
    apply: async ({ relay, exit }) => {
      if (exit.id === "vless") throw Object.assign(new Error("节点校验失败"), { jobEnded: true });
      route = [relay.node.id, exit.id];
    },
    probe: async (pair) => { probed.push(pair.exit.id); },
    inEffect: async (pair) => routeIs({ route }, pair),
  });
  assert.deepEqual(probed, ["ss"]);
  assert.equal(chosen.exit.id, "ss");
  assert.equal(routeIs({ route: ["au", "ss"] }, pairs[1]), true);
  assert.equal(routeIs({ route: ["ss"] }, pairs[1]), false);
});

// No relay in the exit's region: the nearest regions' relays are each tried
// through to the exit and the fastest whole chain is kept, applied again.
test("without a relay in the exit's region the fastest whole chain of the nearest relays is kept", () => {
  const exits = orderedExits([{ id: "ss", name: "🇦🇺 AU · SS" }], [{ name: "🇦🇺 AU · SS", region: "AU" }]);
  const relays = [
    { id: "us", name: "🇺🇸 美国 01" }, { id: "hk", name: "🇭🇰 香港 01" },
    { id: "sg", name: "🇸🇬 新加坡 01" }, { id: "jp", name: "🇯🇵 日本 01" },
  ];
  const measured = [{ node_id: "us", delay: 60 }, { node_id: "hk", delay: 72 }, { node_id: "sg", delay: 98 }, { node_id: "jp", delay: 121 }];
  const pairs = chainCandidates({ exits, candidates: relays, results: measured });
  assert.deepEqual(pairs.map((p) => p.relay.node.id), ["sg", "hk", "jp"]);
  const chain = { sg: 300, hk: 260, jp: 410 };
  return (async () => {
    const applied = [];
    const chosen = await applyWorkingChain({
      pairs,
      apply: async ({ relay }) => applied.push(relay.node.id),
      probe: async ({ relay }) => ({ delay: chain[relay.node.id] }),
    });
    assert.equal(chosen.relay.node.id, "hk");
    assert.equal(chosen.chainDelay, 260);
    // Each tried once, then the fastest applied again (Japan was the last on).
    assert.deepEqual(applied, ["sg", "hk", "jp", "hk"]);
    // The network check fails after each, the last time too: the exit is in
    // another country than before, which the person confirms on the card.
    const checkFails = (works) => applyWorkingChain({
      pairs,
      apply: async ({ relay }) => { applied.push(relay.node.id); throw Object.assign(new Error("联网检查未通过"), { jobEnded: true }); },
      probe: async ({ relay }) => { if (applied.length > 3 && !works) throw new Error("没有回应"); return { delay: chain[relay.node.id] }; },
      inEffect: async ({ relay }) => relay.node.id === applied.at(-1),
    });
    applied.length = 0;
    assert.equal((await checkFails(true)).relay.node.id, "hk");
    assert.deepEqual(applied, ["sg", "hk", "jp", "hk"]);
    applied.length = 0;
    await assert.rejects(checkFails(false), /联网检查未通过/);
    // A relay in the exit's region is kept at once, as before.
    const same = chainCandidates({ exits, candidates: [...relays, { id: "au", name: "🇦🇺 悉尼 01" }], results: [...measured, { node_id: "au", delay: 150 }] });
    applied.length = 0;
    const kept = await applyWorkingChain({ pairs: same, apply: async ({ relay }) => applied.push(relay.node.id), probe: async () => ({ delay: 500 }) });
    assert.equal(kept.relay.node.id, "au");
    assert.deepEqual(applied, ["au"]);
  })();
});

// The restore without a password, on the customer's case: the VLESS exit in
// use fails, the Shadowsocks one works.
test("restoreFerryChain keeps the first pair that answers, the exit in use first", async () => {
  const proxy = {
    running: true, selected: "vless",
    sources: [
      { id: "r", name: "前置订阅", remote: true, nodes: relays },
      { id: "f", name: "Ferry", remote: true, nodes: ferryNodes },
    ],
  };
  const jobs = [];
  const api = async (path, body) => {
    if (path === "/proxy") return proxy;
    if (path === "/ferry") return { source: "f", exits: ferryExits };
    if (path === "/proxy/delay") {
      const relay = results.find((r) => r.node_id === body.node_id);
      if (relay?.delay) return relay;
      if (relay || body.node_id === "vless") throw Object.assign(new Error("测速失败：连接节点或前置失败"), { status: 400 });
      return { delay: 300 };
    }
    throw new Error(path);
  };
  const chosen = await restoreFerryChain(severalAtOnce(api), async (action, input) => { jobs.push([action, ...(input.node_ids || [input.node_id])].join(" ")); });
  assert.deepEqual(jobs, ["route au vless", "route au ss"]);
  assert.equal(chosen.exit.id, "ss");

  // Nothing answers: the route before stays, whatever it carried, and it says so.
  jobs.length = 0;
  const dead = async (path, body) => (path === "/proxy/delay" && ferryNodes.some((node) => node.id === body.node_id) ? Promise.reject(new Error("x")) : api(path, body));
  await assert.rejects(restoreFerryChain(severalAtOnce(dead), async (action, input) => { jobs.push([action, ...(input.node_ids || [input.node_id])].join(" ")); }), /前置节点都连不上 Ferry 出口（试了 6 个组合）/);
  assert.equal(jobs.at(-1), "select vless");

  // An exit on another server leaves from another address: not tried by itself.
  jobs.length = 0;
  proxy.sources[1].nodes = [ferryNodes[0], { ...ferryNodes[1], site: "elsewhere" }];
  await assert.rejects(restoreFerryChain(severalAtOnce(api), async (action, input) => { jobs.push([action, ...(input.node_ids || [input.node_id])].join(" ")); }), /试了 3 个组合/);
  assert.ok(jobs.every((job) => job.endsWith("vless")), jobs.join());
  // One that never answered is nobody's exit: the others are tried too.
  jobs.length = 0;
  const parked = async (path, body) => (path === "/ferry" ? { ...(await api(path, body)), exit_untried: true } : api(path, body));
  assert.equal((await restoreFerryChain(severalAtOnce(parked), async (action, input) => { jobs.push([action, ...(input.node_ids || [input.node_id])].join(" ")); })).exit.id, "ss");
  // Off Ferry's exits any of them will do.
  jobs.length = 0;
  proxy.selected = "own";
  assert.equal((await restoreFerryChain(severalAtOnce(api), async (action, input) => { jobs.push([action, ...(input.node_ids || [input.node_id])].join(" ")); })).exit.id, "ss");
});

// Measuring needs a running core: it starts on the route in use, never on
// another exit; without one, on Ferry's, else on a relay node alone.
test("startCore leaves the environment's exit as it is", async () => {
  const ferrySource = { nodes: [{ id: "gone", blocked_reason: "x" }, { id: "ss" }] };
  const start = async (proxy, source, failure = null, running = true) => {
    const jobs = [];
    await startCore(async () => ({ running, selected: "au" }), async (action, input) => {
      jobs.push([action, ...(input.node_ids || [input.node_id]), input.connect_only && "only to connect"].filter(Boolean).join(" "));
      if (failure) throw Object.assign(new Error("外网尚未恢复"), failure);
    }, { proxy, ids: ["au", "hk"], ferrySource: source });
    return jobs.join();
  };
  assert.equal(await start({ selected: "vless" }, ferrySource), "restart");
  assert.equal(await start({ selected: "" }, ferrySource), "route au ss");
  // A 前置 connected before starts again as it was, before the account too.
  assert.equal(await start({ selected: "", connecting: "au" }, ferrySource), "restart");
  // No route at all: the node is only connected, it is no exit.
  assert.equal(await start({ selected: "" }, null), "select au only to connect");
  // The network check of the job failed, and the core runs: that is enough.
  assert.equal(await start({ selected: "vless" }, ferrySource, { jobEnded: true }), "restart");
  await assert.rejects(start({ selected: "" }, null, { jobEnded: true }), /外网尚未恢复/);
  await assert.rejects(start({ selected: "vless" }, ferrySource, { jobEnded: true }, false), /外网尚未恢复/);
  await assert.rejects(start({ selected: "vless" }, ferrySource, {}), /外网尚未恢复/);
});

test("restoreFerryChain applies nothing once its page was left", async () => {
  const proxy = {
    running: true, selected: "vless",
    sources: [
      { id: "r", name: "前置订阅", remote: true, nodes: relays },
      { id: "f", name: "Ferry", remote: true, nodes: ferryNodes },
    ],
  };
  let alive = true;
  const measured = [];
  const jobs = [];
  const api = async (path, body) => {
    if (path === "/proxy") return proxy;
    if (path === "/ferry") return { source: "f", exits: ferryExits };
    measured.push(body.node_id);
    alive = false;
    return { delay: 50 };
  };
  await assert.rejects(restoreFerryChain(severalAtOnce(api), async (action) => { jobs.push(action); }, { alive: () => alive }), { name: "AbortError" });
  assert.deepEqual(jobs, []);
  assert.ok(measured.length > 0 && measured.length <= 4);
});

// Left while other 前置 are compared: with no route before, the pair that
// answered stays, not the one tried last.
test("restoreFerryChain left part way keeps the pair that answered", async () => {
  const far = [{ id: "hk", name: "🇭🇰 香港" }, { id: "sg", name: "🇸🇬 新加坡" }];
  const proxy = { running: true, selected: "", sources: [{ id: "r", name: "前置订阅", remote: true, nodes: far }, { id: "f", name: "Ferry", remote: true, nodes: [ferryNodes[0]] }] };
  let alive = true, tried = 0;
  const jobs = [];
  const api = async (path, body) => {
    if (path === "/proxy") return proxy;
    if (path === "/ferry") return { source: "f", exits: ferryExits };
    if (body.node_id !== "vless") return { delay: 50 };
    if (++tried === 1) return { delay: 300 };
    alive = false;
    throw Object.assign(new Error("测速失败"), { status: 400 });
  };
  await assert.rejects(restoreFerryChain(severalAtOnce(api), async (action, input) => { jobs.push(input.node_ids.join(">")); }, { alive: () => alive }), { name: "AbortError" });
  assert.equal(jobs.at(-1), jobs[0], jobs.join());
});

test("a Ferry first run stopped part way: the relay imported, the route not at a Ferry exit", () => {
  const relay = { name: RELAY_SOURCE, remote: true, nodes: [{ id: "r1" }] };
  const ferry = { name: "Ferry", remote: true, nodes: [{ id: "f1" }] };
  assert.equal(ferryStoppedPartWay({ sources: [relay], selected: "r1" }), true);
  assert.equal(ferryStoppedPartWay({ sources: [relay, ferry], selected: "r1" }), true);
  assert.equal(ferryStoppedPartWay({ sources: [relay, ferry], selected: "f1" }), false);
  assert.equal(ferryStoppedPartWay({ sources: [{ name: "机场", remote: true, nodes: [{ id: "x" }] }], selected: "x" }), false);
  assert.equal(ferryStoppedPartWay(null), false);
  // 手动配置 chosen: the wizard opens as usual; a chain made later forgets it.
  const kept = new Map();
  const storage = { getItem: (k) => kept.get(k) ?? null, setItem: (k, v) => kept.set(k, v), removeItem: (k) => kept.delete(k) };
  chooseFerryManual(true, storage);
  assert.equal(ferryStoppedPartWay({ sources: [relay], selected: "r1" }, "", storage), false);
  chooseFerryManual(false, storage);
  assert.equal(ferryStoppedPartWay({ sources: [relay], selected: "r1" }, "", storage), true);
  // The Ferry source is the one ferry.json names, before one only named Ferry.
  const own = { id: "mine", name: "Ferry", remote: true, nodes: [{ id: "m1" }] };
  const real = { id: "ferry-src", name: "Ferry", remote: true, nodes: [{ id: "f2" }] };
  assert.equal(ferryStoppedPartWay({ sources: [relay, own, real], selected: "f2" }, "ferry-src", storage), false);
  assert.equal(ferryStoppedPartWay({ sources: [relay, own, real], selected: "m1" }, "ferry-src", storage), true);
});

// The chain in use: a 前置 (a node or an auto group in the saved hops) and a
// Ferry exit, on an account Ferry still serves (as the card's canRestore).
test("ferryChainInUse reads the saved hops and leaves out accounts Ferry no longer serves", () => {
  const sources = [{ id: "air", name: RELAY_SOURCE, remote: true, nodes: relays }, { id: "f", name: "Ferry", remote: true, nodes: ferryNodes }];
  const known = { source: "f" };
  assert.equal(ferryChainInUse({ sources, selected: "ss", route: ["au", "ss"] }, known), true);
  assert.equal(ferryChainInUse({ sources, selected: "ss", route: ["ss"] }, known), false);
  assert.equal(ferryChainInUse({ sources, selected: "au", route: ["hk", "au"] }, known), false);
  const auto = { sources, selected: "ss", route: ["CAGE-RELAY-0", "ss"], route_hops: [{ relay: { strategy: "url-test", source_id: "air" } }, { node_id: "ss" }] };
  assert.equal(ferryChainInUse(auto, known), true);
  for (const off of [{ account_off: "disabled" }, { revoked: 1 }, { subscription_off: true }]) {
    assert.equal(ferryChainInUse({ sources, selected: "ss", route: ["au", "ss"] }, { ...known, ...off }), false, JSON.stringify(off));
  }
  const expired = [sources[0], { ...sources[1], usage: "upload=0; download=0; expire=1" }];
  assert.equal(ferryChainInUse({ sources: expired, selected: "ss", route: ["au", "ss"] }, known), false);
  assert.equal(ferryUsageExpired("expire=1"), true);
  assert.equal(ferryUsageExpired("expire=4102444800"), false);
  assert.equal(ferryUsageExpired(""), false);
});

// Many exits in one region used to spend all 8 tries on its fastest relay,
// which may not carry them at all (audit 12-12 M5).
test("the tries spread over relays: one relay takes at most two pairs while others are left", () => {
  const exits = orderedExits(Array.from({ length: 9 }, (_, i) => ({ id: `e${i}`, name: `🇯🇵 东京 ${i}` })), []);
  const jp = Array.from({ length: 4 }, (_, i) => ({ id: `jp${i}`, name: `🇯🇵 日本 0${i}` }));
  const measured = jp.map((node, i) => ({ node_id: node.id, delay: 50 + i }));
  const pairs = chainCandidates({ exits, candidates: jp, results: measured });
  assert.equal(pairs.length, 8);
  assert.ok(new Set(pairs.map((p) => p.relay.node.id)).size >= 3, pairs.map((p) => p.relay.node.id).join(" "));
  assert.equal(pairs[0].relay.node.id, "jp0");
});

// 重新选择前置 on a working chain (HK → JP exit, three faster JP relays):
// the current pair is among the tries, and when none works the chain that
// worked goes back on, not a lone relay (audit 12-12 M3).
test("restoreFerryChain puts a working Ferry chain back when no pair works", async () => {
  const exitNodes = [{ id: "jpx", name: "🇯🇵 JP" }];
  const relayNodes = [
    { id: "jp1", name: "🇯🇵 日本 01" }, { id: "jp2", name: "🇯🇵 日本 02" }, { id: "jp3", name: "🇯🇵 日本 03" },
    { id: "hk", name: "🇭🇰 香港 01" },
  ];
  const proxy = {
    running: true, selected: "jpx", route: ["hk", "jpx"],
    sources: [
      { id: "r", name: "前置订阅", remote: true, nodes: relayNodes },
      { id: "f", name: "Ferry", remote: true, nodes: exitNodes },
    ],
  };
  const jobs = [];
  const api = async (path, body) => {
    if (path === "/proxy") return proxy;
    if (path === "/ferry") return { source: "f", exits: [{ name: "🇯🇵 JP", region: "JP" }], exit_ok: true };
    if (path === "/proxy/delay") {
      if (body.node_id === "jpx") throw Object.assign(new Error("测速失败：连接节点或前置失败"), { status: 400 });
      return { delay: body.node_id === "hk" ? 90 : 40 };
    }
    throw new Error(path);
  };
  await assert.rejects(
    restoreFerryChain(severalAtOnce(api), async (action, input) => { jobs.push([action, ...(input.node_ids || [input.node_id])].join(" ")); }),
    /前置节点都连不上 Ferry 出口（试了 4 个组合）；最后一次 🇭🇰 香港 01 → 🇯🇵 JP：测速失败：连接节点或前置失败/,
  );
  assert.deepEqual(jobs, ["route jp1 jpx", "route jp2 jpx", "route jp3 jpx", "route hk jpx", "route hk jpx"]);
  assert.deepEqual(savedRoute(proxy), { action: "route", input: { node_ids: ["hk", "jpx"] } });
});

// GET /api/proxy sends each hop as managedproxy.ResolvedHop; POST
// /api/proxy/route reads managedproxy.RouteHop and refuses unknown fields
// (server.go readJSON). The put-back must send only node_id and relay.
test("savedRoute puts an auto 前置 back in the shape the route request takes", () => {
  const proxy = {
    selected: "jpx", route: ["CAGE-RELAY-0", "jpx"],
    route_hops: [
      { relay: { strategy: "url-test", node_ids: ["jp1", "jp2"] }, group_name: "CAGE-RELAY-0", candidate_count: 2, active_node_id: "jp2" },
      { node_id: "jpx" },
    ],
  };
  assert.deepEqual(savedRoute(proxy), { action: "route", input: { hops: [
    { relay: { strategy: "url-test", node_ids: ["jp1", "jp2"] } },
    { node_id: "jpx" },
  ] } });
  const source = { ...proxy, route_hops: [{ relay: { strategy: "url-test", source_id: "air" }, group_name: "CAGE-RELAY-0", candidate_count: 9 }, { node_id: "jpx" }] };
  assert.deepEqual(savedRoute(source), { action: "route", input: { hops: [{ relay: { strategy: "url-test", source_id: "air" } }, { node_id: "jpx" }] } });
  const allowed = new Set(["node_id", "relay"]);
  for (const hop of savedRoute(proxy).input.hops) for (const key of Object.keys(hop)) assert.ok(allowed.has(key), key);
});

test("applyWorkingChain applies no pair once its page was left", async () => {
  const pairs = chainCandidates({ exits: orderedExits(ferryNodes, ferryExits), candidates: relays, results });
  let alive = true;
  const applied = [];
  await assert.rejects(applyWorkingChain({
    pairs,
    apply: async (pair) => { applied.push(pair.exit.id); alive = false; },
    probe: async () => { throw new Error("x"); },
    alive: () => alive,
  }), { name: "AbortError" });
  assert.equal(applied.length, 1);
});

test("one Ferry run at a time: a second waits for the first to end", async () => {
  const order = [];
  let release;
  const first = exclusiveFerryRun(() => new Promise((resolve) => { release = resolve; }).then(() => order.push("first")));
  let waited = false;
  const second = exclusiveFerryRun(async () => order.push("second"), () => { waited = true; });
  await new Promise((resolve) => setTimeout(resolve, 10));
  assert.deepEqual(order, []);
  release();
  await Promise.all([first, second]);
  assert.deepEqual(order, ["first", "second"]);
  assert.equal(waited, true);
});

// The Ferry exit used alone, working: 恢复 builds a chain, and when no pair
// works the exit goes back on, not a lone relay (review 12-12).
test("restoreFerryChain puts a working exit used alone back when no pair works", async () => {
  const proxy = {
    running: true, selected: "ss", route: ["ss"],
    sources: [
      { id: "r", name: "前置订阅", remote: true, nodes: relays },
      { id: "f", name: "Ferry", remote: true, nodes: ferryNodes },
    ],
  };
  const jobs = [];
  const api = async (path, body) => {
    if (path === "/proxy") return proxy;
    if (path === "/ferry") return { source: "f", exits: ferryExits, exit_ok: true };
    if (path === "/proxy/delay") {
      if (ferryNodes.some((node) => node.id === body.node_id)) throw Object.assign(new Error("测速失败：连接节点或前置失败"), { status: 400 });
      const relay = results.find((r) => r.node_id === body.node_id);
      if (relay?.delay) return relay;
      throw Object.assign(new Error("测速超时"), { status: 400 });
    }
    throw new Error(path);
  };
  await assert.rejects(restoreFerryChain(severalAtOnce(api), async (action, input) => { jobs.push([action, ...(input.node_ids || [input.node_id])].join(" ")); }), /前置节点都连不上 Ferry 出口/);
  assert.equal(jobs.at(-1), "select ss");
});

// The route to put back is gone meanwhile: the best relay alone keeps the
// network (review 12-12 #5).
test("restoreFerryChain ends on its first pair when the put-back fails", async () => {
  const proxy = {
    running: true, selected: "ss", route: ["ss"],
    sources: [
      { id: "r", name: "前置订阅", remote: true, nodes: relays },
      { id: "f", name: "Ferry", remote: true, nodes: ferryNodes },
    ],
  };
  const jobs = [];
  const api = async (path, body) => {
    if (path === "/proxy") return proxy;
    if (path === "/ferry") return { source: "f", exits: ferryExits, exit_ok: true };
    if (path === "/proxy/delay") {
      if (ferryNodes.some((node) => node.id === body.node_id)) throw Object.assign(new Error("测速失败：连接节点或前置失败"), { status: 400 });
      const relay = results.find((r) => r.node_id === body.node_id);
      if (relay?.delay) return relay;
      throw Object.assign(new Error("测速超时"), { status: 400 });
    }
    throw new Error(path);
  };
  const runJob = async (action, input) => {
    const job = [action, ...(input.node_ids || [input.node_id])].join(" ");
    jobs.push(job);
    if (job === "select ss") throw Object.assign(new Error("节点不存在"), { jobEnded: true });
  };
  await assert.rejects(restoreFerryChain(severalAtOnce(api), runJob), /前置节点都连不上 Ferry 出口/);
  assert.deepEqual(jobs.slice(-2), ["select ss", "route au ss"]);
});

test("takeFerryExit goes by the network check, else by two tests, and says what is back", async () => {
  const take = async ({ open = false, delays = [], check = "" }) => {
    const proxy = { selected: "ss", route: ["jp", "ss"], sources: [{ id: "f", nodes: ferryNodes }] };
    const jobs = [];
    const api = async (path) => {
      if (path === "/status") return { network_open: open };
      if (path === "/proxy") return proxy;
      const delay = delays.shift();
      if (delay) return { delay };
      throw new Error("测速超时：5 秒内没有响应");
    };
    const run = async (action, input) => {
      jobs.push(input.node_ids.join(">"));
      proxy.selected = input.node_ids.at(-1);
      if (check && proxy.selected === "vless") throw Object.assign(new Error(check), { jobEnded: true });
    };
    const error = await takeFerryExit(api, run, { ...proxy }, "vless").then(() => "", (e) => e.message);
    return { jobs, error, left: delays.length };
  };
  // The job checked the network through it: no test of its own can undo that.
  assert.deepEqual(await take({ open: true }), { jobs: ["jp>vless"], error: "", left: 0 });
  assert.deepEqual(await take({ delays: [0, 90, 80] }), { jobs: ["jp>vless"], error: "", left: 1 });
  assert.deepEqual(await take({ delays: [0, 0] }), { jobs: ["jp>vless", "jp>ss"], error: "更换 Ferry 出口失败，已换回「🇦🇺 AU · SS」：测速超时：5 秒内没有响应", left: 0 });
  assert.equal((await take({ open: true, check: "联网检查未通过" })).error, "更换 Ferry 出口失败，已换回「🇦🇺 AU · SS」：联网检查未通过");
});
