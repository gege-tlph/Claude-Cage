import test from "node:test";
import assert from "node:assert/strict";
import {
  batchCloseRows,
  isClientProjectPath,
  liveBrowserSnapshot,
  precedesTabChoice,
  mergeBrowserTabs,
  splitTab,
  paneDropSide,
  halfDropSide,
  mergeTabs,
  orderedProjects,
  orderedTabs,
  unplacedOpened,
  persistProjectAppearance,
  projectAppearance,
  projectSaveOpens,
  readProjectAppearances,
  setProjectAppearance,
  sameState,
  shouldShowBrowserError,
  togglePinnedProject,
} from "./workspace-state.mjs";

test("project appearance keeps each project independent, rejects unknown values and resets to default", () => {
  assert.deepEqual(projectAppearance(undefined, "/a"), { color: "", icon: "" });
  assert.deepEqual(projectAppearance({ "/a": "red" }, "/a"), { color: "", icon: "" });
  assert.deepEqual(projectAppearance({ "/a": { color: "url(x)", icon: "../../etc" } }, "/a"), { color: "", icon: "" });
  assert.deepEqual(projectAppearance({}, "toString"), { color: "", icon: "" });
  let saved = setProjectAppearance({}, "/a", { color: "red", icon: "code" });
  saved = setProjectAppearance(saved, "/b", { color: "blue" });
  assert.deepEqual(saved, { "/a": { color: "red", icon: "code" }, "/b": { color: "blue" } });
  assert.deepEqual(projectAppearance(saved, "/b"), { color: "blue", icon: "" });
  assert.deepEqual(setProjectAppearance(saved, "/c", { color: "#fff;display:none", icon: "<img>" }), saved);
  const reset = setProjectAppearance(saved, "/a", {});
  assert.deepEqual(reset, { "/b": { color: "blue" } });
  assert.deepEqual(saved["/a"], { color: "red", icon: "code" }, "input is not mutated");
  assert.deepEqual(setProjectAppearance(null, "__proto__", { color: "red" }), {});
});

test("changes and resets touch only the saved project and preserve older appearance settings", () => {
  const key = "cage-sidebar-project-appearance";
  const original = { "/env": { "/alpha": { icon: "book" }, "/beta": { color: "red" } } };
  const backing = new Map([[key, JSON.stringify(original)]]);
  const storage = {
    get length() { return backing.size; },
    key: i => [...backing.keys()][i],
    getItem: k => backing.get(k) ?? null,
    setItem: (k, v) => backing.set(k, v),
    removeItem: k => backing.delete(k),
  };
  assert.deepEqual(readProjectAppearances(key, storage), original);
  persistProjectAppearance(key, "/env", "/alpha", { color: "blue" }, storage);
  persistProjectAppearance(key, "/env", "/beta", undefined, storage);
  persistProjectAppearance(key, "/other", "/alpha", { icon: "star" }, storage);
  assert.deepEqual(readProjectAppearances(key, storage), {
    "/env": { "/alpha": { color: "blue" } }, "/other": { "/alpha": { icon: "star" } },
  });
  const entryCount = storage.length;
  persistProjectAppearance(key, "/other", "/alpha", undefined, storage);
  assert.equal(storage.length, entryCount - 1);
  assert.deepEqual(readProjectAppearances(key, storage), { "/env": { "/alpha": { color: "blue" } } });
});

test("sameState compares nested JSON values structurally without false negatives", () => {
  assert.equal(sameState(null, null), true);
  assert.equal(sameState(null, {}), false);
  assert.equal(sameState({ a: 1, b: [2, { c: "x" }] }, { b: [2, { c: "x" }], a: 1 }), true);
  assert.equal(sameState({ a: 1, b: [2, { c: "x" }] }, { a: 1, b: [2, { c: "y" }] }), false);
  assert.equal(sameState({ a: 1 }, { a: 1, b: undefined }), false);
  assert.equal(sameState([], {}), false);
});

test("mergeTabs preserves previous array and item references when unchanged", () => {
  const previous = [
    { id: "b1", kind: "web", title: "Home", url: "https://example.com" },
    { id: "terminal:t1", kind: "terminal", title: "Claude", closed: false },
  ];
  const unchanged = mergeTabs(previous, [
    { id: "terminal:t1", kind: "terminal", title: "Claude", closed: false },
    { id: "b1", kind: "web", title: "Home", url: "https://example.com" },
  ]);
  assert.equal(unchanged, previous);

  const updated = mergeTabs(previous, [
    { id: "b1", kind: "web", title: "Home", url: "https://example.com" },
    { id: "terminal:t1", kind: "terminal", title: "Claude 2", closed: false },
    { id: "b2", kind: "web", title: "New", url: "https://example.org" },
  ]);
  assert.notEqual(updated, previous);
  assert.equal(updated[0], previous[0], "unchanged tab keeps previous object identity");
  assert.equal(updated[1].title, "Claude 2");
  assert.equal(updated[2].id, "b2");
});

test("mergeBrowserTabs preserves terminals and avoids replacing unchanged browser tabs", () => {
  const previous = [
    { id: "b1", kind: "web", title: "Docs" },
    { id: "terminal:t1", kind: "terminal", title: "Shell" },
  ];
  const unchanged = mergeBrowserTabs(previous, [{ id: "b1", kind: "web", title: "Docs" }]);
  assert.equal(unchanged, previous);

  const removed = mergeBrowserTabs(previous, []);
  assert.notEqual(removed, previous);
  assert.deepEqual(removed, [previous[1]]);
  assert.equal(removed[0], previous[1]);
});

test("shouldShowBrowserError hides transient browser errors when the browser view is closed", () => {
  const base = {
    browserError: "读取浏览器标签页失败：连接在返回完整结果前中断。",
    browserVisible: true,
    managementPage: "",
    running: true,
    connectionError: "",
  };
  assert.equal(shouldShowBrowserError(base), true);
  assert.equal(shouldShowBrowserError({ ...base, browserVisible: false }), false);
  assert.equal(shouldShowBrowserError({ ...base, managementPage: "plugins" }), false);
  assert.equal(shouldShowBrowserError({ ...base, running: false }), false);
  assert.equal(shouldShowBrowserError({ ...base, connectionError: "连接中断" }), false);
  assert.equal(shouldShowBrowserError({ ...base, browserError: "" }), false);
});

test("orderedProjects places pinned projects first and respects saved order within each group", () => {
  const projects = ["/p/a", "/p/b", "/p/c", "/p/d"];
  assert.deepEqual(orderedProjects(projects, [], ["/p/c"]), ["/p/c", "/p/a", "/p/b", "/p/d"]);
  assert.deepEqual(
    orderedProjects(projects, ["/p/d", "/p/b", "/p/c", "/p/a"], ["/p/a", "/p/c"]),
    ["/p/c", "/p/a", "/p/d", "/p/b"],
  );
  assert.deepEqual(togglePinnedProject(["/p/a"], "/p/b"), ["/p/a", "/p/b"]);
  assert.deepEqual(togglePinnedProject(["/p/a", "/p/b"], "/p/a"), ["/p/b"]);
  assert.equal(isClientProjectPath("/run/client-projects/0123456789abcdef0123456789abcdef"), true);
  assert.equal(isClientProjectPath("/run/cage-client-projects/0123456789abcdef0123456789abcdef"), true);
  assert.equal(isClientProjectPath("/projects/alpha"), false);
});

test("projectSaveOpens skips activation only for a direct sidebar edit", () => {
  assert.equal(projectSaveOpens("edit", "/p/b"), false);
  assert.equal(projectSaveOpens("browse", "/p/b"), true);
  assert.equal(projectSaveOpens("browse", ""), true);
  assert.equal(projectSaveOpens("edit", ""), true);
});

test("a tab goes beside what the screen shows, never a hidden tab", () => {
  // Only the dragged terminal on screen: nothing to put it beside (12-11).
  assert.deepEqual(splitTab({ active: "terminal:1", other: "web:1", side: "right" }, ["terminal:1"], "terminal:1", "left"),
    { active: "terminal:1", other: "web:1", side: "right" });
  assert.deepEqual(splitTab({ active: "terminal:1" }, ["terminal:1"], "terminal:1", "right"), { active: "terminal:1" });
  // The browser on screen: the terminal goes beside it.
  assert.deepEqual(splitTab({ active: "web:1" }, ["web:1"], "terminal:1", "right"),
    { active: "terminal:1", other: "web:1", side: "right" });
  // A split on screen: the side dropped on is replaced, the other stays.
  assert.deepEqual(splitTab({ active: "web:1", other: "terminal:2", side: "left" }, ["web:1", "terminal:2"], "terminal:3", "left"),
    { active: "terminal:3", other: "terminal:2", side: "left" });
});

test("the drop hint keeps its side in the middle and where two edges meet", () => {
  // Plainly near an edge: that edge.
  assert.equal(paneDropSide(0.9, 0.5), "right");
  assert.equal(paneDropSide(0.5, 0.1), "top");
  // The middle changes nothing: the side shown stays; none shown, none.
  assert.equal(paneDropSide(0.5, 0.5, "right"), "right");
  assert.equal(paneDropSide(0.62, 0.38, "left"), "left");
  assert.equal(paneDropSide(0.5, 0.5), null);
  // Where right and top meet, the side shown stays until the other edge is
  // clearly nearer.
  assert.equal(paneDropSide(0.86, 0.13, "right"), "right");
  assert.equal(paneDropSide(0.87, 0.14, "top"), "top");
  assert.equal(paneDropSide(0.95, 0.25, "top"), "right");
  assert.equal(paneDropSide(0.75, 0.05, "right"), "top");
  // Halves: near the line the side shown stays.
  assert.equal(halfDropSide(0.2), "left");
  assert.equal(halfDropSide(0.8), "right");
  assert.equal(halfDropSide(0.53, 0.5, "left"), "left");
  assert.equal(halfDropSide(0.47, 0.5, "right"), "right");
  assert.equal(halfDropSide(0.5, 0.5), null);
  assert.equal(halfDropSide(0.62, 0.5, "left"), "right");
});

test("batch close rows skip pinned tabs and the tab the menu is on", () => {
  const tabs = ["a", "b", "c", "d", "e"].map(id => ({ id }));
  const saved = { a: { pinned: true } };
  const ids = rows => rows.map(([key, label, list]) => [key, label, list.map(tab => tab.id)]);
  assert.deepEqual(ids(batchCloseRows(tabs, tabs[2], saved)), [
    ["others", "关闭其他标签", ["b", "d", "e"]],
    ["before", "关闭左侧标签", ["b"]],
    ["after", "关闭右侧标签", ["d", "e"]],
  ]);
  assert.deepEqual(ids(batchCloseRows(tabs, tabs[1], saved, true)), [
    ["others", "关闭其他标签", ["c", "d", "e"]],
    ["above", "关闭上方标签", []],
    ["below", "关闭下方标签", ["c", "d", "e"]],
  ]);
  assert.deepEqual(ids(batchCloseRows([tabs[0]], tabs[0], saved)).map(([, , list]) => list), [[], [], []]);
});

test("a delayed focus for a closed download popup keeps the selected page and download", () => {
  const tabs = [{ id: "oldest" }, { id: "report" }];
  const downloads = [{ id: "export", state: "saved" }];
  const stale = { active: "popup", focus: true, tabs, downloads };
  assert.deepEqual(liveBrowserSnapshot(stale, "report"), {
    active: "report", focus: false, tabs, downloads,
  });
  assert.equal(liveBrowserSnapshot({ ...stale, tabs: [] }, "report").active, "");
  const next = { ...stale, active: "oldest" };
  assert.equal(liveBrowserSnapshot(next, "report"), next);
});

test("a browser state sent before the last page choice does not bring the earlier page back", () => {
  const tabs = [{ id: "home" }, { id: "neighbour" }];
  const known = new Set(["home", "neighbour"]);
  const choice = { id: "home", until: Infinity };
  const late = { active: "neighbour", focus: false, tabs };
  assert.equal(precedesTabChoice(late, choice, known), true);
  // The poll's answer carries no focus.
  assert.equal(precedesTabChoice({ active: "neighbour", tabs }, choice, known), true);
  // Confirmed, or nothing chosen.
  assert.equal(precedesTabChoice({ ...late, active: "home" }, choice, known), false);
  assert.equal(precedesTabChoice(late, null, known), false);
  // News: a page that asks for focus, one that just opened, the chosen page gone, no page left.
  assert.equal(precedesTabChoice({ ...late, focus: true }, choice, known), false);
  assert.equal(precedesTabChoice({ ...late, active: "popup", tabs: [...tabs, { id: "popup" }] }, choice, known), false);
  assert.equal(precedesTabChoice({ ...late, tabs: [tabs[1]] }, choice, known), false);
  assert.equal(precedesTabChoice({ active: "", focus: false, tabs: [] }, choice, known), false);
  // Answered and never confirmed: the browser's states count again.
  assert.equal(precedesTabChoice(late, { id: "home", until: 1000 }, known, 1000), true);
  assert.equal(precedesTabChoice(late, { id: "home", until: 1000 }, known, 1001), false);
});

test("orderedTabs puts a tab a page opened right after that page and its earlier ones", () => {
  const tab = (id, opener) => ({ id, kind: "web", ...(opener ? { opener } : {}) });
  const ids = (tabs, saved = {}) => orderedTabs(tabs, saved).map((item) => item.id);
  // Without a saved order: after the opener, in the order they opened.
  assert.deepEqual(ids([tab("a"), tab("b"), tab("c"), tab("x", "a"), tab("y", "a")]), ["a", "x", "y", "b", "c"]);
  // With a saved order, the first one already placed there.
  assert.deepEqual(ids([tab("a"), tab("b"), tab("x", "a"), tab("y", "a")], { order: ["b", "a", "x"] }), ["b", "a", "x", "y"]);
  // A tab the opened one opened goes after it.
  assert.deepEqual(ids([tab("a"), tab("b"), tab("x", "a"), tab("z", "x")]), ["a", "x", "z", "b"]);
  // Pinned tabs stay first; one opened from a pinned tab goes after it.
  assert.deepEqual(ids([tab("a"), tab("p"), tab("x", "p")], { p: { pinned: true } }), ["p", "x", "a"]);
  // An opener no longer open, or none: last, as before.
  assert.deepEqual(ids([tab("a"), tab("b"), tab("x", "gone"), tab("n")]), ["a", "b", "x", "n"]);
  assert.equal(unplacedOpened([tab("a"), tab("x", "a")], { order: ["a"] }), true);
  assert.equal(unplacedOpened([tab("a"), tab("x", "a")], { order: ["a", "x"] }), false);
  assert.equal(unplacedOpened([tab("a"), tab("b")], {}), false);
});
