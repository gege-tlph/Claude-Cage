import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { APP_PAGE_TOOLS, DESKTOP_PAGE_TOOLS, appOpening, desktopOpening, failurePlace, jobAction, requestFailure, runFailed, runFailure, runID, windowOpening } from "./app-page-failure.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { setMessages } from "./message-catalog.mjs";

const english = JSON.parse(readFileSync(new URL("./locales/en.json", import.meta.url), "utf8"));

test("a row marks its window's opening, and the failure until its card is closed", () => {
  const job = { id: "a", kind: "claude-desktop-start", running: true };
  assert.equal(desktopOpening(job), "opening");
  assert.equal(desktopOpening({ ...job, running: false, error: "x" }), "failed");
  assert.equal(desktopOpening({ ...job, running: false, error: "x" }, "a"), "");
  assert.equal(desktopOpening({ ...job, running: false, error: "x", canceled: true }), "");
  assert.equal(desktopOpening({ ...job, running: false }), "");
  assert.equal(desktopOpening({ ...job, kind: "claude-desktop-update", error: "x", running: false }), "");
  assert.equal(desktopOpening(undefined), "");
  // An application says the same from its status, whoever reads it.
  const opening = windowOpening({ action: "start", op: "1", busy: true });
  assert.deepEqual(opening, { op: "1", state: "opening" });
  assert.equal(appOpening(opening), "opening");
  const failed = windowOpening({ action: "start", op: "1", busy: false, error: "x" });
  assert.equal(appOpening(failed), "failed");
  assert.equal(appOpening(failed, "1"), "");
  assert.equal(appOpening(failed, "0"), "failed");
  assert.equal(windowOpening({ action: "stop", op: "2", error: "x" }), null);
  assert.equal(windowOpening({ action: "start", op: "3" }), null);
  assert.equal(windowOpening(null), null);
  assert.equal(appOpening(undefined), "");
});

test("the card is on the veil, or above what still goes on", () => {
  const failure = { lead: "打开 Claude Desktop 失败" };
  assert.equal(failurePlace(null, {}), "");
  assert.equal(failurePlace(failure, {}), "veil");
  assert.equal(failurePlace(failure, { running: true }), "top");
  assert.equal(failurePlace(failure, { working: true }), "top");
  // Not before the state is read: the card would move from one to the other.
  assert.equal(failurePlace(failure, { reading: true }), "");
});

test("a failed opening can be tried again", () => {
  const session = { level: "error", lead: "打开 Claude Desktop 失败", reason: "原因是环境的桌面会话没有启动", next: "重启环境", tools: ["restart", "diagnostics"] };
  assert.deepEqual(requestFailure({ error: "joined", failure: session }, "Claude Desktop", DESKTOP_PAGE_TOOLS).tools, ["restart", "open-desktop", "diagnostics"]);
  // A tool that opens it on its way stays the only one.
  for (const tools of [["open-desktop", "log"], ["install-desktop"], ["reopen-desktop"], ["repair-desktop"]])
    assert.deepEqual(requestFailure({ failure: { ...session, tools } }, "Claude Desktop", DESKTOP_PAGE_TOOLS).tools, tools);
  // Another action's failure keeps its own tools.
  assert.deepEqual(requestFailure({ failure: session, action: "update" }, "Claude Desktop", DESKTOP_PAGE_TOOLS).tools, session.tools);
  assert.deepEqual(session.tools, ["restart", "diagnostics"]);
});

test("an error without three parts names its action and is quoted", () => {
  const failure = requestFailure({ error: "connect ECONNREFUSED", action: "start" }, "Codex", APP_PAGE_TOOLS);
  assert.equal(failure.lead, "打开 Codex 失败");
  assert.equal(failure.raw, "connect ECONNREFUSED");
  assert.deepEqual(failure.tools, ["open-app", "diagnostics", "log"]);
  assert.equal(requestFailure({ error: "x", action: "update" }, "Claude Desktop", DESKTOP_PAGE_TOOLS).lead, "更新 Claude Desktop 失败");
  // Three parts joined into one text come apart again; parts that name no
  // operation get the page's.
  const joined = requestFailure({ error: "更新 Codex 失败，原因是网络中断。解决建议：重试。", action: "update" }, "Codex", APP_PAGE_TOOLS);
  assert.deepEqual([joined.lead, joined.reason, joined.next, joined.tools], ["更新 Codex 失败", "原因是网络中断", "重试", ["update-app", "diagnostics", "log"]]);
  assert.equal(requestFailure({ error: "x", failure: { reason: "原因是网络中断", tools: ["log"] }, action: "repair" }, "Codex", APP_PAGE_TOOLS).lead, "修复 Codex 失败");
  assert.deepEqual(requestFailure({ error: "x", action: "remove" }, "Codex", APP_PAGE_TOOLS).tools, ["diagnostics", "log"]);
  assert.equal(jobAction({ kind: "claude-desktop-repair" }), "repair");
  assert.equal(jobAction({ kind: "desktop-app-install" }), "install");
});

test("a run that ended by itself names the cause with its number", () => {
  const say = (state) => runFailure(state, "Codex", APP_PAGE_TOOLS);
  const oom = say({ failure_reason: "oom-kill", failure_status: 9, memory_mib: 4096 });
  assert.equal(oom.lead + "，" + oom.reason, "Codex 已被系统关闭，原因是环境内存不足（共 4.0 GB）");
  assert.deepEqual(oom.tools, ["settings:resources", "open-app"]);
  assert.equal(say({ failure_reason: "oom-kill" }).reason, "原因是环境内存不足");
  const line = (state) => { const f = say(state); return f.lead + "，" + f.reason + (f.raw ? ` ${f.raw}` : ""); };
  assert.equal(line({ failure_reason: "exit-code", failure_status: 1 }), "Codex 意外退出，原因是程序以退出码 1 结束");
  assert.equal(line({ failure_reason: "exit-code", failure_status: 255 }), "Codex 意外退出，原因是程序以退出码 255 结束");
  // The shell's 128 and the signal.
  assert.equal(line({ failure_reason: "exit-code", failure_status: 133 }), "Codex 意外退出，原因是程序被信号 5 结束");
  assert.equal(line({ failure_reason: "exit-code", failure_status: 137 }), "Codex 意外退出，原因是程序被信号 9 结束");
  assert.equal(line({ failure_reason: "signal", failure_status: 11 }), "Codex 意外退出，原因是程序被信号 11 结束");
  assert.equal(line({ failure_reason: "timeout" }), "Codex 未能启动，原因是启动超时");
  assert.equal(line({ failure_reason: "start-limit-hit" }), "Codex 未能启动，原因是短时间内反复退出");
  assert.equal(line({ failure_reason: "resources" }), "Codex 未能启动，原因未识别 resources");
  assert.equal(line({}), "Codex 未能启动，原因未识别");
  assert.deepEqual(say({}).tools, ["open-app", "repair-app", "diagnostics"]);
});

test("a closed card stays closed for that run alone", () => {
  const state = { installed: true, failed: true, running: false, failure_id: "run1" };
  assert.equal(runFailed(state), true);
  assert.equal(runFailed(state, runID(state)), false);
  assert.equal(runFailed({ ...state, failure_id: "run2" }, "run1"), true);
  assert.equal(runFailed({ ...state, failure_id: "" }, runID({})), false);
  assert.equal(runFailed({ ...state, running: true }), false);
  assert.equal(runFailed({ ...state, installed: false }), false);
  assert.equal(runFailed(null), false);
});

test("every text of the cards has English", (t) => {
  setMessages(english);
  t.after(() => setMessages({}));
  const failures = ["oom-kill", "exit-code", "signal", "timeout", "start-limit-hit", ""].flatMap((failure_reason) =>
    [0, 4096].map((memory_mib) => runFailure({ failure_reason, failure_status: 1, memory_mib }, "Codex", APP_PAGE_TOOLS)));
  for (const action of ["start", "stop", "install", "update", "repair", "remove", "clear", "cancel"])
    for (const title of ["Codex", "Claude Desktop"]) failures.push(requestFailure({ error: "x", action }, title, APP_PAGE_TOOLS));
  for (const failure of failures) for (const part of [failure.lead, failure.reason, failure.next])
    assert.doesNotMatch(localizeBackendMessage(part), /\p{Script=Han}/u, part);
});
