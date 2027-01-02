import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { installDetailsMotion, moveDetails, needsDetailsMotion } from "./details-motion.mjs";

// A <details> as WebKit lays it out: the height is the title's 40 plus the
// content's, which is the length set, 300 when open at rest, or none.
function fake(open) {
  const style = new Map(), timers = new Map(), heights = new WeakMap(), pending = [], log = [];
  const details = {
    open, dataset: {},
    style: { setProperty: (name, value) => { style.set(name, value); if (!("measure" in details.dataset)) log.push(`${details.open ? "open" : "closed"} ${value}`); }, removeProperty: (name) => style.delete(name) },
    getBoundingClientRect: () => ({ height: 40 + (style.has("--details-height") ? parseFloat(style.get("--details-height")) : details.open ? 300 : 0) }),
  };
  let heard = 0;
  const change = (next, options = {}) => {
    details.open = next;
    moveDetails(details, { timers, heights, still: () => false, quiet: (body) => { body(); heard += 1; }, setTimer: (body) => pending.push(body), clearTimer: (id) => { if (id) pending[id - 1] = null; }, ...options });
  };
  return { details, style, log, change, settle: () => pending.forEach((body, at) => { pending[at] = null; body?.(); }), quiet: () => heard };
}

test("opens from nothing to the height of its content", () => {
  const it = fake(false);
  it.change(true);
  assert.deepEqual(it.log, ["open 300px"]);
  assert.deepEqual(it.details.dataset, { moving: "" }, "measuring is over");
  assert.equal(it.quiet(), 0, "nothing was changed to measure it");
  it.settle();
  assert.deepEqual([it.details.dataset, [...it.style]], [{}, []], "at rest it follows its content");
});

test("closes from the height it had", () => {
  const it = fake(true);
  it.change(false);
  assert.deepEqual([it.log, it.details.open, it.quiet()], [["closed 0px"], false, 2], "opened for the measure and closed again, unheard");
  it.settle();
  assert.deepEqual([it.details.dataset, [...it.style]], [{}, []]);
});

test("turns round on its way", () => {
  const it = fake(false);
  it.change(true); it.change(false); it.change(true);
  assert.deepEqual(it.log, ["open 300px", "closed 0px", "open 300px"]);
  assert.equal(it.quiet(), 0, "it is measured only at rest");
  it.settle();
  assert.deepEqual(it.details.dataset, {});
});

test("stays still with reduced motion and for code that scrolls to it", () => {
  for (const [instant, still] of [[false, true], [true, false]]) {
    const it = fake(false);
    if (instant) it.details.dataset.instant = "";
    it.change(true, { still: () => still });
    assert.deepEqual([it.log, "moving" in it.details.dataset], [[], false]);
  }
});

test("Windows, whose web view does it by itself, gets nothing", () => {
  const view = (...has) => (...asked) => has.includes(asked.join(":"));
  assert.equal(needsDetailsMotion(view("interpolate-size:allow-keywords", "selector(::details-content)")), false);
  assert.equal(installDetailsMotion({}, view("interpolate-size:allow-keywords", "selector(::details-content)")), false);
  assert.equal(needsDetailsMotion(view("selector(::details-content)")), true);
  assert.equal(needsDetailsMotion(view()), false, "without the part that moves there is nothing to move");
  const css = readFileSync(new URL("./motion.css", import.meta.url), "utf8");
  const only = css.match(/@supports not \(interpolate-size: allow-keywords\) \{[\s\S]*?\n\}/)[0];
  for (const rule of ["data-moving", "data-measure"]) assert.ok(!css.replace(only, "").includes(`details[${rule}`), `${rule} only where it is needed`);
});
