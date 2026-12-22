import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { localizeBackendMessage } from "./backend-message.mjs";
import { setMessages, translate } from "./message-catalog.mjs";

const read = (path) => readFileSync(new URL(path, import.meta.url), "utf8");
const han = /\p{Script=Han}/u;

// What the Mac shell answers a page with when something fails. The page
// translates it; the shell's own windows take theirs from the native catalog
// (internal/uilocale checks those).
const calls = {
  "Cage.swift": [/\b(?:replyHandler|reply)\(nil, ?"((?:[^"\\]|\\.)*)"/g, /\berror \?\? "((?:[^"\\]|\\.)*)"/g, /\bas\? String \?\? "([^"\\]*\p{Script=Han}[^"\\]*)"\)/gu, /CageUpdateError\("((?:[^"\\]|\\.)*)"\)/g, /\bfinish\(nil, "((?:[^"\\]|\\.)*)"\)/g],
  "AccountDevice.swift": [/CageAccountError\("((?:[^"\\]|\\.)*)"\)/g, /biometricSigningMessage = "((?:[^"\\]|\\.)*)"/g],
  "SharedClipboard.swift": [/tooLarge = "([^"]*)"/g, /return \(false, "([^"]*)"\)/g],
};

test("every failure the Mac shell reports to the page has English", () => {
  setMessages(JSON.parse(read("./locales/en.json")));
  try {
    for (const [file, patterns] of Object.entries(calls)) {
      const source = read(`../../desktop/${file}`).replace(/^\s*\/\/.*$/gm, "");
      const texts = new Set(patterns.flatMap((pattern) => [...source.matchAll(pattern)].map((match) => match[1])).filter((text) => han.test(text)));
      assert.ok(texts.size >= (file === "SharedClipboard.swift" ? 2 : 15), `${file}: found only ${texts.size} texts; the patterns no longer match`);
      for (const text of texts) {
        // A value in place of each interpolation.
        const shown = localizeBackendMessage(text.replace(/\\\([^()]*\)/g, "-34018"), translate);
        assert.ok(!han.test(shown), `${file}: no English for ${text}: ${shown}`);
      }
    }
  } finally {
    setMessages({});
  }
});
