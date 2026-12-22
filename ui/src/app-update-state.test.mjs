import assert from "node:assert/strict";
import test from "node:test";
import { releaseOnlyVersion } from "./app-update-state.mjs";

// The states as the App sends them: a failure and a new check keep the version.
const follow = (steps) => {
  let known = "";
  return steps.map(([phase, latestVersion]) => (known = releaseOnlyVersion(known, { phase, latestVersion })));
};

test("a release without an installer here stays one through later checks", () => {
  assert.deepEqual(follow([
    ["idle"], ["checking"], ["manual", "0.3.4"], ["checking", "0.3.4"], ["failed", "0.3.4"], ["checking", "0.3.4"], ["manual", "0.3.5"],
  ]), ["", "", "0.3.4", "0.3.4", "0.3.4", "0.3.4", "0.3.5"]);
});

test("a release that can be installed is an update again, and its failure is one", () => {
  assert.deepEqual(follow([
    ["manual", "0.3.4"], ["checking", "0.3.4"], ["available", "0.3.5"], ["downloading", "0.3.5"], ["failed", "0.3.5"],
  ]), ["0.3.4", "0.3.4", "", "", ""]);
  assert.deepEqual(follow([["available", "0.3.4"], ["failed", "0.3.4"]]), ["", ""]);
  assert.deepEqual(follow([["manual", "0.3.4"], ["current", "0.3.4"], ["failed", "0.3.4"]]), ["0.3.4", "", ""]);
  // Linux reports "manual" without a version when there is nothing newer.
  assert.deepEqual(follow([["manual"], ["failed"]]), ["", ""]);
});
