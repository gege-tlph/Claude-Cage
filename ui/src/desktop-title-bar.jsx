import React, { useEffect, useRef, useState } from "react";
import { Pin, PinOff } from "lucide-react";
import { useTranslation } from "./interface-language.mjs";
import { readDesktopToolbarPinned, saveDesktopToolbarPinned } from "./account-desktop-state.mjs";

// Each Desktop pane's title bar (方案 1), as the full-screen bars
// of VMware and Remote Desktop behave. Pinned, it stays down over the top of
// the screen and never goes up; it takes no row of its own. Unpinned, it
// is out of sight: when the pointer rests at the pane's top edge
// it slides down over the top of the screen, centred, without resizing it,
// and goes back up a moment after the pointer leaves it. An unpinned pane
// keeps a small tab at its top: in a split the Desktop's name, so the two
// halves are told apart, alone a short handle. Each pane has its own bar.

// The pointer rests this long at the top edge (or on the tab) before the bar
// comes down; it stays this long after leaving the bar.
export const REVEAL_DELAY = 300;
export const HIDE_DELAY = 700;
// The top edge: this many CSS pixels of the pane.
const EDGE = 6;

// useDesktopToolbar holds one pane's pinning, per instance and per viewer.
export function useDesktopToolbar(storageKey) {
  const [pinned, setStored] = useState(() => readDesktopToolbarPinned(storageKey));
  const pinButton = useRef(null);
  const refocus = useRef(false);
  // An unpinned bar first stays where the pinned one was, then goes up.
  const justUnpinned = useRef(false);
  const setPinned = (next) => {
    // Keyboard focus follows the pin to the other bar; a click's does not,
    // or an unpinned bar would stay down while its pin had focus.
    refocus.current = Boolean(pinButton.current?.matches(":focus-visible"));
    justUnpinned.current = !next;
    setStored(next);
    saveDesktopToolbarPinned(storageKey, next);
  };
  useEffect(() => {
    if (!refocus.current) return;
    refocus.current = false;
    pinButton.current?.focus();
  }, [pinned]);
  return { pinned, setPinned, pinButton, justUnpinned };
}

// children: the bar's content before the pin (title, actions, the split
// buttons); end: after the pin, at the bar's right end (关闭实例).
export function DesktopTitleBar({ toolbar, name, split = false, className, end, children }) {
  const tr = useTranslation();
  const pin = <button type="button" ref={toolbar.pinButton}
    className="icon-button desktop-toolbar-pin"
    aria-label={tr("钉住 {0} 的工具栏", name)} aria-pressed={toolbar.pinned}
    title={tr(toolbar.pinned ? "取消钉住" : "钉住工具栏")}
    onClick={() => toolbar.setPinned(!toolbar.pinned)}>
    {/* Pinned, it offers 取消钉住: the pin struck through. */}
    {toolbar.pinned ? <PinOff size={15} aria-hidden="true" /> : <Pin size={15} aria-hidden="true" />}
  </button>;
  const classes = ["desktop-title-bar", className].filter(Boolean).join(" ");
  const shownFirst = toolbar.justUnpinned.current;
  toolbar.justUnpinned.current = false;
  // A new bar on each change: pinned, it is down from the start and listens
  // for nothing; unpinned, it first stays where the pinned one was.
  return <FloatingTitleBar key={toolbar.pinned ? "pinned" : "floating"} pinned={toolbar.pinned}
    name={name} split={split} className={classes} shownFirst={shownFirst}>
    {children}{pin}{end}
  </FloatingTitleBar>;
}

function FloatingTitleBar({ name, split, className, shownFirst, pinned = false, children }) {
  const layer = useRef(null);
  const bar = useRef(null);
  const [shown, setShown] = useState(shownFirst || pinned);
  useEffect(() => {
    const own = layer.current;
    const pane = own?.parentElement;
    if (!pane || pinned) return undefined;
    let showing = shownFirst;
    let over = false;
    let timer = 0;
    const clear = () => { clearTimeout(timer); timer = 0; };
    const later = (action, delay) => {
      clear();
      timer = setTimeout(() => { timer = 0; action(); }, delay);
    };
    // The bar stays while the pointer is on it, the keyboard is in it, or a
    // menu it opened is open. Focus a click left on a button does not hold it.
    const held = () => over || Boolean(own.querySelector(":focus-visible")) || Boolean(bar.current?.querySelector('[aria-expanded="true"]'));
    const show = () => { clear(); showing = true; setShown(true); };
    // Held by the keyboard or a menu, it looks again later: a menu chosen
    // from takes the bar up without the pointer moving.
    const hide = () => {
      if (held()) {
        if (!over) later(hide, HIDE_DELAY);
        return;
      }
      showing = false;
      setShown(false);
    };
    const atEdge = (event) => {
      const box = pane.getBoundingClientRect();
      return event.clientY - box.top <= EDGE && event.clientX >= box.left && event.clientX <= box.right;
    };
    const move = (event) => {
      if (own.contains(event.target)) return;
      if (showing) {
        // Back at the top edge before the bar went up: it stays, as if the
        // pointer had come to bring it down.
        if (!event.buttons && atEdge(event)) clear();
        else if (!timer) later(hide, HIDE_DELAY);
        return;
      }
      // A drag along the top (a held button) never brings the bar down.
      if (!event.buttons && atEdge(event)) {
        if (!timer) later(show, REVEAL_DELAY);
      } else clear();
    };
    const leavePane = () => {
      if (showing) later(hide, HIDE_DELAY);
      else clear();
    };
    const enterBar = () => { over = true; clear(); };
    const leaveBar = () => { over = false; later(hide, HIDE_DELAY); };
    const enterTab = () => { if (!showing) later(show, REVEAL_DELAY); };
    const leaveTab = (event) => { if (!showing && !own.contains(event.relatedTarget)) clear(); };
    const focusIn = (event) => { if (event.target.matches?.(":focus-visible")) show(); };
    const focusOut = (event) => { if (!own.contains(event.relatedTarget)) later(hide, HIDE_DELAY); };
    const tab = own.querySelector(".desktop-title-tag");
    pane.addEventListener("pointermove", move, true);
    pane.addEventListener("pointerleave", leavePane);
    bar.current?.addEventListener("pointerenter", enterBar);
    bar.current?.addEventListener("pointerleave", leaveBar);
    tab?.addEventListener("pointerenter", enterTab);
    tab?.addEventListener("pointerleave", leaveTab);
    own.addEventListener("focusin", focusIn);
    own.addEventListener("focusout", focusOut);
    if (shownFirst) later(hide, HIDE_DELAY);
    return () => {
      clear();
      pane.removeEventListener("pointermove", move, true);
      pane.removeEventListener("pointerleave", leavePane);
      bar.current?.removeEventListener("pointerenter", enterBar);
      bar.current?.removeEventListener("pointerleave", leaveBar);
      tab?.removeEventListener("pointerenter", enterTab);
      tab?.removeEventListener("pointerleave", leaveTab);
      own.removeEventListener("focusin", focusIn);
      own.removeEventListener("focusout", focusOut);
    };
  }, []);
  return <div ref={layer} className="desktop-title-float" data-shown={shown ? "" : undefined}>
    <header ref={bar} className={className}>{children}</header>
    {split
      ? <span className="desktop-title-tag" aria-hidden="true">{name}</span>
      : <span className="desktop-title-tag desktop-title-handle" aria-hidden="true" />}
  </div>;
}
