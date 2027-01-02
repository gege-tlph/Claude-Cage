import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";

const read = (name) => fs.readFileSync(new URL(name, import.meta.url), "utf8");
const account = read("account.jsx"), ferry = read("ferry-setup.jsx"), modal = read("modal.jsx");

test("both first runs are the same cards", () => {
  // Nothing of the first run draws a card of its own beside FerryCard.
  assert.equal((account + ferry).match(/<section className=\{?[`"]account-entry/g).length, 1);
  assert.match(account, /\{recovery && <FirstRunWelcome ferry \/>\}/);
  assert.match(account, /if \(welcoming\) return \([\s\S]{0,140}<FirstRunWelcome \/>/);
});

test("only the account 从 Cage 配置 has just made gets the welcome", () => {
  // A new key from 设置 → 账户 shows over the workbench, which stays open.
  assert.match(account, /const welcoming = setupMode === "cage" && Boolean\(recovery\?\.created\);/);
  assert.match(account, /created: action === "create"/);
});

test("受组织管理 tells what the company may collect, as the page's 「?」 does", () => {
  assert.match(ferry, /managed: \["受组织管理", REPORT_HELP\]/);
  assert.match(ferry, /login: \["登录 Ferry", \[[^\]]*\.\.\.REPORT_HELP,\n {2}\]\]/);
  assert.match(ferry, /const REPORT_HELP = \[\n {2}"公司可以开启「企业上报」/);
});

test("closing a dialog opened inside a form does not send the form", () => {
  for (const [button] of modal.matchAll(/<button\b[\s\S]*?>/g)) assert.match(button, /type="button"/);
});

test("the import cards stand one gap apart, whatever is in them", () => {
  const layout = read("proxy-layout.css");
  assert.match(layout, /\.proxy-import-tab \{ display: grid; gap: 16px; \}/);
  assert.match(layout, /\.proxy-import-tab :is\(\.local-config-import, \.ferry-import\) \{ margin: 0; \}/);
});
