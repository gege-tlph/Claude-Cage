import { test } from "node:test";
import assert from "node:assert/strict";
import { rowMoves, uniqueNames } from "./list-motion.mjs";

test("rowMoves: rows that swap slide from where they were", () => {
  assert.deepEqual(rowMoves({ a: [0, 0], b: [0, 44], c: [0, 88] }, { b: [0, 0], a: [0, 44], c: [0, 88] }),
    { moved: { b: [0, 44], a: [0, -44] }, added: [] });
});

test("rowMoves: a new row is added, the ones below it move, a removed one is not named", () => {
  assert.deepEqual(rowMoves({ a: [0, 0], b: [0, 44], gone: [0, 88] }, { a: [0, 0], fresh: [0, 44], b: [0, 88] }),
    { moved: { b: [0, -44] }, added: ["fresh"] });
});

test("rowMoves: cards in two columns move sideways too; less than a pixel is no move", () => {
  assert.deepEqual(rowMoves({ a: [0, 0], b: [300, 0] }, { a: [0.4, 0], b: [0, 0] }), { moved: { b: [300, 0] }, added: [] });
});

test("uniqueNames: rows of the same name stay apart, in order", () => {
  assert.deepEqual(uniqueNames(["", "exit", "", ""]), ["", "exit", "#1", "#2"]);
});
