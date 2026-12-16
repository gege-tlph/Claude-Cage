// The address bar puts its tab's address back after a navigation that stopped
// without a new page (a 204 answer, a download): Chromium then keeps the
// tab's address, while the field still holds what was opened.
//
// Only an edit made after the last opened address keeps the field as it is;
// every way of opening an address (Enter, Ctrl+Enter, a suggestion) clears
// the edit. A focused field is not changed: the restore waits until the
// field loses focus, and is dropped when an edit was made by then.
//
// Called while rendering, with that render's state: seen is the loading
// state already handled, waiting a restore held back by focus. Returns the
// changes to make: seen, waiting, and show (put the tab's address back).
export function addressRestore({ seen, loading, edited, focused, waiting }) {
  const changes = {};
  const now = Boolean(loading);
  if (seen !== now) {
    changes.seen = now;
    if (seen && !edited) {
      if (focused) changes.waiting = waiting = true;
      else changes.show = true;
    }
  }
  if (waiting && !focused) {
    changes.waiting = false;
    if (!edited) changes.show = true;
  }
  return changes;
}
