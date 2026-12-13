import assert from "node:assert/strict";
import test from "node:test";

const stored = new Map();
globalThis.localStorage = {
  getItem: (key) => (stored.has(key) ? stored.get(key) : null),
  setItem: (key, value) => stored.set(key, String(value)),
};
const { MASKED_NAME, accountName, accountNameOrNumber, privacyMasked, setPrivacyMasked } = await import("./privacy-mask.mjs");

test("an account with neither a name nor an email is named by its number (撤销添加「#01」？)", () => {
  for (const masked of [false, true]) {
    assert.equal(accountNameOrNumber({ number: 1, label: "", email: "" }, masked), "#01");
    assert.equal(accountNameOrNumber({ number: 12, label: "  " }, masked), "#12");
    assert.equal(accountNameOrNumber({ number: 2, label: "工作号", email: "" }, masked), "工作号");
  }
  assert.equal(accountNameOrNumber({ number: 3, email: "lin@example.com" }, false), "lin@example.com");
  assert.equal(accountNameOrNumber({ number: 3, email: "lin@example.com" }, true), MASKED_NAME);
  // Without a number it is accountName.
  assert.equal(accountNameOrNumber({}, false), "");
  assert.equal(accountNameOrNumber(null, true), MASKED_NAME);
});

test("accountName hides emails while masked and keeps names the user gave (#836)", () => {
  const email = { email: "lin@example.com", label: "lin@example.com", organization: "Example Co" };
  const named = { email: "lin@example.com", label: "工作号" };
  assert.equal(accountName(email, false), "lin@example.com");
  assert.equal(accountName(named, false), "工作号");
  assert.equal(accountName({ email: "lin@example.com" }, false), "lin@example.com");
  assert.equal(accountName(named, true), "工作号");
  for (const account of [email, { email: "lin@example.com" }, { label: "other@example.org" }, {}, null]) {
    const shown = accountName(account, true);
    assert.equal(shown, MASKED_NAME);
    assert.ok(!shown.includes("@"));
  }
});

test("the mask is saved and every subscriber reads the same value", () => {
  assert.equal(privacyMasked(), false);
  setPrivacyMasked(true);
  assert.equal(stored.get("cage-privacy-mask"), "true");
  assert.equal(privacyMasked(), true);
  setPrivacyMasked(false);
  assert.equal(privacyMasked(), false);
  stored.set("cage-privacy-mask", "not json");
  assert.equal(privacyMasked(), false);
});
