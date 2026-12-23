import React, { useCallback, useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { X } from "lucide-react";
import { localizeBackendMessage } from "./backend-message.mjs";
import { useTranslation } from "./interface-language.mjs";
import { LEAVE_MS, nextNotices, noticeParts, noticesAfter, noticeState, noticeTime } from "./notice-state.mjs";
import { SafetyChecklistButton } from "./safety-message";
import { MIN_BUSY_MS, reducedMotion } from "./status-phase.mjs";
import { StatusIcon } from "./status-icon.jsx";
import { useWindowVisibility } from "./window-visibility";
import "./notice.css";

// useNotices holds what the workbench says of what was done: the card on
// screen, and what is read out (StatusActivity), which is all of it.
//
// notify(text, tone, { action, stays }) says it. tone is "error", "success",
// "busy", "info", or "quiet" for a success that can be seen where it
// happened, which is read out and shows no card; without one the text decides
// (notice-state.mjs). action is one step back ({ label, run }), e.g. 恢复 after
// closing tabs. stays: until what notify gives back is called, which takes
// away this notice only. turn is the card's key: what is said while one shows
// changes that card, and one that comes after it has gone is another.
export function useNotices() {
  const [{ card, turn }, setCards] = useState({ card: null, kept: null, turn: 0 });
  const [spoken, setSpoken] = useState({ text: "", count: 0 });
  const last = useRef(0);
  const change = (count, to) => setCards((current) => current.card?.count === count ? to(current) : current);
  const leave = useCallback((count) => change(count, (current) => ({ ...current, card: { ...current.card, leaving: true } })), []);
  const close = useCallback((count) => change(count, (current) => ({ ...noticesAfter(current), turn: current.turn + 1 })), []);
  const notify = useCallback((text, tone = "", { action = null, stays = false } = {}) => {
    if (!text) return undefined;
    // Each one counts: one said twice in a row stays its full time again, and
    // is heard again.
    const count = ++last.current, at = performance.now();
    setSpoken({ text, count });
    const state = tone === "quiet" ? tone : noticeState(text, tone);
    setCards((current) => ({ ...current, ...nextNotices(current, { text, state, count, action, stays }) }));
    return () => { setTimeout(() => leave(count), Math.max(0, at + MIN_BUSY_MS - performance.now())); };
  }, [leave]);
  return { card, turn, spoken, notify, leave, close };
}

// The card comes while the user types elsewhere: its buttons leave the
// keyboard there, and do not take it with them when they go.
const keepKeyboard = (event) => event.preventDefault();

// Notice is the block above the status bar that says what just happened
// (useNotices). It fades out by itself, but not while the pointer or the focus
// is on it, after which its time starts again, nor while the window is not to
// be seen, which its time does not run in. Its X takes it away at once.
export function Notice({ card, onLeave, onClose }) {
  const { text, state, count, action, stays, leaving } = card;
  const tr = useTranslation();
  const [held, setHeld] = useState(false);
  const visible = useWindowVisibility();
  const left = useRef(0);
  useEffect(() => { left.current = noticeTime(state, action); }, [count, held]);
  const waits = held || stays || leaving || !visible;
  useEffect(() => {
    if (waits) return undefined;
    const from = performance.now();
    const timer = setTimeout(() => onLeave(count), left.current);
    return () => {
      clearTimeout(timer);
      left.current -= performance.now() - from;
    };
  }, [count, held, waits]);
  // By time, not by the end of an animation, which without motion never comes.
  useEffect(() => {
    if (!leaving) return undefined;
    const timer = setTimeout(() => onClose(count), reducedMotion() ? 0 : LEAVE_MS);
    return () => clearTimeout(timer);
  }, [count, leaving]);
  const { title, body } = noticeParts(text);
  return createPortal(
    <div className={["notice", action && "has-action", leaving && "leaving"].filter(Boolean).join(" ")} data-state={state}
      onPointerEnter={() => setHeld(true)} onPointerLeave={() => setHeld(false)}
      onFocus={() => setHeld(true)} onBlur={() => setHeld(false)}>
      <StatusIcon state={state} />
      <div className="notice-text">
        <p className={body ? "notice-title" : undefined}>{localizeBackendMessage(title, tr)}</p>
        {body && <p>{localizeBackendMessage(body, tr)}</p>}
        <SafetyChecklistButton message={text} />
      </div>
      {/* The step back sits on the notice's line, before its X. */}
      {action && <button type="button" className="notice-action" onMouseDown={keepKeyboard}
        onClick={() => { onClose(count); action.run(); }}>{tr(action.label)}</button>}
      <button type="button" className="icon-button" aria-label={tr("关闭")} onMouseDown={keepKeyboard} onClick={() => onClose(count)}><X size={15} /></button>
    </div>,
    document.body,
  );
}
