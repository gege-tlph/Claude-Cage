// Rows that change places, come or go slide there instead of jumping, and
// what follows the list moves along with its height.
import { useLayoutEffect, useRef } from "react";
import { reducedMotion } from "./status-phase.mjs";

const TIMING = { duration: 200, easing: "cubic-bezier(0.22, 1, 0.36, 1)" };
// A long list changes at once: only a part of it is on screen.
const MOST_ROWS = 60;

// rowMoves compares two layouts, each { name: [x, y] }: how far each row of the
// new one was from where it is now (moved), and which rows are new (added).
export function rowMoves(before, after) {
  const moved = {}, added = [];
  for (const [name, [x, y]] of Object.entries(after)) {
    if (!Object.hasOwn(before, name)) { added.push(name); continue; }
    const dx = before[name][0] - x, dy = before[name][1] - y;
    if (Math.abs(dx) >= 1 || Math.abs(dy) >= 1) moved[name] = [dx, dy];
  }
  return { moved, added };
}

// uniqueNames tells rows of the same name apart (two hops still to choose).
export function uniqueNames(names) {
  const seen = new Map();
  return names.map((name) => {
    const count = seen.get(name) || 0;
    seen.set(name, count + 1);
    return count ? `${name}#${count}` : `${name}`;
  });
}

// Where the rows are on screen now, against their list: a row still sliding
// counts from the place it has reached.
function placesOf(node, rows, names) {
  const base = node.getBoundingClientRect();
  return Object.fromEntries(rows.slice(0, names.length).map((row, index) => {
    const box = row.getBoundingClientRect();
    return [names[index], [box.left - base.left, box.top - base.top]];
  }));
}

function playHeight(node, from) {
  const to = node.offsetHeight;
  if (Math.abs(from - to) < 1 || typeof node.animate !== "function") return null;
  // While the box is taller than its rows, a grid would stretch them.
  const rows = /grid|flex/.test(getComputedStyle(node).display) ? { alignContent: "start" } : {};
  const step = (height) => ({ height: `${height}px`, maxHeight: "none", overflow: "clip", ...rows });
  return node.animate([step(from), step(to)], TIMING);
}

// useHeightMotion lets a box grow or shrink to its new height when key
// changes; at any other time it follows its content at once.
export function useHeightMotion(ref, key) {
  const shown = useRef(key), from = useRef(null), playing = useRef(null);
  // Read while the page still shows the old content.
  if (shown.current !== key && ref.current) from.current = { node: ref.current, height: ref.current.offsetHeight };
  useLayoutEffect(() => {
    const before = from.current;
    from.current = null;
    shown.current = key;
    if (!before || before.node !== ref.current || reducedMotion()) return;
    playing.current?.cancel();
    playing.current = playHeight(before.node, before.height);
  }, [key]);
}

// useListMotion takes the list's element and the names of its rows, in order.
// rows picks them where the element has other children too; extra is anything
// else that changes a row's height; height false leaves the list's own height
// alone (a list that scrolls); reorderOnly leaves rows that come or go to the
// caller; when still changes (a search, a filter) the rows just show.
export function useListMotion(ref, names, { rows = (node) => [...node.children], extra = "", height = true, reorderOnly = false, still = "" } = {}) {
  const keys = uniqueNames(names), signature = JSON.stringify([keys, extra]);
  const shown = useRef({ keys, signature, still }), from = useRef(null), playing = useRef([]);
  // Read while the page still shows the old rows.
  if (shown.current.signature !== signature && ref.current && Math.max(keys.length, shown.current.keys.length) <= MOST_ROWS) {
    from.current = { node: ref.current, height: ref.current.offsetHeight, places: placesOf(ref.current, rows(ref.current), shown.current.keys) };
  }
  useLayoutEffect(() => {
    const before = from.current, was = shown.current, node = ref.current;
    from.current = null;
    shown.current = { keys, signature, still };
    if (!before || before.node !== node || was.still !== still || !was.keys.length || reducedMotion()) return;
    if (reorderOnly && [...was.keys].sort().join("\n") !== [...keys].sort().join("\n")) return;
    for (const animation of playing.current) animation?.cancel();
    const elements = rows(node), { moved, added } = rowMoves(before.places, placesOf(node, elements, keys));
    playing.current = [height ? playHeight(node, before.height) : null];
    elements.slice(0, keys.length).forEach((row, index) => {
      if (typeof row.animate !== "function") return;
      const offset = moved[keys[index]];
      if (offset) playing.current.push(row.animate([{ transform: `translate(${offset[0]}px, ${offset[1]}px)` }, { transform: "none" }], TIMING));
      // In a list no longer than it was, a new name took another one's place.
      else if (keys.length > was.keys.length && added.includes(keys[index])) playing.current.push(row.animate([{ opacity: 0 }, { opacity: 1 }], TIMING));
    });
  }, [signature, still]);
}
