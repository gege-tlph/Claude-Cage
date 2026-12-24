import { translate } from "./message-catalog.mjs";

// Nodes timed at the same time, in one request, as the backend's own pool does.
const TOGETHER = 4;

// SETTLE_MS is how long the other nodes get once one works.
export const SETTLE_MS = 5000;

// TEST_LIMIT_MS bounds a test in which no node answers: 300 of them would
// take about 12 minutes.
export const TEST_LIMIT_MS = 120_000;

// noWorkingNode says none of total nodes works, and how many were tested when
// the time limit ended the test before the others.
export const noWorkingNode = (tested, total) => tested < total
  ? translate("前置订阅没有可用节点（已测 {0}/{1} 个）", tested, total)
  : translate("前置订阅没有可用节点");

// How often a test looks whether its page is still there.
const LOOK_MS = 250;

// measureNodes times nodes in the order given, a few in a request and one
// request after the other. A browser opens six connections to one address at
// most, and the window's event streams hold four of them: requests side by
// side left none for the status, and the workbench looked disconnected. All
// nodes in one request would not do either: a node that does not answer takes
// 10 seconds, and a request forwarded to the backend fails after 30 seconds
// without a reply.
//
// It stops settle ms after the first node that works, and after limit ms (0:
// no such stop), and once the page is left. The request still waiting is then
// cancelled, and its nodes are in no result. The reply is as POST
// /api/proxy/delay's: { results: [{ node_id, delay, target } | { node_id,
// error, failure }], best }, and failure: what ended the test early, or null.
//
// A result's error is about that node. Anything else (the backend is gone or
// locked, the computer's network, the core, the view was switched) says
// nothing about the nodes: it ends the test, and is thrown when no node has
// worked.
export async function measureNodes(api, ids, { settle = SETTLE_MS, limit = TEST_LIMIT_MS, alive = () => true, onResult } = {}) {
  const controller = new AbortController();
  const { signal } = controller;
  const results = [];
  const asks = [];
  for (let i = 0; i < ids.length; i += TOGETHER) asks.push(ids.slice(i, i + TOGETHER));
  let best = null;
  let failure = null;
  let settled = 0;
  let end;
  const ended = new Promise((resolve) => { end = resolve; });
  const stop = () => { controller.abort(); end(); };
  const timers = limit ? [setTimeout(stop, limit)] : [];
  const look = setInterval(() => { if (!alive()) stop(); }, LOOK_MS);
  const work = async () => {
    while (asks.length && !signal.aborted && alive()) {
      const asked = asks.shift(), since = Date.now();
      let answers;
      try {
        answers = (await api("/proxy/delay", { node_ids: asked }, undefined, {}, { signal })).results;
      } catch (error) {
        if (signal.aborted) return;
        if (error?.status !== 400) { failure = error; return; }
        // Refused as a whole: one of them is gone from the list by now.
        if (asked.length > 1) { asks.unshift(...asked.map((id) => [id])); continue; }
        answers = [{ node_id: asked[0], error: error.message }];
      }
      if (signal.aborted) return;
      for (const result of answers) {
        // Not measured: the core was gone.
        if (result.failure === "core") { failure = new Error(result.error); continue; }
        results.push(result);
        onResult?.(result);
        if (result.delay > 0 && (!best || result.delay < best.delay)) best = result;
      }
      if (failure) return;
      if (!best || !settle) continue;
      // The first one worked within the request, not at its end.
      if (!settled) {
        settled = Math.min(Date.now(), since + best.delay) + settle;
        timers.push(setTimeout(stop, settled - Date.now()));
      }
      if (Date.now() >= settled) return;
    }
  };
  await Promise.race([work(), ended]);
  timers.forEach((timer) => clearTimeout(timer));
  clearInterval(look);
  if (!best && failure) throw failure;
  return { results, best: best?.node_id || "", failure };
}

// loadNodes applies one node so that the core runs with the current nodes,
// which is what measuring them needs; false when that node itself does not
// work. With the environment running, the job also checks the network through
// it, and a failed check leaves the core running with it applied: the other
// nodes can be measured all the same.
export async function loadNodes(api, runJob, id) {
  try {
    await runJob("select", { node_id: id });
    return true;
  } catch (error) {
    if (!error?.jobEnded) throw error;
    const proxy = await api("/proxy").catch(() => null);
    if (!proxy?.running || proxy.selected !== id) throw error;
    return false;
  }
}
