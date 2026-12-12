import assert from "node:assert/strict";
import test from "node:test";
import {
  IDLE, expired, reasonText, runVerify, verifyAnnouncement, verifyClickable, verifyLabel, verifyOutcome, verifyText, verifyTone,
} from "./system-verify-state.mjs";

// A fake launcher: answers one result per call, or throws.
const launcher = (...answers) => {
  const calls = [];
  const native = async (action, body) => {
    calls.push({ action, ...body });
    const answer = answers.shift();
    if (answer instanceof Error) throw answer;
    return answer;
  };
  return { native, calls };
};
const english = { "{0}，重新验证": "{0}, verify again", "已取消验证": "Verification cancelled" };
const tr = (text, ...values) => values.reduce((out, value, i) => out.replace(`{${i}}`, value), english[text] ?? text);

test("the four states: at rest, verifying, verified, failed", () => {
  assert.equal(verifyText(IDLE), "验证 Windows 账户");
  assert.equal(verifyText(IDLE, { mac: true }), "验证 Mac 账户");
  assert.equal(verifyText({ phase: "verifying" }), "正在验证");
  assert.equal(verifyText({ phase: "verified" }), "已验证 Windows 账户");
  assert.equal(verifyText({ phase: "verified" }, { mac: true }), "已验证 Mac 账户");
  assert.equal(verifyText({ phase: "failed", reason: "cancelled" }), "已取消验证");
  assert.equal(verifyText({ phase: "failed", reason: "unknown" }), "验证未通过");
  assert.equal(verifyText(expired()), "验证已失效");
  assert.deepEqual([IDLE, { phase: "verifying" }, { phase: "verified" }, expired()].map(verifyTone), ["", "", "verified", "failed"]);
});

test("only at rest and after a failure is it clickable: a click retries", () => {
  assert.equal(verifyClickable(IDLE), true);
  assert.equal(verifyClickable({ phase: "verifying" }), false);
  assert.equal(verifyClickable({ phase: "verified" }), false);
  assert.equal(verifyClickable({ phase: "failed", reason: "cancelled" }), true);
  assert.equal(verifyClickable(expired()), true);
});

test("under the pointer or the keyboard focus a failure says 重新验证; nothing else changes", () => {
  assert.equal(verifyText({ phase: "failed", reason: "cancelled" }, { hot: true }), "重新验证");
  assert.equal(verifyText(expired(), { hot: true }), "重新验证");
  assert.equal(verifyText(IDLE, { hot: true }), "验证 Windows 账户");
  assert.equal(verifyText({ phase: "verified" }, { hot: true }), "已验证 Windows 账户");
});

test("the reasons a launcher may give, and a launcher that gives none", () => {
  assert.equal(reasonText("retries"), "尝试次数过多");
  assert.equal(reasonText("other-user"), "不是当前 Windows 用户");
  assert.equal(reasonText("other-user", true), "不是当前 Mac 用户");
  assert.equal(reasonText("busy"), "另一个验证正在进行");
  assert.equal(reasonText("something-new"), "验证未通过");
  assert.deepEqual(verifyOutcome({ verified: true, proof: "p" }), { phase: "verified", proof: "p" });
  assert.deepEqual(verifyOutcome({ verified: false, cancelled: true }), { phase: "failed", reason: "cancelled" });
  assert.deepEqual(verifyOutcome({ verified: false, reason: "retries" }), { phase: "failed", reason: "retries" });
  assert.deepEqual(verifyOutcome({ verified: false }), { phase: "failed", reason: "unknown" });
  // A verified answer without a proof is no proof; only the backend says expired.
  assert.deepEqual(verifyOutcome({ verified: true }), { phase: "failed", reason: "unknown" });
  assert.deepEqual(verifyOutcome({ verified: false, reason: "expired" }), { phase: "failed", reason: "unknown" });
  assert.deepEqual(verifyOutcome(null), { phase: "failed", reason: "unknown" });
});

test("screen readers: the reason and what a click does; said politely, a failure at once", () => {
  const cancelled = { phase: "failed", reason: "cancelled" };
  assert.equal(verifyLabel(cancelled), "已取消验证，重新验证");
  assert.equal(verifyLabel(cancelled, { tr }), "Verification cancelled, verify again");
  assert.equal(verifyLabel(expired()), "验证已失效，重新验证");
  assert.equal(verifyLabel(IDLE), "验证 Windows 账户");
  assert.equal(verifyLabel({ phase: "verified" }, { mac: true }), "已验证 Mac 账户");
  assert.equal(verifyAnnouncement(IDLE), null);
  assert.deepEqual(verifyAnnouncement({ phase: "verifying" }), { text: "正在验证", live: "polite" });
  assert.deepEqual(verifyAnnouncement({ phase: "verified" }), { text: "已验证 Windows 账户", live: "polite" });
  assert.deepEqual(verifyAnnouncement(cancelled), { text: "已取消验证", live: "assertive" });
  assert.deepEqual(verifyAnnouncement({ phase: "failed", reason: "retries" }), { text: "尝试次数过多", live: "assertive" });
});

test("with a fake launcher: cancel, failure, retry, a launcher that throws, then the backend's expiry", async () => {
  const { native, calls } = launcher(
    { verified: false, cancelled: true },
    { verified: false },
    { verified: true, proof: "fixture-system-proof" },
    new Error("launcher gone"),
  );
  assert.deepEqual(await runVerify(native, "查看保存的密码"), { phase: "failed", reason: "cancelled" });
  assert.deepEqual(calls[0], { action: "verifySystemAccount", operation: "verify", reason: "查看保存的密码" });
  // Retry: a failure without a reason.
  assert.deepEqual(await runVerify(native, "查看保存的密码"), { phase: "failed", reason: "unknown" });
  // Retry again: verified.
  assert.deepEqual(await runVerify(native, "查看保存的密码"), { phase: "verified", proof: "fixture-system-proof" });
  assert.deepEqual(await runVerify(native, "查看保存的密码"), { phase: "failed", reason: "unknown" });
  assert.equal(calls.length, 4);
  // The proof was refused (used once, two minutes): 验证已失效, clickable to verify again.
  const state = expired();
  assert.equal(verifyText(state), "验证已失效");
  assert.equal(verifyClickable(state), true);
});
