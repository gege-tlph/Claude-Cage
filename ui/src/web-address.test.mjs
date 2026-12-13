import assert from "node:assert/strict";
import test from "node:test";
import { withHttps } from "./web-address.mjs";

test("a bare host is taken as an HTTPS address", () => {
  assert.equal(withHttps("bing.com"), "https://bing.com");
  assert.equal(withHttps("  mail.example.com/inbox?x=1 "), "https://mail.example.com/inbox?x=1");
  assert.equal(withHttps("localhost:8080"), "https://localhost:8080");
});

test("an address with a scheme of its own stays as typed", () => {
  assert.equal(withHttps("https://example.com/"), "https://example.com/");
  assert.equal(withHttps(" http://example.com "), "http://example.com");
  // Refused by the backend as it is, not turned into something else.
  assert.equal(withHttps("ss://node"), "ss://node");
});

test("an empty field stays empty", () => {
  assert.equal(withHttps(""), "");
  assert.equal(withHttps("   "), "");
  assert.equal(withHttps(undefined), "");
});
