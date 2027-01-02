import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { formatMessage, setMessages } from "./message-catalog.mjs";
import { MARKET_POLLS, marketAnswer, marketKept, marketOffer, marketQuery, marketRequestFailed } from "./plugin-market-state.mjs";

const kept = { fetched: "2026-12-01T00:00:00Z", entries: [{ name: "kept", version: "1.0.0" }] };

test("asking again only waits for the host's read; 刷新 reads now", () => {
  assert.equal(marketQuery(false, false), "");
  assert.equal(marketQuery(false, true), "?poll=1");
  assert.equal(marketQuery(true, false), "?refresh=1");
});

test("reads that fail one after another: the kept list with the failure, nothing turns", () => {
  let step = marketAnswer({ ...kept, refreshing: true }, 0);
  assert.equal(step.again, true);
  assert.equal(step.market.refreshing, true);
  step = marketAnswer({ ...kept, error: "读取插件市场失败" }, 1);
  assert.equal(step.again, false);
  assert.equal(step.market.refreshing, false);
  assert.equal(step.market.loading, false);
  assert.deepEqual(step.market.entries, kept.entries);
  assert.equal(step.market.error, "读取插件市场失败");
  step = marketAnswer({ ...kept, error: "读取插件市场失败" }, 0);
  assert.equal(step.again, false);
  assert.equal(step.market.error, "读取插件市场失败");
});

test("a failed read, then a good one: the failure goes with the new list", () => {
  const failed = marketAnswer({ ...kept, error: "读取插件市场失败" }, 1).market;
  assert.equal(failed.error, "读取插件市场失败");
  const fresh = { fetched: "2026-12-17T00:00:00Z", entries: [{ name: "kept", version: "2.0.0" }] };
  const step = marketAnswer(fresh, 0);
  assert.equal(step.again, false);
  assert.equal(step.market.error, undefined);
  assert.deepEqual(step.market.entries, fresh.entries);
});

test("the last time the page asks, 刷新 stops turning", () => {
  const step = marketAnswer({ ...kept, refreshing: true }, MARKET_POLLS);
  assert.equal(step.again, false);
  assert.equal(step.market.refreshing, false);
  assert.equal(marketAnswer({ ...kept, refreshing: true }, MARKET_POLLS - 1).again, true);
});

test("a request that fails keeps the list shown and stops turning", () => {
  const previous = { ...kept, refreshing: true, loading: false, loaded: true };
  const failed = marketRequestFailed(previous, Object.assign(new Error("连接已断开"), { status: 0 }));
  assert.equal(failed.refreshing, false);
  assert.deepEqual(failed.entries, kept.entries);
  assert.equal(failed.error, "连接已断开");
  const afterRead = marketRequestFailed({ ...previous, failure: { lead: "读取插件市场失败" }, error: "读取插件市场失败" }, new Error("连接已断开"));
  assert.equal(afterRead.failure, undefined);
  assert.equal(afterRead.error, "连接已断开");
  const missing = marketRequestFailed(previous, Object.assign(new Error("not found"), { status: 404 }));
  assert.equal(missing.missing, true);
  assert.equal(missing.error, "");
  assert.equal(missing.refreshing, false);
});

test("a failed read says which list the page still shows", () => {
  const tr = (text, ...values) => formatMessage(text, ...values);
  const time = new Date("2026-12-17T06:05:00Z").toLocaleString("zh-CN");
  assert.equal(marketKept("2026-12-17T06:05:00Z", tr, "zh-CN"), `（保留 ${time} 的列表）`);
  assert.equal(marketKept("", tr, "zh-CN"), "（还没有列表）");
  assert.equal(marketKept(undefined, tr, "zh-CN"), "（还没有列表）");
  assert.equal(marketKept("not a time", tr, "zh-CN"), "（还没有列表）");
});

test("a failed read reads in English", (t) => {
  const english = JSON.parse(readFileSync(new URL("./locales/en.json", import.meta.url), "utf8"));
  const tr = (text, ...values) => formatMessage(Object.hasOwn(english, text) ? english[text] : text, ...values);
  setMessages(english);
  t.after(() => setMessages({}));
  const parts = [
    "读取插件市场失败", "原因是插件市场返回 HTTP 503", "原因是插件列表无法识别", "原因是插件市场 30 秒内没有响应", "原因是连不上插件市场",
    "稍后重试", "检查主机网络或代理后重试",
  ];
  for (const part of parts) assert.doesNotMatch(localizeBackendMessage(part, tr), /\p{Script=Han}/u, part);
  assert.equal(localizeBackendMessage("原因是插件市场返回 HTTP 503", tr), "the plugin market answered HTTP 503");
  assert.doesNotMatch(marketKept("2026-12-17T06:05:00Z", tr, "en"), /\p{Script=Han}/u);
  assert.equal(marketKept("", tr, "en"), " (no list yet)");
});

test("a market entry keeps the project it is built on", () => {
  const project = { project: "computer-use-mcp", version: "2.1", license: "MIT" };
  assert.deepEqual(marketOffer({ name: "a", source: project }, 3), { name: "a", downloads: 3, upstream: project, source: "market" });
  assert.deepEqual(marketOffer({ name: "b" }), { name: "b", upstream: undefined, source: "market" });
});
