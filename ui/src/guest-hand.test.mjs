import assert from "node:assert/strict";
import test from "node:test";
import { copiedByHand, handOnScreen, HAND_MS } from "./guest-hand.mjs";

test("a copy is the user's only soon after their hand was on the screen", () => {
  assert.equal(copiedByHand(0), false, "nobody did anything yet");
  handOnScreen(1000);
  assert.equal(copiedByHand(1000), true);
  assert.equal(copiedByHand(1000 + HAND_MS - 1), true);
  assert.equal(copiedByHand(1000 + HAND_MS), false);
  handOnScreen(9000);
  assert.equal(copiedByHand(9200), true);
});
