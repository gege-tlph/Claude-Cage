import test from "node:test";
import assert from "node:assert/strict";
import { ferryAddress, ferryConfig, ferryOwnLink } from "./ferry-link.mjs";

const server = "https://ferry.example:8443";

test("Ferry's own subscription is refused as the relay", () => {
  assert.equal(ferryOwnLink("https://ferry.example:8443/sub/abc?f=cage", server), true);
  assert.equal(ferryOwnLink(" https://FERRY.example:8443/anything ", server), true);
  // Served from another address (Ferry's sub_url) but still Ferry's: /sub/<token>?f=cage.
  assert.equal(ferryOwnLink("https://sub.example.com/sub/abc?f=cage", server), true);
});

test("an airport's subscription is not mistaken for Ferry's", () => {
  assert.equal(ferryOwnLink("https://v4umy.no-mad-sub.one/link/x?clash=3&extend=1", server), false);
  assert.equal(ferryOwnLink("https://airport.example.net/sub/abc?clash=1", server), false);
  assert.equal(ferryOwnLink("https://ferry.example/sub/abc", server), false);
  assert.equal(ferryOwnLink("not a link", server), false);
  assert.equal(ferryOwnLink("https://airport.example.net/sub/abc", ""), false);
});

test("the Ferry address is what stays of what was typed or pasted", () => {
  for (const [typed, address] of [
    ["", ""],
    ["ferry.example:8443", "https://ferry.example:8443"],
    [" https://ferry.example:8443 ", "https://ferry.example:8443"],
    ["https://ferry.example:8443/", "https://ferry.example:8443/"],
    ["https://ferry.example/panel", "https://ferry.example/panel"],
    ["https://ferry.example:8443/sub/abc?f=cage", "https://ferry.example:8443"],
    ["ferry.example/panel/sub/abc", "https://ferry.example/panel"],
    ["https://ferry.example/#/login", "https://ferry.example"],
    ["http://ferry.example", "http://ferry.example"],
    ["https://", "https://"],
  ]) assert.equal(ferryAddress(typed), address, typed);
});

// The same line as the console makes it (Ferry's setup code test has it too).
const CODE = "ferry1_eyJzIjoiaHR0cHM6Ly9mZXJyeS5leGFtcGxlOjg0NDMiLCJ1Ijoi5byg5LiJIiwicCI6ImE6YiBj77yaZCMxIiwiciI6Imh0dHBzOi8vYWlycG9ydC5leGFtcGxlL2xpbmsveD9jbGFzaD0zIn0";

test("one line from the administrator fills every field", () => {
  const all = { server: "https://ferry.example:8443", username: "张三", password: "a:b c：d#1", relay: "https://airport.example/link/x?clash=3" };
  const encode = (value) => `ferry1_${Buffer.from(typeof value === "string" ? value : JSON.stringify(value)).toString("base64url")}`;
  assert.deepEqual(ferryConfig(CODE), all);
  assert.equal(CODE, encode({ s: all.server, u: all.username, p: all.password, r: all.relay }));
  assert.match(CODE, /^[A-Za-z0-9_-]+$/, "a double click takes it whole");
  assert.deepEqual(ferryConfig(` 张三的配置：${CODE}，收到回我 `), all);
  assert.deepEqual(ferryConfig(`${CODE.slice(0, 60)}\r\n${CODE.slice(60)}\n`), all, "broken over two lines");
  assert.deepEqual(ferryConfig(encode({ s: "ferry.example/sub/t?f=cage", u: "alice", p: "long enough", x: 1 })), { server: "https://ferry.example", username: "alice", password: "long enough" });
  for (const none of ["", null, "hello", "https://airport.example/link/x", "Cage 用户名：张三"]) assert.equal(ferryConfig(none), null, String(none));
  for (const cut of [CODE.slice(0, -9), "ferry1_", "ferry1_x", encode("[1]"), encode("null"), encode({ s: 1, u: {} })]) assert.ok(cut === "ferry1_" ? ferryConfig(cut) === null : ferryConfig(cut).broken, cut);
});
