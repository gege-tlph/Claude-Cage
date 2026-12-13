import assert from "node:assert/strict";
import test from "node:test";
import { placementUnder } from "./place-under.mjs";

// A panel opened from a toolbar button floats under it, its right edge on the
// button's, inside the window.
test("a panel hangs under its button, right edges together", () => {
  const button = { left: 1126, right: 1156, bottom: 75 };
  assert.deepEqual(placementUnder(button, 380, { width: 1280, height: 800 }), { left: 776, top: 81, maxHeight: 711 });
});

test("a panel wider than the room left of its button stays inside the window", () => {
  assert.equal(placementUnder({ left: 1249, right: 1279, bottom: 40 }, 380, { width: 1280, height: 800 }).left, 892);
  assert.equal(placementUnder({ left: 345, right: 375, bottom: 40 }, 380, { width: 375, height: 600 }).left, 8);
});

// A button in the left half of its area (a Desktop's icon, the left half of
// a split) opens its popup rightwards, left edges together, off the sidebar.
test("under a button in the left half, the left edges go together", () => {
  assert.equal(placementUnder({ left: 300, right: 326, bottom: 40 }, 380, { width: 1280, height: 800 }).left, 300);
  // Still inside the window when the panel is wider than the room right of it.
  assert.equal(placementUnder({ left: 600, right: 630, bottom: 40 }, 900, { width: 1280, height: 800 }).left, 372);
});

// The half is the button's area's: right of a 408px sidebar, a button at 665
// is left of the workbench's middle (844) though right of the window's.
test("the half is taken within the area right of the sidebar", () => {
  const region = { left: 408, right: 1280 };
  assert.equal(placementUnder({ left: 665, right: 691, bottom: 40 }, 300, { width: 1280, height: 800 }, region).left, 665);
  assert.equal(placementUnder({ left: 1200, right: 1230, bottom: 40 }, 300, { width: 1280, height: 800 }, region).left, 930);
});
