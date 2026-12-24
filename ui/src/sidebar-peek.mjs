// The collapsed sidebar floats over the page while the pointer rests on its
// button (展开侧栏) and goes once the pointer has left both. The page under
// it keeps its size: a guest's screen is not resized for a look at the
// sidebar, only cut out under it (gpu-head.mjs).
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";

// A pointer passing over the button opens nothing, and one that leaves the
// sidebar for a moment keeps it. HOLD: how often a sidebar kept open by
// something else (a menu, a name being typed) is looked at again.
export const OPEN_AFTER = 250, CLOSE_AFTER = 120, HOLD = 250;
// The fade of sidebar-peek.css.
const FADE = 200;
// The furthest a pointer that stays where it is moves during a click.
const STILL = 8;

// createPeek holds the times. held says whether the sidebar has to stay
// although the pointer is elsewhere; warn runs as soon as the pointer is on
// the button, before the sidebar shows.
export function createPeek({ onChange, held = () => false, warn = () => {}, timers = globalThis }) {
  let open = false, timer = 0, next = null, resting = false;
  const clear = () => { if (timer) timers.clearTimeout(timer); timer = 0; next = null; };
  const set = (value) => { clear(); if (open !== value) { open = value; onChange(value); } };
  const later = (value, delay) => {
    if (next === value) return;
    clear();
    next = value;
    timer = timers.setTimeout(() => {
      clear();
      if (!value && held()) later(false, HOLD);
      else set(value);
    }, delay);
  };
  return {
    // The pointer came to the button, or left it.
    button(on) {
      if (!on) resting = false;
      else if (resting) return;
      if (open) { if (on) clear(); }
      else if (on) { if (next !== true) warn(); later(true, OPEN_AFTER); }
      else clear();
    },
    // Where the pointer is while the sidebar shows: over it, or not.
    over(inside) {
      if (!open) return;
      if (inside) clear();
      else later(false, CLOSE_AFTER);
    },
    close: () => set(false),
    // A click hid the sidebar and left the pointer on the button that shows
    // it: that is no wish to see it again. rest(false): the pointer moved on.
    rest(on) { resting = on; },
    dispose: clear,
  };
}

const BUTTON = "[data-sidebar-peek]";
const MENUS = '[role="menu"], .popup-menu';
const INSIDE = `.sidebar-peek, ${BUTTON}, ${MENUS}`;
const shown = (element) => Boolean(element?.getClientRects?.().length);

// useSidebarPeek: button goes on every 展开侧栏, panel on the sidebar's
// wrapper; both only while the sidebar is collapsed.
export function useSidebarPeek(collapsed, blocked = false) {
  const [open, setOpen] = useState(false);
  // Fades only after it was opened: collapsing the sidebar hides it at once.
  const [used, setUsed] = useState(false);
  // Still fading out: until it is gone it keeps its opening in a guest's
  // picture; then nothing in it takes the pointer or the focus, whatever its
  // own styles say.
  const [fading, setFading] = useState(false);
  const pressed = useRef(false), clicked = useRef(false);
  const peek = useMemo(() => createPeek({
    onChange: (value) => { setOpen(value); setFading(!value); if (value) setUsed(true); },
    held: () => pressed.current || [...document.querySelectorAll(MENUS)].some(shown)
      || Boolean(document.activeElement?.matches?.(".sidebar-peek :is(input, textarea)")),
    warn: () => window.dispatchEvent(new Event("cage-layer-soon")),
  }), []);
  useEffect(() => peek.dispose, [peek]);
  useEffect(() => {
    if (!fading) return undefined;
    const timer = setTimeout(() => setFading(false), FADE);
    return () => clearTimeout(timer);
  }, [fading]);
  useLayoutEffect(() => {
    if (!collapsed) setUsed(false);
    if (!collapsed || blocked) peek.close();
  }, [collapsed, blocked, peek]);
  useLayoutEffect(() => {
    if (!collapsed || !clicked.current) return undefined;
    clicked.current = false;
    peek.rest(true);
    const move = (event) => {
      if (event.target?.closest?.(BUTTON)) return;
      peek.rest(false);
      window.removeEventListener("pointermove", move, true);
    };
    window.addEventListener("pointermove", move, true);
    return () => { peek.rest(false); window.removeEventListener("pointermove", move, true); };
  }, [collapsed, peek]);
  // A press on one 展开侧栏 that ends on another is a click too, and so is one
  // that ends where it began: the sidebar and the corner come and go under
  // the pointer, and the browser gives such a click to neither button.
  useEffect(() => {
    if (!collapsed) return undefined;
    let press = null, timer = 0;
    const button = (event) => event.target?.closest?.(BUTTON);
    const down = (event) => { press = event.button === 0 && button(event) ? { on: button(event), x: event.clientX, y: event.clientY } : null; };
    const up = (event) => {
      if (event.button !== 0 || !press) return;
      const { on, x, y } = press, over = button(event);
      press = null;
      if (over === on || !over && Math.hypot(event.clientX - x, event.clientY - y) > STILL) return;
      const target = on.isConnected ? on : over;
      // After the browser's own click: one that shows the sidebar ends this.
      timer = setTimeout(() => target?.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, detail: event.detail })));
    };
    window.addEventListener("mousedown", down, true);
    window.addEventListener("mouseup", up, true);
    return () => {
      clearTimeout(timer);
      window.removeEventListener("mousedown", down, true);
      window.removeEventListener("mouseup", up, true);
    };
  }, [collapsed]);
  useEffect(() => {
    if (!open) return undefined;
    const inside = (event) => Boolean(event.target?.closest?.(INSIDE));
    const move = (event) => peek.over(inside(event));
    const away = () => peek.over(false);
    // A project or a session being dragged out keeps the sidebar.
    const down = (event) => { pressed.current = inside(event); };
    const up = (event) => { pressed.current = false; peek.over(inside(event)); };
    const root = document.documentElement;
    window.addEventListener("pointermove", move, true);
    window.addEventListener("pointerdown", down, true);
    window.addEventListener("pointerup", up, true);
    window.addEventListener("pointercancel", up, true);
    root.addEventListener("pointerleave", away);
    return () => {
      pressed.current = false;
      window.removeEventListener("pointermove", move, true);
      window.removeEventListener("pointerdown", down, true);
      window.removeEventListener("pointerup", up, true);
      window.removeEventListener("pointercancel", up, true);
      root.removeEventListener("pointerleave", away);
    };
  }, [open, peek]);
  return {
    open: collapsed && open,
    inert: collapsed && !open && !(fading && used),
    // 收起侧栏 was used: by a click (detail counts them) or by a key.
    hidden: (event) => { clicked.current = event?.detail > 0; },
    className: collapsed ? `sidebar-peek${open ? " open" : ""}${used ? " used" : ""}` : "sidebar-docked",
    // A finger or a pen has no hover: it taps the button.
    button: {
      "data-sidebar-peek": "",
      onPointerEnter: (event) => { if (event.pointerType === "mouse" && !blocked) peek.button(true); },
      onPointerLeave: () => peek.button(false),
      // Pressed, it shows the sidebar for good: none floats out before that.
      onPointerDown: (event) => { if (event.button === 0) peek.button(false); },
    },
  };
}
