import { useSyncExternalStore } from "react";

// The failures the user closed on the page of an application, for this
// window: the job it was, an opening or closing that was none (op), and a run
// that ended by itself (run). Kept outside the page, so closed stays closed
// when the page is opened again, and the application's row in the sidebar
// drops its mark with the card. key: "default" for Claude Desktop,
// "<plugin>/<app>" for a plugin's application, the instance's id for an
// account's browser and a numbered Desktop.
const NONE = Object.freeze({ job: "", op: "", run: "" });
let closed = {};
const listeners = new Set();
const subscribe = (listener) => {
  listeners.add(listener);
  return () => listeners.delete(listener);
};

export function closeFailures(key, next) {
  closed = { ...closed, [key]: { ...NONE, ...closed[key], ...next } };
  for (const listener of listeners) listener();
}

export function useClosedFailures() {
  return useSyncExternalStore(subscribe, () => closed);
}

export const closedFailure = (all, key) => all[key] || NONE;
