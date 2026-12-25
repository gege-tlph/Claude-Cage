import test from "node:test";
import assert from "node:assert/strict";
import { callQueue, mayAsk } from "./plugin-calls.mjs";

// send records a call that goes out and answers it when told to.
function backend() {
  const sent = [], answers = new Map();
  const send = (name) => () => new Promise((resolve, reject) => {
    sent.push(name);
    answers.set(name, { resolve, reject });
  });
  const settle = () => new Promise((resolve) => setImmediate(resolve));
  return { sent, send, settle,
    answer: async (name) => { answers.get(name).resolve(name); await settle(); },
    refuse: async (name) => { answers.get(name).reject(new Error(name + " refused")); await settle(); } };
}

test("calls go out one at a time, in the order they were made", async () => {
  const { sent, send, settle, answer } = backend(), queue = callQueue();
  // Three of one page, as Promise.all makes them, and one of another page.
  const replies = ["projects", "models", "discover", "other page"].map((name) => queue(send(name)));
  await settle();
  assert.deepEqual(sent, ["projects"]);
  for (const name of ["projects", "models", "discover"]) await answer(name);
  assert.deepEqual(sent, ["projects", "models", "discover", "other page"]);
  await answer("other page");
  assert.deepEqual(await Promise.all(replies), sent);
});

test("a call that fails lets the next one go, and only its own page hears of it", async () => {
  const { sent, send, settle, answer, refuse } = backend(), queue = callQueue();
  const first = queue(send("first")), second = queue(send("second"));
  const failed = assert.rejects(first, /first refused/);
  await settle();
  await refuse("first");
  await failed;
  assert.deepEqual(sent, ["first", "second"]);
  await answer("second");
  assert.equal(await second, "second");
  const thrown = queue(() => { throw new Error("not sent"); });
  await assert.rejects(thrown, /not sent/);
  const last = queue(send("last"));
  await settle();
  await answer("last");
  assert.equal(await last, "last");
});

test("a page that was closed sends none of its calls that still wait", async () => {
  const { sent, send, settle, answer } = backend(), queue = callQueue();
  let open = true;
  const mine = ["under way", "waiting", "waiting too"].map((name) => queue(send(name), () => open));
  const other = queue(send("other page"));
  const dropped = Promise.all(mine.slice(1).map((reply) => assert.rejects(reply, { code: -32003 })));
  await settle();
  open = false;
  // The one that was sent is seen to its end first: it holds its connection.
  assert.deepEqual(sent, ["under way"]);
  await answer("under way");
  await dropped;
  assert.deepEqual(sent, ["under way", "other page"]);
  await answer("other page");
  assert.equal(await other, "other page");
});

test("a plugin inside the environment that declares nothing is never asked about", () => {
  assert.equal(mayAsk({ kind: "guest", permissions: [] }), false);
  assert.equal(mayAsk({ kind: "guest" }), false);
  assert.equal(mayAsk({ kind: "guest", permissions: ["network"] }), true);
  assert.equal(mayAsk({ kind: "host", permissions: [] }), true);
  assert.equal(mayAsk({ permissions: [] }), true);
});
