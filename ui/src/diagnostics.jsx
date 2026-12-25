import React, { useEffect, useState } from "react";
import { ArrowDownToLine, LoaderCircle } from "lucide-react";
import { Fold } from "./fold";
import { api, native, nativeAvailable } from "./api";
import { reportDiagnostic } from "./diagnostics.mjs";
import { isRemoteClient, runtimeURL } from "./client-context.mjs";
import { useTranslation, translate } from "./interface-language.mjs";
import { TrayPage } from "./tray-page";
import { LogLevelControl } from "./log-level";

// exportDiagnostics saves or downloads the diagnostics package. It returns
// the notice to show, or "" when the save dialog was canceled.
export async function exportDiagnostics() {
  if (nativeAvailable()) {
    const result = await native("exportDiagnostics");
    return result?.canceled ? "" : "诊断包已保存。分享前请检查其中内容。";
  }
  // Fetch before downloading so authentication or disk failures are shown.
  const response = await fetch(runtimeURL("/diagnostics/export"));
  if (!response.ok) throw new Error((await response.text()).trim() || "诊断包导出失败");
  if (!response.headers.get("content-type")?.startsWith("application/zip")) throw new Error("当前后台不支持诊断导出，请重新打开 Cage lite");
  const url = URL.createObjectURL(await response.blob());
  const link = document.createElement("a"); link.href = url; link.download = "cage-diagnostics.zip"; link.click();
  setTimeout(() => URL.revokeObjectURL(url), 30_000);
  return "诊断包已下载。分享前请检查其中内容。";
}

// The log line only when the size is known: a failed or partial answer
// showed 「NaN MiB · 个文件」 (12-13).
const logSize = info => Number.isFinite(info?.bytes) && Number.isFinite(info?.files);

// useDiagnosticsExport reads the logs' size once and exports on request.
function useDiagnosticsExport() {
  const [info, setInfo] = useState(null);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");
  useEffect(() => {
    let live = true;
    api("/diagnostics").then(value => { if (live) setInfo(value); })
      .catch(error => { if (live) setError(error.message); });
    return () => { live = false; };
  }, []);
  const save = async () => {
    setBusy(true); setError(""); setNotice("");
    try {
      const notice = await exportDiagnostics();
      if (notice) setNotice(notice);
    } catch (error) { setError(error.message); }
    finally { setBusy(false); }
  };
  return { info, busy, notice, error, save };
}

// 设置 › 关于 › 诊断: the 操作日志 window's level and the diagnostics
// package. Neither waits for a running job.
export function DiagnosticsCard() {
  const tr = useTranslation();
  const remote = isRemoteClient();
  const { info, busy, notice, error, save } = useDiagnosticsExport();
  return <section className="settings-card about-diagnostics" aria-label={tr("诊断")}>
    <div className="settings-row about-card-title"><strong>{tr("诊断")}</strong></div>
    <div className="settings-row">
      <div className="settings-row-copy"><strong>{tr("日志等级")}</strong></div>
      <LogLevelControl />
    </div>
    <div className="settings-row">
      <div className="settings-row-copy">
        <strong>{tr("诊断包")}</strong>
        {logSize(info) && <small>{remote ? tr("服务器") : tr("本机")}{tr("日志") + " "}{(info.bytes / 1024 / 1024).toFixed(1)} MiB · {info.files}{" " + tr("个文件")}</small>}
      </div>
      <div className="settings-row-control">
        <button disabled={busy} onClick={save}>
          {busy ? <LoaderCircle size={14} className="spin" /> : <ArrowDownToLine size={14} />}
          {busy ? tr("正在导出…") : remote ? tr("导出服务器诊断包") : tr("导出诊断包")}
        </button>
      </div>
    </div>
    <Fold open={Boolean(notice)}><p role="status" className="about-card-note">{tr(notice)}</p></Fold>
    {error && <p role="alert" className="error-message about-card-note">{tr(error)}</p>}
  </section>;
}

export function DiagnosticSettings() {
  const tr = useTranslation();
  const remote = isRemoteClient();
  const { info, busy, notice, error, save } = useDiagnosticsExport();
  return <section className="settings-group" aria-label={tr("诊断包")}>
    <h3>{tr("诊断包")}</h3>
    {logSize(info) && <p className="footnote">{remote ? tr("服务器") : tr("本机")}{tr("日志") + " "}{(info.bytes / 1024 / 1024).toFixed(1)} MiB · {info.files}{" " + tr("个文件")}</p>}
    <button className="secondary-button" disabled={busy} onClick={save}>
      {busy ? <LoaderCircle size={14} className="spin" /> : <ArrowDownToLine size={14} />}
      {busy ? tr("正在导出…") : remote ? tr("导出服务器诊断包") : tr("导出诊断包")}
    </button>
    {notice && <p role="status">{tr(notice)}</p>}
    {error && <p role="alert" className="error-message">{tr(error)}</p>}
  </section>;
}

export class DiagnosticBoundary extends React.Component {
  state = { failed: false };
  static getDerivedStateFromError() { return { failed: true }; }
  componentDidCatch(error, info) { reportDiagnostic("react", new Error(`${error.message}\n${error.stack || ""}\n${info.componentStack || ""}`)); }
  render() {
    if (!this.state.failed) return this.props.children;
    return <main style={{ padding: 32 }}>
      <TrayPage state={{ environment: "error", status: "界面异常" }} />
      <h2>{translate("工作台显示遇到异常")}</h2>
      <p>{translate("后台任务仍可继续运行。可以导出诊断包，再重新加载界面。")}</p>
      <DiagnosticSettings />
      <button className="primary-button" onClick={() => location.reload()}>{translate("重新加载界面")}</button>
    </main>;
  }
}
