import { useLayoutEffect } from "react";
import { anchoredLeft, regionOf } from "./place-under.mjs";

// Places a position:fixed popup under its anchor button (anchoredLeft: left
// edges aligned under a button in the left half of its area, right edges
// otherwise), or above the button when there is no room below. The popup is placed again
// whenever its size changes (a list opening inside it, a second step).
// It writes left/top/visibility on the element directly, before paint, so the
// popup can take focus in the same commit; give it visibility:hidden in CSS.
// align "start": left edge on the button's left edge instead, for a button at
// the start of the workbench (the status bar's network item), so the popup
// stays on the workbench side of the sidebar, expanded or collapsed (12-08).
// align "center": centred on the button, but never left of the status bar
// that holds it, so it still stays off the sidebar (the network item); near
// the right edge it moves left as far as it needs (the GPU bolt). Outside
// the status bar the button's own container bounds it. A popup of a status
// bar button sits on the bar's top edge, above it.
export function useAnchoredPlacement(ref, anchor, align = "end") {
  useLayoutEffect(() => {
    const element = ref.current;
    if (!element || !anchor?.isConnected) return undefined;
    const place = () => {
      if (!anchor.isConnected) return;
      const box = anchor.getBoundingClientRect();
      const below = box.bottom + 6;
      // The larger room under or above the button, for a popup that scrolls in it.
      element.style.setProperty("--popup-room", `${Math.round(Math.max(window.innerHeight - 8 - below, box.top - 14))}px`);
      const { width, height } = element.getBoundingClientRect();
      const centred = align === "center";
      const bar = anchor.closest?.(".status-bar");
      const container = bar ?? anchor.parentElement;
      const floor = centred ? Math.max(8, container?.getBoundingClientRect().left ?? 8) : 8;
      const left = align === "end" ? anchoredLeft(box, width, window.innerWidth, regionOf(box))
        : Math.max(floor, Math.min(align === "start" ? box.left : box.left + (box.width - width) / 2, window.innerWidth - width - 8));
      const top = bar ? Math.max(8, bar.getBoundingClientRect().top - height)
        : below + height <= window.innerHeight - 8 ? below : Math.max(8, box.top - height - 6);
      // It opens away from its button (popover-in).
      element.style.setProperty("--popover-from", top < box.top ? "4px" : "-4px");
      element.style.left = `${Math.round(left)}px`;
      element.style.top = `${Math.round(top)}px`;
      element.style.visibility = "visible";
    };
    place();
    const observer = new ResizeObserver(place);
    observer.observe(element);
    // The button can still be moving when the menu opens (a keyboard shortcut
    // right after the sidebar starts collapsing), so follow it briefly.
    const until = performance.now() + 400;
    let frame = 0;
    const follow = () => {
      place();
      if (performance.now() < until) frame = requestAnimationFrame(follow);
    };
    frame = requestAnimationFrame(follow);
    return () => {
      observer.disconnect();
      cancelAnimationFrame(frame);
    };
  }, [ref, anchor, align]);
}

// What is about to open over the menus: "settings" or a "dialog". Menus are
// above both, so they close first; a popup that asks for confirmation itself
// stays under its dialog. The event comes from the dialog, so that a popup can
// tell its own.
export function closeMenus(opening, dialog = document) {
  dialog.dispatchEvent(new CustomEvent("cage-close-menus", { detail: opening, bubbles: true }));
}

// Ctrl+W closes one layer. An open menu is above the page it was opened on, so
// it hears the command first and keeps it. Returns what stops listening.
export function onCloseCommand(close) {
  const command = (event) => {
    event.stopImmediatePropagation();
    close();
  };
  document.addEventListener("cage-close-modal", command, true);
  return () => document.removeEventListener("cage-close-modal", command, true);
}

// Returns what stops listening.
export function onCloseMenus(close) {
  document.addEventListener("cage-close-menus", close);
  return () => document.removeEventListener("cage-close-menus", close);
}
