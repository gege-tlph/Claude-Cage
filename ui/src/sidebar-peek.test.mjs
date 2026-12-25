import assert from "node:assert/strict";
import test from "node:test";
import { CLOSE_AFTER, HOLD, OPEN_AFTER, createPeek } from "./sidebar-peek.mjs";
import { keepAttention, markAttention, shownMark, strongestAttention } from "./session-attention.mjs";

function clocked(options = {}) {
  let now = 0, id = 0;
  const waiting = new Map(), changes = [];
  const timers = { setTimeout: (f, delay) => { waiting.set(++id, { at: now + delay, f }); return id; }, clearTimeout: (key) => waiting.delete(key) };
  const pass = (ms) => {
    const end = now + ms;
    for (;;) {
      const due = [...waiting].filter(([, t]) => t.at <= end).sort((a, b) => a[1].at - b[1].at)[0];
      if (!due) break;
      waiting.delete(due[0]); now = due[1].at; due[1].f();
    }
    now = end;
  };
  return { peek: createPeek({ onChange: (open) => changes.push([now, open]), timers, ...options }), pass, changes };
}

test("the sidebar floats once the pointer has rested on its button", () => {
  let warned = 0;
  const { peek, pass, changes } = clocked({ warn: () => warned++ });
  peek.button(true); pass(OPEN_AFTER - 50); peek.button(false); pass(1000);
  assert.deepEqual(changes, [], "a pointer passing by opened it");
  peek.button(true); peek.button(true); pass(OPEN_AFTER);
  assert.equal(changes.length, 1);
  assert.equal(warned, 2, "once for each visit to the button");
});

test("it goes after the pointer has left, and not on the way from the button into it", () => {
  const { peek, pass, changes } = clocked();
  peek.button(true); pass(OPEN_AFTER); peek.button(false);
  peek.over(false); pass(CLOSE_AFTER - 20); peek.over(true); pass(1000);
  assert.deepEqual(changes.map(([, open]) => open), [true]);
  // The moves outside do not push the closing back.
  peek.over(false); pass(60); peek.over(false); pass(CLOSE_AFTER - 60);
  assert.deepEqual(changes.map(([, open]) => open), [true, false]);
});

test("a menu opened from it keeps it until the menu is gone", () => {
  let menu = true;
  const { peek, pass, changes } = clocked({ held: () => menu });
  peek.button(true); pass(OPEN_AFTER); peek.over(false); pass(CLOSE_AFTER + 4 * HOLD);
  assert.equal(changes.length, 1);
  menu = false; pass(HOLD);
  assert.deepEqual(changes.map(([, open]) => open), [true, false]);
});

test("expanding or opening settings closes it at once", () => {
  const { peek, pass, changes } = clocked({ held: () => true });
  peek.button(true); peek.close(); pass(1000);
  assert.deepEqual(changes, []);
  peek.button(true); pass(OPEN_AFTER); peek.close();
  assert.deepEqual(changes.map(([, open]) => open), [true, false]);
});

test("the pointer that hid the sidebar does not float it out again until it has left the button", () => {
  const { peek, pass, changes } = clocked();
  peek.rest(true); peek.button(true); pass(1000);
  assert.deepEqual(changes, []);
  peek.button(false); peek.button(true); pass(OPEN_AFTER);
  assert.deepEqual(changes.map(([, open]) => open), [true]);
  // Away from the button without an event of its own: the button moved.
  peek.close(); peek.rest(true); peek.rest(false); peek.button(true); pass(OPEN_AFTER);
  assert.deepEqual(changes.map(([, open]) => open), [true, false, true]);
});

test("a session is marked until it is looked at or its terminal is gone", () => {
  let marks = markAttention({}, { tab_id: "a", kind: "turn_completed" });
  marks = markAttention(marks, { tab_id: "b", kind: "approval_requested" });
  assert.equal(markAttention(marks, {}), marks);
  assert.deepEqual(marks, { a: "done", b: "approval" });
  assert.equal(strongestAttention(marks), "approval");
  assert.equal(strongestAttention(marks, ["a", "c"]), "done");
  assert.equal(strongestAttention({}), "");
  assert.equal(keepAttention(marks, [], ["a", "b"]), marks);
  assert.deepEqual(keepAttention(marks, ["b"], ["a", "b"]), { a: "done" });
  assert.deepEqual(keepAttention(marks, [], ["b"]), { b: "approval" });
});

test("a question nobody answered in time stays marked after the session has finished", () => {
  let marks = markAttention({ b: "approval" }, { tab_id: "a", kind: "approval_expired" });
  marks = markAttention(marks, { tab_id: "a", kind: "turn_completed" });
  marks = markAttention(marks, { tab_id: "b", kind: "turn_completed" });
  // One answered in its terminal or on the phone ends with the reply.
  assert.deepEqual([shownMark(marks.a), shownMark(marks.b)], ["approval", "done"]);
  assert.equal(strongestAttention(marks), "approval");
  marks = keepAttention(marks, ["a"], ["a", "b"]);
  assert.equal(strongestAttention(markAttention(marks, { tab_id: "a", kind: "turn_completed" }), ["a"]), "done");
});
