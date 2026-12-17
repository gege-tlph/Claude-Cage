// Editing a proxy route (demo v11 「链式代理」).
// A route lists node IDs from the first hop to the exit; "" is a hop still to
// choose. The slot being chosen is `active` (-1: none). Every function
// returns the next { route, active } and leaves its input alone.

// nextEmpty is the first hop still to choose, or -1.
export function nextEmpty(route) {
  return route.findIndex((id) => !id);
}

// toChain switches a single exit to a chain: the old exit stays the exit and
// a 前置 slot opens in front of it, the one being chosen.
export function toChain(route) {
  if (route.length > 1) return { route, active: nextEmpty(route) };
  return { route: ["", route[0] || ""], active: 0 };
}

// toSingle keeps the exit (or the only node chosen) as the single node.
export function toSingle(route) {
  const exit = route.at(-1) || route.find(Boolean) || "";
  return { route: [exit], active: -1 };
}

// move swaps hop index with its neighbour (-1 up, +1 down). A hop still to
// choose stays the one being chosen (moving the old exit of a fresh chain up
// makes it the relay and leaves the exit to choose); else the moved hop is.
export function move(route, index, by) {
  const to = index + by;
  if (to < 0 || to >= route.length) return { route, active: index };
  const next = [...route];
  [next[index], next[to]] = [next[to], next[index]];
  const empty = nextEmpty(next);
  return { route: next, active: empty >= 0 ? empty : to };
}

// remove drops a 前置 (never the exit); a chain of one becomes single.
export function remove(route, index) {
  if (index === route.length - 1 || route.length < 2) return { route, active: nextEmpty(route) };
  const next = route.filter((_, i) => i !== index);
  return { route: next, active: next.length > 1 ? nextEmpty(next) : -1 };
}

// addRelay opens a 前置 slot just before the exit.
export function addRelay(route) {
  const next = [...route.slice(0, -1), "", route.at(-1) || ""];
  return { route: next, active: next.length - 2 };
}

// choose puts node id into the slot being chosen (or the first empty one);
// a node already elsewhere in the route trades places with what was there.
// A single route just takes the node as its exit.
export function choose(route, active, id) {
  if (route.length < 2) return { route: [id], active: -1 };
  const slot = active >= 0 ? active : nextEmpty(route);
  if (slot < 0) return { route, active };
  const next = [...route];
  const at = next.indexOf(id);
  if (at >= 0 && at !== slot) next[at] = next[slot];
  next[slot] = id;
  return { route: next, active: nextEmpty(next) };
}

// nodeRowState is a node row's circle and tag in the node list: 当前出口 /
// 当前前置 when applied, 待应用 when chosen. A node whose saved settings the
// running core does not have yet (pending, from GET /api/proxy) is 待应用
// too, with an idle circle: it is not chosen.
export function nodeRowState(node, { route, savedRoute, active, routeChanged }, tr) {
  if (node.blocked_reason) return { icon: "idle" };
  const at = route.indexOf(node.id), applied = active ? savedRoute.indexOf(node.id) : -1;
  if (routeChanged && at >= 0) {
    const role = route.length > 1 ? (at === route.length - 1 ? tr("出口") : tr("前置")) : "";
    return { icon: "selected", tag: role ? tr("{0} · 待应用", role) : tr("待应用"), kind: "pending" };
  }
  if (applied >= 0) return { icon: "done", tag: applied === savedRoute.length - 1 ? tr("当前出口") : tr("当前前置"), kind: "current" };
  if (node.pending) return { icon: "idle", tag: tr("待应用"), kind: "pending", title: tr("节点已保存，代理核心下次启动时应用") };
  return { icon: "idle" };
}

// nodeLabel is a node's name in a list to choose from, with 待应用 while
// its saved settings are not in the running core.
export function nodeLabel(node, tr) {
  return node.pending ? tr("{0} · 待应用", node.name) : node.name;
}

// --- Upstream #1063: hops with single nodes and auto-switch relay groups.
// Pure state helpers for unified multi-hop proxy routes.
//
// Mental model:
// - The final hop (and single-node mode) is always a single fixed node:
//   { kind: "node", node_id: string }
// - Every non-final transit hop is a unified group container:
//   { kind: "relay", strategy: "fallback" | "url-test", source_id: string, node_ids: string[] }
//   * 0 nodes -> empty
//   * 1 node  -> single fixed transit node (auto-switch strategy hidden/unused)
//   * >=2 nodes or a whole source -> auto-switching relay group

export const MAX_RELAY_NODES = 300;
export const RELAY_STRATEGY_FALLBACK = "fallback";
export const RELAY_STRATEGY_URL_TEST = "url-test";

export function nodeHop(nodeID = "") {
  return { kind: "node", node_id: nodeID || "" };
}

export function relayHop({
  strategy = RELAY_STRATEGY_FALLBACK,
  source_id = "",
  node_ids = [],
} = {}) {
  const src = source_id || "";
  return {
    kind: "relay",
    strategy: strategy === RELAY_STRATEGY_URL_TEST ? RELAY_STRATEGY_URL_TEST : RELAY_STRATEGY_FALLBACK,
    source_id: src,
    node_ids: src ? [] : [...new Set((node_ids || []).filter(Boolean))],
  };
}

export function isMultiNodeHop(hop) {
  if (!hop || hop.kind !== "relay") return false;
  return Boolean(hop.source_id) || (hop.node_ids?.length || 0) >= 2;
}

export function singleNodeIDOfHop(hop) {
  if (!hop) return "";
  if (hop.kind === "node") return hop.node_id || "";
  if (!hop.source_id && hop.node_ids?.length === 1) return hop.node_ids[0];
  return "";
}

export function savedHopsFromProxy(proxy) {
  if (Array.isArray(proxy?.route_hops) && proxy.route_hops.length > 0) {
    const lastIdx = proxy.route_hops.length - 1;
    return proxy.route_hops.map((hop, idx) => {
      if (idx === lastIdx) {
        return nodeHop(hop?.node_id || "");
      }
      if (hop?.relay) {
        return relayHop({
          strategy: hop.relay.strategy,
          source_id: hop.relay.source_id || "",
          node_ids: hop.relay.node_ids || [],
        });
      }
      return relayHop({ node_ids: hop?.node_id ? [hop.node_id] : [] });
    });
  }
  if (Array.isArray(proxy?.route) && proxy.route.length > 0) {
    const lastIdx = proxy.route.length - 1;
    return proxy.route.map((id, idx) =>
      idx === lastIdx ? nodeHop(id) : relayHop({ node_ids: id ? [id] : [] }),
    );
  }
  if (proxy?.selected) {
    return [nodeHop(proxy.selected)];
  }
  return [nodeHop("")];
}

// appliedRouteSourceErrors are the sources of the applied route whose last
// update failed. A refused update keeps the old nodes, so the route still
// works; the reason is shown with the route it kept.
export function appliedRouteSourceErrors(proxy) {
  const nodeIDs = new Set(proxy?.route || []);
  const sourceIDs = new Set();
  for (const hop of savedHopsFromProxy(proxy)) {
    if (hop.kind === "node") nodeIDs.add(hop.node_id);
    else if (hop.source_id) sourceIDs.add(hop.source_id);
    else hop.node_ids.forEach((id) => nodeIDs.add(id));
  }
  return (proxy?.sources || []).filter(
    (source) => source.error && (sourceIDs.has(source.id) || (source.nodes || []).some((node) => nodeIDs.has(node.id))),
  );
}

export function serializeHopsForAPI(hops) {
  const hasAutoGroup = hops.some((hop, i) => i < hops.length - 1 && isMultiNodeHop(hop));
  if (!hasAutoGroup) {
    return {
      node_ids: hops.map((hop) => singleNodeIDOfHop(hop)),
    };
  }
  return {
    hops: hops.map((hop, i) => {
      if (i === hops.length - 1 || !isMultiNodeHop(hop)) {
        return { node_id: singleNodeIDOfHop(hop) };
      }
      return {
        relay: hop.source_id
          ? { strategy: hop.strategy, source_id: hop.source_id }
          : { strategy: hop.strategy, node_ids: [...hop.node_ids] },
      };
    }),
  };
}

export function hopsEqual(a, b) {
  if (!Array.isArray(a) || !Array.isArray(b) || a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    const x = a[i];
    const y = b[i];
    if (x.kind !== y.kind) return false;
    if (x.kind === "node") {
      if ((x.node_id || "") !== (y.node_id || "")) return false;
    } else {
      if ((x.source_id || "") !== (y.source_id || "")) return false;
      const xIDs = x.node_ids || [];
      const yIDs = y.node_ids || [];
      if (xIDs.length !== yIDs.length) return false;
      for (let j = 0; j < xIDs.length; j++) {
        if (xIDs[j] !== yIDs[j]) return false;
      }
      // Strategy only matters when the hop actually has multiple nodes.
      if (isMultiNodeHop(x) && x.strategy !== y.strategy) return false;
    }
  }
  return true;
}

export function fixedNodeIDsInHops(hops) {
  const set = new Set();
  for (const hop of hops) {
    const id = singleNodeIDOfHop(hop);
    if (id) set.add(id);
  }
  return set;
}

export function hopCandidateIDs(hop, hops, sources, usableIDs) {
  if (!hop) return [];
  if (hop.kind === "node") {
    return hop.node_id && usableIDs.has(hop.node_id) ? [hop.node_id] : [];
  }
  const fixed = fixedNodeIDsInHops(hops);
  if (hop.source_id) {
    const src = (sources || []).find((s) => s.id === hop.source_id);
    if (!src) return [];
    return (src.nodes || [])
      .map((n) => n.id)
      .filter((id) => usableIDs.has(id) && !fixed.has(id));
  }
  if (hop.node_ids.length === 1) {
    const id = hop.node_ids[0];
    return usableIDs.has(id) ? [id] : [];
  }
  return (hop.node_ids || []).filter((id) => usableIDs.has(id) && !fixed.has(id));
}

export function nodesClaimedByOtherHops(hops, targetIndex, sources, usableIDs) {
  const claimed = new Map();
  const targetIsExit = targetIndex === hops.length - 1;
  for (let i = 0; i < hops.length; i++) {
    if (i === targetIndex) continue;
    const hop = hops[i];
    // A source-based relay dynamically excludes the fixed exit, so it should
    // not block selecting a fixed exit node from that source.
    if (targetIsExit && hop.kind === "relay" && hop.source_id) continue;
    if (hop.kind === "node") {
      if (hop.node_id) claimed.set(hop.node_id, i);
      continue;
    }
    for (const id of hopCandidateIDs(hop, hops, sources, usableIDs)) {
      if (!claimed.has(id)) claimed.set(id, i);
    }
  }
  return claimed;
}

export function sourceUsableRelayCount(source, hops, targetIndex, usableIDs, allSources = []) {
  if (!source) return 0;
  const otherFixed = new Set();
  for (let i = 0; i < hops.length; i++) {
    if (i === targetIndex) continue;
    const id = singleNodeIDOfHop(hops[i]);
    if (id) otherFixed.add(id);
  }
  const otherClaimed = nodesClaimedByOtherHops(hops, targetIndex, allSources, usableIDs);
  let count = 0;
  for (const n of source.nodes || []) {
    if (usableIDs.has(n.id) && !otherFixed.has(n.id) && !otherClaimed.has(n.id)) {
      count++;
    }
  }
  return count;
}

export function validateRouteHops(hops, sources, usableIDs) {
  const issuesByHop = hops.map(() => "");
  const candidateCounts = hops.map(() => 0);
  if (!Array.isArray(hops) || hops.length === 0) {
    return { valid: false, issuesByHop, firstInvalidHop: 0, candidateCounts };
  }
  const fixedSeen = new Set();
  for (let i = 0; i < hops.length; i++) {
    const hop = hops[i];
    const isFinal = i === hops.length - 1;
    if (isFinal) {
      if (hop.kind !== "node" || !hop.node_id || !usableIDs.has(hop.node_id)) {
        issuesByHop[i] = "missing-exit";
      } else if (fixedSeen.has(hop.node_id)) {
        issuesByHop[i] = "duplicate-node";
      } else {
        fixedSeen.add(hop.node_id);
        candidateCounts[i] = 1;
      }
      continue;
    }
    const singleID = singleNodeIDOfHop(hop);
    if (singleID) {
      if (!usableIDs.has(singleID)) {
        issuesByHop[i] = "missing-relay-node";
      } else if (fixedSeen.has(singleID)) {
        issuesByHop[i] = "duplicate-node";
      } else {
        fixedSeen.add(singleID);
        candidateCounts[i] = 1;
      }
    }
  }
  const usedSources = new Set();
  const relayClaimed = new Set();
  for (let i = 0; i < hops.length - 1; i++) {
    const hop = hops[i];
    if (singleNodeIDOfHop(hop)) continue;
    if (!hop.source_id && (hop.node_ids?.length || 0) === 0) {
      issuesByHop[i] = "missing-relay-node";
      continue;
    }
    if (hop.strategy !== RELAY_STRATEGY_FALLBACK && hop.strategy !== RELAY_STRATEGY_URL_TEST) {
      issuesByHop[i] = "invalid-strategy";
      continue;
    }
    if (hop.source_id) {
      if (usedSources.has(hop.source_id)) {
        issuesByHop[i] = "duplicate-relay-source";
        continue;
      }
      usedSources.add(hop.source_id);
      const src = (sources || []).find((s) => s.id === hop.source_id);
      if (!src) {
        issuesByHop[i] = "removed-relay-source";
        continue;
      }
      const candidates = hopCandidateIDs(hop, hops, sources, usableIDs);
      candidateCounts[i] = candidates.length;
      if (candidates.some((id) => relayClaimed.has(id))) {
        issuesByHop[i] = "overlapping-relay";
        continue;
      }
      if (candidates.length > MAX_RELAY_NODES) {
        issuesByHop[i] = "too-many-source-nodes";
        continue;
      }
      if (candidates.length < 2) {
        issuesByHop[i] = "too-few-source-nodes";
        continue;
      }
      for (const id of candidates) relayClaimed.add(id);
    } else {
      const rawIDs = hop.node_ids || [];
      const validIDs = rawIDs.filter((id) => usableIDs.has(id) && !fixedSeen.has(id));
      candidateCounts[i] = validIDs.length;
      if (rawIDs.some((id) => fixedSeen.has(id))) {
        issuesByHop[i] = "custom-contains-fixed";
        continue;
      }
      if (rawIDs.some((id) => !usableIDs.has(id))) {
        issuesByHop[i] = "custom-contains-removed";
        continue;
      }
      if (validIDs.some((id) => relayClaimed.has(id))) {
        issuesByHop[i] = "overlapping-relay";
        continue;
      }
      if (validIDs.length > MAX_RELAY_NODES) {
        issuesByHop[i] = "too-many-custom-nodes";
        continue;
      }
      for (const id of validIDs) relayClaimed.add(id);
    }
  }
  const firstInvalidHop = issuesByHop.findIndex(Boolean);
  return {
    valid: firstInvalidHop === -1,
    issuesByHop,
    firstInvalidHop,
    candidateCounts,
  };
}

export function resolveHopPickerIndex(hops, requestedHop, sources, usableIDs) {
  if (!Array.isArray(hops) || hops.length <= 1) return 0;
  if (Number.isInteger(requestedHop) && requestedHop >= 0 && requestedHop < hops.length) {
    return requestedHop;
  }
  const { issuesByHop } = validateRouteHops(hops, sources, usableIDs);
  const firstInvalid = issuesByHop.findIndex(Boolean);
  if (firstInvalid >= 0) return firstInvalid;
  return hops.length - 1;
}

export function nextHopPickerAfterExitPick(nextHops, sources, usableIDs) {
  if (!Array.isArray(nextHops) || nextHops.length <= 1) return null;
  const { issuesByHop } = validateRouteHops(nextHops, sources, usableIDs);
  const firstInvalid = issuesByHop.findIndex(Boolean);
  return firstInvalid >= 0 ? firstInvalid : null;
}

// Toggle a node inside a transit hop. If the hop currently holds a whole
// subscription (`source_id`), materialize its usable candidates first so
// unchecking one node cleanly keeps the rest as a custom pool, and checking an
// outside node appends it seamlessly.
export function toggleNodeInRelayHop(hops, hopIndex, nodeID, sources, usableIDs, maxNodes = MAX_RELAY_NODES) {
  const target = hops[hopIndex];
  if (!target || target.kind !== "relay") return hops;
  const baseIDs = target.source_id
    ? hopCandidateIDs(target, hops, sources, usableIDs).slice(0, maxNodes)
    : target.node_ids || [];
  const exists = baseIDs.includes(nodeID);
  if (!exists && baseIDs.length >= maxNodes) return hops;
  const nextIDs = exists ? baseIDs.filter((id) => id !== nodeID) : [...baseIDs, nodeID];
  return hops.map((hop, i) =>
    i === hopIndex ? relayHop({ strategy: hop.strategy, source_id: "", node_ids: nextIDs }) : hop,
  );
}

export function bulkToggleNodesInRelayHop(
  hops,
  hopIndex,
  candidateIDs,
  selectAll,
  sources,
  usableIDs,
  maxNodes = MAX_RELAY_NODES,
) {
  const target = hops[hopIndex];
  if (!target || target.kind !== "relay") return hops;
  const current = target.source_id
    ? hopCandidateIDs(target, hops, sources, usableIDs).slice(0, maxNodes)
    : target.node_ids || [];
  let nextIDs;
  if (selectAll) {
    const seen = new Set(current);
    nextIDs = [...current];
    for (const id of candidateIDs) {
      if (nextIDs.length >= maxNodes) break;
      if (!seen.has(id)) {
        seen.add(id);
        nextIDs.push(id);
      }
    }
  } else {
    const removeSet = new Set(candidateIDs);
    nextIDs = current.filter((id) => !removeSet.has(id));
  }
  return hops.map((hop, i) =>
    i === hopIndex ? relayHop({ strategy: hop.strategy, source_id: "", node_ids: nextIDs }) : hop,
  );
}

export function moveNodeInRelayHop(hops, hopIndex, nodeID, delta) {
  const target = hops[hopIndex];
  if (!target || target.kind !== "relay" || target.source_id) return hops;
  const current = [...(target.node_ids || [])];
  const from = current.indexOf(nodeID);
  if (from < 0) return hops;
  let to;
  if (delta === -Infinity) to = 0;
  else if (delta === Infinity) to = current.length - 1;
  else to = Math.max(0, Math.min(current.length - 1, from + delta));
  if (to === from) return hops;
  current.splice(from, 1);
  current.splice(to, 0, nodeID);
  return hops.map((hop, i) => (i === hopIndex ? { ...hop, node_ids: current } : hop));
}

export function canSwapTwoHopRoute(hops) {
  if (!Array.isArray(hops) || hops.length !== 2) return false;
  const h0 = hops[0];
  const h1 = hops[1];
  if (h0?.kind !== "relay" || h1?.kind !== "node") return false;
  if (isMultiNodeHop(h0)) return false;
  return Boolean(singleNodeIDOfHop(h0) || h1.node_id);
}

export function swapTwoHopRoute(hops) {
  if (!canSwapTwoHopRoute(hops)) return hops;
  const transitID = singleNodeIDOfHop(hops[0]);
  const exitID = hops[1].node_id;
  return [
    relayHop({ strategy: hops[0].strategy, node_ids: exitID ? [exitID] : [] }),
    nodeHop(transitID),
  ];
}

export function singleHopFromRoute(hops) {
  if (!Array.isArray(hops) || hops.length === 0) return [nodeHop("")];
  const exit = hops.at(-1);
  if (exit?.kind === "node" && exit.node_id) return [nodeHop(exit.node_id)];
  for (const hop of hops) {
    const id = singleNodeIDOfHop(hop) || hop.node_ids?.[0];
    if (id) return [nodeHop(id)];
  }
  return [nodeHop("")];
}

export function sanitizeRelayHopAfterExitChange(hops, newExitID) {
  if (!newExitID) return hops;
  return hops.map((hop, i) => {
    if (i === hops.length - 1 || hop.kind !== "relay" || hop.source_id) return hop;
    if (hop.node_ids.includes(newExitID)) {
      return { ...hop, node_ids: hop.node_ids.filter((id) => id !== newExitID) };
    }
    return hop;
  });
}

export function hasConfiguredRelays(hops) {
  if (!Array.isArray(hops) || hops.length <= 1) return false;
  return hops.slice(0, -1).some((hop) =>
    hop?.kind === "relay" && (Boolean(hop.source_id) || (hop.node_ids?.length || 0) > 0),
  );
}

export function restoreChainRoute(currentExitHop, rememberedRelays, sources, usableIDs) {
  const exit = currentExitHop?.kind === "node" ? nodeHop(currentExitHop.node_id) : nodeHop("");
  if (!Array.isArray(rememberedRelays) || rememberedRelays.length === 0) {
    return [relayHop(), exit];
  }
  const sourceIDs = new Set((sources || []).map((s) => s.id));
  const cleaned = rememberedRelays
    .filter((hop) => hop?.kind === "relay")
    .map((hop) => {
      if (hop.source_id) {
        return sourceIDs.has(hop.source_id)
          ? relayHop({ strategy: hop.strategy, source_id: hop.source_id })
          : relayHop({ strategy: hop.strategy });
      }
      const kept = (hop.node_ids || []).filter((id) => !usableIDs || usableIDs.has(id));
      return relayHop({ strategy: hop.strategy, node_ids: kept });
    });
  if (cleaned.length === 0) return [relayHop(), exit];
  return sanitizeRelayHopAfterExitChange([...cleaned, exit], exit.node_id);
}
