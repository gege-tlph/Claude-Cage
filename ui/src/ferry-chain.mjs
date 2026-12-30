import { loadNodes, measureNodes, noWorkingNode } from "./node-delays.mjs";
import { exitRegion, nearestFirst, pickRelay } from "./relay-pick.mjs";
import { hopsFromProxy, routeBody } from "./relay-group.mjs";
import { translate } from "./message-catalog.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";

// ferryUsageExpired: the subscription's Subscription-Userinfo expire is past.
// Ferry still serves the subscription of an expired or disabled user
// (disabled: expire=1), but its nodes refuse them.
export function ferryUsageExpired(usage, now = Date.now()) {
  const at = Number(/(?:^|;\s*)expire=(\d+)/.exec(usage || "")?.[1] || 0);
  return at > 0 && at * 1000 <= now;
}

// RELAY_SOURCE is the name the Ferry steps import the relay subscription as
// (the backend's ferryRelaySourceName).
export const RELAY_SOURCE = "前置订阅";
// relay: the backend says so (Source.IsRelaySubscription), whatever its name.
const isRelaySource = (source) => Boolean(source.relay || source.name === RELAY_SOURCE && source.remote);

// A relay can reach the internet on its own and still not carry a Ferry exit:
// an airport node may refuse the exit's port, or break its protocol (a VLESS
// Reality exit behind some airport nodes, 2026-11-29). So a chain is applied
// and tried through to the exit before it is kept.

// orderedExits: the usable nodes of the Ferry source, in the order Ferry
// lists its exits (with Ferry's info, for the region), then the others.
// first, when given, goes before all of them.
export function orderedExits(nodes, exits = [], first = null) {
  const usable = (nodes || []).filter((node) => !node.blocked_reason);
  const out = [];
  const add = (node, info = null) => {
    if (node && !out.some((item) => item.node.id === node.id)) out.push({ node, info });
  };
  if (first) add(usable.find((node) => node.id === first.id), (exits || []).find((exit) => exit.name === first.name));
  for (const exit of exits || []) add(usable.find((node) => node.name === exit.name), exit);
  for (const node of usable) add(node);
  return out;
}

// chainCandidates: the relay → exit pairs to try, round by round: each exit
// in order with its best relay (the fastest working one in its region, else
// the nearest region's, see pickRelay), then each with its second best, and
// so on. Relays outside the exit's region spread over regions, nearest first.
// At most maxRelays relays per exit and maxTries pairs in all, since each try
// applies a route. A relay goes in at most perRelay pairs while others are
// left: with many exits in one region the budget would otherwise go to one
// relay, which may not carry the exits at all (audit 12-12 M5). keep, the
// pair of a working chain in use ({ relayId, exitId }), is always among them,
// last at worst: a search that fails can still end on it.
export function chainCandidates({ exits, candidates, results, maxRelays = 3, maxTries = 8, perRelay = 2, keep = null }) {
  const lists = (exits || []).map(({ node, info }) => {
    const region = exitRegion(info || { name: node.name });
    const picks = [];
    while (picks.length < maxRelays) {
      const avoidRegions = picks.filter((p) => !p.sameRegion && p.region).map((p) => p.region);
      const pick = pickRelay({ region, candidates, results, exclude: picks.map((p) => p.node.id), avoidRegions });
      if (!pick) break;
      picks.push(pick);
    }
    return { exit: node, region, picks };
  });
  const pairs = [];
  const taken = new Set();
  const uses = new Map();
  const add = (relay, exit, region) => {
    pairs.push({ relay, exit, region });
    taken.add(`${relay.node.id}>${exit.id}`);
    uses.set(relay.node.id, (uses.get(relay.node.id) || 0) + 1);
  };
  for (const cap of [perRelay, Infinity]) {
    for (let round = 0; round < maxRelays; round++) {
      for (const { exit, region, picks } of lists) {
        if (pairs.length >= maxTries) break;
        const pick = picks.slice(round).find((p) => !taken.has(`${p.node.id}>${exit.id}`) && (uses.get(p.node.id) || 0) < cap);
        if (pick && pick === picks[round] || pick && cap !== Infinity) add(pick, exit, region);
      }
    }
  }
  if (keep && !pairs.some((p) => p.relay.node.id === keep.relayId && p.exit.id === keep.exitId)) {
    const entry = lists.find((list) => list.exit.id === keep.exitId);
    const node = (candidates || []).find((n) => n.id === keep.relayId);
    if (entry && node) {
      const relay = pickRelay({ region: entry.region, candidates: [node], results: [{ node_id: node.id, delay: delayOf(results, node.id) || 1 }] });
      if (relay) {
        if (pairs.length >= maxTries) pairs.pop();
        pairs.push({ relay, exit: entry.exit, region: entry.region });
      }
    }
  }
  return pairs;
}

const delayOf = (results, id) => (results || []).find((r) => r.node_id === id && r.delay > 0)?.delay || 0;

const exitRegions = (exits) => exits.map(({ node, info }) => exitRegion(info || { name: node.name }));

// The first run measures the relays before it knows the exits, and stops soon
// after one works. measureNearExits then measures the others for at most this
// long, the ones nearest to the exits first, and returns all the results.
const NEAR_LIMIT_MS = 10_000;
export async function measureNearExits(api, { exits, candidates, results, alive = () => true }) {
  const measured = new Set(results.map((result) => result.node_id));
  const others = (candidates || []).filter((node) => !node.blocked_reason && !measured.has(node.id));
  if (!others.length) return results;
  const ids = nearestFirst(exitRegions(exits), others).map((node) => node.id);
  const more = await measureNodes(api, ids, { limit: NEAR_LIMIT_MS, alive });
  return [...results, ...more.results];
}

// pageLeft is the error a run ends with once its page was left.
export const pageLeft = () => new DOMException("The page was left", "AbortError");

// savedRoute is the applied route as a proxy job puts it back: the saved
// hops (an auto 前置 among them), the node IDs, or the one node; null
// without one. The hops go back in the shape POST /api/proxy/route takes
// (routeBody): GET adds group_name, candidate_count and active_node_id,
// which the route request refuses as unknown fields (contract audit 12-14).
export function savedRoute(proxy) {
  if (!proxy?.selected) return null;
  const hops = hopsFromProxy(proxy);
  if (hops) return { action: "route", input: routeBody(hops) };
  const route = proxy.route || [];
  if (route.length > 1) return { action: "route", input: { node_ids: route } };
  return { action: "select", input: { node_id: proxy.selected } };
}

// routeNodes are the node IDs of the applied route (the saved hops, where an
// auto 前置 counts all its chosen nodes).
export function routeNodes(proxy) {
  const hops = proxy?.route_hops;
  if (Array.isArray(hops) && hops.length) return hops.flatMap((hop) => (hop?.relay ? hop.relay.node_ids || [] : [hop?.node_id || ""])).filter(Boolean);
  const route = proxy?.route || [];
  return route.length ? route : proxy?.selected ? [proxy.selected] : [];
}

// chainFailure says no pair reached a Ferry exit, how many were tried, and
// the last one with why (failures: applyWorkingChain's).
export function chainFailure(pairs, failures = []) {
  const head = translate("前置节点都连不上 Ferry 出口（试了 {0} 个组合）", pairs.length);
  const last = failures.at(-1);
  if (!last) return head;
  const why = last.error?.message ? localizeBackendMessage(last.error.message, translate) : translate("出口没有回应");
  return `${head}${translate("；最后一次 {0} → {1}：{2}", last.pair.relay.node.name, last.pair.exit.name, why)}`;
}

// One Ferry run at a time, across the cards that start them: a run whose
// card was left finishes the job it is in and stops, and a new run waits for
// it rather than interleave (audit 12-12 M2). onWait: the new run waits.
let ferryRunning = null;
export async function exclusiveFerryRun(task, onWait) {
  while (ferryRunning) {
    onWait?.();
    await ferryRunning.catch(() => {});
  }
  const run = Promise.resolve().then(task);
  ferryRunning = run;
  try {
    return await run;
  } finally {
    if (ferryRunning === run) ferryRunning = null;
  }
}

// routeIs: the applied route is exactly relay → exit.
export function routeIs(proxy, { relay, exit }) {
  const route = proxy?.route || [];
  return route.length === 2 && route[0] === relay.node.id && route[1] === exit.id;
}

// applyWorkingChain applies each pair in turn and keeps the first whose exit
// answers through its relay; null when none does. A relay outside the exit's
// region is not kept at once: up to compare relays of that exit are tried
// and the one whose whole chain answers fastest (the probe's delay) is
// applied again and kept, since the way on from the relay to the exit counts
// as much as the way to it. An apply job that ran and
// failed (jobEnded: with the environment running, the job checks the network
// through the new chain) is that pair's failure; any other failure to apply
// (another job running) stops the search. After a failed job the pair is
// probed only when inEffect says the route is the pair's: a job refused
// before applying, or rolled back, leaves the previous route, whose exit
// may answer and would be taken for this pair.
export async function applyWorkingChain({ pairs, apply, probe, inEffect = async () => true, compare = 3, alive = () => true, failures = [] }) {
  // tryPair: the chain's delay through to the exit, or null. A page left
  // applies no more pairs.
  const tryPair = async (pair) => {
    if (!alive()) throw pageLeft();
    try {
      await apply(pair);
    } catch (e) {
      if (!e?.jobEnded) throw e;
      failures.push({ pair, error: e });
      if (!(await inEffect(pair).catch(() => false))) return null;
    }
    try {
      const answer = await probe(pair);
      return Number.isFinite(answer?.delay) && answer.delay > 0 ? answer.delay : Infinity;
    } catch (e) {
      failures.push({ pair, error: e });
      return null;
    }
  };
  for (const [i, pair] of pairs.entries()) {
    const delay = await tryPair(pair);
    if (delay === null) continue;
    if (pair.relay.sameRegion || compare <= 1) return pair;
    // Other relays of the same exit from other regions, nearest first.
    const answered = [{ pair, delay }];
    let lastTried = pair;
    for (const other of pairs.slice(i + 1)) {
      if (answered.length >= compare) break;
      if (other.exit.id !== pair.exit.id || other.relay.sameRegion) continue;
      lastTried = other;
      const otherDelay = await tryPair(other);
      if (otherDelay !== null) answered.push({ pair: other, delay: otherDelay });
    }
    const best = answered.reduce((a, b) => (b.delay < a.delay ? b : a));
    // The route now is the last one tried: the fastest goes back on.
    if (best.pair !== lastTried) {
      if (!alive()) throw pageLeft();
      await apply(best.pair);
    }
    return { ...best.pair, chainDelay: Number.isFinite(best.delay) ? best.delay : undefined };
  }
  return null;
}

// restoreFerryChain builds the Ferry chain again from the relay subscription
// and the Ferry exits already imported, with no password: the relay nodes are
// measured, and each relay → exit pair is applied and tried through to the
// exit, the exit in use first. runJob(action, input) runs a proxy job and
// waits for it, throwing with jobEnded set when the job itself failed.
// alive false: the page was left, so a test still running ends and nothing
// more is applied.
export async function restoreFerryChain(api, runJob, { alive = () => true } = {}) {
  const [proxy, known] = await Promise.all([api("/proxy"), api("/ferry")]);
  const sources = proxy?.sources || [];
  const relaySource = relaySourceOf(proxy, known);
  const ferrySource = sources.find((source) => source.id && source.id === known?.source) || sources.find((source) => source.name === "Ferry" && source.remote) || null;
  if (!ferrySource) throw new Error("Ferry 账号没有可用出口");
  const relays = (relaySource?.nodes || []).filter((node) => !node.blocked_reason);
  if (!relays.length) throw new Error("前置订阅没有可用节点");
  const exitNode = ferrySource.nodes.find((node) => node.id === proxy.selected) || null;
  const exits = orderedExits(ferrySource.nodes, known?.exits || [], exitNode);
  if (!exits.length) throw new Error("Ferry 账号没有可用出口");
  // A working Ferry chain (重新选择前置) is put back when no pair works, and
  // its relay stays a candidate (audit 12-12 M3); otherwise the network goes
  // on through the best relay alone, as before.
  // So is the Ferry exit used alone once the watcher found it working: a
  // lone relay would lose it. Not known to work, the relay keeps the network.
  const exitAlone = Boolean(proxy.selected && ferrySource.nodes.some((node) => node.id === proxy.selected) && routeNodes(proxy).length === 1);
  const working = ferryChainInUse(proxy, known) ? known?.exit_ok !== false : exitAlone && known?.exit_ok === true;
  const before = working ? savedRoute(proxy) : null;
  const route = routeNodes(proxy);
  const keep = working && route.length > 1 ? { relayId: route[route.length - 2], exitId: proxy.selected } : null;
  const ids = nearestFirst(exitRegions(exits), relays).map((node) => node.id).slice(0, 300);
  // Measuring needs the core: apply a relay node first when it is stopped.
  if (!proxy.running) await loadNodes(api, runJob, ids[0]);
  const measured = await measureNodes(api, ids, { alive });
  if (!alive()) throw pageLeft();
  const pairs = chainCandidates({ exits, candidates: relaySource.nodes, results: measured.results, keep });
  if (!pairs.length) throw new Error(noWorkingNode(measured.results.length, ids.length));
  const failures = [];
  // The route before goes back; when that fails too (its nodes gone
  // meanwhile), the best relay alone keeps the network (review 12-12 #5).
  const settle = async () => {
    if (before && (await runJob(before.action, before.input).then(() => true, () => false))) return;
    await runJob("select", { node_id: pairs[0].relay.node.id }).catch(() => {});
  };
  let chosen;
  try {
    chosen = await applyWorkingChain({
      pairs,
      apply: ({ relay, exit }) => runJob("route", { node_ids: [relay.node.id, exit.id] }),
      probe: ({ exit }) => api("/proxy/delay", { node_id: exit.id }),
      inEffect: async (pair) => routeIs(await api("/proxy"), pair),
      alive,
      failures,
    });
  } catch (e) {
    // Left part way: the route goes back to what it was, if it worked.
    if (before && e?.name === "AbortError") await settle();
    throw e;
  }
  if (!chosen) {
    await settle();
    throw new Error(chainFailure(pairs, failures));
  }
  // A Ferry chain again: a 手动配置 chosen before is forgotten.
  chooseFerryManual(false);
  return chosen;
}

// usesSource: a route goes through a node of source, or an auto 前置 takes
// all of it (its hop names the source, no nodes). route is GET /proxy's, or
// the input of a saved one (savedRoute).
export function usesSource(route, source) {
  const hops = route?.route_hops?.length ? route.route_hops : route?.hops || [];
  if (hops.some((hop) => hop?.relay?.source_id && hop.relay.source_id === source?.id)) return true;
  const nodes = new Set([...routeNodes(route), ...routeNodes({ route_hops: route?.hops }), ...(route?.node_ids || []), route?.node_id].filter(Boolean));
  return Boolean(source?.nodes?.some((node) => nodes.has(node.id)));
}

// relaySourceOf is the 前置 in use, for the pages to name and to chain with:
// the one the applied Ferry chain goes through; else the one ferry.json
// names (known.relay_source, kept by ID so a renamed one is still found);
// else, as the backend has it (ferryRelaySourceID), the one the route goes
// through, or the last one imported.
export function relaySourceOf(proxy, known) {
  const all = proxy?.sources || [];
  const relays = all.filter((source) => isRelaySource(source) || source.id && source.id === known?.relay_source && (source.remote || source.relay));
  const inRoute = relays.find((source) => usesSource(proxy, source));
  return ferryChainInUse(proxy, known) && inRoute
    || relays.find((source) => source.id && source.id === known?.relay_source) || inRoute || relays.at(-1) || null;
}

// ferrySkippedExits: the exits of the Ferry source its last import skipped
// (an endpoint import refuses), by name, with their reasons. An update that
// skipped the exit in use moved the route to the nearest exit
// (ferryFollowExit); the card names them as a state.
export function ferrySkippedExits(ferrySource) {
  const seen = new Set();
  return (ferrySource?.skipped || []).filter((issue) => issue?.name && !seen.has(issue.name) && seen.add(issue.name));
}

// ferryChainInUse: the applied route is a Ferry chain, a 前置 and then an
// exit of the Ferry source, and Ferry still lets this computer use it, as
// the card's canRestore and the backend's ferryRouteInUse read it: not after
// the account expired or was disabled, nor signed out of a limited account,
// nor on shared exits Ferry no longer serves. The Ferry source is the one
// ferry.json names (known.source), else one named Ferry.
export function ferryChainInUse(proxy, known) {
  const sources = proxy?.sources || [];
  const ferrySource = sources.find((source) => source.id && source.id === known?.source) || sources.find((source) => source.name === "Ferry" && source.remote);
  if (!ferrySource || ferryUsageExpired(ferrySource.usage) || known?.account_off || known?.revoked || known?.subscription_off) return false;
  // proxy.route names an auto 前置 by its core group: read the saved hops.
  const route = hopsFromProxy(proxy) || proxy?.route || [];
  return Boolean(proxy?.selected && route.length > 1 && (ferrySource.nodes || []).some((node) => node.id === proxy.selected));
}

// ferryStoppedPartWay: a 从 Ferry 配置 stopped part way — the relay
// subscription it imports is there, and the route does not end at a node of
// the Ferry source. The first-run wizard's 网络代理 then opens on the Ferry
// card (proxy-settings.jsx).
// The Ferry source is the one ferry.json names (sourceId, from /api/ferry),
// else one named Ferry, as everywhere else.
export function ferryStoppedPartWay(proxy, sourceId = "", storage = globalThis.localStorage) {
  if (ferryManualChosen(storage)) return false;
  const sources = proxy?.sources || [];
  if (!sources.some((source) => isRelaySource(source) && source.nodes?.length)) return false;
  const ferry = sources.find((source) => sourceId && source.id === sourceId) || sources.find((source) => source.name === "Ferry" && source.remote);
  return !ferry?.nodes?.some((node) => node.id === proxy.selected);
}

// 手动配置 after the chain failed is the user's own choice: the wizard then
// opens 网络代理 as usual, not on the Ferry card. A Ferry chain that comes
// together later forgets it.
const MANUAL_KEY = "cage.ferry-manual";
export function chooseFerryManual(chosen, storage = globalThis.localStorage) {
  try {
    if (chosen) storage?.setItem(MANUAL_KEY, "1");
    else storage?.removeItem(MANUAL_KEY);
  } catch { /* Not kept: the wizard opens on the Ferry card. */ }
}
export function ferryManualChosen(storage = globalThis.localStorage) {
  try { return storage?.getItem(MANUAL_KEY) === "1"; } catch { return false; }
}
