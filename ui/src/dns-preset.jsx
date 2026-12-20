import React, { useEffect, useRef, useState } from "react";
import { LoaderCircle } from "lucide-react";
import { api } from "./api";
import { InlineSelect } from "./inline-select";
import { FailureCard } from "./failure-card.jsx";
import { SafetyMessage } from "./safety-message";
import { useTranslation } from "./interface-language.mjs";
import { MAX_FALLBACKS, dnsCheckKey, dnsOutcome, dnsPresets, dnsTLSFailure, fallbackList, hostOf, presetLabel, quad9Draft } from "./dns-preset-state.mjs";
import "./dns-preset.css";

// 预设 beside a field's name (upstream 9920f8b8, version A of the 12-03
// mock-up): it floats under its button and only edits the draft. For the
// fallbacks it is 添加预设 and appends one.
export function DNSPreset({ fallback = false, draft, update, disabled }) {
  const tr = useTranslation();
  const saved = fallbackList(draft);
  return <InlineSelect aria-label={tr(fallback ? "备用加密 DNS 预设" : "加密 DNS 预设")} displayLabel={tr(fallback ? "添加预设" : "预设")} value=""
    disabled={disabled || (fallback && saved.length >= MAX_FALLBACKS)}
    onValueChange={(url) => (fallback ? update("dns_fallback_urls", [...saved, url]) : update("dns_url", url))}>
    {dnsPresets.map((preset) => <option key={preset[1]} value={preset[1]}
      disabled={preset[1] === (draft.dns_url || "").trim() || (fallback && saved.includes(preset[1]))}>{presetLabel(preset)}</option>)}
  </InlineSelect>;
}

// The field's name with its 预设, then the field.
export function DNSField({ name, preset, children }) {
  return <div className="dns-field">
    <div className="dns-field-head"><span className="dns-field-name">{name}</span>{preset}</div>
    {children}
  </div>;
}

// useDNSCheck runs 检查加密 DNS on a draft. A result or error belongs to the
// fields it checked and goes away once they change.
export function useDNSCheck(draft) {
  const [state, setState] = useState(null);
  const [checking, setChecking] = useState(false);
  const request = useRef(null);
  useEffect(() => () => request.current?.abort(), []);
  const check = async (value = draft) => {
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    const key = dnsCheckKey(value);
    setChecking(true);
    setState(null);
    try {
      const result = await api("/settings/dns-check", value, undefined, {}, { signal: controller.signal });
      if (!controller.signal.aborted) setState({ key, result });
    } catch (e) {
      if (!controller.signal.aborted) setState({ key, error: e.message });
    } finally {
      if (request.current === controller) {
        request.current = null;
        setChecking(false);
      }
    }
  };
  const current = state?.key === dnsCheckKey(draft) ? state : null;
  return { result: current?.result || null, error: current?.error || "", checking, check };
}

// 改用 Quad9 fills in both Quad9 addresses and checks again.
export function quad9Tool(draft, update, check, result) {
  return async (name) => {
    if (name !== "dns-quad9") return;
    const next = quad9Draft(draft, result);
    update("dns_url", next.dns_url);
    update("dns_fallback_urls", next.dns_fallback_urls);
    await check(next);
  };
}

// Each endpoint's result; a failure above them when the node could not be
// reached (upstream #1189) or when every handshake was cut off (9920f8b8).
export function DNSCheckResults({ result, onTool }) {
  const tr = useTranslation();
  if (!result) return null;
  const tls = dnsTLSFailure(result, tr);
  return <>
    {result.node_failure && <FailureCard compact failure={result.node_failure} />}
    {tls && <FailureCard compact failure={tls} onTool={onTool} />}
    <ul className="dns-check-results" aria-label={tr("解析 {0}", result.host)}>
      {(result.endpoints || []).map((check) => <li key={check.endpoint} data-result={check.result} title={check.detail || undefined}>
        <span>{hostOf(check.endpoint)}</span>
        <strong>{dnsOutcome(check, tr)}</strong>
      </li>)}
    </ul>
  </>;
}

// 设置 · 网络与代理 · 加密 DNS: the first run's check, on the settings draft.
// Each new request (the checklist's 检查加密 DNS) checks once, as the button.
export function SettingsDNSCheck({ draft, update, disabled, request = 0 }) {
  const tr = useTranslation();
  const dns = useDNSCheck(draft);
  // A request made while settings are busy runs once they are free.
  const handled = useRef(0);
  useEffect(() => {
    if (!request || disabled || handled.current === request) return;
    handled.current = request;
    void dns.check();
  }, [request, disabled]);
  return <div className="dns-check">
    <button type="button" disabled={disabled || dns.checking} onClick={() => dns.check()} title={tr("经所选节点解析 {0}", "deb.debian.org")}>
      {dns.checking && <LoaderCircle size={15} className="spin" />}{tr("检查加密 DNS")}
    </button>
    <DNSCheckResults result={dns.result} onTool={quad9Tool(draft, update, dns.check, dns.result)} />
    {dns.error && <p role="alert" className="error-message"><SafetyMessage message={dns.error} /></p>}
  </div>;
}
