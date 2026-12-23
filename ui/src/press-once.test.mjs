import assert from "node:assert/strict";
import test from "node:test";
import { atMost, createPress } from "./press-once.mjs";

// A clock that runs when told to.
function clock() {
  let at = 0, id = 0;
  const timers = new Map();
  return {
    now: () => at,
    setTimer: (fn, ms) => { timers.set(++id, { fn, due: at + ms }); return id; },
    clearTimer: (timer) => timers.delete(timer),
    pass(ms) {
      const end = at + ms;
      for (;;) {
        const next = [...timers].filter(([, timer]) => timer.due <= end).sort((a, b) => a[1].due - b[1].due)[0];
        if (!next) break;
        timers.delete(next[0]);
        at = next[1].due;
        next[1].fn();
      }
      at = end;
    },
  };
}
const settle = () => new Promise((resolve) => setImmediate(resolve));
function pressed() {
  const time = clock(), seen = [], open = [];
  const press = createPress((state) => seen.push(`${state.phase}${state.key && ":" + state.key} ${time.now()}`), time);
  const send = (key) => press.run(() => new Promise((resolve, reject) => open.push({ resolve, reject })), key);
  return { time, seen, open, press, send };
}

test("a second press sends nothing until the first has ended", async () => {
  const { seen, open, send } = pressed();
  const first = send();
  assert.equal(await send(), undefined);
  assert.equal(open.length, 1);
  open[0].resolve("sent");
  assert.equal(await first, "sent");
  void send();
  assert.equal(open.length, 2);
  assert.deepEqual(seen, ["held 0", "idle 0", "held 0"]);
});

test("nothing turns for an answer that comes soon", async () => {
  const { time, seen, open, send } = pressed();
  const first = send();
  time.pass(399);
  open[0].resolve();
  await first;
  time.pass(2000);
  assert.deepEqual(seen, ["held 0", "idle 399"]);
});

test("a slow one turns after 400 ms, on the button pressed, and for 400 ms at least", async () => {
  const { time, seen, open, send } = pressed();
  const first = send("heading");
  time.pass(450);
  open[0].resolve();
  await first;
  assert.equal(await send("start"), undefined, "taken while the first one's button still turns");
  time.pass(400);
  assert.deepEqual(seen, ["held:heading 0", "busy:heading 400", "idle 800"]);
  const second = send("start");
  time.pass(5000);
  open[1].resolve();
  await second;
  time.pass(0);
  assert.equal(seen.at(-1), "idle 5850");
});

test("a failure is the caller's, and the button takes a press again", async () => {
  const { open, press, send } = pressed();
  const first = send();
  open[0].reject(new Error("refused"));
  await assert.rejects(first, /refused/);
  assert.equal(press.phase, "idle");
  const second = send();
  open[1].resolve(2);
  assert.equal(await second, 2);
});

test("what never answers is waited for no longer than said", async () => {
  const time = clock();
  let over = false;
  const wait = atMost(new Promise(() => {}), 5000, time.setTimer).then(() => { over = true; });
  time.pass(4999);
  await settle();
  assert.equal(over, false);
  time.pass(1);
  await wait;
  assert.equal(await atMost(Promise.resolve("read"), 5000, time.setTimer), "read");
});
