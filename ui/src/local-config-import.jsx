import React, { useEffect, useRef, useState } from "react";
import { Check, ExternalLink, LoaderCircle, Plus, RefreshCw } from "lucide-react";
import { api, native, nativeAvailable } from "./api";
import "./local-config-import.css";
import { useTranslation } from "./interface-language.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";

// The network guide's section on importing from local proxy software, in our
// fork's documentation (the desktop shells open the same page).
const guideURL = "https://github.com/gege-tlph/Claude-Cage/blob/main/docs/guide/network.md#%E4%BB%8E%E6%9C%AC%E6%9C%BA%E4%BB%A3%E7%90%86%E8%BD%AF%E4%BB%B6%E5%AF%BC%E5%85%A5";

// ProxyMigrationGuide links that section; the desktop shells open it
// themselves, and a failure to do so goes to onError.
export function ProxyMigrationGuide({ onError }) {
  const tr = useTranslation();
  async function openGuide(event) {
    if (!nativeAvailable()) return;
    event.preventDefault();
    try { await native("appReference", { kind: "proxy-migration" }); } catch (failure) { onError(failure.message); }
  }
  return <a className="proxy-guide-link" href={guideURL} onClick={openGuide} target="_blank" rel="noopener noreferrer"><ExternalLink size={13} aria-hidden="true" />{tr("使用文档")}</a>;
}

// onAddSubscription opens 订阅 with an empty subscription-link form, for a
// client whose nodes cannot be read (migration_guide, upstream eff55824).
export function LocalConfigImport({ busy, onImport, onAddSubscription }) {
  const tr = useTranslation();
  const [configs, setConfigs] = useState([]), [loading, setLoading] = useState(true);
  const [error, setError] = useState(""), [imported, setImported] = useState({});
  const request = useRef(null), importing = useRef(false);
  async function detect() {
    request.current?.abort();
    const controller = new AbortController(); request.current = controller;
    setLoading(true); setError("");
    try {
      const result = await api("/proxy/local-configs", undefined, undefined, {}, { signal: controller.signal });
      if (!controller.signal.aborted) setConfigs(result.configs || []);
    } catch (error) { if (!controller.signal.aborted) setError(error.message); }
    finally { if (!controller.signal.aborted) setLoading(false); }
  }
  useEffect(() => { void detect(); return () => request.current?.abort(); }, []);
  async function importConfig(config) {
    if (busy || importing.current) return;
    importing.current = true;
    try {
      if (await onImport(config.id)) setImported(value => ({ ...value, [config.id]: true }));
    } finally { importing.current = false; }
  }
  // A private cache (macOS Vortex: 蓝天云, SakuraCat) names its state only;
  // the reason is the tooltip, and the way on is the guide or 添加订阅.
  const migrationRow = (config) => <li key={config.id} data-migration="true">
    <div><strong>{tr(config.client)} · {tr(config.name)}</strong>
      <p className="local-config-state" title={localizeBackendMessage(config.error, tr)}>{tr("私有缓存 · 不能导入")}</p></div>
    <div className="local-config-actions">
      <ProxyMigrationGuide onError={setError} />
      <button type="button" disabled={busy || !onAddSubscription} onClick={onAddSubscription}><Plus size={14} />{tr("添加订阅")}</button>
    </div>
  </li>;
  return <section className="local-config-import" aria-label={tr("导入本机代理配置")}>
    <div className="local-config-heading"><h4>{tr("从已有代理软件导入节点")}</h4><button type="button" disabled={busy || loading} onClick={detect}><RefreshCw size={14} />{tr("重新扫描")}</button></div>
    {loading ? <p role="status"><LoaderCircle size={16} className="spin" />{tr("正在查找本机配置…")}</p> : error ? <p role="alert" className="local-config-error">{localizeBackendMessage(error, tr)}</p> : configs.length ? <ul className="local-config-list">{configs.map(config => config.migration_guide ? migrationRow(config) : <li key={config.id}>
      <div><strong>{config.client} · {tr(config.name)}</strong><p>{[config.current && tr("当前配置"), ...(config.error ? [localizeBackendMessage(config.error, tr)] : [tr("{0} 个可导入节点", config.nodes), config.skipped && tr("{0} 个节点不兼容", config.skipped), config.refreshable ? tr("保留订阅链接，可手动更新") : tr("本地副本")])].filter(Boolean).join(" · ")}</p>{config.warning && <p className="local-config-warning">{localizeBackendMessage(config.warning, tr)}</p>}</div>
      <button type="button" disabled={busy || Boolean(config.error) || imported[config.id]} onClick={() => importConfig(config)}>{imported[config.id] ? <><Check size={14} />{tr("已导入")}</> : tr("导入此配置")}</button>
    </li>)}</ul> : <p role="status">{tr("还没有找到可导入的配置")}</p>}
  </section>;
}
