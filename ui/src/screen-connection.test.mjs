import assert from "node:assert/strict";
import test from "node:test";
import {
  ATTEMPT_TIMEOUT, FADE_MS, FRAME_WAIT, KEPT_AFTER_WINDOW, LOST_AFTER, QUICK_RETRIES, REOPEN_AFTER, SHOW_WAIT_AFTER, SLOW_RETRY, STABLE_AFTER,
  screenConnection, watchAway,
} from "./screen-connection.mjs";

// A clock the test advances by hand, and the view's side: every attempt the
// machine asks for and every display it hands over.
function setup() {
  const pending = [], attempts = [], shown = [];
  let now = 0, next = 1;
  const timers = {
    setTimeout(run, delay) { pending.push({ id: next, at: now + delay, run }); return next++; },
    clearTimeout(id) { const index = pending.findIndex(entry => entry.id === id); if (index >= 0) pending.splice(index, 1); },
  };
  const advance = (ms) => {
    const end = now + ms;
    for (;;) {
      pending.sort((a, b) => a.at - b.at || a.id - b.id);
      if (!pending.length || pending[0].at > end) break;
      const entry = pending.shift();
      now = entry.at;
      entry.run();
    }
    now = end;
  };
  const screen = screenConnection({ timers, now: () => now, onAttempt: id => attempts.push(id), onChange: value => shown.push(value) });
  const last = () => attempts.at(-1);
  // What the user sees, without the connection underneath.
  const seen = () => shown.map(({ veil, pending, frozen, label, leaving, reopen, retrying }) =>
    JSON.stringify({ veil, pending, frozen, label, leaving, reopen, retrying })).filter((value, index, all) => value !== all[index - 1]);
  // A working screen: connected and drawn.
  const live = () => { screen.connected(last()); screen.framed(last()); };
  return { screen, attempts, shown, seen, advance, last, live, timers: () => pending.length, view: () => screen.state() };
}

test("a screen that connects at once shows no veil", () => {
  const { screen, advance, last, view, attempts } = setup();
  screen.resume();
  assert.equal(attempts.length, 1, "the first attempt starts at once");
  assert.equal(view().veil, "waiting");
  assert.equal(view().pending, true, "the waiting veil is there but not shown");
  advance(SHOW_WAIT_AFTER - 1);
  screen.connected(last());
  assert.equal(view().veil, "");
  assert.equal(view().shown, true);
  advance(SHOW_WAIT_AFTER);
  assert.equal(view().veil, "", "no veil once connected");
});

test("a slow first connection shows the waiting veil until its first frame", () => {
  const { screen, advance, last, view } = setup();
  screen.resume();
  advance(SHOW_WAIT_AFTER);
  assert.deepEqual([view().veil, view().pending], ["waiting", false]);
  screen.connected(last());
  assert.equal(view().veil, "waiting", "the veil stays until the picture is drawn");
  assert.equal(view().shown, false);
  screen.framed(last());
  assert.deepEqual([view().veil, view().leaving, view().shown], ["", "waiting", true]);
  advance(FADE_MS);
  assert.equal(view().leaving, "");
});

test("following another veil, the waiting veil shows at once", () => {
  const { screen, view } = setup();
  screen.resume({ immediate: true });
  assert.deepEqual([view().veil, view().pending, view().phase], ["waiting", false, "connecting"]);
});

test("a connection that never draws is uncovered after FRAME_WAIT", () => {
  const { screen, advance, last, view } = setup();
  screen.resume();
  advance(SHOW_WAIT_AFTER);
  screen.connected(last());
  advance(FRAME_WAIT);
  assert.equal(view().shown, true);
});

test("a blip keeps the last frame under 正在重新连接 and leaves no veil", () => {
  const { screen, advance, last, live, view, attempts } = setup();
  screen.resume();
  live();
  advance(STABLE_AFTER);
  screen.failed(last());
  assert.deepEqual([view().phase, view().frozen, view().label, view().veil], ["frozen", true, true, ""]);
  // Quick retries while the screen may come back.
  advance(QUICK_RETRIES[0]);
  assert.equal(attempts.length, 2);
  screen.failed(last());
  advance(QUICK_RETRIES[1]);
  assert.equal(attempts.length, 3);
  screen.connected(last());
  // The label goes at once; the frame stays until the new picture is drawn.
  assert.deepEqual([view().label, view().frozen, view().veil, view().shown], [false, true, "", false]);
  screen.framed(last());
  assert.deepEqual([view().frozen, view().leaving, view().shown], [false, "frozen", true]);
  advance(FADE_MS);
  assert.equal(view().leaving, "");
  advance(LOST_AFTER);
  assert.equal(view().phase, "live", "a screen that came back is not escalated later");
});

test("a screen away for LOST_AFTER becomes the resting veil; retries change nothing shown", () => {
  const { screen, advance, last, live, view, attempts, seen } = setup();
  screen.resume();
  live();
  advance(STABLE_AFTER);
  screen.failed(last());
  let elapsed = 0;
  // Every attempt fails at once.
  while (view().phase === "frozen") {
    const before = attempts.length;
    advance(50);
    elapsed += 50;
    if (attempts.length > before) screen.failed(last());
  }
  assert.ok(elapsed >= LOST_AFTER - 50 && elapsed <= LOST_AFTER, `lost after ${elapsed} ms`);
  assert.deepEqual([view().veil, view().frozen, view().label, view().reopen], ["resting", false, false, false]);
  const changes = seen().length, before = attempts.length;
  for (let i = 0; i < 4; i++) {
    advance(SLOW_RETRY);
    screen.failed(last());
  }
  assert.equal(attempts.length, before + 4, "a retry every SLOW_RETRY");
  assert.equal(seen().length, changes, "retries leave title and button as they are");
});

test("the button retries at once with a spinner, which stops when the attempt fails", () => {
  const { screen, advance, last, live, view, attempts } = setup();
  screen.resume();
  live();
  advance(STABLE_AFTER);
  screen.failed(last());
  advance(LOST_AFTER);
  assert.equal(view().phase, "lost");
  const before = attempts.length;
  screen.retryNow();
  assert.equal(attempts.length, before + 1);
  assert.equal(view().retrying, true);
  screen.retryNow();
  assert.equal(attempts.length, before + 1, "a second press while it runs starts nothing");
  screen.failed(last());
  assert.deepEqual([view().retrying, view().veil], [false, "resting"]);
});

test("from the veil, a connection settles before the veil fades out", () => {
  const { screen, advance, last, live, view } = setup();
  screen.resume();
  live();
  advance(STABLE_AFTER);
  screen.failed(last());
  advance(LOST_AFTER);
  advance(SLOW_RETRY);
  screen.connected(last());
  screen.framed(last());
  assert.equal(view().veil, "resting", "the veil stays while the connection is young");
  advance(STABLE_AFTER - 1);
  assert.equal(view().veil, "resting");
  advance(1);
  assert.deepEqual([view().veil, view().leaving, view().shown], ["", "resting", true]);
});

test("a connection flapping under the veil never shows its picture", () => {
  const { screen, advance, last, live, view, seen } = setup();
  screen.resume();
  live();
  advance(STABLE_AFTER);
  screen.failed(last());
  advance(LOST_AFTER);
  const changes = seen().length;
  for (let i = 0; i < 3; i++) {
    advance(SLOW_RETRY);
    screen.connected(last());
    screen.framed(last());
    advance(STABLE_AFTER / 2);
    screen.failed(last());
  }
  assert.equal(view().veil, "resting");
  assert.equal(seen().length, changes, "nothing visible changed");
});

test("a connection back from the frozen frame that drops within STABLE_AFTER goes to the veil, once", () => {
  const { screen, advance, last, live, view } = setup();
  screen.resume();
  live();
  advance(STABLE_AFTER);
  screen.failed(last());
  advance(QUICK_RETRIES[0]);
  live();
  advance(STABLE_AFTER / 2);
  screen.failed(last());
  assert.equal(view().veil, "resting");
  // It stays there: the next connection settles under it first.
  advance(SLOW_RETRY);
  screen.connected(last());
  assert.equal(view().veil, "resting");
});

test("a connection that holds ends the outage: the next drop freezes again", () => {
  const { screen, advance, last, live, view } = setup();
  screen.resume();
  live();
  advance(STABLE_AFTER);
  screen.failed(last());
  advance(QUICK_RETRIES[0]);
  live();
  advance(STABLE_AFTER);
  screen.failed(last());
  assert.deepEqual([view().phase, view().label], ["frozen", true]);
});

test("a first connection that keeps failing turns into the veil after LOST_AFTER", () => {
  const { screen, advance, last, view } = setup();
  screen.resume();
  screen.failed(last());
  assert.deepEqual([view().veil, view().pending], ["waiting", true]);
  advance(SHOW_WAIT_AFTER);
  assert.equal(view().veil, "waiting");
  for (let t = 0; t < LOST_AFTER; t += 100) {
    const before = last();
    advance(100);
    if (last() !== before && view().phase !== "lost") screen.failed(last());
  }
  assert.equal(view().veil, "resting");
});

test("an attempt that hangs is given up after ATTEMPT_TIMEOUT", () => {
  const { screen, advance, view, attempts } = setup();
  screen.resume();
  advance(LOST_AFTER);
  assert.equal(view().veil, "waiting", "a slow first attempt is still connecting");
  advance(ATTEMPT_TIMEOUT - LOST_AFTER);
  assert.equal(view().veil, "resting");
  advance(SLOW_RETRY);
  assert.equal(attempts.length, 2);
});

test("away REOPEN_AFTER, the veil also offers to reopen the app", () => {
  const { screen, advance, last, live, view } = setup();
  screen.resume();
  live();
  advance(STABLE_AFTER);
  screen.failed(last());
  for (let t = 0; t < REOPEN_AFTER; t += SLOW_RETRY / 5) {
    const before = last();
    advance(SLOW_RETRY / 5);
    if (last() !== before && view().reopen === false && t + SLOW_RETRY / 5 < REOPEN_AFTER) screen.failed(last());
  }
  assert.deepEqual([view().veil, view().reopen], ["resting", true]);
});

test("late news from a connection given up is ignored", () => {
  const { screen, advance, last, live, view, attempts } = setup();
  screen.resume();
  live();
  advance(STABLE_AFTER);
  const old = last();
  screen.failed(old);
  screen.failed(old);
  assert.equal(attempts.length, 1, "one drop, one retry scheduled");
  advance(QUICK_RETRIES[0]);
  screen.connected(old);
  assert.equal(view().phase, "frozen");
  screen.connected(last());
  assert.equal(view().phase, "live");
});

test("hidden, nothing runs; shown again, it reconnects at once and hidden time does not count", () => {
  const { screen, advance, last, live, view, attempts, timers } = setup();
  screen.resume();
  live();
  advance(STABLE_AFTER);
  screen.pause();
  assert.equal(view().phase, "idle");
  assert.equal(timers(), 0);
  advance(60_000);
  screen.resume();
  assert.equal(attempts.length, 2, "reconnects at once");
  assert.equal(view().pending, true, "a fresh start, no disconnect shown");
  // Frozen when hidden: still frozen after, with its time left.
  live();
  advance(STABLE_AFTER);
  screen.failed(last());
  advance(LOST_AFTER - 1000);
  screen.pause();
  advance(60_000);
  screen.resume();
  assert.equal(view().phase, "frozen");
  screen.failed(last());
  advance(999);
  assert.equal(view().phase, "frozen");
  advance(1);
  assert.equal(view().phase, "lost");
});

test("the workbench's quiet reconnect starts at once without a spinner and leaves a live screen alone", () => {
  const { screen, advance, last, live, view, attempts } = setup();
  screen.resume();
  live();
  screen.retryNow({ quiet: true });
  assert.equal(attempts.length, 1, "a connected screen is left alone");
  advance(STABLE_AFTER);
  screen.failed(last());
  screen.retryNow({ quiet: true });
  assert.equal(attempts.length, 2);
  assert.equal(view().retrying, false);
});

test("disposed, it starts nothing more", () => {
  const { screen, advance, last, attempts, timers } = setup();
  screen.resume();
  screen.failed(last());
  screen.dispose();
  assert.equal(timers(), 0);
  advance(LOST_AFTER);
  assert.equal(attempts.length, 1);
});

test("a GPU output's connection outlives the window by five minutes, each time anew", () => {
  // As useKeptOnHead runs it (remote-screen.jsx): anew whenever the window
  // comes or goes, what waited before is stopped first.
  const pending = [];
  let now = 0, away = false, stop;
  const timers = {
    setTimeout(run, delay) { const entry = { at: now + delay, run }; pending.push(entry); return entry; },
    clearTimeout(entry) { const index = pending.indexOf(entry); if (index >= 0) pending.splice(index, 1); },
  };
  const advance = (ms) => {
    now += ms;
    for (const entry of pending.filter(({ at }) => at <= now)) { pending.splice(pending.indexOf(entry), 1); entry.run(); }
  };
  const windowVisible = (visible) => { stop?.(); stop = watchAway(visible, value => { away = value; }, timers); };

  windowVisible(true);
  windowVisible(false);
  assert.equal(away, false, "the window just went");
  advance(KEPT_AFTER_WINDOW - 1);
  assert.equal(away, false);
  advance(1);
  assert.equal(away, true);
  windowVisible(true);
  assert.equal(away, false, "back at once");
  // Going again and again never adds up.
  for (let time = 0; time < 5; time++) {
    windowVisible(false);
    advance(KEPT_AFTER_WINDOW - 1);
    assert.equal(away, false);
    windowVisible(true);
    advance(1000);
    assert.equal(away, false, "nothing waits while the window shows");
  }
  windowVisible(false);
  advance(KEPT_AFTER_WINDOW);
  assert.equal(away, true);
  windowVisible(true);
  windowVisible(false);
  stop();
  assert.equal(pending.length, 0, "the page closed: nothing waits");
});
