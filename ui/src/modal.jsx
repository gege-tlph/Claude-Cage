import { rememberDragRelease, reorderedTap } from "./reordered-tap.mjs";
import { anchoredLeft, regionOf } from "./place-under.mjs";
import React, { useEffect, useLayoutEffect, useRef } from "react";
import { X } from "lucide-react";
import { useTranslation } from "./interface-language.mjs";
import { closeMenus } from "./menu-placement.mjs";
import { usableDialogs } from "./inert.mjs";
import { typingIn, typingOwed } from "./typing-focus.js";

// Whether a dialog is open: another one must not replace or cover it.
export const modalOpen = () => Boolean(document.querySelector('[aria-modal="true"]'));

// The dialogs whose turn for the focus came, not one that is just opening,
// and the one on top (inert.mjs). The question before quitting is always that
// one.
const shown = new Set();
const topModal = () => usableDialogs('[aria-modal="true"]').filter((node) => shown.has(node)).at(-1);

// afterDialogs runs run once no dialog is open: at once, or when the last one
// has closed and given back the focus. For what takes the keyboard on its own,
// as the environment's screen when it shows: keys typed in a dialog must not
// go to the page behind it. Returns what calls it off.
const waiting = new Set();
export function afterDialogs(run) {
  if (!modalOpen()) {
    run();
    return () => {};
  }
  waiting.add(run);
  return () => waiting.delete(run);
}
function dialogsClosed() {
  if (modalOpen()) return;
  const runs = [...waiting];
  waiting.clear();
  for (const run of runs) run();
}

function focusModal(node) {
  const target =
    (node.contains(document.activeElement) ? document.activeElement : null) ||
    (node.hasAttribute("tabindex") ? node : null) ||
    node.querySelector("[autofocus]:not([disabled])") ||
    node.querySelector(
      ':scope > :not(.modal-head) :is(input,textarea,select,button,[tabindex]):not([disabled]):not([tabindex="-1"])',
    ) ||
    node.querySelector("input:not([disabled]),button:not([disabled]),select:not([disabled])");
  target?.focus();
}

// icon, when given, goes before the title (a status icon); aside goes after
// it, before the close button. scrimCloses false keeps the dialog open when
// the page around it is clicked: one that pops up on its own must not take a
// click meant for the page as an answer. closeLabel names what the close
// button does, when that is more than closing.
// scrimClassName styles the page around it, as the theme editor's clear one.
// movable: its head drags it about, kept inside the window (the theme editor);
// a double-click on the head puts it back.
// focusSelf: the focus goes to the dialog, not to one of its buttons. One that
// pops up on its own must not take a space or Enter being typed as an answer;
// screen readers say its name.
export function Modal({ title, icon, aside, children, onClose, wide = false, footer, anchor, scrimCloses = true, closeLabel = "关闭面板", scrimClassName = "", movable = false, focusSelf = false }) {
  const tr = useTranslation();
  const panel = useRef(),
    closeRef = useRef(onClose),
    offset = useRef({ x: 0, y: 0 });
  closeRef.current = onClose;
  // The terminal that was typed in. Read before a field with autoFocus is
  // there, which takes the keyboard as it comes.
  const typed = useRef();
  if (typed.current === undefined) typed.current = typingIn();
  // A double click on what opened the dialog opens it once: its second click
  // neither closes it nor presses a button that came under the pointer.
  const opened = useRef(0);
  const secondClick = (event) => event.detail > 1 && performance.now() - opened.current < 600;
  // Moves by the CSS translate property, apart from the opening animation's
  // transform.
  const place = (x, y) => {
    const node = panel.current;
    if (!node) return;
    const rect = node.getBoundingClientRect();
    const left = rect.left - offset.current.x, top = rect.top - offset.current.y;
    const keep = 8;
    x = Math.max(keep - left, Math.min(window.innerWidth - keep - rect.width - left, x));
    y = Math.max(keep - top, Math.min(window.innerHeight - keep - rect.height - top, y));
    offset.current = { x: Math.round(x), y: Math.round(y) };
    node.style.translate = x || y ? `${offset.current.x}px ${offset.current.y}px` : "";
  };
  useEffect(() => {
    if (!movable) return;
    const fit = () => place(offset.current.x, offset.current.y);
    window.addEventListener("resize", fit);
    return () => window.removeEventListener("resize", fit);
  }, [movable]);
  const drag = (event) => {
    if (event.button !== 0 || event.target.closest("button, input, select, textarea, a") || reorderedTap(event)) return;
    event.preventDefault();
    const head = event.currentTarget;
    const start = { x: event.clientX - offset.current.x, y: event.clientY - offset.current.y };
    head.setPointerCapture?.(event.pointerId);
    head.classList.add("dragging");
    const move = (e) => place(e.clientX - start.x, e.clientY - start.y);
    const end = () => {
      head.classList.remove("dragging");
      head.removeEventListener("pointermove", move);
      head.removeEventListener("pointerup", end);
      head.removeEventListener("pointercancel", end);
    };
    head.addEventListener("pointermove", move);
    head.addEventListener("pointerup", end);
    head.addEventListener("pointercancel", end);
  };
  useLayoutEffect(() => {
    if (!anchor) return;
    const node = panel.current;
    anchor.setAttribute("aria-expanded", "true");
    const position = () => {
      if (!anchor.isConnected) {
        closeRef.current?.();
        return;
      }
      const rect = anchor.getBoundingClientRect();
      // Layout size: the opening animation scales the dialog (place-under.mjs).
      const box = { width: node.offsetWidth, height: node.offsetHeight };
      const left = anchoredLeft(rect, box.width, window.innerWidth, regionOf(rect));
      const below = rect.bottom + 6;
      const top = below + box.height <= window.innerHeight - 8
        ? below : Math.max(8, rect.top - box.height - 6);
      node.style.setProperty("--popover-from", top < rect.top ? "4px" : "-4px");
      node.style.left = `${left}px`;
      node.style.top = `${top}px`;
    };
    position();
    const observer = new ResizeObserver(position);
    observer.observe(node);
    window.addEventListener("resize", position);
    document.addEventListener("scroll", position, true);
    return () => {
      anchor.focus();
      anchor.removeAttribute("aria-expanded");
      observer.disconnect();
      window.removeEventListener("resize", position);
      document.removeEventListener("scroll", position, true);
    };
  }, [anchor]);
  useEffect(() => {
    opened.current = performance.now();
    const current = panel.current;
    // Before reading the focus: an open menu gives it back to its button.
    closeMenus("dialog", current);
    const previous = typed.current || typingOwed() || anchor || document.activeElement;
    shown.add(current);
    // One that opens under another leaves the focus there: Enter must not
    // answer a dialog nobody sees.
    if (topModal() === current) focusModal(current);
    const key = (e) => {
      if (usableDialogs().at(-1) !== panel.current) return;
      if (e.key === "Escape") {
        // An open list, or a field that undoes its own step on Escape
        // (data-modal-escape="field"), keeps the dialog open.
        if (e.target.closest?.('[role="combobox"][aria-expanded="true"], [data-modal-escape="field"]')) return;
        e.preventDefault();
        // Closing this one can make the next dialog the last one before its
        // listener runs: one Escape closes one dialog.
        e.stopImmediatePropagation();
        closeRef.current?.();
        return;
      }
      if (e.key === "Tab") {
        const nodes = [
          ...panel.current.querySelectorAll(
            'input:not([disabled]),button:not([disabled]),select:not([disabled]),textarea:not([disabled]),a[href],[tabindex]:not([tabindex="-1"])',
          ),
        ].filter((n) => n.offsetParent !== null);
        if (!nodes.length) return;
        const index = nodes.indexOf(document.activeElement);
        if (e.shiftKey && index <= 0) {
          e.preventDefault();
          nodes.at(-1).focus();
        } else if (!e.shiftKey && (index === nodes.length - 1 || index < 0)) {
          e.preventDefault();
          nodes[0].focus();
        }
      }
    };
    const closeEvent = () => {
      if (usableDialogs().at(-1) === panel.current) closeRef.current?.();
    };
    document.addEventListener("cage-close-modal", closeEvent);
    document.addEventListener("keydown", key, true);
    return () => {
      document.removeEventListener("keydown", key, true);
      document.removeEventListener("cage-close-modal", closeEvent);
      shown.delete(current);
      // The lock came over the page and has the focus for its password.
      if (document.activeElement?.closest?.(".account-veil")) return;
      const next = topModal();
      // One that closes under another leaves the focus there too.
      if (next?.contains(document.activeElement)) return;
      previous?.focus?.();
      // One that opened under this one has its turn now.
      if (next && !next.contains(document.activeElement)) focusModal(next);
      dialogsClosed();
    };
  }, []);
  return (
    <div
      className={`modal-scrim${anchor ? " anchored-modal-scrim" : ""}${scrimClassName ? " " + scrimClassName : ""}`}
      onMouseDown={(e) => {
        if (scrimCloses && e.target === e.currentTarget && !secondClick(e)) onClose?.();
      }}
      onClickCapture={(e) => {
        if (secondClick(e)) { e.preventDefault(); e.stopPropagation(); }
      }}
    >
      <section
        ref={panel}
        className={`modal ${wide ? "wide" : ""}${movable ? " movable" : ""}`}
        role="dialog"
        aria-modal="true"
        aria-label={tr(title)}
        tabIndex={focusSelf ? -1 : undefined}
      >
        <header
          className="modal-head"
          onPointerDown={movable ? drag : undefined}
          onPointerUpCapture={movable ? rememberDragRelease : undefined}
          onDoubleClick={movable ? (e) => { if (!e.target.closest("button")) { offset.current = { x: 0, y: 0 }; panel.current.style.translate = ""; } } : undefined}
        >
          <h2>{icon}{tr(title)}</h2>
          {aside}
          {onClose && (
            <button
              type="button"
              className="icon-button close-modal"
              aria-label={tr(closeLabel)}
              onClick={onClose}
            >
              <X size={17} />
            </button>
          )}
        </header>
        {children}
        {footer && <footer className="modal-footer">{footer}</footer>}
      </section>
    </div>
  );
}
