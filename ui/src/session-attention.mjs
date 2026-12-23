// Sessions that want the user and have not been looked at since: "approval"
// (等待确认) or "done" (已完成回复), by tab ID. They come from the events
// behind the notifications, whether or not notifications are on.
export const markAttention = (marks, event) => event?.tab_id
  ? { ...marks, [event.tab_id]: event.kind === "approval_requested" ? "approval" : "done" } : marks;

// Without the sessions on screen and those whose terminal is gone. The same
// object when nothing changes.
export function keepAttention(marks, seen, tabs) {
  const kept = Object.entries(marks).filter(([id]) => !seen.includes(id) && tabs.includes(id));
  return kept.length === Object.keys(marks).length ? marks : Object.fromEntries(kept);
}

// What one mark for several sessions says.
export function strongestAttention(marks, ids = Object.keys(marks)) {
  const kinds = ids.map((id) => marks[id]);
  return kinds.includes("approval") ? "approval" : kinds.includes("done") ? "done" : "";
}
