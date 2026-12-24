import test from "node:test";
import assert from "node:assert/strict";
import { sendComposition } from "./composition-begin.mjs";

const FIRST = "a".repeat(32), SECOND = "b".repeat(32), SESSION = "c".repeat(32);

// The guest's input bridge (internal/cage/native-ime.py) for the field in
// focus, behind the queue that keeps every message in order.
function guest({ context = SECOND, available = true, password = false } = {}) {
  const g = { context, available, password, session: "", preedit: "", committed: [], modes: [] };
  const send = async (value) => {
    g.modes.push(value.mode);
    if (!g.available) throw new Error("no field");
    if (value.mode === "begin") {
      if (value.context !== g.context) throw new Error("Input target changed");
      g.session = value.session;
    } else if (value.mode !== "status") {
      if (value.session !== g.session) throw new Error("Input session expired");
      if (value.mode === "update") g.preedit = value.text;
      else { g.session = g.preedit = ""; g.committed.push(value.text); }
    }
    return { available: true, context: g.context, ...(g.password && { password: true }) };
  };
  let queue = Promise.resolve();
  g.send = value => queue = queue.then(() => sendComposition(send, value));
  return g;
}
const phrase = (g, context = FIRST) => Promise.allSettled([
  g.send({ mode: "begin", session: SESSION, sequence: 0, context }),
  g.send({ mode: "update", session: SESSION, sequence: 1, text: "nihao" }),
  g.send({ mode: "commit", session: SESSION, sequence: 2, text: "你好" }),
]);

test("a composition that begins from an outdated field reading goes on in the field in focus", async () => {
  const g = guest();
  const results = await phrase(g);
  assert.deepEqual(results.map(({ status }) => status), ["fulfilled", "fulfilled", "fulfilled"]);
  assert.equal(results[0].value.context, SECOND);
  assert.deepEqual(g.committed, ["你好"]);
  // The field is read again in the begin's own turn, before what waits behind it.
  assert.deepEqual(g.modes, ["begin", "status", "begin", "update", "commit"]);
});

test("a composition that is accepted sends nothing more", async () => {
  const g = guest();
  await phrase(g, SECOND);
  assert.deepEqual(g.modes, ["begin", "update", "commit"]);
  assert.deepEqual(g.committed, ["你好"]);
});

test("without another editable field the refusal stands", async () => {
  for (const [state, reason] of [
    [{ available: false }, "no field"], [{ password: true }, "Input target changed"],
  ]) {
    const g = guest(state);
    const results = await phrase(g);
    assert.deepEqual(results.map(({ reason: error }) => error?.message), [reason, reason, reason]);
    assert.deepEqual(g.committed, []);
    assert.equal(g.modes.filter(mode => mode === "begin").length, 1);
  }
  // The same field refused for another reason: once more would not help.
  const failure = new Error("Input bridge timed out"), modes = [];
  await assert.rejects(sendComposition(async ({ mode }) => {
    modes.push(mode);
    if (mode === "begin") throw failure;
    return { available: true, context: FIRST };
  }, { mode: "begin", session: SESSION, sequence: 0, context: FIRST }), failure);
  assert.deepEqual(modes, ["begin", "status"]);
});

test("text of a composition under way never moves to another field", async () => {
  const g = guest({ context: FIRST });
  await g.send({ mode: "begin", session: SESSION, sequence: 0, context: FIRST });
  Object.assign(g, { context: SECOND, session: "" });
  await assert.rejects(g.send({ mode: "commit", session: SESSION, sequence: 1, text: "你好" }), /expired/);
  assert.deepEqual(g.committed, []);
  assert.deepEqual(g.modes, ["begin", "commit"]);
});
