import assert from "node:assert/strict";
import test from "node:test";

const stored = new Map();
globalThis.localStorage = {
  getItem: (key) => (stored.has(key) ? stored.get(key) : null),
  setItem: (key, value) => stored.set(key, String(value)),
};
const { MASKED_NAME, accountEmail, accountName, accountNameOrNumber, accountRedactor, dialogBody, dialogTitle, labelName, noteDraft, privacyMasked, renameUnderMask, setPrivacyMasked } = await import("./privacy-mask.mjs");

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

test("an account's settings show its email only unmasked", () => {
  const account = { number: 1, label: "工作号", email: "lin@example.com" };
  assert.equal(accountEmail(account, false), "lin@example.com");
  assert.equal(accountEmail(account, true), MASKED_NAME);
  for (const masked of [false, true]) assert.equal(accountEmail({ number: 2 }, masked), "");
});

test("the note editor starts with the note, never an address while masked", () => {
  const email = "lin@example.com";
  for (const masked of [false, true]) {
    assert.equal(noteDraft({ label: email, email }, masked), "");
    assert.equal(noteDraft({ label: "工作号", email }, masked), "工作号");
    assert.equal(noteDraft({ email }, masked), "");
  }
  assert.equal(noteDraft({ label: "home@lab", email }, false), "home@lab");
  assert.equal(noteDraft({ label: "home@lab", email }, true), "");
});

test("a Desktop rename box does not open while masked and closes when the mask turns on", () => {
  const desktop = { id: "c".repeat(24), title: "lin@example.com", desktop: true };
  const tab = { id: "t1", title: "lin@example.com 的笔记" };
  // Masked first, then 重命名: nothing opens.
  assert.equal(renameUnderMask(desktop, true), null);
  // Open first, then masked: the box closes; other renames stay.
  assert.equal(renameUnderMask(desktop, false), desktop);
  assert.equal(renameUnderMask(tab, true), tab);
  assert.equal(renameUnderMask(null, true), null);
});

test("an open confirm dialog naming an account follows the mask", () => {
  const email = "lin@example.com";
  const dialog = {
    title: `把这段对话交给 ${email} 继续？`, privateTitle: `把这段对话交给 ${labelName(email, true)} 继续？`,
    body: `当前终端会结束，这段对话改用 ${email} 继续。`, privateBody: `当前终端会结束，这段对话改用 ${labelName(email, true)} 继续。`,
  };
  // Opened unmasked, then masked.
  assert.equal(dialogTitle(dialog, false), dialog.title);
  assert.equal(dialogBody(dialog, false), dialog.body);
  for (const text of [dialogTitle(dialog, true), dialogBody(dialog, true)]) {
    assert.ok(!text.includes(email));
    assert.ok(text.includes(MASKED_NAME));
  }
  // A dialog without private texts keeps its own.
  assert.equal(dialogTitle({ title: "关闭 Claude Desktop？" }, true), "关闭 Claude Desktop？");
  assert.deepEqual(dialogBody({ body: ["a", "b"] }, true), ["a", "b"]);
});
