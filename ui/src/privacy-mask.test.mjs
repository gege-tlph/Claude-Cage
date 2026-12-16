import assert from "node:assert/strict";
import test from "node:test";

const stored = new Map();
globalThis.localStorage = {
  getItem: (key) => (stored.has(key) ? stored.get(key) : null),
  setItem: (key, value) => stored.set(key, String(value)),
};
const { MASKED_NAME, accountName, accountNameOrNumber, accountRedactor, labelName, privacyMasked, setPrivacyMasked } = await import("./privacy-mask.mjs");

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

test("free text hides account addresses and organizations while masked", () => {
  const accounts = [
    { label: "工作", email: "work@example.org", organization: "Acme" },
    { label: "spare@example.org", email: "spare@example.org" },
  ];
  const detected = { email: "shell@example.org", organization: "Shell Org" };
  const text = "账号 work@example.org（Acme）和 shell@example.org、stranger@example.net 的登录失败；工作 · Shell Org · Acmeish";
  assert.equal(accountRedactor({ accounts, detected }, false)(text), text);
  const redact = accountRedactor({ accounts, detected }, true);
  assert.equal(redact(text),
    `账号 ${MASKED_NAME}（${MASKED_NAME}）和 ${MASKED_NAME}、${MASKED_NAME} 的登录失败；工作 · ${MASKED_NAME} · Acmeish`);
  for (const empty of [undefined, null, ""]) assert.equal(redact(empty), empty);
});

test("a label from the controller is hidden only when it is an address", () => {
  assert.equal(labelName("work@example.org", true), MASKED_NAME);
  assert.equal(labelName("工作", true), "工作");
  assert.equal(labelName("work@example.org", false), "work@example.org");
  assert.equal(labelName("", true), "");
});
