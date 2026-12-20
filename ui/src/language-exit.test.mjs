import assert from "node:assert/strict";
import test from "node:test";

const { MASKED_NAME } = await import("./privacy-mask.mjs");
const { languageExitList, languageExitName, languageExitRoute } = await import("./language-exit.mjs");

const english = {
  "环境出口": "Environment exit", "账号出口": "Account exit", "{0}：{1}": "{0}: {1}", "；": "; ",
};
const en = (text, ...values) => values.reduce((out, value, i) => out.replace(`{${i}}`, value), english[text] ?? text);

const exits = [
  { country: "US" },
  { country: "JP", account: "b".repeat(24), number: 2, label: "备用账号", email: "spare@example.test" },
  { country: "SG", account: "c".repeat(24), number: 3, label: "", email: "third@example.test" },
  { country: "DE", account: "d".repeat(24), number: 4 },
];

test("the hover list names each exit and its country (「环境出口：美国；#02 备用账号：日本」)", () => {
  assert.equal(languageExitList(exits.slice(0, 2), undefined, false, "zh-CN"), "环境出口：美国；#02 备用账号：日本");
  assert.equal(languageExitList(exits.slice(0, 2), en, false, "en"), "Environment exit: US; #02 备用账号: Japan");
  assert.equal(languageExitList([], undefined, false, "zh-CN"), "");
  assert.equal(languageExitList(undefined, undefined, false, "zh-CN"), "");
});

test("accounts are named as their cards name them, masked as the cards are", () => {
  assert.equal(languageExitName(exits[2], undefined, false), "#03 third@example.test");
  assert.equal(languageExitName(exits[2], undefined, true), `#03 ${MASKED_NAME}`);
  // A name the user gave stays under the mask; an account without a name or
  // an email has its number.
  assert.equal(languageExitName(exits[1], undefined, true), "#02 备用账号");
  assert.equal(languageExitName(exits[3], undefined, false), "#04");
  assert.equal(languageExitName(exits[0], en, true), "Environment exit");
});

test("an account card names the exit its browser goes out through", () => {
  assert.equal(languageExitRoute(exits[0], undefined, "zh-CN"), "环境出口：美国");
  assert.equal(languageExitRoute(exits[1], undefined, "zh-CN"), "账号出口：日本");
  assert.equal(languageExitRoute(exits[1], en, "en"), "Account exit: Japan");
});
