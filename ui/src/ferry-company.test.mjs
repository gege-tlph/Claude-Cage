import assert from "node:assert/strict";
import test from "node:test";
import { exitInUse, expiryText, helpView, trafficText } from "./ferry-company.mjs";

const GB = 1024 ** 3;

test("the month's traffic, with a quota when there is one", () => {
  assert.equal(trafficText({ used: [GB, GB / 2], quota: 0 }), "1.5 GB");
  assert.equal(trafficText({ used: [20 * GB, GB], quota: 100 * GB }), "21 GB / 100 GB");
  assert.equal(trafficText(null), "0.0 GB");
});

test("when the account ends", () => {
  const now = new Date(2026, 11, 30);
  const at = (...date) => new Date(...date).getTime() / 1000;
  assert.deepEqual(expiryText({ expire_at: 0 }, now), ["永久"]);
  assert.deepEqual(expiryText({ expire_at: at(2027, 0, 5) }, now), ["2027-01-05"]);
  assert.deepEqual(expiryText({ expire_at: at(2026, 10, 5) }, now), ["{0} 已到期", "2026-11-05"]);
});

test("only the company's own exit counts as one", () => {
  const proxy = { selected: "n2", sources: [{ id: "a", nodes: [{ id: "n2", name: "airport" }] }, { id: "f", nodes: [{ id: "n1", name: "JP" }] }] };
  assert.equal(exitInUse({ source: "f" }, proxy), null);
  assert.equal(exitInUse({ source: "f" }, { ...proxy, selected: "n1" }).name, "JP");
  assert.equal(exitInUse({}, null), null);
});

test("a request for help", () => {
  const now = new Date(2026, 11, 30, 12);
  assert.deepEqual(helpView({ state: "open", at: new Date(2026, 11, 30, 9, 5).getTime() / 1000 }, now), { state: "info", label: "待处理", at: "09:05" });
  assert.equal(helpView({ state: "done", at: 0 }, now).label, "已处理");
});
