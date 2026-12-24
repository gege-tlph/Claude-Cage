// Sessions that want the user and have not been looked at since: "approval"
// (等待确认), "unanswered" or "done" (已完成回复), by tab ID. They come from the
// events behind the notifications, whether or not notifications are on.
// "unanswered" is a question about this computer (host-approval-modal.jsx)
// refused because nobody answered in time. It shows as "approval", but the
// session goes on without the answer and soon finishes: that does not take the
// place of what the user has missed.
const MARKS = { approval_requested: "approval", approval_expired: "unanswered" };
export const markAttention = (marks, event) => event?.tab_id && marks[event.tab_id] !== "unanswered"
  ? { ...marks, [event.tab_id]: MARKS[event.kind] || "done" } : marks;

// Without the sessions on screen and those whose terminal is gone. The same
// object when nothing changes.
export function keepAttention(marks, seen, tabs) {
  const kept = Object.entries(marks).filter(([id]) => !seen.includes(id) && tabs.includes(id));
  return kept.length === Object.keys(marks).length ? marks : Object.fromEntries(kept);
}

export const shownMark = (kind) => kind === "unanswered" ? "approval" : kind;

// What one mark for several sessions says.
export function strongestAttention(marks, ids = Object.keys(marks)) {
  const kinds = ids.map((id) => shownMark(marks[id]));
  return kinds.includes("approval") ? "approval" : kinds.includes("done") ? "done" : "";
}
