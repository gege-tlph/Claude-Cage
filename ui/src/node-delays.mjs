import { translate } from "./message-catalog.mjs";

// The most nodes a request may name (proxyDelayMaxIDs).
const MOST = 300;

// The first request of a longer list is answered after three seconds, so that
// rows fill soon; a node that had not answered by then is measured again after
// the others.
// The next ones go on starting nodes for ten seconds and end each.
const FIRST_MS = 3000, NEXT_MS = 10_000;

// Nodes in a request to a backend that knows no such bounds, as many as its
// own pool times at once.
const TOGETHER = 4;

// How much later than the backend, which replies with what it has measured, a
// request is given up here.
const GRACE_MS = 2000;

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

// measureNodes times nodes in the order given, one request after the other. A
// browser opens six connections to one address at most, and the window's
// event streams hold four of them: requests side by side left none for the
// status, and the workbench looked disconnected. A node that does not answer
// takes 10 seconds, and a request forwarded to the backend fails after 30
// seconds without a reply: each request names all the nodes left, and the
// backend replies in time with those it has measured (proxyDelayInput), four
// at a time.
//
// It stops settle ms after the first node that works, and after limit ms (0:
// no such stop), and once the page is left. The nodes not measured by then
// are in no result. The reply is as POST /api/proxy/delay's: { results: [{
// node_id, delay, target } | { node_id, error, failure }], best }, and
// failure: what ended the test early, or null.
//
// A result's error is about that node. Anything else (the backend is gone or
// locked, the computer's network, the core, the view was switched) says
// nothing about the nodes: it ends the test, and is thrown when no node has
// worked.
export async function measureNodes(api, ids, { settle = SETTLE_MS, limit = TEST_LIMIT_MS, alive = () => true, onResult } = {}) {
  const controller = new AbortController();
  const { signal } = controller;
  const results = [];
  let left = [...ids];
  let bounded = true;
  let alone = 0; // of the nodes left, this many go one by one
  let best = null;
  let failure = null;
  let settled = 0;
  let end;
  const ended = new Promise((resolve) => { end = resolve; });
  const stop = () => { controller.abort(); end(); };
  const start = Date.now();
  const timers = limit ? [setTimeout(stop, limit + GRACE_MS)] : [];
  const look = setInterval(() => { if (!alive()) stop(); }, LOOK_MS);
  const work = async () => {
    for (let asks = 0; left.length && !signal.aborted && alive(); asks += 1) {
      const since = Date.now();
      const ends = [limit && start + limit, settled].filter(Boolean);
      const time = Math.min(...ends) - since;
      if (time <= 0) return;
      const asked = left.slice(0, bounded ? MOST : alone ? 1 : TOGETHER);
      const soon = bounded && !asks && asked.length > TOGETHER;
      const bounds = !bounded ? {} : {
        ...(soon ? {} : { within_ms: NEXT_MS }),
        ...(settle && !settled ? { settle_ms: settle } : {}),
        ...(soon || ends.length ? { by_ms: Math.min(time, soon ? FIRST_MS : time) } : {}),
      };
      let answers;
      try {
        answers = (await api("/proxy/delay", { node_ids: asked, ...bounds }, undefined, {}, { signal })).results;
      } catch (error) {
        if (signal.aborted) return;
        if (error?.status !== 400) { failure = error; return; }
        // Refused as a whole: a backend that does not know the bounds, or one
        // of the nodes is gone from the list by now.
        if (bounded) { bounded = false; continue; }
        if (asked.length > 1) { alone = asked.length; continue; }
        answers = [{ node_id: asked[0], error: error.message }];
      }
      if (signal.aborted) return;
      alone = Math.max(0, alone - 1);
      const told = new Set(answers.map((result) => result.node_id));
      left = left.filter((id) => !told.has(id));
      // Those before the last one told had their turn: after the others.
      const passed = new Set(asked.slice(0, asked.findLastIndex((id) => told.has(id)) + 1));
      left = [...left.filter((id) => !passed.has(id)), ...left.filter((id) => passed.has(id))];
      for (const result of answers) {
        // Not measured: the core was gone.
        if (result.failure === "core") { failure = new Error(result.error); continue; }
        results.push(result);
        onResult?.(result);
        if (result.delay > 0 && (!best || result.delay < best.delay)) best = result;
      }
      if (failure || !soon && !told.size) return;
      // The first one worked within the request, not at its end.
      if (best && settle && !settled) {
        settled = Math.min(Date.now(), since + best.delay) + settle;
        timers.push(setTimeout(stop, settled - Date.now() + GRACE_MS));
      }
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
