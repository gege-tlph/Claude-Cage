import test from "node:test";
import assert from "node:assert/strict";
import { changesRegion, exitRegion, pickRelay, regionDistance } from "./relay-pick.mjs";

const candidates = [
  { id: "hk", name: "🇭🇰 香港 01" },
  { id: "au1", name: "澳大利亚 悉尼 01" },
  { id: "au2", name: "🇦🇺 Sydney 02" },
  { id: "jp", name: "日本 东京" },
  { id: "info", name: "剩余流量：100 GB" },
];
const results = [
  { node_id: "hk", delay: 40 },
  { node_id: "au1", delay: 180 },
  { node_id: "au2", delay: 150 },
  { node_id: "jp", error: "测速超时" },
  { node_id: "info", error: "上游失败" },
];

test("the relay is the fastest working node in the exit's region", () => {
  assert.deepEqual(pickRelay({ region: "AU", candidates, results }), { node: candidates[2], delay: 150, sameRegion: true, region: "AU" });
});

test("without a node in the region the nearest region's fastest node is used, and says so", () => {
  // From the US, Hong Kong is nearer than Sydney.
  assert.deepEqual(pickRelay({ region: "US", candidates, results }), { node: candidates[0], delay: 40, sameRegion: false, region: "HK" });
  // No region to be near to: the fastest.
  assert.deepEqual(pickRelay({ region: "", candidates, results }), { node: candidates[0], delay: 40, sameRegion: false, region: "HK" });
});

// 2026-11-30: an Australian exit behind a subscription with no Australian
// node. The fastest from this computer (the US) is the farthest from the
// exit; Singapore is the nearest, then Hong Kong, then Japan.
test("the nearest region goes first, however fast a far one is from here", () => {
  const relays = [
    { id: "us", name: "🇺🇸 美国 01" },
    { id: "hk", name: "🇭🇰 香港 01" },
    { id: "sg", name: "🇸🇬 新加坡 01" },
    { id: "sg2", name: "🇸🇬 新加坡 02" },
    { id: "jp", name: "🇯🇵 日本 01" },
    { id: "odd", name: "专线 A" },
  ];
  const measured = [
    { node_id: "us", delay: 60 }, { node_id: "hk", delay: 72 }, { node_id: "sg", delay: 98 },
    { node_id: "sg2", delay: 130 }, { node_id: "jp", delay: 121 }, { node_id: "odd", delay: 30 },
  ];
  assert.equal(pickRelay({ region: "AU", candidates: relays, results: measured }).node.id, "sg");
  // Spread: Singapore tried, Hong Kong next, then Japan, before a second Singapore node.
  assert.equal(pickRelay({ region: "AU", candidates: relays, results: measured, exclude: ["sg"], avoidRegions: ["SG"] }).node.id, "hk");
  assert.equal(pickRelay({ region: "AU", candidates: relays, results: measured, exclude: ["sg", "hk"], avoidRegions: ["SG", "HK"] }).node.id, "jp");
  // A node of no known region comes after every known one.
  assert.equal(pickRelay({ region: "AU", candidates: relays, results: measured, exclude: ["sg", "sg2", "hk", "jp", "us"] }).node.id, "odd");
  assert.ok(regionDistance("AU", "SG") < regionDistance("AU", "HK"));
  assert.ok(regionDistance("AU", "HK") < regionDistance("AU", "US"));
  assert.equal(regionDistance("AU", ""), Infinity);
});

test("failed, missing and excluded nodes are never chosen", () => {
  assert.equal(pickRelay({ region: "JP", candidates, results }).node.id, "hk");
  assert.equal(pickRelay({ region: "AU", candidates, results, exclude: ["au2"] }).node.id, "au1");
  assert.equal(pickRelay({ region: "AU", candidates, results: [{ node_id: "jp", error: "x" }] }), null);
  assert.equal(pickRelay({ region: "AU", candidates: [], results }), null);
});

test("the exit's region comes from the panel, else from its name", () => {
  assert.equal(exitRegion({ name: "悉尼住宅", region: "AU" }), "AU");
  assert.equal(exitRegion({ name: "🇯🇵 东京住宅", region: "" }), "JP");
  assert.equal(exitRegion({ name: "office" }), "");
  assert.equal(exitRegion(null), "");
});

test("an exit changes the region by its name, or by where the one in use was seen", () => {
  const la = { name: "洛杉矶 01" }, lax = { name: "洛杉矶 02" }, london = { name: "伦敦 01" }, plain = { name: "专线 7" };
  assert.equal(changesRegion(la, london), true);
  assert.equal(changesRegion(la, lax), false);
  assert.equal(changesRegion(la, lax, "SG"), false, "the name says it first");
  assert.equal(changesRegion(la, plain), false, "an exit that shows no region");
  assert.equal(changesRegion(plain, la), true);
  assert.equal(changesRegion(plain, la, "US"), false);
  assert.equal(changesRegion(undefined, la, "US"), false, "the route went with its subscription");
  assert.equal(changesRegion(la, undefined), false);
  assert.equal(changesRegion({ name: "专线 7", region: "GB" }, london), false, "a region its panel declares");
});
