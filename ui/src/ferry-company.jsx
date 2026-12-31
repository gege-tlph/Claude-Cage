import React, { useCallback, useEffect, useRef, useState } from "react";
import { ArrowDownToLine, LoaderCircle, RefreshCw } from "lucide-react";
import { api } from "./api";
import { localizeBackendMessage } from "./backend-message.mjs";
import { exportDiagnostics } from "./diagnostics.jsx";
import { exitInUse, expiryText, helpView, trafficText } from "./ferry-company.mjs";
import { deviceState, seenAt, sortDevices } from "./ferry-devices.mjs";
import { FerryTelemetry } from "./ferry-telemetry.jsx";
import { useTranslation } from "./interface-language.mjs";
import { MASKED_NAME, usePrivacyMask } from "./privacy-mask.mjs";
import { StatusIcon } from "./status-icon";

// 设置 › 公司, for a computer signed in to the organisation's Ferry: the
// account, the exit, its computers, the report and asking for help. Everything
// here has another place too; a part this Ferry does not have is left out.
export function FerryCompany({ onSection, onConfirm }) {
  const tr = useTranslation();
  const masked = usePrivacyMask();
  const [page, setPage] = useState(null);
  const [known, setKnown] = useState(null);
  const [proxy, setProxy] = useState(null);
  const [error, setError] = useState("");
  const [working, setWorking] = useState("");
  const [reportOpen, setReportOpen] = useState(false);
  const live = useRef(true);
  const load = useCallback(async () => {
    setWorking((now) => now || "load");
    const [company, ferry, routes] = await Promise.allSettled([api("/ferry/company"), api("/ferry"), api("/proxy")]);
    if (!live.current) return;
    if (company.status === "fulfilled") setPage(company.value); else setError(company.reason.message);
    if (ferry.status === "fulfilled") setKnown(ferry.value);
    if (routes.status === "fulfilled") setProxy(routes.value);
    setWorking((now) => (now === "load" ? "" : now));
  }, []);
  useEffect(() => { live.current = true; load(); return () => { live.current = false; }; }, [load]);
  const act = async (name, work) => {
    setWorking(name); setError("");
    try { await work(); await load(); return true; } catch (e) { if (live.current) setError(e.message); return false; }
    finally { if (live.current) setWorking(""); }
  };
  const text = (item) => (Array.isArray(item) ? tr(...item) : item);
  const revoke = async (device) => {
    if (!await onConfirm({ title: tr("注销「{0}」？", device.name || tr("未命名电脑")), body: "那台电脑将退出 Ferry，它的外网随之暂停。", confirm: "注销" })) return;
    await act(`revoke:${device.id}`, () => api("/ferry/company/revoke", { id: device.id }));
  };
  const company = page?.company;
  const exit = exitInUse(known, proxy);
  // Only among the exits Ferry gives; with one there is nothing to change.
  const several = (proxy?.sources || []).find((source) => source.id && source.id === known?.source)?.nodes.length > 1;
  const exitState = exit ? known?.exit_ok === false ? "fail" : known?.exit_ok ? "done" : "idle" : "warn";
  return (
    <div className="ferry-company">
      <div className="section-title">
        <h3>{tr("公司")}</h3>
        <button type="button" className="icon-button" aria-label={tr("刷新")} title={tr("刷新")} disabled={Boolean(working)} onClick={load}>
          <RefreshCw size={15} className={working === "load" ? "spin" : ""} />
        </button>
      </div>
      {page?.stale && <p className="ferry-company-stale" role="status"><StatusIcon state="warn" size={14} />{tr("无法连接 Ferry")}{page.at > 0 && ` · ${tr("更新于 {0}", seenAt(page.at))}`}</p>}
      {error && <p className="account-error" role="alert">{localizeBackendMessage(error, tr)}</p>}
      {company?.notice?.text && <section className="settings-card" aria-label={tr("公告")}>
        <div className="settings-row"><div className="settings-row-copy"><strong>{tr("公告")}</strong><small className="ferry-company-notice">{company.notice.text}</small></div></div>
      </section>}
      <section className="settings-card" aria-label={tr("账号")}>
        <Row name={tr("账号")} value={[masked ? MASKED_NAME : company?.user || known?.user, company?.department].filter(Boolean).join(" · ") || tr("暂无")} />
        {(company || page?.stale) && <Row name={tr("到期时间")} value={company ? text(expiryText(company)) : tr("暂无")} />}
        {(company || page?.stale) && <Row name={tr("本月流量")} value={company ? trafficText(company) : tr("暂无")} />}
        <div className="settings-row">
          <div className="settings-row-copy"><strong>{tr("公司出口")}</strong></div>
          <div className="settings-row-control"><span className="ferry-company-value"><StatusIcon state={exitState} size={14} />{exit ? exit.name : tr("未使用 Ferry 出口")}</span>
            {several && <button type="button" onClick={() => onSection("network")}>{tr("更换")}</button>}</div>
        </div>
        {known?.telemetry && <div className="settings-row">
          <div className="settings-row-copy"><strong>{tr("企业上报")}</strong></div>
          <div className="settings-row-control"><span className="ferry-company-value">{tr("已开启")}</span>
            <button type="button" onClick={() => setReportOpen(true)}>{tr("查看记录")}</button></div>
        </div>}
      </section>
      {page?.devices && <section aria-label={tr("我的电脑")}>
        <h4>{tr("我的电脑")}{company?.max_devices > 0 && <span className="ferry-muted"> {page.devices.length} / {company.max_devices}</span>}</h4>
        {page.devices.length ? <ul className="ferry-device-list">
          {sortDevices(page.devices).map((device) => <li key={device.id}>
            <StatusIcon state={device.online ? "done" : "idle"} size={16} />
            <span className="ferry-device-text"><span>{device.name || tr("未命名电脑")}{device.this && <span className="ferry-tag">{tr("本机")}</span>}</span>
              <span className="ferry-muted">{text(deviceState(device))}</span></span>
            {!device.this && <button type="button" disabled={Boolean(working)} onClick={() => revoke(device)}>
              {working === `revoke:${device.id}` && <LoaderCircle size={14} className="spin" />}{tr("注销")}</button>}
          </li>)}
        </ul> : <p className="ferry-muted">{tr("暂无")}</p>}
      </section>}
      {page && <Help requests={page.help} working={working} act={act} />}
      {reportOpen && known?.telemetry && <FerryTelemetry server={known.server} onClose={() => setReportOpen(false)} />}
    </div>
  );
}

function Row({ name, value }) {
  return <div className="settings-row"><div className="settings-row-copy"><strong>{name}</strong></div><div className="settings-row-control"><span className="ferry-company-value">{value}</span></div></div>;
}

// Help sends a note, and the diagnostics package unless it is taken out. With
// a Ferry that has no such thing the package is exported as in 关于.
function Help({ requests, working, act }) {
  const tr = useTranslation();
  const [note, setNote] = useState("");
  const [bundle, setBundle] = useState(true);
  const [notice, setNotice] = useState("");
  const send = async () => {
    setNotice("");
    if (requests && await act("help", () => api("/ferry/company/help", { note, package: bundle }))) { setNote(""); setNotice("已提交"); }
    if (!requests) await act("export", async () => setNotice(await exportDiagnostics()));
  };
  const sending = working === "help" || working === "export";
  return <section aria-label={tr("求助")}>
    <h4>{tr("求助")}</h4>
    <div className="settings-card ferry-company-help">
      {requests && <textarea aria-label={tr("说明")} placeholder={tr("说明")} rows={3} maxLength={1000} value={note} disabled={sending} onChange={(event) => setNote(event.target.value)} />}
      <div className="ferry-company-send">
        {requests && <label className="check-line"><input type="checkbox" checked={bundle} disabled={sending} onChange={(event) => setBundle(event.target.checked)} />{tr("附上诊断包")}</label>}
        {notice && <span className="ferry-muted" role="status">{tr(notice)}</span>}
        <button type="button" className={requests ? "primary" : ""} disabled={Boolean(working) || Boolean(requests) && !note.trim() && !bundle} onClick={send}>
          {sending ? <LoaderCircle size={14} className="spin" /> : !requests && <ArrowDownToLine size={14} />}{tr(requests ? sending ? "正在提交…" : "提交" : sending ? "正在导出…" : "导出诊断包")}</button>
      </div>
    </div>
    {requests?.length > 0 && <ul className="ferry-device-list" aria-label={tr("求助记录")}>
      {requests.map((request) => {
        const view = helpView(request);
        return <li key={request.id}>
          <StatusIcon state={view.state} size={16} />
          <span className="ferry-device-text"><span>{request.note || tr("诊断包")}</span>
            <span className="ferry-muted">{[tr(view.label), request.package && request.note && tr("诊断包"), request.reply && tr("回复：{0}", request.reply)].filter(Boolean).join(" · ")}</span></span>
          <span className="ferry-muted">{view.at}</span>
        </li>;
      })}
    </ul>}
  </section>;
}
