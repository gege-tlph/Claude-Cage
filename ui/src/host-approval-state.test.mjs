import assert from "node:assert/strict";
import test from "node:test";
import {
  approvalChannelsForContext, approvalRemainingSeconds, approvalScroll, approvalTimed, approvalWaiting, durationParts,
  fileTexts, isFileRequest, lineCount, payloadText, removeApprovalFromQueue, upsertApprovalQueue,
} from "./host-approval-state.mjs";

// Ported from upstream 0a89cd51 / 28fe7ad9, with our additions.

test("the payload is the text the host checked, as it is", () => {
  assert.equal(payloadText({ kind: "command", command: "unity -batchmode -quit" }), "unity -batchmode -quit");
  assert.equal(payloadText({ kind: "tool", arguments: '{"scene":"Main","play":true}' }), '{"scene":"Main","play":true}');
  // Escaped invisible characters and duplicate keys stay as the host saw them.
  const disguised = '{"path":"x\\u202egnp.exe","path":"safe"}';
  assert.equal(payloadText({ kind: "tool", arguments: disguised }), disguised);
  assert.equal(payloadText({ kind: "tool", arguments: "{}" }), "");
  assert.equal(payloadText({ kind: "tool", arguments: "   " }), "");
  assert.equal(payloadText({ kind: "tool", arguments: "plain text payload" }), "plain text payload");
  assert.equal(payloadText(null), "");
});

test("the window listens to its own questions and, on this computer's environment, the controller's", () => {
  const runtimeURL = (path) => `/api${path}?connection=c1`;
  const desktopLocal = approvalChannelsForContext(
    { desktop_gateway: true, mode: "local", connection_id: "c1", connection: { state: "connected" } },
    runtimeURL,
  );
  assert.equal(desktopLocal.length, 2);
  assert.equal(desktopLocal[0].eventsUrl, "/api/client/approvals/events");
  assert.equal(desktopLocal[1].eventsUrl, "/api/host-tools/approvals/events?connection=c1");
  assert.equal(desktopLocal[1].respondPath("id-1"), "/host-tools/approvals/id-1");

  const desktopRemote = approvalChannelsForContext(
    { desktop_gateway: true, mode: "remote", connection_id: "r1", connection: { state: "connected" } },
    runtimeURL,
  );
  assert.equal(desktopRemote.length, 1);
  assert.equal(desktopRemote[0].respondPath("id/2"), "/client/approvals/id%2F2");

  const standalone = approvalChannelsForContext({ desktop_gateway: false, mode: "local", connection_id: "local" }, runtimeURL);
  assert.equal(standalone.length, 1);
  assert.equal(standalone[0].eventsUrl, "/api/client/approvals/events");
  assert.deepEqual(approvalChannelsForContext(null, runtimeURL), []);
});

test("a request sent again replaces itself in the queue; a resolved one leaves", () => {
  let queue = [];
  queue = upsertApprovalQueue(queue, { id: "a", command: "ls" });
  queue = upsertApprovalQueue(queue, { id: "b", command: "pwd" });
  queue = upsertApprovalQueue(queue, { id: "a", command: "ls -la", queued: 2 });
  assert.deepEqual(queue, [{ id: "a", command: "ls -la", queued: 2 }, { id: "b", command: "pwd" }]);
  queue = removeApprovalFromQueue(queue, "a");
  assert.deepEqual(queue, [{ id: "b", command: "pwd" }]);
  assert.strictEqual(removeApprovalFromQueue(queue, "missing"), queue);
  assert.strictEqual(upsertApprovalQueue(queue, { command: "no id" }), queue);
});

test("+N counts the requests in the window and those the hosts hold back", () => {
  assert.equal(approvalWaiting([]), 0);
  assert.equal(approvalWaiting([{ id: "a" }]), 0);
  assert.equal(approvalWaiting([{ id: "a", queued: 2 }]), 2);
  assert.equal(approvalWaiting([{ id: "a", queued: 1 }, { id: "b" }]), 2);
  assert.equal(approvalWaiting([{ id: "a", queued: -3 }, { id: "b", queued: "x" }]), 1);
});

test("the countdown runs to zero and stops there", () => {
  const request = { timeout_sec: 120, expires_at: 1_120_000 };
  assert.equal(approvalRemainingSeconds(request, 1_060_000), 60);
  assert.equal(approvalRemainingSeconds(request, 1_119_001), 1);
  assert.equal(approvalRemainingSeconds(request, 1_200_000), 0);
  assert.equal(approvalRemainingSeconds({ timeout_sec: 90 }), 90);
  assert.equal(approvalTimed(request), true);
  assert.equal(approvalTimed({ timeout_sec: 90 }), false);
});

test("a time limit reads the way the host writes it", () => {
  assert.equal(durationParts(0), null);
  assert.deepEqual(durationParts(45), ["{0} 秒", 45]);
  assert.deepEqual(durationParts(90), ["{0} 分 {1} 秒", 1, 30]);
  assert.deepEqual(durationParts(1800), ["{0} 分钟", 30]);
  assert.deepEqual(durationParts(21600), ["{0} 小时", 6]);
  assert.deepEqual(durationParts(8100), ["{0} 小时 {1} 分钟", 2, 15]);
});

test("a host-mode file tool shows its path and the text it writes", () => {
  const write = { kind: "tool", plugin: "commands", tool: "write_local_file", path: "/p/a.txt", content: "x\ny" };
  assert.equal(isFileRequest(write), true);
  assert.deepEqual(fileTexts(write), [["内容", "x\ny"]]);
  const edit = { kind: "tool", plugin: "commands", tool: "edit_local_file", path: "/p/a.txt", old_text: "a", new_text: "" };
  assert.deepEqual(fileTexts(edit), [["原文", "a"], ["新文", ""]]);
  assert.deepEqual(fileTexts({ kind: "tool", plugin: "commands", tool: "read_local_file", path: "/p/a.txt" }), []);
  assert.equal(isFileRequest({ kind: "tool", plugin: "clock", tool: "now", arguments: "{}" }), false);
  assert.equal(isFileRequest({ kind: "command", command: "ls" }), false);
});

test("a question taller than the dialog allows nothing until it is read to its end", () => {
  assert.deepEqual(approvalScroll({ scrollTop: 0, scrollHeight: 400, clientHeight: 400 }), { overflows: false, atEnd: true });
  assert.deepEqual(approvalScroll({ scrollTop: 0, scrollHeight: 401, clientHeight: 400 }), { overflows: false, atEnd: true });
  assert.deepEqual(approvalScroll({ scrollTop: 0, scrollHeight: 900, clientHeight: 400 }), { overflows: true, atEnd: false });
  assert.deepEqual(approvalScroll({ scrollTop: 300, scrollHeight: 900, clientHeight: 400 }), { overflows: true, atEnd: false });
  assert.deepEqual(approvalScroll({ scrollTop: 498.5, scrollHeight: 900, clientHeight: 400 }), { overflows: true, atEnd: true });
  assert.deepEqual(approvalScroll({ scrollTop: 500, scrollHeight: 900, clientHeight: 400 }), { overflows: true, atEnd: true });
  assert.deepEqual(approvalScroll(), { overflows: false, atEnd: true });
});

test("a card counts the lines of its text", () => {
  assert.equal(lineCount(""), 0);
  assert.equal(lineCount(undefined), 0);
  assert.equal(lineCount("ls"), 1);
  assert.equal(lineCount("y\n"), 1);
  assert.equal(lineCount("a\nb\n\nc"), 4);
  assert.equal(lineCount(Array.from({ length: 29 }, (_, i) => `step ${i}`).join("\n")), 29);
});
