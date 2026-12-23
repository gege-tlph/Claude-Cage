import { useEffect, useLayoutEffect, useRef } from "react";

// The terminal input that has the keyboard, or null.
export const typingIn = () => {
  const node = document.activeElement;
  return node?.closest?.(".xterm") ? node : null;
};

// What the mouse is pressed on beside a terminal: the buttons of the sidebar
// and the status bar, and the one that shows the sidebar again. A right click,
// which opens a menu or nothing, counts anywhere on the two but in a field.
const buttons = ':is(.workspace-sidebar, .status-bar) :is(button, a[href], [role="button"]), .sidebar-toggle';
const areas = ".workspace-sidebar, .status-bar, .sidebar-toggle";
const beside = (event) => event.button === 0 ? event.target.closest?.(buttons)
  : event.button === 2 && event.target.closest?.(areas) && !event.target.closest("input, textarea");

// What takes the keyboard shows it in every case, however it got it.
const field = "input, textarea, select, [contenteditable]";

// Habits of the hand, for the whole page:
// - A button pressed beside the terminal being typed in leaves the keyboard
//   there: typing goes on, and an input method keeps what it is composing.
//   Buttons reached with the keyboard keep it, as ever.
// - What such a press opens shows no focus ring until a key is pressed. The
//   browser takes the focus for the keyboard's, as it comes from a field; only
//   the call that moves it can tell (focusVisible), and those are everywhere.
// - A double click opens a menu, a list or a sub-panel of the sidebar once. Its
//   second click would close it again, or fall on what is there now.
export function MouseHabits() {
  useEffect(() => {
    let held = false, first = null;
    const press = (event) => {
      if (event.detail < 2) first = event.target;
      held = Boolean(typingIn() && beside(event));
      if (held || overtaken(event)) event.preventDefault();
    };
    // The first click brought a sub-panel over the sidebar it was made on.
    const overtaken = (event) => event.detail > 1 && first?.closest?.(".workspace-sidebar[inert]");
    const click = (event) => {
      if (event.detail < 2 || !event.target.closest?.('button:is([aria-haspopup], [role="combobox"])') && !overtaken(event)) return;
      event.preventDefault();
      event.stopPropagation();
    };
    const key = () => { held = false; };
    const { focus } = HTMLElement.prototype;
    HTMLElement.prototype.focus = function (options) {
      return focus.call(this, held && !this.matches(field) ? { focusVisible: false, ...options } : options);
    };
    document.addEventListener("mousedown", press, true);
    document.addEventListener("click", click, true);
    document.addEventListener("keydown", key, true);
    return () => {
      HTMLElement.prototype.focus = focus;
      document.removeEventListener("mousedown", press, true);
      document.removeEventListener("click", click, true);
      document.removeEventListener("keydown", key, true);
    };
  }, []);
  return null;
}

// A menu or panel opened with the mouse beside a terminal gives the keyboard
// back to it when it closes, unless something else took it meanwhile. layer
// is a ref to what opens, or to what holds it and its button; opener is the
// button when it lies elsewhere. Call it before the effect that moves the
// focus into the layer. Returns a ref: set to null, the keyboard stays where
// it is.
export function useTypingBack(open, layer, opener) {
  const typed = useRef(null);
  useLayoutEffect(() => { if (open) typed.current = typingIn(); }, [open]);
  // Not in a layout effect's cleanup: React puts the focus back where it was
  // at the end of a commit that moves it.
  useEffect(() => open ? () => {
    const terminal = typed.current, at = document.activeElement;
    if (!terminal?.isConnected) return;
    if (at === document.body || layer.current?.contains(at) || opener?.contains(at)) terminal.focus({ preventScroll: true });
  } : undefined, [open]);
  return typed;
}
