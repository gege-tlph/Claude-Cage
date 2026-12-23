import assert from "node:assert/strict";
import test from "node:test";
import { remainingTerminals, succeedLayout, terminalSuccessors, withTerminal } from "./terminal-succession.mjs";

const page = { id: "page-1", kind: "web" };
const terminal = (id, session = "", more = {}) => ({ id: "terminal:" + id, sessionId: id, kind: "terminal", ...(session && { cli_session_id: session }), ...more });

test("a session's new terminal succeeds the one the list lost", () => {
  const before = [page, terminal("a", "s1", { closed: true }), terminal("b", "s2"), terminal("c")];
  // Lost, with nothing for its session yet.
  assert.equal(terminalSuccessors(before, [page, terminal("b", "s2"), terminal("c")]).size, 0);
  assert.deepEqual([...terminalSuccessors(before, [terminal("b", "s2"), terminal("n", "s1")])], [["terminal:a", "terminal:n"]]);
  // Both listed: the ended one has not gone.
  assert.equal(terminalSuccessors(before, [...before, terminal("n", "s1")]).size, 0);
  // One that runs is chosen over another that ended; a plain terminal has none.
  assert.deepEqual([...terminalSuccessors([terminal("a", "s1"), terminal("c")], [terminal("m", "s1", { closed: true }), terminal("n", "s1"), terminal("d")])],
    [["terminal:a", "terminal:n"]]);
});

test("a kept terminal remains, ended, until the list has it or its successor", () => {
  const live = terminal("a", "s1", { claude_running: true, host_input: true }), ended = terminal("b", "", { closed: true });
  const kept = new Map([["terminal:a", 1], ["terminal:b", 2]]);
  const rest = remainingTerminals([page, live, ended, terminal("c")], [], kept);
  assert.deepEqual(rest.map((tab) => [tab.id, tab.closed]), [["terminal:a", true], ["terminal:b", true]]);
  assert.equal(rest[0].claude_running || rest[0].host_input, false);
  assert.equal(rest[1], ended, "the same tab, for nothing to render again");
  assert.deepEqual(remainingTerminals([live, ended], [live], kept).map((tab) => tab.id), ["terminal:b"]);
  assert.deepEqual(remainingTerminals([live, ended], [], kept, new Map([["terminal:a", "terminal:n"]])).map((tab) => tab.id), ["terminal:b"]);
});

test("a new terminal comes where its session's was, else at the end", () => {
  const tabs = [terminal("a", "s1"), page, terminal("b")];
  const ids = (list) => list.map((tab) => tab.id);
  assert.deepEqual(ids(withTerminal(tabs, terminal("n", "s1"))), ["terminal:n", "page-1", "terminal:b"]);
  assert.deepEqual(ids(withTerminal(tabs, terminal("n"))), ["terminal:a", "page-1", "terminal:b", "terminal:n"]);
  // Listed already, beside the one it replaces: one of them is left.
  assert.deepEqual(ids(withTerminal([...tabs, terminal("n", "s1")], terminal("n", "s1"))), ["terminal:n", "page-1", "terminal:b"]);
  assert.equal(withTerminal(tabs, { ...terminal("b"), title: "new" })[2].title, "new");
});

test("a successor has the same half of the screen", () => {
  const successors = new Map([["a", "b"], ["b", "c"]]);
  assert.deepEqual(succeedLayout({ active: "a", other: "page", side: "left" }, successors), { active: "c", other: "page", side: "left" });
  assert.deepEqual(succeedLayout({ active: "page", other: "a", side: "left" }, successors), { active: "page", other: "c", side: "left" });
  const layout = { active: "page" };
  assert.equal(succeedLayout(layout, successors), layout);
  assert.deepEqual(succeedLayout({ active: "a", other: "c", side: "left" }, successors), { active: "c" });
});
