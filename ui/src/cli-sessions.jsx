import React, { useEffect, useRef, useState } from "react";
import { Folder, ListFilter, RefreshCw, Search, Trash2 } from "lucide-react";
import { api } from "./api";
import { InlineSelect } from "./inline-select";
import { Fold } from "./fold";
import { useListMotion } from "./list-motion.mjs";
import "./cli-sessions.css";
import { activeInterfaceLanguage, translate, useTranslation } from "./interface-language.mjs";
import { PageWait } from "./page-wait.jsx";
import { useWait } from "./page-wait.mjs";
import { reconcileSessionSnapshot, retainArchivedSelection, startSessionPolling } from "./cli-session-state.mjs";

export const desktopSessionRequest = (path, options = {}) => api("/cli" + path, options.body, undefined, {}, options);
export const sessionsChanged = () => window.dispatchEvent(new Event("cage-cli-sessions-changed"));
const archiveDateCache = new Map();
// One project's archived sessions.
function ArchiveRows({ items, still, children }) {
  const list = useRef(null);
  useListMotion(list, items.map(session => session.id), { still });
  return <div ref={list} className="archive-project-list">{children}</div>;
}

function formatArchiveDate(date) {
  const lang = activeInterfaceLanguage();
  let formatter = archiveDateCache.get(lang);
  if (!formatter) {
    formatter = new Intl.DateTimeFormat(lang, {year:"numeric",month:"long",day:"numeric",hour:"2-digit",minute:"2-digit",hour12:false});
    archiveDateCache.set(lang, formatter);
  }
  return formatter.format(date);
}
const projectLabel = path => path.replaceAll("\\", "/").split("/").filter(Boolean).at(-1) || path;
const archiveFilters = {all:"全部会话",pinned:"已置顶",deleting:"删除未完成"};

function ArchiveSelection({ items, selected, onToggle, disabled, label, children }) {
  const input = useRef(null);
  const count = items.filter(item => selected.has(item.id)).length;
  useEffect(() => { input.current.indeterminate = count > 0 && count < items.length; }, [count, items.length]);
  return <label className="archive-selection check-line">
    <input ref={input} type="checkbox" aria-label={label} checked={items.length > 0 && count === items.length}
      disabled={disabled} onChange={() => onToggle(items)} />
    {children && <span>{children}</span>}
  </label>;
}

export function useCLISessions(enabled, visible) {
  const [sessions, setSessions] = useState([]);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [revision, setRevision] = useState(0);
  // A list has come back since the environment was last read: an empty one
  // then means no sessions, not "not read yet" (the home page, 12-08).
  const [loaded, setLoaded] = useState(false);
  const refresh = () => { setLoading(true); setRevision(value => value + 1); };
  useEffect(() => {
    window.addEventListener("cage-cli-sessions-changed", refresh);
    return () => window.removeEventListener("cage-cli-sessions-changed", refresh);
  }, []);
  useEffect(() => {
    if (!enabled) setLoaded(false);
    if (!enabled || !visible) { setLoading(false); return; }
    return startSessionPolling(signal => desktopSessionRequest("/sessions", { signal }), {
      onLoading: setLoading,
      onResult: result => {
        setSessions(previous => reconcileSessionSnapshot(previous, result.sessions || [], Boolean(result.notice)));
        setError(result.notice || "");
        setLoaded(true);
      },
      onError: error => { if (!error.lost) setError(error.message); },
    });
  }, [enabled, visible, revision]);
  const continued = view => {
    setSessions(previous => previous.map(session => session.id === view.id ? { ...session, paused: view.paused } : session));
    refresh();
  };
  return { sessions, error, loading, loaded, refresh, continued };
}

// canRestore: 取消归档 is offered (canArchiveSession: the lock, shared
// beside the Desktop install, and the backend in reach); the restore
// otherwise waits on the lock, or is refused. path: what request asks, for
// the reason of a failed read.
export function ArchivedSessions({ request = desktopSessionRequest, path = "/cli/sessions", ready, canRestore = true, onRestored }) {
  const tr = useTranslation();
  const [sessions, setSessions] = useState(null);
  const [error, setError] = useState("");
  // Why the list could not be read ({ message }), until it is.
  const [readError, setReadError] = useState(null);
  const wait = useWait(!sessions && !readError);
  const [busy, setBusy] = useState(false);
  const [confirming, setConfirming] = useState("");
  const [revision, setRevision] = useState(0);
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState("all");
  const [project, setProject] = useState("");
  const [selected, setSelected] = useState(new Set());
  const [bulkConfirm, setBulkConfirm] = useState(null);
  const [resultMessage, setResultMessage] = useState("");
  const [progress, setProgress] = useState(null);
  // 重试 reads again at once: the polling starts over, and its first answer
  // tells the button.
  const answered = useRef(null);
  const readAgain = () => new Promise(resolve => {
    answered.current = resolve;
    setRevision(value => value + 1);
  });
  useEffect(() => {
    if (busy) return;
    const settle = ok => { answered.current?.(ok); answered.current = null; };
    return startSessionPolling(signal => request("/sessions?archived=true", { signal }), {
      onResult: result => {
        const list = result.sessions || [];
        setSessions(previous => reconcileSessionSnapshot(previous, list));
        setSelected(previous => retainArchivedSelection(previous, list));
        setReadError(result.notice ? { message: result.notice } : null);
        settle(true);
      },
      onError: error => { setReadError(error); settle(false); },
    });
  }, [request, revision, busy]);
  const change = async (items, operation) => {
    if (busy) return;
    setBusy(true); setError(""); setResultMessage("");
    setProgress({done:0, total:items.length});
    const completed = new Set(), failures = [];
    try {
      for (const session of items) {
        try {
          await request("/sessions/" + session.id + "/" + operation, {body:operation === "purge" ? {confirm:true} : {}});
          completed.add(session.id);
        } catch (error) { failures.push({session, message:error.message}); }
        setProgress({done:completed.size + failures.length, total:items.length});
      }
      setSessions(list => list.filter(item => !completed.has(item.id)));
      setSelected(previous => new Set([...previous].filter(id => !completed.has(id))));
      if (completed.size) {
        setConfirming("");
        setResultMessage(operation === "restore" ? translate("已取消归档 {0} 个会话。", completed.size) : translate("已永久删除 {0} 个会话。", completed.size));
        sessionsChanged();
      }
      setBulkConfirm(null);
      if (failures.length) setError(translate("{0} 个会话处理失败：{1}", failures.length, failures.map(({session,message}) => translate("“{0}”：{1}", session.title || translate("新会话"), message)).join("; ")));
      if (operation === "restore") for (const id of completed) onRestored?.(id);
    } finally { setBusy(false); setProgress(null); }
  };
  const resetSelection = (setter, value) => {
    setter(value); setSelected(new Set()); setBulkConfirm(null); setConfirming(""); setResultMessage("");
  };
  const toggleSelection = items => {
    const all = items.every(item => selected.has(item.id));
    setSelected(previous => {
      const next = new Set(previous);
      for (const item of items) { if (all) next.delete(item.id); else next.add(item.id); }
      return next;
    });
    setBulkConfirm(null); setConfirming(""); setResultMessage("");
  };
  const projects = [...new Set(sessions?.map(session => session.workspace) || [])];
  const selectedProject = projects.includes(project) ? project : "";
  const search = query.trim().toLocaleLowerCase();
  const groups = new Map();
  for (const session of sessions || []) {
    if (selectedProject && session.workspace !== selectedProject) continue;
    if (filter === "pinned" && !session.pinned || filter === "deleting" && !session.deleting) continue;
    if (search && !(session.title + " " + session.workspace).toLocaleLowerCase().includes(search)) continue;
    if (!groups.has(session.workspace)) groups.set(session.workspace, []);
    groups.get(session.workspace).push(session);
  }
  const visible = [...groups.values()].flat();
  const selectedItems = visible.filter(session => selected.has(session.id));
  const hasDeleting = selectedItems.some(session => session.deleting);
  return <section className="archived-sessions" aria-label={tr("已归档会话")}>
    <h2 className="archive-page-title">{tr("已归档会话")}</h2>
    <div className="archive-toolbar">
      <div className="archive-search"><Search size={16} aria-hidden="true" />
        <input className="archive-search-input" type="search" aria-label={tr("搜索已归档的会话")} placeholder={tr("搜索已归档的会话")} value={query} disabled={busy} onChange={event => resetSelection(setQuery, event.target.value)} />
      </div>
      <InlineSelect aria-label={tr("会话筛选")} value={filter} disabled={busy} onValueChange={value => resetSelection(setFilter, value)}
        displayLabel={<span className="archive-filter-label"><ListFilter size={17}/><span>{tr(archiveFilters[filter])}</span></span>}>
        {Object.entries(archiveFilters).map(([value,label]) => <option key={value} value={value}>{tr(label)}</option>)}
      </InlineSelect>
      <InlineSelect aria-label={tr("项目筛选")} value={selectedProject} disabled={busy} onValueChange={value => resetSelection(setProject, value)}
        displayLabel={<span className="archive-filter-label"><Folder size={17}/><span>{selectedProject ? projectLabel(selectedProject) : tr("所有项目")}</span></span>}>
        <option value="">{tr("所有项目")}</option>
        {projects.map(path => <option key={path} value={path}>{projects.some(other => other !== path && projectLabel(other) === projectLabel(path)) ? path : projectLabel(path)}</option>)}
      </InlineSelect>
    </div>
    {visible.length > 0 && <div className="archive-bulk-toolbar" role="group" aria-label={tr("批量处理会话")}>
      <ArchiveSelection items={visible} selected={selected} onToggle={toggleSelection} disabled={busy} label={tr("全选当前筛选结果")}>{tr("全选")}</ArchiveSelection>
      <span className="archive-note">{tr("已选择") + " "}{selectedItems.length}{" " + tr("个会话")}</span>
      <div className="archived-session-actions">
        <button className="archive-button" disabled={busy || !selectedItems.length} onClick={() => resetSelection(setSelected, new Set())}>{tr("清空选择")}</button>
        <button className="archive-restore" disabled={busy || !canRestore || !selectedItems.length || hasDeleting} onClick={() => change(selectedItems, "restore")}>{tr("批量取消归档")}</button>
        <button className="archive-button archive-delete" disabled={busy || !ready || !selectedItems.length} onClick={() => { setConfirming(""); setBulkConfirm(selectedItems); }}>{tr("批量删除")}</button>
      </div>
      {hasDeleting && <p className="archive-note archive-bulk-note">{tr("所选会话包含删除未完成项，请取消选择这些会话后再取消归档。")}</p>}
    </div>}
    <Fold open={Boolean(progress)}>{progress && <p role="status" className="archive-note">{tr("正在处理") + " "}{progress.done} / {progress.total}{" " + tr("个会话…")}</p>}</Fold>
    <Fold open={Boolean(resultMessage)}><p role="status" className="archive-note">{resultMessage}</p></Fold>
    {bulkConfirm && <div className="archive-confirm" role="group" aria-label={tr("确认批量永久删除会话")}>
      <p>{tr("永久删除所选的") + " "}{bulkConfirm.length}{" " + tr("个会话及其 Claude Code 原始对话和子代理记录？此操作无法撤销。")}</p>
      <div className="archived-session-actions"><button className="archive-button" disabled={busy} onClick={() => setBulkConfirm(null)}>{tr("取消")}</button>
        <button className="archive-button archive-delete" disabled={busy || !ready} onClick={() => change(bulkConfirm, "purge")}>{tr("永久删除所选会话")}</button></div>
    </div>}
    {(!sessions || wait) && <PageWait wait={wait} error={readError} path={path} failed="读取已归档会话失败，原因是{0}" buttonClass="archive-button" onRetry={readAgain} />}
    {(error || sessions && readError) && <div role="alert" className="archive-error">{error || readError.message}
      {readError && <button className="archive-button" onClick={readAgain} disabled={busy}>{tr("重试")}</button>}
    </div>}
    {!wait && sessions?.length === 0 && <p className="archive-note">{tr("暂无已归档会话。")}</p>}
    {Boolean(sessions?.length) && !groups.size && <p className="archive-note">{tr("没有符合筛选条件的已归档会话。")}</p>}
    {[...groups].map(([path,items]) => <section className="archive-project" key={path} aria-label={projectLabel(path) + tr("的已归档会话")}>
      <header className="archive-project-heading">
        <ArchiveSelection items={items} selected={selected} onToggle={toggleSelection} disabled={busy} label={tr("全选项目 {0} 的当前筛选结果", (path))} />
        <Folder size={18}/><h3 title={path}>{projectLabel(path)}</h3><span>{items.length}{" " + tr("个会话")}</span></header>
      <ArchiveRows items={items} still={`${filter} ${selectedProject} ${search}`}>{items.map(session => {
        const date = new Date(session.updated_at);
        return <article className="archived-session" key={session.id}>
          <div className="archived-session-row">
            <ArchiveSelection items={[session]} selected={selected} onToggle={toggleSelection} disabled={busy} label={tr("选择会话 {0}", (session.title || tr("新会话")))} />
            <div className="archived-session-title"><h4>{session.title || tr("新会话")}</h4>
              {!Number.isNaN(date.valueOf()) && <time dateTime={session.updated_at}>{formatArchiveDate(date)}</time>}
            </div>
            <div className="archived-session-actions">
              <button className="archive-icon-button" aria-label={session.deleting ? tr("重试删除") : tr("删除会话")} title={session.deleting ? tr("重试删除") : tr("删除会话")}
                disabled={busy || !ready} onClick={() => { setBulkConfirm(null); session.deleting ? change([session], "purge") : setConfirming(session.id); }}>
                {session.deleting ? <RefreshCw size={16}/> : <Trash2 size={16}/>}</button>
              <button className="archive-restore" disabled={busy || !canRestore || session.deleting} onClick={() => change([session], "restore")}>{tr("取消归档")}</button>
            </div>
          </div>
          {session.deleting && <p className="archive-note">{tr("永久删除尚未完成，连接恢复后可重试。")}</p>}
          {confirming === session.id && <div className="archive-confirm" role="group" aria-label={tr("确认永久删除会话")}>
            <p>{tr("永久删除“")}{session.title || tr("新会话")}{tr("”及其 Claude Code 原始对话和子代理记录？此操作无法撤销。")}</p>
            <div className="archived-session-actions"><button className="archive-button" disabled={busy} onClick={() => setConfirming("")}>{tr("取消")}</button>
              <button className="archive-button archive-delete" disabled={busy || !ready} onClick={() => change([session], "purge")}>{tr("永久删除")}</button></div>
          </div>}
        </article>;
      })}</ArchiveRows>
    </section>)}
    {!ready && null}
  </section>;
}
