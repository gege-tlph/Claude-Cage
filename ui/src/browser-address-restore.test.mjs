import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { addressRestore } from "./browser-address-restore.mjs";

// The address bar's state as BrowserAddressBar keeps it: each step is one
// batch of updates from a handler or a new tab state, followed by renders
// until addressRestore asks for nothing more.
function field(url = "https://example.com/") {
  const state = { url, address: url, seen: false, loading: false, edited: false, focused: false, waiting: false };
  const render = () => {
    for (let pass = 0; pass < 5; pass++) {
      const changes = addressRestore(state);
      if (!Object.keys(changes).length) return;
      if (changes.seen !== undefined) state.seen = changes.seen;
      if (changes.waiting !== undefined) state.waiting = changes.waiting;
      if (changes.show) state.address = state.url;
    }
    assert.fail("addressRestore did not settle");
  };
  const step = (update) => { update(state); render(); };
  return {
    state,
    focus: () => step(s => { s.focused = true; }),
    blur: () => step(s => { s.focused = false; }),
    type: text => step(s => { s.address = text; s.edited = true; }),
    // Enter, Ctrl+Enter or a suggestion: the address opens and the field
    // loses focus in the same handler.
    open: address => step(s => { s.address = address; s.edited = false; s.waiting = false; s.focused = false; }),
    loading: value => step(s => { s.loading = value; }),
  };
}

test("an opened address that ends without a page shows the tab's address again", () => {
  const bar = field();
  bar.focus();
  bar.type("example.org");
  bar.open("https://www.example.org/");
  bar.loading(true);
  bar.loading(false);
  assert.equal(bar.state.address, "https://example.com/");
});

test("an edit not yet opened stays when a load ends", () => {
  const bar = field();
  bar.loading(true);
  bar.focus();
  bar.type("draft");
  bar.blur();
  bar.loading(false);
  assert.equal(bar.state.address, "draft");
});

test("a load ending while the field has focus restores when the field loses it", () => {
  const bar = field();
  bar.open("https://www.example.org/");
  bar.loading(true);
  bar.focus();
  bar.loading(false);
  assert.equal(bar.state.address, "https://www.example.org/");
  assert.equal(bar.state.waiting, true);
  bar.blur();
  assert.equal(bar.state.address, "https://example.com/");
  assert.equal(bar.state.waiting, false);
});

test("text typed after the load ended is kept when the field loses focus", () => {
  const bar = field();
  bar.open("https://www.example.org/");
  bar.loading(true);
  bar.focus();
  bar.loading(false);
  bar.type("new text");
  bar.blur();
  assert.equal(bar.state.address, "new text");
  assert.equal(bar.state.waiting, false);
});

test("opening an address while a restore waits does not bring the old address back", () => {
  const bar = field();
  bar.open("https://www.example.org/");
  bar.loading(true);
  bar.focus();
  bar.loading(false);
  bar.type("example.net");
  bar.open("https://www.example.net/");
  assert.equal(bar.state.address, "https://www.example.net/");
  assert.equal(bar.state.waiting, false);
});

test("a load that starts again changes nothing", () => {
  assert.deepEqual(addressRestore({ seen: false, loading: true, edited: false, focused: false, waiting: false }), { seen: true });
  assert.deepEqual(addressRestore({ seen: true, loading: true, edited: false, focused: true, waiting: false }), {});
  assert.deepEqual(addressRestore({ seen: false, loading: undefined, edited: false, focused: false, waiting: false }), {});
});

test("Ctrl+Enter opens like Enter and ends the edit", () => {
  const source = readFileSync(new URL("./browser-address-bar.jsx", import.meta.url), "utf8");
  assert.match(source, /const completed = completeDotCom\(typed \|\| address\);\s*if \(completed\) \{\s*event\.preventDefault\(\);\s*opened\(\);/);
  assert.match(source, /const opened = \(\) => \{[^}]*setTyped\(""\);[^}]*setEdited\(false\);[^}]*setRestoreWaiting\(false\);/);
  assert.match(source, /const commitItem = \(item\) => \{\s*opened\(\);/);
  assert.match(source, /const handleSubmit = [\s\S]*?opened\(\);\s*onNavigate\(address, barRef\.current\);/);
});
