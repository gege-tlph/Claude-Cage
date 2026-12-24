import assert from "node:assert/strict";
import test from "node:test";
import { oneRead } from "./one-read.mjs";

// A read that ends when it is told to.
function reads() {
  const open = [];
  const ask = oneRead(async () => {
    const at = open.length;
    await new Promise((resolve, reject) => open.push({ resolve, reject }));
    return at;
  });
  return { ask, open };
}
const settle = () => new Promise((resolve) => setImmediate(resolve));

test("asked for during a read, one more follows it and answers", async () => {
  const { ask, open } = reads();
  const first = ask();
  assert.equal(open.length, 1);
  let answered = false;
  const late = ask().then((at) => { answered = true; return at; });
  const later = ask();
  await settle();
  assert.equal(open.length, 1, "two reads ran side by side");
  open[0].resolve();
  assert.equal(await first, 0);
  await settle();
  assert.equal(open.length, 2, "the one asked for was dropped, or sent twice");
  assert.equal(answered, false, "answered with the read that had left before");
  open[1].resolve();
  assert.deepEqual(await Promise.all([late, later]), [1, 1]);
  await settle();
  assert.equal(open.length, 2);
});

test("each read is new, and one that fails holds up none", async () => {
  const { ask, open } = reads();
  const first = ask();
  const second = ask();
  open[0].reject(new Error("no"));
  await assert.rejects(first, /no/);
  await settle();
  open[1].resolve();
  assert.equal(await second, 1);
  const third = ask();
  open[2].resolve();
  assert.equal(await third, 2);
});
