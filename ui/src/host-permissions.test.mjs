import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { missingSystemPermissions, neededSystemPermissions, needsNewStart } from "./host-permissions.mjs";

const plugin = (permissions, more = {}) => ({ enabled: true, kind: "host", permissions, ...more });

test("only plugins on this Mac that see the screen or use the input need macOS", () => {
  assert.deepEqual(neededSystemPermissions(plugin(["screen", "files", "input"]), "darwin"), ["input", "screen"], "Accessibility first, as the guide goes");
  assert.deepEqual(neededSystemPermissions(plugin(["screen"]), "darwin"), ["screen"]);
  assert.deepEqual(neededSystemPermissions(plugin(["files", "commands", "network"]), "darwin"), []);
  for (const platform of ["windows", "linux", undefined]) assert.deepEqual(neededSystemPermissions(plugin(["screen", "input"]), platform), []);
  assert.deepEqual(neededSystemPermissions(plugin(["screen"], { kind: "guest" }), "darwin"), [], "inside the environment");
  assert.deepEqual(neededSystemPermissions(plugin(["screen"], { enabled: false }), "darwin"), [], "turned off");
  assert.deepEqual(neededSystemPermissions(undefined, "darwin"), [], "not installed");
});

test("an unknown answer asks for nothing", () => {
  const needed = ["input", "screen"];
  assert.deepEqual(missingSystemPermissions(needed, null), []);
  assert.deepEqual(missingSystemPermissions(needed, {}), []);
  assert.deepEqual(missingSystemPermissions(needed, { input: true, screen: false }), ["screen"]);
  assert.deepEqual(missingSystemPermissions(needed, { input: false, screen: false }), needed);
  assert.deepEqual(missingSystemPermissions(needed, { input: true, screen: true }), []);
});

test("a running plugin starts again once it may use the input", () => {
  assert.equal(needsNewStart({ input: false, screen: false }, { input: true, screen: false }), true);
  for (const [before, now] of [[null, { input: true }], [{ input: true }, { input: true }], [{ input: true }, { input: false }], [{ input: false, screen: false }, { input: false, screen: true }], [{ input: false }, null]])
    assert.equal(needsNewStart(before, now), false, JSON.stringify([before, now]));
});

test("the shell knows the same names and order", () => {
  const shell = readFileSync(new URL("../../desktop/PermissionGuide.swift", import.meta.url), "utf8");
  assert.match(shell, /enum CagePermission: String, CaseIterable \{[^}]*?case input, screen\n/);
  const bridge = readFileSync(new URL("../../desktop/Cage.swift", import.meta.url), "utf8");
  assert.match(bridge, /case "hostPermissions":[\s\S]*?case "status":[\s\S]*?case "guide":[\s\S]*?case "return":/);
  assert.match(bridge, /CustomEvent\('cage-host-permissions'/);
});
