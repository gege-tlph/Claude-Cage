// State for the approval questions shown in the Cage lite window (upstream
// 0a89cd51, 28fe7ad9, dda5db38 and 70de0628), in our words.

// payloadText is the text the host checked, shown as it is: decoding the
// JSON would turn an escaped invisible or bidirectional character into a
// real one and fold duplicate keys (28fe7ad9).
export function payloadText(request) {
  if (!request || typeof request !== "object") return "";
  if (request.kind === "command") return typeof request.command === "string" ? request.command : "";
  const raw = typeof request.arguments === "string" ? request.arguments.trim() : "";
  return raw === "{}" ? "" : raw;
}

// A request that takes the place of another must not inherit a click aimed
// at the one before it (28fe7ad9).
export const approvalAllowDelayMs = 500;

// The event streams a window listens to: this computer's own questions, and,
// for a desktop window on this computer's environment, the controller's.
export function approvalChannelsForContext(context, runtimeURL) {
  if (!context || typeof context !== "object") return [];
  const channels = [{
    key: "client",
    eventsUrl: "/api/client/approvals/events",
    respondPath: (id) => `/client/approvals/${encodeURIComponent(id)}`,
  }];
  if (context.desktop_gateway && context.mode === "local" && context.connection?.state === "connected" && typeof runtimeURL === "function") {
    channels.push({
      key: `runtime:${context.connection_id || "local"}`,
      eventsUrl: runtimeURL("/host-tools/approvals/events"),
      respondPath: (id) => `/host-tools/approvals/${encodeURIComponent(id)}`,
    });
  }
  return channels;
}

export function upsertApprovalQueue(queue, entry) {
  if (!entry?.id) return queue;
  const index = queue.findIndex((item) => item.id === entry.id);
  if (index < 0) return [...queue, entry];
  const next = queue.slice();
  next[index] = { ...next[index], ...entry };
  return next;
}

export function removeApprovalFromQueue(queue, id) {
  if (!id) return queue;
  const next = queue.filter((item) => item.id !== id);
  return next.length === queue.length ? queue : next;
}

// approvalWaiting is how many requests wait behind the one shown ("+N"):
// those in this window's queue, and those each host holds back behind the
// one it sent.
export function approvalWaiting(queue) {
  if (!Array.isArray(queue) || !queue.length) return 0;
  return queue.reduce((sum, item) => sum + 1 + Math.max(0, Number(item?.queued) || 0), 0) - 1;
}

export function approvalRemainingSeconds(request, now = Date.now()) {
  if (typeof request?.expires_at === "number" && Number.isFinite(request.expires_at)) return Math.max(0, Math.ceil((request.expires_at - now) / 1000));
  return request?.timeout_sec > 0 ? Math.ceil(request.timeout_sec) : 0;
}

// approvalTimed says whether the request ends on its own, so the deny button
// counts down and the window refuses it at zero.
export function approvalTimed(request) {
  return typeof request?.expires_at === "number" && Number.isFinite(request.expires_at) && request.expires_at > 0;
}

// durationParts splits seconds the way the host writes a time limit: the
// template and its values, for the window's translation.
export function durationParts(seconds) {
  const total = Math.round(Number(seconds) || 0);
  if (total <= 0) return null;
  if (total < 60) return ["{0} 秒", total];
  if (total < 3600) return total % 60 ? ["{0} 分 {1} 秒", Math.floor(total / 60), total % 60] : ["{0} 分钟", total / 60];
  const minutes = Math.floor(total / 60) % 60;
  return minutes ? ["{0} 小时 {1} 分钟", Math.floor(total / 3600), minutes] : ["{0} 小时", Math.floor(total / 3600)];
}

// The file a host-mode file tool reads or writes, and the text it writes.
export function fileTexts(request) {
  if (request?.kind !== "tool") return [];
  const cards = [];
  if (typeof request.content === "string" && request.tool === "write_local_file") cards.push(["内容", request.content]);
  if (request.tool === "edit_local_file") {
    cards.push(["原文", typeof request.old_text === "string" ? request.old_text : ""]);
    cards.push(["新文", typeof request.new_text === "string" ? request.new_text : ""]);
  }
  return cards;
}

// A host-mode file tool shows its path and text instead of arguments.
export function isFileRequest(request) {
  return request?.kind === "tool" && request.plugin === "commands" && typeof request.path === "string" && request.path !== "";
}

// approvalScroll reads where the body of the question is scrolled: whether
// what it shows is taller than the dialog, and whether the user has reached
// its end. Until then the answers that allow wait: nothing below the fold can
// be agreed to unseen. A pixel or two of slack covers fractional sizes.
export function approvalScroll({ scrollTop = 0, scrollHeight = 0, clientHeight = 0 } = {}) {
  const overflows = scrollHeight - clientHeight > 1;
  return { overflows, atEnd: !overflows || scrollTop + clientHeight >= scrollHeight - 2 };
}

// lineCount is how many lines a card's text has, a final line break aside.
export function lineCount(text) {
  if (typeof text !== "string" || text === "") return 0;
  return text.replace(/\r?\n$/, "").split("\n").length;
}
