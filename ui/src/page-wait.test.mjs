import test from "node:test";
import assert from "node:assert/strict";
import { createWait, readReason } from "./page-wait.mjs";
import { connectionErrorMessage, httpErrorMessage, localizeFailure, errorText } from "./error-message.mjs";
import { formatMessage } from "./message-catalog.mjs";
import en from "./locales/en.json" with { type: "json" };

// A clock run by hand.
function clock() {
  let time = 0, next = 1;
  const timers = new Map();
  return {
    now: () => time,
    setTimer: (run, ms) => { timers.set(next, { at: time + ms, run }); return next++; },
    clearTimer: (id) => timers.delete(id),
    go(ms) {
      const until = time + ms;
      for (;;) {
        const [id, due] = [...timers].filter(([, timer]) => timer.at <= until).sort((a, b) => a[1].at - b[1].at)[0] || [];
        if (!due) break;
        time = due.at;
        timers.delete(id);
        due.run();
      }
      time = until;
    },
    get pending() { return timers.size; },
  };
}
const watch = () => {
  const time = clock(), seen = [];
  return { time, seen, wait: createWait((shown) => seen.push([time.now(), shown]), time) };
};

test("an answer within 400 ms shows no waiting words", () => {
  const { time, seen, wait } = watch();
  wait.begin();
  time.go(399);
  wait.end();
  time.go(5_000);
  assert.deepEqual(seen, []);
  assert.equal(time.pending, 0);
});

test("the words come at 400 ms and stay at least 400 ms", () => {
  const { time, seen, wait } = watch();
  wait.begin();
  time.go(410);
  wait.end();
  time.go(389);
  assert.deepEqual(seen, [[400, true]]);
  time.go(1);
  assert.deepEqual(seen, [[400, true], [800, false]]);
});

test("words already shown long enough go at once", () => {
  const { time, seen, wait } = watch();
  wait.begin();
  time.go(3_000);
  wait.end();
  time.go(0);
  assert.deepEqual(seen, [[400, true], [3_000, false]]);
});

test("a wait that goes on is not timed again", () => {
  const { time, seen, wait } = watch();
  wait.begin();
  time.go(300);
  wait.begin();
  time.go(100);
  assert.deepEqual(seen, [[400, true]]);
  // Another one begun while the words still show keeps them.
  wait.end();
  time.go(100);
  wait.begin();
  time.go(5_000);
  assert.deepEqual(seen, [[400, true]]);
});

test("a page gone meanwhile hears nothing", () => {
  const { time, seen, wait } = watch();
  wait.begin();
  wait.dispose();
  time.go(5_000);
  assert.deepEqual(seen, []);
});

// The reason alone: the line around it already names what was being read.
const english = (template, ...values) => formatMessage(en[template] || template, ...values);
for (const [language, tr] of [["zh", formatMessage], ["en", english]]) {
  const failure = (status, body, type = "text/plain; charset=utf-8") =>
    Object.assign(new Error(httpErrorMessage("/proxy", status, body, type, "GET", tr)), { status });
  test(`why a page could not be read (${language})`, () => {
    const lost = new Error(connectionErrorMessage("/proxy", "GET", tr));
    assert.equal(readReason("/proxy", lost, tr), tr("与 Cage lite 后台的连接已中断"));
    assert.equal(readReason("/proxy", failure(502, "<html>", "text/html"), tr), tr("后台未能连接环境内的服务。请确认环境已启动，再检查环境组件状态。"));
    assert.equal(readReason("/proxy", failure(400, "代理配置已损坏"), tr), "代理配置已损坏");
    const invalid = new Error(localizeFailure(tr, errorText.invalidResponse, "读取代理设置"));
    assert.equal(readReason("/proxy", invalid, tr), tr("后台返回的结果格式无效"));
  });
}
