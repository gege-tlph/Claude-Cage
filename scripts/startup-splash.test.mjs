import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

// The Mac and Windows windows draw the same page while the backend starts,
// and the workbench's splash (ui/src/startup-splash.jsx) continues either.
const read = path => readFileSync(new URL(`../${path}`, import.meta.url), "utf8");
const page = (path, start) => {
  const source = read(path);
  const from = source.indexOf(start);
  assert.ok(from >= 0, `${path}: the page starts with ${start}`);
  const text = source.slice(from + start.length, source.indexOf('"""', from + start.length));
  return text.split("\n").map(line => line.trim()).filter(Boolean);
};

test("the Mac window starts with the same page as the Windows window", () => {
  const mac = page("desktop/StartupSplash.swift", 'static let template = """');
  assert.ok(mac.length > 40, `${mac.length} lines`);
  assert.deepEqual(mac, page("desktop/windows/StartupSplash.cs", 'const string Template = """'));
});

test("both hand the page over with the fields the workbench reads", () => {
  const fields = ["background", "dark", "shown"];
  const reader = read("ui/src/startup-splash.jsx");
  const mac = read("desktop/StartupSplash.swift").match(/window\.cageStartupSplash = Object\.freeze\((.*)\);"/)?.[1] ?? "";
  const windows = read("desktop/windows/StartupSplash.cs").match(/JsonSerializer\.Serialize\(new \{(.*?)\}\)/)?.[1] ?? "";
  for (const field of fields) {
    assert.match(reader, new RegExp(`handoff\\.${field}\\b`));
    assert.match(mac, new RegExp(`\\b${field}:`));
    assert.match(windows, new RegExp(`\\b${field}\\b`));
  }
});
