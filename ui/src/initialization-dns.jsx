import React, { useEffect, useState } from "react";
import { LoaderCircle } from "lucide-react";
import { api } from "./api";
import { SafetyMessage } from "./safety-message";
import { useTranslation } from "./interface-language.mjs";
import { DNSCheckResults, DNSField, DNSPreset, quad9Tool, useDNSCheck } from "./dns-preset";
import { hostOf } from "./dns-preset-state.mjs";
import { settingChanged } from "./settings-pending.mjs";
import { OutboundInterfaceRow } from "./outbound-interface";

// Encrypted DNS on the first-run proxy step. APT in the first installation
// resolves through these endpoints, so when it cannot, they can be tested
// through the applied node and changed here before continuing (#815). A
// preset beside each field fills it in; when every endpoint's handshake is
// cut off, the failure offers Quad9 (upstream 9920f8b8). 出口网卡 comes
// first: a VPN or a second adapter can keep the check from passing on the
// adapter chosen by route, and the settings page is not reachable yet.
export function InitializationDNS({ status, disabled, open, onDirty }) {
  const tr = useTranslation();
  const [saved, setSaved] = useState(null);
  const [draft, setDraft] = useState(null);
  const dns = useDNSCheck(draft);
  const [jobId, setJobId] = useState("");
  const [error, setError] = useState("");
  const load = () => api("/settings").then((value) => {
    setSaved(value);
    setDraft(value);
  }).catch((e) => setError(e.message));
  useEffect(() => { load(); }, []);
  useEffect(() => {
    if (!jobId || status.job?.id !== jobId || status.job.running) return;
    setJobId("");
    if (status.job.error) setError(status.job.error);
    else load();
  }, [jobId, status.job]);
  const dirty = Boolean(draft) && ["outbound_interface", "dns_url", "dns_fallback_urls"].some((key) => settingChanged(key, draft, saved));
  // The install reads the saved settings: the step holds 下一步 meanwhile.
  useEffect(() => {
    onDirty(dirty);
    return () => onDirty(false);
  }, [onDirty, dirty]);

  // The collapsed header holds the block's place while the settings load.
  if (!draft) return error ? <p role="alert" className="error-message"><SafetyMessage message={error} /></p>
    : <details className="initialization-dns" aria-busy="true"><summary>{tr("加密 DNS")}</summary></details>;
  const busy = disabled || dns.checking || Boolean(jobId) || Boolean(status.job?.running);
  const update = (key, value) => {
    setDraft((previous) => ({ ...previous, [key]: value }));
    setError("");
  };
  const save = async () => {
    setError("");
    try {
      const accepted = await api("/settings", draft);
      setJobId(accepted.id);
    } catch (e) {
      setError(e.message);
    }
  };

  return <details className="initialization-dns" open={open || undefined}>
    <summary>{tr("加密 DNS")}<small>{hostOf(saved.dns_url)}</small></summary>
    <OutboundInterfaceRow field value={draft.outbound_interface ?? ""} disabled={busy}
      onChange={(next) => update("outbound_interface", next)} />
    <DNSField name={tr("加密 DNS")} preset={<DNSPreset draft={draft} update={update} disabled={busy} />}>
      <input aria-label={tr("加密 DNS")} value={draft.dns_url} onChange={(e) => update("dns_url", e.target.value)} disabled={busy} spellCheck="false" />
    </DNSField>
    <DNSField name={tr("备用加密 DNS")} preset={<DNSPreset fallback draft={draft} update={update} disabled={busy} />}>
      <textarea aria-label={tr("备用加密 DNS")} rows={2} value={(draft.dns_fallback_urls ?? []).join("\n")} disabled={busy} spellCheck="false" placeholder="https://…/dns-query"
        onChange={(e) => update("dns_fallback_urls", e.target.value.split(/\r?\n/))} />
    </DNSField>
    <div className="initialization-dns-actions">
      <button type="button" disabled={busy} onClick={() => dns.check()} title={tr("经所选节点解析 {0}", "deb.debian.org")}>
        {dns.checking && <LoaderCircle size={15} className="spin" />}{tr("检查加密 DNS")}
      </button>
      <button type="button" className="primary" disabled={busy || !dirty} onClick={save}>
        {jobId && <LoaderCircle size={15} className="spin" />}{tr("保存")}
      </button>
    </div>
    {/* The core could not reach the node: every endpoint failed for that
        reason, not its own (upstream #1189). Every handshake cut off offers
        Quad9 (upstream 9920f8b8). */}
    <DNSCheckResults result={dns.result} onTool={quad9Tool(draft, update, dns.check, dns.result)} />
    {(error || dns.error) && <p role="alert" className="error-message"><SafetyMessage message={error || dns.error} /></p>}
  </details>;
}
