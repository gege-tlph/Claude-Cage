import assert from "node:assert/strict";
import test from "node:test";
import { composingKey } from "./ime-key.mjs";

test("keys of an input method composition are recognised", () => {
  assert.equal(composingKey({ key: "Enter", isComposing: true, keyCode: 13 }), true);
  assert.equal(composingKey({ key: "Process", isComposing: false, keyCode: 229 }), true);
  assert.equal(composingKey({ key: "Enter", isComposing: false, keyCode: 13 }), false);
  assert.equal(composingKey({ key: "Escape" }), false);
  assert.equal(composingKey(undefined), false);
});
