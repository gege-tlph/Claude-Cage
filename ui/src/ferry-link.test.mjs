import test from "node:test";
import assert from "node:assert/strict";
import { ferryAddress, ferryOwnLink } from "./ferry-link.mjs";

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
