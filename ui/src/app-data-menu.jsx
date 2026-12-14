import React, { useEffect, useState } from "react";
import { DatabaseZap, Download, LoaderCircle } from "lucide-react";
import { api } from "./api";
import { PopupMenu } from "./popup-menu";
import { saveDownload } from "./browser-downloads";
import { useTranslation } from "./interface-language.mjs";
import { appConfirm, appDataChecks, desktopAppPath } from "./plugin-desktop-app-state.mjs";
import "./app-data-menu.css";

// 数据管理 of a plugin desktop application, or of Claude Desktop's default
// instance (path /claude-desktop), under the button that opened it: its two
// sets of data with their sizes (desktop_apps.go appDataTarget),
// 导出 to a file on this computer and 清除 after a confirmation. Both wait
// for the application to be closed.
export function AppDataMenu({ anchor, plugin, app, path: basePath = "", title, running = false, onClose, onConfirm, onNotify }) {
  const tr = useTranslation();
  const path = basePath || desktopAppPath(plugin, app.id);
  const [sizes, setSizes] = useState(null);
  const [readError, setReadError] = useState("");
  const [ticks, setTicks] = useState({ data: true, records: false });
  const [busy, setBusy] = useState("");
  useEffect(() => {
    let live = true;
    api(path + "/data").then((value) => { if (live) setSizes(value); }, (error) => { if (live) setReadError(error.message); });
    return () => { live = false; };
  }, [path]);
  const checks = appDataChecks(sizes, { clearing: true, neutral: true });
  const chosen = { data: ticks.data, records: ticks.records };
  const empty = !chosen.data && !chosen.records;
  const exportData = async () => {
    setBusy("export");
    try {
      const item = await api(path + "/export", chosen);
      const saved = await saveDownload(item);
      if (saved?.path) onNotify?.(tr("已导出到 {0}", saved.path));
      onClose();
    } catch (error) {
      onNotify?.(error.message, "error");
      setBusy("");
    }
  };
  const clearData = async () => {
    onClose();
    if (!await onConfirm?.(appConfirm("clear", title))) return;
    try { await api(path + "/clear", chosen); }
    catch (error) { onNotify?.(error.message, "error"); }
  };
  return (
    <PopupMenu anchor={anchor} label={tr("{0} 数据管理", title)} role="dialog" onClose={busy ? () => {} : onClose} className="app-data-menu">
      <div className="popup-menu-label">{tr("{0} 数据管理", title)}</div>
      {readError ? <p className="app-data-error" role="alert">{readError}</p> : checks.map((item) => (
        <label key={item.key} className="popup-menu-switch app-data-row">
          <span>{tr(item.label)}</span>
          <span className="app-data-size">{sizes ? item.detail : <LoaderCircle size={12} className="spin" aria-label={tr("正在读取")} />}</span>
          <input type="checkbox" role="switch" checked={ticks[item.key]} disabled={Boolean(busy)}
            onChange={(event) => setTicks((current) => ({ ...current, [item.key]: event.target.checked }))} />
        </label>
      ))}
      <div className="app-data-actions">
        <button type="button" className="quiet-button" disabled={empty || running || Boolean(busy) || !sizes}
          title={running ? tr("关闭 {0} 后可导出", title) : undefined} onClick={exportData}>
          {busy === "export" ? <LoaderCircle size={14} className="spin" aria-hidden="true" /> : <Download size={14} aria-hidden="true" />}
          {tr(busy === "export" ? "正在导出" : "导出")}
        </button>
        <button type="button" className="quiet-button danger" disabled={empty || running || Boolean(busy) || !sizes}
          title={running ? tr("关闭 {0} 后可清除", title) : undefined} onClick={clearData}>
          <DatabaseZap size={14} aria-hidden="true" />{tr("清除")}
        </button>
      </div>
    </PopupMenu>
  );
}
