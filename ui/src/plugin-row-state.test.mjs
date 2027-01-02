import assert from "node:assert/strict";
import test from "node:test";
import { pluginUsable } from "./plugin-row-state.mjs";

test("a plugin that cannot be used is grey, whatever the reason", () => {
  for (const tone of ["online", "waiting", ""]) assert.equal(pluginUsable({ tone }), true, tone);
  for (const tone of ["off", "problem"]) assert.equal(pluginUsable({ tone }), false, tone);
  assert.equal(pluginUsable({ tone: "waiting" }, true), false, "has to be set up");
});
