import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import { typingElsewhere } from "./typing-focus.js";

// An element of the page as the check reads it: its tag, its classes, those of
// what it lies in, and whether it is laid out.
const element = (tag, { classes = [], inside = [], editable = false, shown = true } = {}) => ({
  matches: (selector) => selector.split(",").map((part) => part.trim())
    .some((part) => part === tag || part === "[contenteditable]" && editable),
  closest: (selector) => selector.split(",").map((part) => part.trim())
    .some((part) => [...classes, ...inside].includes(part.replace(/^\./, ""))) ? {} : null,
  getClientRects: () => shown ? [{}] : [],
});
const typingAt = (node) => {
  globalThis.document = { activeElement: node };
  return typingElsewhere();
};
afterEach(() => { delete globalThis.document; });

test("a field away from the terminals keeps the keyboard", () => {
  assert.equal(typingAt(element("input", { inside: ["browser-chrome"] })), true, "the address bar");
  assert.equal(typingAt(element("input", { inside: ["modal"] })), true, "a new name");
  assert.equal(typingAt(element("textarea")), true);
  assert.equal(typingAt(element("select")), true);
  assert.equal(typingAt(element("div", { editable: true })), true);
});

test("a terminal takes the keyboard from anything else", () => {
  assert.equal(typingAt(element("button", { inside: ["workspace-sidebar"] })), false, "the button that made it");
  assert.equal(typingAt(element("body")), false);
  assert.equal(typingAt(null), false);
  assert.equal(typingAt(element("textarea", { classes: ["xterm-helper-textarea"], inside: ["xterm"] })), false, "another terminal");
  assert.equal(typingAt(element("textarea", { classes: ["remote-text-input"] })), false, "the browser's screen");
  assert.equal(typingAt(element("input", { inside: ["browser-chrome"], shown: false })), false, "the address bar of a page now hidden");
});
