import React, { useEffect, useRef, useState } from "react";
import { LoaderCircle, ShieldCheck, ShieldX } from "lucide-react";
import { native } from "./api";
import { getClientContext } from "./client-context.mjs";
import { useTranslation } from "./interface-language.mjs";
import {
  IDLE, expired, runVerify, verifyAnnouncement, verifyClickable, verifyLabel, verifyText, verifyTone,
} from "./system-verify-state.mjs";

// VerifyButton asks the system to verify its user (Windows Hello or the
// Windows password; Touch ID or the Mac's password), for AccountProof, the
// keyless reset, the password vault and 记住我 (user 12-13). A failure or a
// cancel shows in the button itself, never on a line of its own: a red
// shield and the reason, kept until the next click, which retries; under the
// pointer or the keyboard focus it says 重新验证.
//   purpose: what the system's prompt says it is for, e.g. 「验证 Cage lite 账户」.
//   onProof(proof): verified; the proof goes with the one action it is for.
//   variant: "quiet" in dialogs, "primary" as the step's main button.
//   showVerified: stay green once verified (false: the next step takes over).
//   invalidate: a count; each new one says the proof was refused (验证已失效).
//   proven: whether the proof is still held; false shows the button at rest
//   again (the dialog let go of it).
export function VerifyButton({ purpose, onProof, variant = "quiet", disabled = false, showVerified = true, invalidate = 0, proven, className = "", autoFocus = false }) {
  const tr = useTranslation();
  const mac = getClientContext().client_platform === "darwin";
  const [state, setState] = useState(IDLE);
  // The pointer over it, and the keyboard focus on it, since the failure
  // showed: the reason shows first, until the pointer moves or Tab comes.
  const [pointer, setPointer] = useState(false);
  const [keyboard, setKeyboard] = useState(false);
  // Counts failures: each one shakes the button and is said again.
  const [failures, setFailures] = useState(0);
  const live = useRef(true);
  useEffect(() => { live.current = true; return () => { live.current = false; }; }, []);
  const fail = (next) => {
    setState(next);
    setPointer(false);
    setKeyboard(false);
    setFailures((count) => count + 1);
  };
  useEffect(() => { if (invalidate) fail(expired()); }, [invalidate]);
  const shown = state.phase === "verified" && (!showVerified || proven === false) ? IDLE : state;
  const verify = async () => {
    if (disabled || !verifyClickable(shown)) return;
    setState({ phase: "verifying" });
    const outcome = await runVerify(native, tr(purpose));
    if (!live.current) return;
    if (outcome.phase !== "verified") { fail(outcome); return; }
    setState(showVerified ? { phase: "verified" } : IDLE);
    onProof(outcome.proof);
  };
  const hot = shown.phase === "failed" && (pointer || keyboard);
  const said = verifyAnnouncement(shown, { mac });
  const Icon = shown.phase === "verifying" ? LoaderCircle : shown.phase === "failed" ? ShieldX : ShieldCheck;
  const tone = verifyTone(shown);
  return <>
    <button
      type="button"
      // Each failure shakes it anew (two names for one animation), without
      // a new button: the focus stays on it.
      className={["verify-button", variant === "primary" ? "primary" : "quiet-button", tone,
        tone === "failed" && (failures % 2 ? "shake-odd" : "shake-even"), className].filter(Boolean).join(" ")}
      disabled={disabled}
      autoFocus={autoFocus || undefined}
      // Verifying or verified: not clickable, but it keeps its colour and the
      // focus (aria-disabled, not disabled), so Enter retries after a failure.
      aria-disabled={!disabled && !verifyClickable(shown) ? true : undefined}
      aria-label={verifyLabel(shown, { mac, tr })}
      title={mac ? tr("Touch ID 或登录密码") : tr("Windows Hello 或 Windows 密码")}
      onClick={verify}
      onPointerMove={() => { if (!pointer) setPointer(true); }}
      onPointerLeave={() => setPointer(false)}
      onFocus={(event) => setKeyboard(event.currentTarget.matches(":focus-visible"))}
      onBlur={() => setKeyboard(false)}
    >
      <Icon size={16} className={shown.phase === "verifying" ? "spin" : undefined} aria-hidden="true" />
      <span className="verify-button-text">{tr(verifyText(shown, { mac, hot }))}</span>
    </button>
    {/* Said to screen readers once a state comes: politely, or at once
        after a failure (as the lock's 密码不正确), each failure anew. */}
    <span className="sr-only" role="status" aria-live="polite">{said?.live === "polite" ? tr(said.text) : ""}</span>
    {said?.live === "assertive" && <span key={failures} className="sr-only" role="alert">{tr(said.text)}</span>}
  </>;
}
