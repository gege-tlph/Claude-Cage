import { useEffect, useLayoutEffect, useRef } from "react";

// The terminal input that has the keyboard, or null.
export const typingIn = () => {
  const node = document.activeElement;
  return node?.closest?.(".xterm") ? node : null;
};

// What the mouse is pressed on beside a terminal: the buttons of the sidebar
// and the status bar, and the one that shows the sidebar again, with the
// corner around it. A right click, which opens a menu or nothing, counts
// anywhere on the two but in a field.
const buttons = ':is(.workspace-sidebar, .status-bar) :is(button, a[href], [role="button"]), .sidebar-toggle, [data-sidebar-peek]';
const areas = ".workspace-sidebar, .status-bar, .sidebar-toggle";
const beside = (event) => event.button === 0 ? event.target.closest?.(buttons)
  : event.button === 2 && event.target.closest?.(areas) && !event.target.closest("input, textarea");

// 展开侧栏 and 收起侧栏, with the corner around the button; and what a click on
// 展开侧栏 can bring under the pointer: a sub-panel's 返回 is at its place once
// the sidebar stands beside the page.
const toggles = ".sidebar-toggle, [data-sidebar-peek]";
const underToggles = `${toggles}, .sidebar-submenu .sidebar-top`;

// What takes the keyboard shows it in every case, however it got it.
const field = "input, textarea, select, [contenteditable]";

// Whether a field away from the terminals has the keyboard, as the address bar
// or a new name: a terminal that gets ready does not take it from there. Not
// what an environment's screen types with (remote-input.js), nor a field gone
// from the page, which loses the keyboard only with the next frame.
export const typingElsewhere = () => {
  const node = document.activeElement;
  return Boolean(node?.matches?.(field) && !node.closest(".xterm, .remote-text-input") && node.getClientRects().length);
};

// The terminal a menu could not give the keyboard back to, as what was opened
// from it, or by the click that closed it, has the focus: that one owes it now.
// It can be open already (layers), or come until the click is over: some menus
// close as the button goes down.
const layers = new Set();
let owed = null, pressing = false;
const forgive = () => setTimeout(() => { if (!pressing) owed = null; });
const owe = (terminal, at) => {
  owed = terminal;
  forgive();
  for (const { typed, holds } of layers) if (holds(at)) typed.current ||= terminal;
};
export const typingOwed = () => owed;

// Habits of the hand, for the whole page:
// - A button pressed beside the terminal being typed in leaves the keyboard
//   there: typing goes on, and an input method keeps what it is composing.
//   Buttons reached with the keyboard keep it, as ever.
// - What such a press opens shows no focus ring until a key is pressed. The
//   browser takes the focus for the keyboard's, as it comes from a field; only
//   the call that moves it can tell (focusVisible), and those are everywhere.
// - A double click opens a menu, a list or a sub-panel of the sidebar once, and
//   folds or shows the sidebar once. Its second click would undo that, or fall
//   on what is there now.
export function MouseHabits() {
  useEffect(() => {
    let held = false, first = null;
    const press = (event) => {
      if (event.detail < 2) first = null;
      held = Boolean(typingIn() && beside(event));
      if (held || overtaken(event)) event.preventDefault();
    };
    // The first click brought a sub-panel over the sidebar it was made on, or
    // the button that undoes it under the pointer. A press that ended without
    // a click, or elsewhere, brought nothing.
    const overtaken = (event) => event.detail > 1 && (first?.closest?.(".workspace-sidebar[inert]")
      || first?.closest?.(toggles) && event.target.closest?.(underToggles));
    const click = (event) => {
      if (event.detail < 2) first = event.target;
      if (event.detail < 2 || !event.target.closest?.('button:is([aria-haspopup], [role="combobox"])') && !overtaken(event)) return;
      event.preventDefault();
      event.stopPropagation();
    };
    const key = () => { held = false; };
    const down = () => { pressing = true; };
    const up = () => { pressing = false; forgive(); };
    const { focus } = HTMLElement.prototype;
    HTMLElement.prototype.focus = function (options) {
      return focus.call(this, held && !this.matches(field) ? { focusVisible: false, ...options } : options);
    };
    document.addEventListener("mousedown", press, true);
    document.addEventListener("click", click, true);
    document.addEventListener("keydown", key, true);
    document.addEventListener("pointerdown", down, true);
    for (const end of ["pointerup", "pointercancel"]) document.addEventListener(end, up, true);
    return () => {
      HTMLElement.prototype.focus = focus;
      document.removeEventListener("mousedown", press, true);
      document.removeEventListener("click", click, true);
      document.removeEventListener("keydown", key, true);
      document.removeEventListener("pointerdown", down, true);
      for (const end of ["pointerup", "pointercancel"]) document.removeEventListener(end, up, true);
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
  useEffect(() => {
    if (!open) return undefined;
    typed.current ||= typingOwed();
    const holds = (at) => Boolean(layer.current?.contains(at) || opener?.contains(at)), own = { typed, holds };
    layers.add(own);
    return () => {
      layers.delete(own);
      const terminal = typed.current, at = document.activeElement;
      if (!terminal?.isConnected) return;
      if (at === document.body || holds(at)) terminal.focus({ preventScroll: true });
      else owe(terminal, at);
    };
  }, [open]);
  return typed;
}
