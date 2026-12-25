import React, { useLayoutEffect, useRef } from "react";
import { createPortal } from "react-dom";
import { onCloseCommand, onCloseMenus, useAnchoredPlacement } from "./menu-placement.mjs";
import { StatusIcon } from "./status-icon";
import { composingKey } from "./ime-key.mjs";
import { isInert } from "./inert.mjs";
import { useTypingBack } from "./typing-focus.js";
import "./popup-menu.css";

// A menu under the button that opened it, drawn like the project menu: right
// edge on the button's right edge, above it when there is no room below.
// Closes on a click elsewhere, Escape, Tab, scrolling the page, resizing, and
// when settings or a dialog opens. A popup with a search field takes role
// "dialog" and marks the field data-autofocus.
export function PopupMenu({ anchor, label, onClose, className = "", role = "menu", align = "end", children }) {
  const node = useRef(null);
  const closeRef = useRef(onClose);
  closeRef.current = onClose;
  // Placed again when its content changes size (a list appearing inside).
  useAnchoredPlacement(node, anchor, align);
  // Before the effect below that takes the focus.
  const typing = useTypingBack(true, node, anchor);

  useLayoutEffect(() => {
    const element = node.current;
    if (!element || !anchor?.isConnected) {
      closeRef.current();
      return undefined;
    }
    const dismiss = (restoreFocus) => {
      if (restoreFocus && anchor.isConnected) anchor.focus();
      closeRef.current();
    };
    const outside = (event) => {
      if (!element.contains(event.target) && !anchor.contains(event.target)) dismiss(false);
    };
    // Escape closes this popup and nothing under it. Taken on the way down
    // (window, capture), before settings' or a dialog's own Escape listener
    // on document, whichever of them was registered first.
    const escape = (event) => {
      // Escape may end a composition in a field of the popup.
      if (event.key !== "Escape" || event.defaultPrevented || composingKey(event) || isInert(element)) return;
      event.preventDefault();
      event.stopPropagation();
      dismiss(true);
    };
    const keydown = (event) => {
      // Enter may end a composition in a field of the popup.
      if (event.defaultPrevented || composingKey(event) || isInert(element)) return;
      if (event.key === "Tab" && element.contains(document.activeElement)) {
        // Focus goes back to the button first, so Tab continues from there.
        typing.current = null;
        dismiss(true);
      } else if (element.contains(document.activeElement)) {
        moveFocus(element, event);
      }
    };
    // Only scrolling that moves the button closes the menu (a list or a
    // terminal scrolling elsewhere on the page does not).
    const scroll = (event) => {
      if (!element.contains(event.target) && event.target.contains?.(anchor)) dismiss(false);
    };
    const close = () => dismiss(false);
    document.addEventListener("click", outside, true);
    // A right click, which is no click, can open another menu.
    document.addEventListener("contextmenu", outside, true);
    window.addEventListener("keydown", escape, true);
    document.addEventListener("keydown", keydown);
    document.addEventListener("scroll", scroll, true);
    window.addEventListener("resize", close);
    const stopListening = onCloseMenus(() => dismiss(true));
    const stopCommand = onCloseCommand(() => dismiss(true));
    return () => {
      stopListening();
      stopCommand();
      document.removeEventListener("click", outside, true);
      document.removeEventListener("contextmenu", outside, true);
      window.removeEventListener("keydown", escape, true);
      document.removeEventListener("keydown", keydown);
      document.removeEventListener("scroll", scroll, true);
      window.removeEventListener("resize", close);
    };
  }, [anchor]);

  // Runs after the placement above, so the menu is visible and can take focus.
  useLayoutEffect(() => {
    focusChecked(node.current);
  }, [anchor]);

  return createPortal(
    <div ref={node} role={role} aria-label={label} className={`popup-menu ${className}`}>
      {children}
    </div>,
    document.body,
  );
}

// Arrow keys, Home and End move between the enabled items of a popup: its
// buttons and its switches (Space toggles one).
export function moveFocus(element, event) {
  if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(event.key)) return;
  // Home and End move the caret in a text field.
  if ((event.key === "Home" || event.key === "End") && document.activeElement?.matches?.('input:not([type="checkbox"]):not([role="switch"])')) return;
  const items = [...element.querySelectorAll('button:not(:disabled), input[role="switch"]:not(:disabled), [data-autofocus]:not(:disabled)')];
  // A popup of text alone (info-button.jsx) scrolls with these keys.
  if (items.length === 1 && items[0] === document.activeElement && !items[0].matches("button, input")) return;
  event.preventDefault();
  if (!items.length) return;
  const index = items.indexOf(document.activeElement);
  const next = event.key === "Home" ? 0
    : event.key === "End" ? items.length - 1
    : (index + (event.key === "ArrowDown" ? 1 : -1) + items.length) % items.length;
  items[next]?.focus();
}

// Opening a popup focuses its field marked data-autofocus, its checked item,
// or else its first button.
export function focusChecked(element) {
  const target = element?.querySelector("[data-autofocus]:not(:disabled)") ||
    element?.querySelector('[aria-checked="true"]:not(:disabled)') || element?.querySelector("button:not(:disabled)");
  target?.focus({ preventScroll: true });
  // Not a text body: taller than the popup, it would scroll past its own top.
  if (target?.matches("button, input")) target.scrollIntoView?.({ block: "nearest" });
}

// One choice of a group; role "radio" outside a menu, "menuitemradio" in one.
// The leading circle is the StatusIcon language used across the app (the
// settings node list too): empty ring = not chosen, blue dot = chosen.
// waiting: no choice for now (a save), but unlike disabled it keeps the focus,
// so the arrow keys still work. hint: a short state after the name.
export function RadioItem({ checked, disabled, waiting, title, value, hint, role = "menuitemradio", onSelect, children }) {
  return <button type="button" role={role} aria-checked={checked} className="popup-menu-item popup-menu-radio"
    data-value={value} disabled={disabled} aria-disabled={waiting || undefined} title={title} onClick={() => { if (!checked && !waiting) onSelect(); }}>
    <StatusIcon state={checked ? "selected" : "idle"} size={15} className="popup-menu-radio-mark" />
    <span>{children}</span>
    {hint && <small className="popup-menu-hint">{hint}</small>}
  </button>;
}

// A switch row inside a popup (添加账号 → 需要前置).
export function SwitchItem({ checked, disabled, label, title, onChange }) {
  return <label className="popup-menu-switch" title={title}>
    <span>{label}</span>
    <input type="checkbox" role="switch" checked={checked} disabled={disabled} onChange={(event) => onChange(event.target.checked)} />
  </label>;
}

export function MenuGroup({ label, role = "group", title, children }) {
  return <div role={role} aria-label={label} className="popup-menu-group">
    <div className="popup-menu-label" aria-hidden="true" title={title}>{label}</div>
    {children}
  </div>;
}
