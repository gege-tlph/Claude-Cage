// The states of the system verification button (VerifyButton,
// system-verify.jsx), kept pure so they can be tested without React
// (user 12-13). A failure or a cancel shows inside the button, a red shield
// with its reason, and stays until the next click; the button stays
// clickable then, and says 重新验证 under the pointer or the keyboard focus.

// What a launcher may answer for a verification that did not pass, and
// "expired": the backend refused a proof that was used or too old. Today's
// launchers (SystemAccount.cs, Cage.swift) send only cancelled or not, so
// 已取消验证 or 验证未通过 show; retries, other-user and busy wait for them
// to send a reason (not done in 0.3.2, contract audit 12-14).
const REASONS = {
  cancelled: "已取消验证",
  retries: "尝试次数过多",
  "other-user": "不是当前 Windows 用户",
  busy: "另一个验证正在进行",
  expired: "验证已失效",
  unknown: "验证未通过",
};

export const IDLE = Object.freeze({ phase: "idle" });

// reasonText names why a verification did not pass. A launcher without
// reasons answers only cancelled or not: 已取消验证 or 验证未通过.
export function reasonText(reason, mac = false) {
  if (reason === "other-user") return mac ? "不是当前 Mac 用户" : REASONS["other-user"];
  return REASONS[reason] || REASONS.unknown;
}

// verifyOutcome turns the launcher's answer into the button's next state.
export function verifyOutcome(result) {
  if (result?.verified && result.proof) return { phase: "verified", proof: result.proof };
  if (result?.cancelled || result?.reason === "cancelled") return { phase: "failed", reason: "cancelled" };
  const reason = ["retries", "other-user", "busy"].includes(result?.reason) ? result.reason : "unknown";
  return { phase: "failed", reason };
}

// runVerify asks the launcher (native, as api.js's) to verify the system's
// user; purpose is what the system's own prompt says it is for. A launcher
// that fails outright is 验证未通过.
export async function runVerify(native, purpose) {
  try {
    return verifyOutcome(await native("verifySystemAccount", { operation: "verify", reason: purpose }));
  } catch {
    return { phase: "failed", reason: "unknown" };
  }
}

// expired is the state after the backend refused the proof (used once, two
// minutes): verify again.
export const expired = () => ({ phase: "failed", reason: "expired" });

// clickable: at rest, and after a failure (the click retries). Not while
// it verifies, nor once verified.
export const verifyClickable = (state) => state.phase === "idle" || state.phase === "failed";

// verifyText is what the button shows. hot: under the pointer, or the
// keyboard focus, after the failure was shown.
export function verifyText(state, { mac = false, hot = false } = {}) {
  switch (state.phase) {
    case "verifying": return "正在验证";
    case "verified": return mac ? "已验证 Mac 账户" : "已验证 Windows 账户";
    case "failed": return hot ? "重新验证" : reasonText(state.reason, mac);
    default: return mac ? "验证 Mac 账户" : "验证 Windows 账户";
  }
}

// verifyLabel is the button's name for screen readers: the visible text,
// but after a failure its reason and what a click does, whether or not the
// pointer is over it (the hover text is not read again). tr translates.
export function verifyLabel(state, { mac = false, tr = (text, ...values) => values.reduce((out, value, i) => out.replace(`{${i}}`, value), text) } = {}) {
  if (state.phase === "failed") return tr("{0}，重新验证", tr(reasonText(state.reason, mac)));
  return tr(verifyText(state, { mac }));
}

// verifyAnnouncement is what the live region says when the state changes:
// politely while verifying and once verified, at once (assertive) after a
// failure or a cancel. Nothing at rest.
export function verifyAnnouncement(state, { mac = false } = {}) {
  if (state.phase === "failed") return { text: reasonText(state.reason, mac), live: "assertive" };
  if (state.phase === "verifying" || state.phase === "verified") return { text: verifyText(state, { mac }), live: "polite" };
  return null;
}

// verifyTone styles the button: red after a failure, green once verified.
export const verifyTone = (state) => state.phase === "failed" ? "failed" : state.phase === "verified" ? "verified" : "";
