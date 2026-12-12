import assert from "node:assert/strict";
import test from "node:test";
import { placementUnder } from "./place-under.mjs";

// A panel opened from a toolbar button floats under it, its right edge on the
// button's, inside the window (user 12-14).
test("a panel hangs under its button, right edges together", () => {
  const button = { right: 1156, bottom: 75 };
  assert.deepEqual(placementUnder(button, 380, { width: 1280, height: 800 }), { left: 776, top: 81, maxHeight: 711 });
});

test("a panel wider than the room left of its button stays inside the window", () => {
  assert.equal(placementUnder({ right: 200, bottom: 40 }, 380, { width: 1280, height: 800 }).left, 8);
  assert.equal(placementUnder({ right: 1279, bottom: 40 }, 380, { width: 1280, height: 800 }).left, 892);
  assert.equal(placementUnder({ right: 375, bottom: 40 }, 380, { width: 375, height: 600 }).left, 8);
});
