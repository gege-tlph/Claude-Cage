import React from "react";
import { useTranslation } from "./interface-language.mjs";
import { shownMark } from "./session-attention.mjs";

// What a session that waits for the user says (session-attention.mjs).
export const markText = (kind, tr) => shownMark(kind) === "approval" ? tr("等待确认") : kind === "done" ? tr("已完成回复") : undefined;

// Its mark; the button that holds it says the same as its aria-description.
export function SidebarMark({ kind }) {
  const tr = useTranslation();
  return kind ? <i className={`sidebar-mark ${shownMark(kind)}`} role="img" aria-label={markText(kind, tr)} /> : null;
}
