import React, { useEffect, useRef, useState } from "react";
import { reducedMotion } from "./status-phase.mjs";

// A little over the 200 ms of motion.css: a hidden window sends no
// transitionend.
const MOVE_MS = 220;

// Fold shows its children while open, and opens and closes by their height
// (motion.css). Closed, they are not mounted; while closing they keep their
// last content and take no input. Open from the start, or with instant, it
// opens at once (for code that scrolls to it in the same step).
export function Fold({ open, instant = false, children }) {
  const now = Boolean(open);
  const [state, setState] = useState({ open: now, moving: "" });
  // Set while rendering, so the first frame already has it.
  if (state.open !== now) {
    setState({ open: now, moving: instant && now || reducedMotion() ? "" : now ? "open" : "close" });
  }
  const kept = useRef(null);
  if (now) kept.current = children;
  useEffect(() => {
    if (!state.moving) return undefined;
    const timer = setTimeout(() => setState((current) => ({ ...current, moving: "" })), MOVE_MS);
    return () => clearTimeout(timer);
  }, [state]);
  if (!now && !state.moving) return null;
  return <div className="fold" data-moving={state.moving || undefined} inert={!now}>
    <div className="fold-body">{now ? children : kept.current}</div>
  </div>;
}
