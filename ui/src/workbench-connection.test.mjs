import assert from "node:assert/strict";
import test from "node:test";
import { ANSWER_WITHIN, ASLEEP, LOST_AFTER, RETRY_UNSEEN, SILENT_AFTER, unreachable, workbenchConnection } from "./workbench-connection.mjs";

const settle = async () => { for (let turn = 0; turn < 12; turn++) await Promise.resolve(); };

// A clock moved by hand, and the workbench's side: it reads the status, and
// reads it again 3 s after an answer.
// backend(at) answers the request sent at that time: a value, an error, or
// nothing at all (undefined). after: how long the answer takes.
function setup(backend, { after = 0, watching = true } = {}) {
  const pending = [], shown = [], sent = [], given = [];
  let now = 0, next = 1;
  const timers = {
    setTimeout(run, delay) { pending.push({ id: next, at: now + delay, run }); return next++; },
    clearTimeout(id) { const index = pending.findIndex((entry) => entry.id === id); if (index >= 0) pending.splice(index, 1); },
  };
  const send = (signal) => new Promise((resolve, reject) => {
    const reply = backend(now), slow = reply?.after !== undefined, value = slow ? reply.reply : reply;
    sent.push({ at: now, signal });
    signal.addEventListener("abort", () => reject(signal.reason));
    if (value === undefined) return;
    timers.setTimeout(() => (value instanceof Error ? reject(value) : resolve(value)), slow ? reply.after : after);
  });
  const link = workbenchConnection({ send, watching, timers, now: () => now, onChange: (message) => shown.push([now, message]) });
  const poll = async () => {
    try { const value = await link.read(); given.push([now, value]); }
    catch (error) { given.push([now, error.message]); }
    timers.setTimeout(poll, 3000);
  };
  // The clock moves on by ms, timer by timer.
  const pass = async (ms) => {
    const end = now + ms;
    await settle();
    for (;;) {
      pending.sort((a, b) => a.at - b.at || a.id - b.id);
      if (!pending.length || pending[0].at > end) break;
      const entry = pending.shift();
      now = Math.max(now, entry.at);
      entry.run();
      await settle();
    }
    now = end;
  };
  return { link, shown, sent, given, poll, pass, sleep: (ms) => { now += ms; }, wait: (run, delay) => timers.setTimeout(run, delay), timers: () => pending.length, now: () => now, times: () => sent.map(({ at }) => at) };
}

const gone = Object.assign(new Error("连接已中断"), { unreachable: true });
const answer = (status, message = "HTTP " + status) => Object.assign(new Error(message), { status });
const ok = { ready: true };

test("a request that did not get through is told from an answer", () => {
  assert.equal(unreachable(gone), true);
  // The desktop gateway's answer for a backend that is gone or stuck; the
  // backend's own 502 is about something it could not reach itself.
  assert.equal(unreachable(Object.assign(answer(502), { gateway: true })), true);
  for (const status of [400, 401, 409, 423, 500, 502, 503, 504]) assert.equal(unreachable(answer(status)), false, String(status));
  // An answer cut off on its way, and one that is no JSON.
  assert.equal(unreachable(new Error("无法解析", { cause: new TypeError("network error") })), true);
  assert.equal(unreachable(new Error("无法解析", { cause: new SyntaxError("Unexpected token") })), false);
  assert.equal(unreachable(new TypeError("undefined is not a function")), false);
  assert.equal(unreachable(new DOMException("signal timed out", "TimeoutError")), true);
  assert.equal(unreachable(undefined), false);
});

test("a break shorter than five seconds is never named", async () => {
  for (const error of [gone, answer(502), answer(504)]) {
    const { shown, times, given, poll, pass } = setup((at) => at < 4500 ? error : ok);
    void poll();
    await pass(12000);
    assert.deepEqual(shown, []);
    // Asked again after a second, and at the usual pace once it is back.
    assert.deepEqual(times(), [0, 1000, 2000, 3000, 4000, 5000, 8000, 11000]);
    assert.deepEqual(given[0], [5000, ok]);
  }
});

test("a connection gone for five seconds is named, and is back with the first answer", async () => {
  const { shown, poll, pass } = setup((at) => at < 12000 ? gone : ok);
  void poll();
  await pass(4999);
  assert.deepEqual(shown, []);
  await pass(15000);
  assert.deepEqual(shown, [[5000, gone.message], [12000, ""]]);
});

test("the moment it would be named, one more request decides", async () => {
  // Requests that take a while run out of step with the seconds: the last one
  // before the fifth second failed, and the backend is back since.
  const { shown, times, poll, pass } = setup((at) => at < 4500 ? gone : ok, { after: 120 });
  void poll();
  await pass(5300);
  assert.deepEqual(times(), [0, 1120, 2240, 3360, 4480, 5120]);
  assert.deepEqual(shown, []);
});

test("five seconds are not enough without three failures in a row", async () => {
  // Each request takes 2.4 s to fail: the third one fails at 9.2 s.
  const slow = setup(() => gone, { after: 2400 });
  void slow.poll();
  await slow.pass(9199);
  assert.deepEqual(slow.shown, []);
  await slow.pass(1);
  assert.deepEqual(slow.shown, [[9200, gone.message]]);
  // An answer between two failures starts the count over.
  const mended = setup((at) => at === 2000 || at === 9000 ? ok : gone);
  void mended.poll();
  await mended.pass(9000);
  assert.deepEqual(mended.shown, []);
});

test("an answer that says the backend failed, or refuses, is named at once", async () => {
  for (const status of [500, 423, 401]) {
    const { shown, given, poll, pass } = setup((at) => at ? ok : answer(status));
    void poll();
    await pass(3000);
    assert.deepEqual(shown, [[0, "HTTP " + status], [3000, ""]]);
    assert.deepEqual(given, [[0, "HTTP " + status], [3000, ok]]);
  }
});

test("a request without an answer counts as a failure after five seconds, and its answer still counts", async () => {
  const { shown, sent, times, given, poll, pass } = setup((at) => at ? undefined : { after: 7000, reply: ok });
  void poll();
  await pass(ANSWER_WITHIN);
  assert.equal(sent[0].signal.aborted, false, "the request was taken back");
  // Asked again a second later; the first request's answer ends the break.
  await pass(2000);
  assert.deepEqual(times(), [0, 6000]);
  assert.deepEqual(given, [[7000, ok]]);
  assert.equal(sent[1].signal.aborted, true, "a request nobody needs any more was left open");
  // One that comes before the next request does as well.
  const soon = setup((at) => at ? undefined : { after: 5500, reply: ok });
  void soon.poll();
  await soon.pass(5500);
  assert.deepEqual([soon.given, soon.times()], [[[5500, ok]], [0]]);
  assert.deepEqual([...shown, ...soon.shown], []);
});

test("ten seconds without any answer are named, counted from the request", async () => {
  const { shown, sent, poll, pass } = setup((at) => at < 30000 ? undefined : ok);
  void poll();
  await pass(SILENT_AFTER - 1);
  assert.deepEqual(shown, []);
  await pass(1);
  assert.equal(shown.length, 1);
  assert.match(shown[0][1], /等待后台响应超时/);
  // The oldest request is kept, and one beside it at most.
  await pass(19000);
  assert.equal(sent[0].signal.aborted, false);
  assert.equal(sent.filter(({ signal }) => !signal.aborted).length, 2);
  await pass(5000);
  assert.deepEqual(shown[1], [30000, ""]);
  assert.ok(sent.slice(0, -2).every(({ signal }) => signal.aborted), "requests were left open");
});

test("a backend that takes eleven seconds each time is named once, not at every read", async () => {
  const { shown, given, poll, pass } = setup(() => ok, { after: 11000 });
  void poll();
  await pass(120000);
  assert.deepEqual(shown.map(([at, message]) => [at, Boolean(message)]), [[10000, true], [11000, false]]);
  assert.deepEqual(given.slice(0, 3).map(([at]) => at), [11000, 25000, 39000]);
});

test("a slow answer gives the next ones twice its time, sixty seconds at most, until one is quick", async () => {
  // took: how long the answers take, one after the other; the last one stays.
  const slow = async (took, silentFrom = Infinity) => {
    let reads = 0;
    const fixture = setup((at) => at >= silentFrom ? undefined : { after: took[Math.min(reads, took.length - 1)], reply: ok });
    const said = async (ms) => { const before = fixture.shown.length; await fixture.pass(ms); return fixture.shown.slice(before).filter(([, message]) => message).map(([at]) => at); };
    const counted = async () => { for (;;) { await fixture.link.read(); reads++; await new Promise((resolve) => fixture.wait(resolve, 3000)); } };
    void counted();
    return { ...fixture, said };
  };
  // Seven seconds are late, though in time: the next read has fourteen.
  const late = await slow([7000, 13000, 13000]);
  assert.deepEqual(await late.said(60000), []);
  // Forty seconds: the next one has sixty, not eighty.
  const long = await slow([40000, 70000]);
  assert.deepEqual(await long.said(43000 + 69000), [10000, 43000 + 60000]);
  // Quick once, and it is ten seconds again.
  const mended = await slow([11000, 200, 11000]);
  assert.deepEqual(await mended.said(11000 + 3000 + 200 + 3000 + 10500), [10000, 27200]);
  // A backend that answers no more is named, after the time it was given.
  const gone = await slow([11000], 14000);
  assert.deepEqual(await gone.said(60000), [10000, 14000 + 22000]);
});

test("a request that did not get through is named after five seconds also behind a slow backend", async () => {
  const { shown, poll, pass } = setup((at) => at < 14000 ? { after: 11000, reply: ok } : gone);
  void poll();
  await pass(14000 + LOST_AFTER);
  assert.deepEqual(shown.map(([at, message]) => [at, Boolean(message)]), [[10000, true], [11000, false], [19000, true]]);
});

test("nothing is counted while the window is not seen, and the time starts over", async () => {
  const { link, shown, times, poll, pass } = setup((at) => at < 60000 ? gone : ok);
  void poll();
  await pass(3000);
  link.watch(false);
  await pass(20000);
  assert.deepEqual(shown, []);
  assert.deepEqual(times().slice(-3), [3000, 4000, 4000 + RETRY_UNSEEN]);
  link.watch(true);
  await settle();
  assert.equal(times().at(-1), 23000, "the window's return did not ask at once");
  await pass(LOST_AFTER - 1);
  assert.deepEqual(shown, []);
  await pass(1);
  assert.deepEqual(shown, [[28000, gone.message]]);
  // Named, it stays so until an answer comes, seen or not.
  link.watch(false);
  link.watch(true);
  await pass(1000);
  assert.equal(shown.length, 1);
});

test("a window that comes back during a silent request asks again, with the time over again", async () => {
  const { link, shown, times, poll, pass } = setup(() => undefined, { watching: false });
  void poll();
  await pass(12000);
  link.watch(true);
  await settle();
  assert.equal(times().at(-1), 12000);
  await pass(30000);
  assert.deepEqual(shown.map(([at]) => at), [22000], "the time before the window came back was counted");
  // A request held back until then does not make the backend a slow one.
  const held = setup((at) => at === 0 ? { after: 12000, reply: ok } : undefined, { watching: false });
  void held.poll();
  await held.pass(11900);
  held.link.watch(true);
  await held.pass(30000);
  assert.deepEqual(held.shown.map(([at]) => at), [15000 + SILENT_AFTER]);
});

test("a sleep of the computer is no break", async () => {
  // Asleep with a request on its way, which the sleep cuts off, or during a
  // break; the network takes four seconds after the wake.
  for (const cut of [100, 2500]) {
    const { shown, times, poll, pass, sleep, now } = setup((at) => at > 3600000 + 4000 ? ok : at === 0 ? { after: 200, reply: gone } : gone);
    void poll();
    await pass(cut);
    sleep(3600000);
    const woke = now();
    await pass(4500);
    assert.deepEqual(shown, [], `asleep ${cut} ms after the first request`);
    assert.ok(times().includes(woke), "the wake did not ask at once");
    await pass(5000);
    assert.deepEqual(shown, []);
  }
  // Nor does the answer that comes after it say that the backend is slow.
  const answered = setup((at) => at === 0 ? { after: 200, reply: ok } : undefined);
  void answered.poll();
  await answered.pass(100);
  answered.sleep(3600000);
  const again = answered.now() + 3000;
  await answered.pass(30000);
  assert.deepEqual(answered.shown.map(([at]) => at), [again + SILENT_AFTER]);
  // A busy computer whose timers come a little late is not asleep.
  const late = setup(() => gone);
  void late.poll();
  await late.pass(4500);
  late.sleep(ASLEEP - 1500);
  await late.pass(1000);
  assert.equal(late.shown.length, 1);
});

test("who waits to ask again hears of an answer from now on, or of the loss", async () => {
  // back() gives [when, what]; null while it waits.
  const waits = (fixture, signal) => {
    const heard = { value: null };
    fixture.link.back(signal).then((value) => { heard.value = [fixture.now(), value]; }, (error) => { heard.value = [fixture.now(), error.name]; });
    return heard;
  };
  const short = setup((at) => at < 2500 ? gone : ok);
  void short.poll();
  await short.pass(100);
  const over = waits(short);
  await short.pass(4000);
  assert.deepEqual(over.value, [3000, true]);
  // Without a read of the status under way it asks by itself; an answer to a
  // request sent before does not count.
  const own = setup((at) => at === 0 ? { after: 300, reply: ok } : at < 1500 ? gone : ok);
  void own.poll();
  await own.pass(100);
  const later = waits(own);
  await own.pass(250);
  assert.equal(later.value, null);
  await own.pass(3000);
  assert.deepEqual([later.value, own.times().slice(0, 4)], [[2300, true], [0, 300, 1300, 2300]]);
  // Lost, and once lost at once.
  const lost = setup(() => gone);
  void lost.poll();
  await lost.pass(100);
  const vain = waits(lost), called = new AbortController(), off = waits(lost, called.signal);
  called.abort();
  await lost.pass(4000);
  assert.deepEqual([vain.value, off.value], [null, [100, "AbortError"]]);
  await lost.pass(1000);
  assert.deepEqual(vain.value, [5000, false]);
  const late = waits(lost);
  await settle();
  assert.deepEqual(late.value?.[1], false);
});

test("an answer leaves no timer behind but the next read's", async () => {
  const { poll, pass, timers, link } = setup(() => ok);
  void poll();
  await pass(10);
  assert.equal(timers(), 1);
  link.dispose();
  const broken = setup(() => undefined);
  void broken.poll();
  await broken.pass(6500);
  broken.link.dispose();
  assert.equal(broken.timers(), 0);
  assert.ok(broken.sent.every(({ signal }) => signal.aborted));
});
