// What a notice (notice.jsx) shows. Pure so it can be tested without React.

const states = { error: "fail", success: "done", busy: "busy", info: "info" };

// noticeState is the notice's icon: "fail", "busy", "done" or "info". What is
// said here has its tone; without one the text decides, as for a few that come
// from the desktop apps.
export function noticeState(text, tone = "") {
  if (states[tone]) return states[tone];
  if (/^正在/.test(text)) return "busy";
  if (/失败|未能|无法|不能|未完成|未收到|未就绪|尚未|没有可|不支持|不存在|超时|错误|请.*重试|fail|couldn't|can't|unable|error|try again/i.test(text)) return "fail";
  if (/已(复制|粘贴|传递|保存|刷新|恢复|交给)|(copied|pasted|saved|restored|refreshed)\b/i.test(text)) return "done";
  return "info";
}

// noticeParts splits a notice at its first line break: what happened, and
// under it the rest. Most have only the first part.
export function noticeParts(text) {
  const [title, ...rest] = String(text).split("\n");
  return { title, body: rest.join(" ").trim() };
}

// How long a notice stays, in ms: a failure takes longer to read and may need
// something done, as does one that offers a step back; a success only confirms
// what was just done.
export const noticeTime = (state, action = null) => action ? 10_000 : ({ fail: 10_000, done: 2500 })[state] ?? 4500;

// How long it takes to fade out.
export const LEAVE_MS = 130;

// nextNotices is what shows ({ card, kept }) after something more was said.
// "quiet" shows no card: its result is on screen, and it is only heard. A
// failure gives way to another failure only, until it is over. What offers a
// step back is kept, the last one, when it comes during a failure or something
// else takes its place: its button is on its card only, which shows once the
// other is over.
export function nextNotices({ card, kept }, next) {
  if (next.state === "quiet") return { card, kept };
  if (card?.state === "fail" && !card.leaving && next.state !== "fail") return { card, kept: next.action ? next : kept };
  return { card: next, kept: next.action ? null : card?.action && !card.leaving ? card : kept };
}

// noticesAfter is what shows once the card has gone.
export const noticesAfter = ({ kept }) => ({ card: kept, kept: null });
