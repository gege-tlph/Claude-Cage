import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import test from "node:test";
import { isInert, usableDialogs } from "./inert.mjs";

// A dialog drawn in the layers named: closest() answers for those only.
const dialog = (name, ...layers) => ({ name, closest: (selector) => layers.includes(selector) || null });
const page = (...nodes) => ({ querySelectorAll: () => nodes });
const names = (...nodes) => usableDialogs('[role="dialog"]', page(...nodes)).map((node) => node.name);

test("what lies in an inert part of the page is known by any ancestor", () => {
  assert.equal(isInert(dialog("form", "[inert]")), true);
  assert.equal(isInert(dialog("form")), false);
  assert.equal(isInert(null), false);
  assert.equal(isInert({}), false);
});

test("the dialog on top is the one drawn on top, not the last in the document", () => {
  assert.deepEqual(names(dialog("form"), dialog("confirm")), ["form", "confirm"]);
  assert.deepEqual(names(dialog("approval", ".host-approval-layer"), dialog("cookies")), ["cookies", "approval"]);
  assert.deepEqual(names(dialog("quit", ".quit-layer"), dialog("approval", ".host-approval-layer"), dialog("form")), ["form", "approval", "quit"]);
  assert.deepEqual(names(dialog("form", "[inert]"), dialog("approval", ".host-approval-layer", "[inert]")), []);
});

// Under the lock the page below goes on listening. A listener for the keys of
// the whole page has to know whether its own part can be used, or be about
// something else, as named here.
test("every listener for the keys of the whole page asks whether it is under the lock", () => {
  const about = {
    "account.jsx": "isInert(root.current)",
    "audio.jsx": "output.activate()", // any key lets the browser play sound
    "icon-hints.jsx": "dismiss()", // hides a hint, wherever it is
    "main.jsx": "if (covered) return;",
    "modal.jsx": "usableDialogs().at(-1) !== panel.current",
    "host-plugins.jsx": "inPlugins", // only keys pressed in the plugins
    "token-usage.jsx": "clearHoverNow()", // hides a chart's hint
    "workspace-sidebar.jsx": "isInert(element)",
  };
  const directory = new URL("./", import.meta.url);
  const listening = readdirSync(directory).filter((name) => /\.jsx$/.test(name)
    && /(window|document)\.addEventListener\("keydown"/.test(readFileSync(new URL(name, directory), "utf8")));
  assert.ok(listening.length >= 15, `only ${listening.length} files listen`);
  for (const name of listening) {
    const source = readFileSync(new URL(name, directory), "utf8");
    assert.ok(source.includes(about[name] || "isInert("), `${name} takes keys under the lock`);
  }
});
