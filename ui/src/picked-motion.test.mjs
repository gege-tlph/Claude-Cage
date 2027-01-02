import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { faceBefore, installPickedMotion, needsPickedMotion, pickedBefore } from "./picked-motion.mjs";

const button = (values) => ({ getAttribute: (name) => values[name] ?? null });

test("knows the button that was chosen before, however a row marks it", () => {
  const old = button({ "aria-selected": "false", "aria-pressed": "false", class: "row" }), next = button({ "aria-selected": "true", class: "row selected" });
  for (const [attributeName, was] of [["aria-selected", "true"], ["aria-pressed", "true"], ["class", "row selected"]]) {
    const records = [{ target: next, attributeName, oldValue: attributeName === "class" ? "row" : "false" }, { target: old, attributeName, oldValue: was }];
    assert.equal(pickedBefore(records), old, attributeName);
  }
  assert.equal(pickedBefore([{ target: next, attributeName: "class", oldValue: "row unselected" }]), null, "a class that only contains the word");
  assert.equal(pickedBefore([{ target: next, attributeName: "aria-selected", oldValue: null }]), null, "the first choice comes from nowhere");
});

test("the face starts at the old button and keeps its insets", () => {
  const row = { left: 100, top: 50 }, old = { left: 110, top: 55, width: 80 }, next = { left: 200, top: 85, width: 120 };
  assert.deepEqual(faceBefore({ left: 100, top: 35, width: 120 }, old, next, row), { left: 10, top: 5, width: 80 }, "a face as large as the button, on another line");
  assert.deepEqual(faceBefore({ left: 110, top: 75, width: 100 }, { ...old, top: 85 }, next, row), { left: 20, top: 75, width: 60 }, "an underline, inset, on the row's own line");
});

test("Windows gets nothing, and the two engines move alike", () => {
  const view = (...has) => (...asked) => has.includes(asked.join(":"));
  assert.equal(needsPickedMotion(view("interpolate-size:allow-keywords", "anchor-scope:all")), false);
  assert.equal(installPickedMotion({}, view("interpolate-size:allow-keywords", "anchor-scope:all")), false);
  assert.equal(needsPickedMotion(view("anchor-scope:all")), true);
  assert.equal(needsPickedMotion(view()), false, "without anchors each button draws its own face");
  const css = ["motion.css", "style.css"].map((name) => readFileSync(new URL(`./${name}`, import.meta.url), "utf8")).join("\n"), script = readFileSync(new URL("./picked-motion.mjs", import.meta.url), "utf8");
  assert.match(css, /transition: left 200ms var\(--ease-out\), top 200ms var\(--ease-out\), width 200ms var\(--ease-out\);/);
  const ease = css.match(/--ease-out: (cubic-bezier\([^)]*\));/)[1];
  assert.ok(script.includes(`{ duration: 200, easing: "${ease}"`), `as ${ease}`);
});
