import test from "node:test";
import assert from "node:assert/strict";
import { speedLabel } from "./speed-label.mjs";

const K = 1024, M = K ** 2, G = K ** 3;

test("a rate has three digits at most and its unit", () => {
  for (const [value, text] of [
    [null, "—"], [0, "0 B/s"], [62.4, "62 B/s"], [999, "999 B/s"],
    [999.6, "1.0 K/s"], [1300, "1.3 K/s"], [99.94 * K, "99.9 K/s"], [99.96 * K, "100 K/s"], [356.7 * K, "357 K/s"],
    [999.4 * K, "999 K/s"], [1023.9 * K, "1.0 M/s"], [12.4 * M, "12.4 M/s"], [999.6 * M, "1.0 G/s"], [2.5 * G, "2.5 G/s"],
  ]) assert.equal(speedLabel(value), text, String(value));
});
