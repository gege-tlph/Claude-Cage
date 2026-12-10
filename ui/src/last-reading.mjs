import { getClientContext } from "./client-context.mjs";

// The last reading of something only a running environment can answer
// (versions, disk use), kept for when it cannot (user 12-11: with no live
// answer, stopped or failing, the last one shows). One per connection, so a
// remote host's never shows for this one; kept across restarts.
const memory = new Map();
const keyOf = (name) => `cage-last-${name}:${getClientContext()?.connection_id || "local"}`;

export function lastReading(name) {
  const key = keyOf(name);
  if (!memory.has(key)) {
    let value = null;
    try { value = JSON.parse(localStorage.getItem(key) || "null"); } catch { value = null; }
    memory.set(key, value);
  }
  return memory.get(key);
}

export function keepReading(name, value) {
  const key = keyOf(name);
  memory.set(key, value);
  try { localStorage.setItem(key, JSON.stringify(value)); } catch { /* full or blocked: memory only */ }
}
