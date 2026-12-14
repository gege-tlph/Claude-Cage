import assert from "node:assert/strict";
import test from "node:test";
import { accentOf } from "./icon-accent.mjs";

const pixels = (...list) => Uint8ClampedArray.from(list.flat());

test("the colour of the coloured pixels, not of the grey or clear ones", () => {
  assert.equal(accentOf(pixels([40, 80, 240, 255], [255, 255, 255, 255], [128, 128, 128, 255], [255, 0, 0, 0])), "#2850f0");
});

test("a picture without colour has none", () => {
  assert.equal(accentOf(pixels([255, 255, 255, 255], [20, 20, 20, 255])), "");
  assert.equal(accentOf(new Uint8ClampedArray()), "");
});
