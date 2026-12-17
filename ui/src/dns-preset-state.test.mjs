import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { localizeBackendMessage } from "./backend-message.mjs";
import { setMessages, translate } from "./message-catalog.mjs";
import { dnsCheckKey, dnsOutcome, dnsPresets, dnsTLSFailure, quad9Draft } from "./dns-preset-state.mjs";

const english = JSON.parse(readFileSync(new URL("./locales/en.json", import.meta.url), "utf8"));
const zh = (key, ...values) => key.replace(/\{(\d+)\}/g, (_, i) => values[i]);
const cut = (endpoint) => ({ endpoint, result: "connection", tls: "interrupted", detail: "EOF" });

test("the presets start with the default endpoint and list both Quad9 addresses", () => {
  assert.deepEqual(dnsPresets.map(([name]) => name), ["Cloudflare", "Quad9", "Quad9", "AdGuard DNS", "OpenDNS"]);
  assert.equal(dnsPresets[0][1], "https://1.1.1.1/dns-query");
  assert.ok(dnsPresets.every(([, url]) => url.startsWith("https://") && url.endsWith("/dns-query")));
});

test("Quad9 is offered only when every handshake was cut off and the node answered", () => {
  const endpoints = [cut("https://1.1.1.1/dns-query"), cut("https://8.8.8.8/dns-query")];
  const failure = dnsTLSFailure({ host: "deb.debian.org", endpoints }, zh);
  assert.deepEqual(failure, {
    level: "error",
    lead: "检查加密 DNS 失败",
    reason: "原因是 1.1.1.1、8.8.8.8 的 TLS 握手都被中断（2/2）",
    next: "改用 Quad9 后重新检查",
    tools: ["dns-quad9"],
  });
  assert.equal(dnsTLSFailure({ endpoints: endpoints.slice(0, 1) }, zh).reason, "原因是 1.1.1.1 的 TLS 握手被中断");
  // The node could not be reached: that failure is shown instead.
  assert.equal(dnsTLSFailure({ endpoints, node_failure: { lead: "检查加密 DNS 失败" } }, zh), null);
  // Windows refused the core's own connection: not the endpoints' fault.
  assert.equal(dnsTLSFailure({ endpoints: [endpoints[0], { ...endpoints[1], interface: true }] }, zh), null);
  // A stalled handshake counts too (upstream a1d7a093, #1662): the default
  // is a single endpoint.
  const stalled = (endpoint) => ({ endpoint, result: "connection", tls: "timeout", detail: "context deadline exceeded" });
  assert.equal(dnsTLSFailure({ endpoints: [stalled("https://1.1.1.1/dns-query")] }, zh).reason, "原因是 1.1.1.1 的 TLS 握手超时");
  assert.equal(dnsTLSFailure({ endpoints: [stalled("https://1.1.1.1/dns-query"), stalled("https://8.8.8.8/dns-query")] }, zh).reason, "原因是 1.1.1.1、8.8.8.8 的 TLS 握手都超时（2/2）");
  assert.equal(dnsTLSFailure({ endpoints: [endpoints[0], stalled("https://8.8.8.8/dns-query")] }, zh).reason, "原因是 1.1.1.1、8.8.8.8 的 TLS 握手都没有完成（2/2）");
  // One answered, timed out before the handshake, or failed the handshake otherwise.
  assert.equal(dnsTLSFailure({ endpoints: [endpoints[0], { endpoint: "https://8.8.8.8/dns-query", result: "ok", address: "1.2.3.4" }] }, zh), null);
  assert.equal(dnsTLSFailure({ endpoints: [endpoints[0], { endpoint: "https://8.8.8.8/dns-query", result: "connection", detail: "timeout" }] }, zh), null);
  assert.equal(dnsTLSFailure({ endpoints: [stalled("https://1.1.1.1/dns-query")], node_failure: { lead: "检查加密 DNS 失败" } }, zh), null);
  assert.equal(dnsTLSFailure({ endpoints: [endpoints[0], { ...endpoints[1], tls: "failed" }] }, zh), null);
  // Quad9 was cut off too.
  assert.equal(dnsTLSFailure({ endpoints: [endpoints[0], cut("https://149.112.112.112/dns-query")] }, zh), null);
  assert.equal(dnsTLSFailure({ endpoints: [cut("https://dns.quad9.net/dns-query")] }, zh), null);
  assert.equal(dnsTLSFailure({ endpoints: [] }, zh), null);
  assert.equal(dnsTLSFailure(null, zh), null);
});

test("the failure reads in English through the catalog", () => {
  setMessages(english);
  try {
    const failure = dnsTLSFailure({ endpoints: [cut("https://1.1.1.1/dns-query"), cut("https://8.8.8.8/dns-query")] }, translate);
    assert.equal(localizeBackendMessage(failure.lead, translate), "Couldn't check encrypted DNS");
    assert.equal(localizeBackendMessage(failure.reason, translate), "the TLS handshakes with 1.1.1.1, 8.8.8.8 were all cut off (2/2)");
    assert.equal(localizeBackendMessage(failure.next, translate), "Switch to Quad9 and check again");
    const stalled = { endpoint: "https://1.1.1.1/dns-query", result: "connection", tls: "timeout" };
    assert.equal(localizeBackendMessage(dnsTLSFailure({ endpoints: [stalled] }, translate).reason, translate), "the TLS handshake with 1.1.1.1 timed out");
    assert.equal(localizeBackendMessage(dnsTLSFailure({ endpoints: [stalled, { ...stalled, endpoint: "https://8.8.8.8/dns-query" }] }, translate).reason, translate), "the TLS handshakes with 1.1.1.1, 8.8.8.8 all timed out (2/2)");
    assert.equal(localizeBackendMessage(dnsTLSFailure({ endpoints: [stalled, cut("https://8.8.8.8/dns-query")] }, translate).reason, translate), "none of the TLS handshakes with 1.1.1.1, 8.8.8.8 completed (2/2)");
  } finally {
    setMessages({});
  }
});

test("each row names its result; a handshake failure says so", () => {
  assert.equal(dnsOutcome({ result: "ok", address: "1.2.3.4" }, zh), "可用 · 1.2.3.4");
  assert.equal(dnsOutcome({ result: "no_address" }, zh), "没有地址");
  assert.equal(dnsOutcome({ result: "response", detail: "HTTP 503" }, zh), "返回错误 · HTTP 503");
  assert.equal(dnsOutcome({ result: "connection", tls: "interrupted", interface: true }, zh), "本机网卡无法连接节点");
  assert.equal(dnsOutcome({ result: "connection", tls: "interrupted" }, zh), "TLS 握手失败");
  assert.equal(dnsOutcome({ result: "connection", tls: "failed" }, zh), "TLS 握手失败");
  assert.equal(dnsOutcome({ result: "connection", tls: "timeout" }, zh), "TLS 握手超时");
  assert.equal(dnsOutcome({ result: "connection", detail: "dial tcp: timeout" }, zh), "连接失败");
});

test("改用 Quad9 replaces the endpoints that were cut off and keeps the rest of the draft", () => {
  const draft = { dns_url: "https://1.1.1.1/dns-query", dns_fallback_urls: ["https://dns.google/dns-query", ""], dns_public_fallback: true, dns_bootstrap_urls: ["https://223.5.5.5/dns-query"], timezone: "Asia/Shanghai" };
  const result = { endpoints: [cut("https://1.1.1.1/dns-query"), cut("https://dns.google/dns-query"), cut("https://8.8.8.8/dns-query")] };
  const next = quad9Draft(draft, result);
  assert.equal(next.dns_url, "https://9.9.9.9/dns-query");
  assert.deepEqual(next.dns_fallback_urls, ["https://149.112.112.112/dns-query"]);
  // 节点域名解析 keeps the domestic resolvers (2cf8e05e); nothing else changes.
  assert.deepEqual(next.dns_bootstrap_urls, draft.dns_bootstrap_urls);
  assert.equal(next.dns_public_fallback, true);
  assert.equal(next.timezone, "Asia/Shanghai");
  // A fallback the check did not reach stays after Quad9.
  assert.deepEqual(quad9Draft({ ...draft, dns_fallback_urls: ["https://dns.example/dns-query"] }, { endpoints: [cut(draft.dns_url)] }).dns_fallback_urls,
    ["https://149.112.112.112/dns-query", "https://dns.example/dns-query"]);
});

test("a result belongs to the endpoints it checked", () => {
  const draft = { dns_url: "https://1.1.1.1/dns-query", dns_fallback_urls: ["https://a/dns-query", ""], dns_public_fallback: true };
  assert.equal(dnsCheckKey(draft), dnsCheckKey({ ...draft, dns_fallback_urls: [" https://a/dns-query"], timezone: "UTC" }));
  assert.notEqual(dnsCheckKey(draft), dnsCheckKey({ ...draft, dns_url: "https://9.9.9.9/dns-query" }));
  assert.notEqual(dnsCheckKey(draft), dnsCheckKey({ ...draft, dns_public_fallback: false }));
  assert.notEqual(dnsCheckKey(draft), dnsCheckKey({ ...draft, dns_fallback_urls: [] }));
  // The check runs on the draft's adapter.
  assert.equal(dnsCheckKey(draft), dnsCheckKey({ ...draft, outbound_interface: "" }));
  assert.notEqual(dnsCheckKey(draft), dnsCheckKey({ ...draft, outbound_interface: "WLAN" }));
});
