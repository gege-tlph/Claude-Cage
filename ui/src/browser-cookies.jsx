import React, { useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { ChevronLeft, ChevronRight, Cookie, Eye, EyeOff, MoreHorizontal, Pencil, Plus, RefreshCw, Search, Trash2, X } from "lucide-react";
import { api } from "./api";
import { InlineSelect } from "./inline-select";
import { Modal } from "./modal";
import { PopupMenu } from "./popup-menu";
import { onCloseCommand, onCloseMenus } from "./menu-placement.mjs";
import { placeUnder } from "./place-under.mjs";
import { isInert } from "./inert.mjs";
import { activeInterfaceLanguage, useTranslation } from "./interface-language.mjs";
import { cookieEditable, cookieForm, cookieFormReady, cookieFromForm, newCookieForm, siteHostname } from "./browser-cookie-form.mjs";

const PAGE_SIZE = 50;

// Cookie 管理: a panel under the browser's ⋯ button (place-under.mjs), as
// 收藏夹 and 浏览历史, so the page keeps its height; 浏览器设置 › 隐私与
// 网站数据 shows the same content in its section. The panel is the shell, its
// content is BrowserCookies.
export function BrowserCookiesPanel({ tab, anchorRef, onClose }) {
  const tr = useTranslation();
  const panel = useRef();
  const closeRef = useRef(onClose);
  closeRef.current = onClose;
  // What the content has open over the panel: "editor" stands in for the
  // panel until it closes; "layer" is a menu or a question.
  const [layer, setLayer] = useState("");
  const layerRef = useRef("");
  layerRef.current = layer;
  useEffect(() => {
    const focusButton = () => anchorRef.current?.focus();
    let focusGiven = false;
    // A menu and a dialog of its own take Escape first (popup-menu.jsx,
    // modal.jsx) and stop it there.
    const key = event => {
      if (event.key !== "Escape" || event.defaultPrevented || layerRef.current || isInert(panel.current)) return;
      event.preventDefault();
      event.stopPropagation();
      closeRef.current();
    };
    document.addEventListener("keydown", key);
    // Its own editor and questions open over it. Any other dialog, and
    // settings, take the focus from the ⋯ button, to give it back there: not
    // once they have it.
    const stopListening = onCloseMenus(event => {
      if (event.target?.closest?.("[data-cookie-layer]")) return;
      focusGiven = true;
      focusButton();
      closeRef.current();
    });
    return () => {
      document.removeEventListener("keydown", key);
      stopListening();
      if (!focusGiven) focusButton();
    };
  }, [anchorRef]);
  // Ctrl+W closes one layer: a menu or a dialog of its own listens itself.
  useEffect(() => {
    if (layer) return undefined;
    return onCloseCommand(() => closeRef.current());
  }, [layer]);
  useLayoutEffect(() => {
    const place = () => placeUnder(anchorRef.current, panel.current);
    place();
    window.addEventListener("resize", place);
    return () => window.removeEventListener("resize", place);
  }, [anchorRef]);
  // Cookies belong to a site: moving within one keeps the list, its search
  // and selection; another site starts over.
  let site = tab.url;
  try { const url = new URL(tab.url); site = `${url.protocol}//${url.hostname}`; } catch { /* kept whole */ }
  return createPortal(<>
    <div className="favorites-dismiss" onClick={() => closeRef.current()} />
    <section ref={panel} className={`favorites-panel cookie-panel${layer === "editor" ? " behind" : ""}`} role="dialog"
      aria-label={tr("Cookie 管理")} data-browser-dialog>
      <BrowserCookies key={site} tab={tab} floating anchorRef={anchorRef} onClose={() => closeRef.current()} onLayer={setLayer} />
    </section>
  </>, document.body);
}

// The value field is masked until shown and is never logged; the form is
// discarded on close so the value does not outlive the editor. Under the
// button it opened from, as 添加收藏 (browser-favorites.jsx).
function CookieEditor({ editor, anchor, busy, error, onChange, onSave, onClose }) {
  const tr = useTranslation();
  const [revealed, setRevealed] = useState(false);
  const formId = useId(), valueId = useId();
  const { form } = editor;
  const ready = cookieFormReady(form);
  const title = editor.key ? "编辑 Cookie" : "新增 Cookie";
  const set = (name, value) => onChange({ ...form, [name]: value });
  const text = (name, extra = {}) => <input value={form[name]} disabled={busy} spellCheck={false} autoComplete="off"
    autoCapitalize="off" onChange={event => set(name, event.target.value)} {...extra} />;
  const toggle = (name, label) => <label className="modal-check">{label}<input type="checkbox" role="switch"
    checked={form[name]} disabled={busy} onChange={event => set(name, event.target.checked)} /></label>;
  return createPortal(<div className="cookie-layer cookie-editor-layer" data-cookie-layer data-browser-dialog>
    <Modal anchor={anchor?.isConnected ? anchor : undefined} title={title} onClose={busy ? undefined : onClose} footer={<>
      <button type="button" disabled={busy} onClick={onClose}>{tr("取消")}</button>
      <button type="submit" form={formId} className="primary" disabled={busy || !ready}>{tr("保存")}</button>
    </>}>
      <form id={formId} className="cookie-form" aria-label={tr(title)} noValidate
        onSubmit={event => { event.preventDefault(); if (ready && !busy) onSave(); }}>
        <label>{tr("名称")}{text("name", { maxLength: 4096, autoFocus: true })}</label>
        <div className="cookie-field">
          <label htmlFor={valueId}>{tr("值")}</label>
          <span className="password-input">
            <input id={valueId} className={revealed ? "" : "cookie-secret"} value={form.value} disabled={busy} maxLength={4096}
              spellCheck={false} autoComplete="off" autoCapitalize="off" data-sensitive="true"
              onChange={event => set("value", event.target.value)} />
            <button type="button" className="icon-button" aria-label={revealed ? tr("隐藏值") : tr("显示值")}
              title={revealed ? tr("隐藏值") : tr("显示值")} aria-pressed={revealed} onClick={() => setRevealed(!revealed)}>
              {revealed ? <EyeOff size={15} /> : <Eye size={15} />}
            </button>
          </span>
        </div>
        <div className="cookie-pair">
          <label>{tr("域名")}{text("domain", { maxLength: 254 })}</label>
          <label>{tr("路径")}{text("path", { maxLength: 1024 })}</label>
        </div>
        <div className="cookie-switches">
          {toggle("session", tr("会话结束时过期"))}
          {!form.session && <label className="modal-check cookie-expiry">{tr("过期时间")}
            <input type="datetime-local" value={form.expires} disabled={busy} onChange={event => set("expires", event.target.value)} /></label>}
          {toggle("secure", "Secure")}
          {toggle("httpOnly", "HttpOnly")}
          <div className="modal-check cookie-samesite"><span>SameSite</span>
            <InlineSelect aria-label="SameSite" value={form.sameSite} disabled={busy} onValueChange={sameSite => set("sameSite", sameSite)}>
              <option value="">{tr("未指定")}</option><option value="Lax">Lax</option><option value="Strict">Strict</option><option value="None">None</option>
            </InlineSelect></div>
        </div>
        {error && <p className="favorites-error" role="alert">{tr(error)}</p>}
      </form>
    </Modal>
  </div>, document.body);
}

// A question in the middle of the window, one sentence, before clearing or
// deleting more than one cookie. Over the panel: its own layer, not the
// workbench's (main.jsx confirm), which would sit under the panel.
function CookieQuestion({ question, onAnswer }) {
  const tr = useTranslation();
  return createPortal(<div className="cookie-layer cookie-question-layer" data-cookie-layer data-browser-dialog>
    <Modal title={question.title} onClose={() => onAnswer(false)} footer={<>
      <button type="button" onClick={() => onAnswer(false)}>{tr("取消")}</button>
      <button type="button" className="primary danger" onClick={() => onAnswer(true)}>{question.confirm}</button>
    </>}>
      <div className="modal-body"><p>{question.body}</p></div>
    </Modal>
  </div>, document.body);
}

// The list of one tab's cookies. floating: inside BrowserCookiesPanel, with
// its title, 刷新, ⋯ and 关闭 at the top; anchorRef is the browser's ⋯
// button, which the editor opens under in place of the panel. Without it (浏览
// 器设置) 刷新 and ⋯ follow 新增, and the editor opens under its button.
// onLayer tells the panel what is open over it.
export function BrowserCookies({ tab, floating = false, anchorRef, onClose, onLayer }) {
  const tr = useTranslation();
  const hostname = siteHostname(tab.url);
  const [scope, setScope] = useState(hostname ? "site" : "all");
  const [query, setQuery] = useState("");
  const [page, setPage] = useState(0);
  const [revision, setRevision] = useState(0);
  const [data, setData] = useState(null);
  const [value, setValue] = useState(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [selected, setSelected] = useState(new Set());
  const [editor, setEditor] = useState(null);
  const [question, setQuestion] = useState(null);
  // One menu at a time: { kind: "clear" | "row", anchor, cookie }.
  const [menu, setMenu] = useState(null);
  const generation = useRef(0), search = useRef(null), operation = useRef(false), selectAll = useRef(null), rows = useRef(null);
  // The button an editor or a question opened from, to go back to.
  const opener = useRef(null);
  const selectableKeys = data?.selectableKeys || [];
  const allSelected = selectableKeys.length > 0 && selectableKeys.every(key => selected.has(key));
  const updateNeeded = Boolean(data) && !data.selectableKeys;
  useEffect(() => {
    if (selectAll.current) selectAll.current.indeterminate = selected.size > 0 && !allSelected;
  }, [selected, allSelected, data]);
  useEffect(() => { if (floating) search.current?.focus(); }, [floating]);
  useEffect(() => { onLayer?.(editor ? "editor" : question || menu ? "layer" : ""); }, [editor, question, menu, onLayer]);
  useEffect(() => () => onLayer?.(""), [onLayer]);
  // Back from the editor or a question: to the button it opened from, or the
  // search when that button went with the list.
  const layerOpen = Boolean(editor || question);
  useEffect(() => {
    if (layerOpen || !opener.current) return;
    const target = opener.current;
    opener.current = null;
    (target.isConnected ? target : search.current)?.focus();
  }, [layerOpen]);
  useEffect(() => {
    const version = ++generation.current;
    // The rows stay while the next ones load: a search does not blank the list.
    setLoading(true); setValue(null); setError("");
    api("/browser/cookies", { id: tab.id, url: tab.url, mode: "list", scope, query, page })
      .then(result => {
        if (version !== generation.current) return;
        setData(result);
        const available = new Set(result.selectableKeys);
        setSelected(previous => new Set([...previous].filter(key => available.has(key))));
      })
      .catch(error => { if (version === generation.current) setError(error.message); })
      .finally(() => { if (version === generation.current) setLoading(false); });
    return () => { generation.current++; };
  }, [tab.id, hostname, scope, query, page, revision]);
  useEffect(() => { if (rows.current) rows.current.scrollTop = 0; }, [data?.page, scope, query]);
  // extra.scope: 清空 names its own range; the list then reads its own again.
  const run = async (mode, cookieKey, extra = {}, edit = null) => {
    if (operation.current || loading) return false;
    operation.current = true; setBusy(true); setError("");
    const version = generation.current;
    try {
      const result = await api("/browser/cookies", { id: tab.id, url: tab.url, mode, scope, query, page, cookieKey,
        ...(mode === "delete-selected" ? { cookieKeys: [...selected] } : {}), ...extra });
      if (version !== generation.current) return false;
      if (mode === "details" && edit) {
        setValue(null); setEditor({ key: cookieKey, form: cookieForm(edit, result.value) });
      } else if (mode === "details") setValue({ key: cookieKey, value: result.value });
      else {
        setValue(null); setEditor(null);
        if (extra.scope && extra.scope !== scope) { setSelected(new Set()); setRevision(revision + 1); return true; }
        setData(result);
        const available = new Set(result.selectableKeys);
        setSelected(previous => new Set([...previous].filter(key => available.has(key))));
      }
      return true;
    } catch (error) {
      if (version === generation.current) setError(error.message);
      return false;
    } finally { operation.current = false; setBusy(false); }
  };
  const idle = !busy && !loading;
  const changeView = change => { setSelected(new Set()); setMenu(null); change(); setPage(0); };
  const refresh = () => { setSelected(new Set()); setRevision(revision + 1); };
  const openEditor = (next, from) => { opener.current = from; setError(""); setEditor(next); };
  const closeEditor = () => { setEditor(null); setError(""); };
  const ask = (next, from) => { opener.current = from; setQuestion(next); };
  // 清空 does not follow the search: the site's own count is read for it.
  const askClear = async (range, from) => {
    setMenu(null);
    from?.focus();
    if (range === "all") {
      ask({ title: tr("清空所有网站的 Cookie？"), confirm: tr("清空"), run: () => run("clear", undefined, { scope: "all" }),
        body: tab.incognito ? tr("这个无痕会话里所有网站的 Cookie 将删除，各网站上的登录将退出。") : tr("普通会话里所有网站的 Cookie 将删除，各网站上的登录将退出。") }, from);
      return;
    }
    let count = scope === "site" && !query && data ? data.total : null;
    if (count === null) {
      try { count = (await api("/browser/cookies", { id: tab.id, url: tab.url, mode: "list", scope: "site", query: "", page: 0 })).total; }
      catch (error) { setError(error.message); return; }
    }
    ask({ title: tr("清空 {0} 的 Cookie？", hostname), confirm: tr("清空"), run: () => run("clear", undefined, { scope: "site" }),
      body: tr("{0} 的 {1} 条 Cookie 将删除，在这个网站上的登录将退出。", hostname, count) }, from);
  };
  const askDeleteSelected = from => ask({ title: tr("删除 {0} 条 Cookie？", selected.size), confirm: tr("删除"), run: () => run("delete-selected"),
    body: tr("所选的 {0} 条 Cookie 将删除，无法恢复。", selected.size) }, from);
  // A cleared or deleted row takes the focus with it: it goes to the search.
  const keepFocus = useRef(false);
  useEffect(() => {
    if (!keepFocus.current) return;
    keepFocus.current = false;
    const focused = document.activeElement;
    if (!focused || focused === document.body) search.current?.focus();
  }, [data]);
  const answer = async yes => {
    const current = question;
    setQuestion(null);
    if (!yes || !current) return;
    keepFocus.current = true;
    await current.run();
  };
  const toggleMenu = (next, event) => setMenu(menu?.anchor === event.currentTarget ? null : { ...next, anchor: event.currentTarget });
  const session = tab.incognito ? tr("无痕会话") : tr("普通会话");
  const name = cookie => cookie.name || tr("（空名称）");
  const expiry = cookie => cookie.session ? tr("会话结束时过期")
    : tr("{0} 过期", new Date(cookie.expires * 1000).toLocaleDateString(activeInterfaceLanguage(), { year: "numeric", month: "2-digit", day: "2-digit" }));
  const partitionNote = tr("分区 Cookie 只能随清空所有网站删除");
  const tools = <>
    <button className="icon-button" aria-label={tr("刷新 Cookie")} title={tr("刷新")} disabled={!idle} onClick={refresh}><RefreshCw size={15} /></button>
    <button className="icon-button cookie-more" aria-label={tr("更多")} title={tr("更多")} aria-haspopup="menu"
      aria-expanded={menu?.kind === "clear" || undefined} disabled={!data} onClick={event => toggleMenu({ kind: "clear" }, event)}>
      <MoreHorizontal size={17} /></button>
  </>;
  const pages = data && data.total > PAGE_SIZE;
  // A row's ⋯: 编辑 and 删除. 编辑 of another site's cookie stays in the
  // menu, unable, and takes the focus first: Enter there deletes nothing.
  const rowMenu = menu?.kind === "row" && (() => {
    const { cookie, anchor: from } = menu;
    const editable = cookieEditable(cookie, hostname);
    const edit = async () => {
      if (!editable) return;
      setMenu(null); from.focus();
      opener.current = from;
      if (!(await run("details", cookie.key, {}, cookie))) opener.current = null;
    };
    return <PopupMenu anchor={from} label={tr("更多")} className="vault-menu cookie-menu" onClose={() => setMenu(null)}>
      <button type="button" role="menuitem" className="popup-menu-item" disabled={!idle} aria-disabled={!editable || undefined}
        title={cookie.partitionKey || cookie.partitionKeyOpaque ? tr("暂不支持编辑分区 Cookie") : editable ? undefined : tr("只能编辑当前网站的 Cookie")}
        onClick={edit}><Pencil size={16} /><span>{tr("编辑")}</span></button>
      <button type="button" role="menuitem" className="popup-menu-item vault-menu-danger" disabled={!idle || cookie.partitionKeyOpaque}
        title={cookie.partitionKeyOpaque ? partitionNote : undefined}
        onClick={() => { setMenu(null); from.focus(); keepFocus.current = true; void run("delete", cookie.key); }}>
        <Trash2 size={16} /><span>{tr("删除")}</span></button>
    </PopupMenu>;
  })();
  return <div className={`cookie-manager${floating ? "" : " embedded"}`} aria-busy={busy || loading}
    {...(floating ? {} : { role: "region", "aria-label": tr("Cookie 管理") })}>
    {floating && <header>
      <h2>{tr("Cookie")}</h2><span className="cookie-session">{session}</span>
      {tools}
      <button className="icon-button" aria-label={tr("关闭")} title={tr("关闭")} onClick={onClose}><X size={17} /></button>
    </header>}
    {hostname && <div className="plugin-segmented picked-slide cookie-scope" role="radiogroup" aria-label={tr("Cookie 网站范围")}>
      {[["site", hostname], ["all", tr("所有网站")]].map(([id, label]) => <button key={id} type="button" role="radio"
        aria-checked={scope === id} disabled={busy} onClick={() => scope !== id && changeView(() => setScope(id))}>{label}</button>)}
    </div>}
    <div className="cookie-tools">
      <label className="favorites-search"><Search size={15} />
        <input ref={search} aria-label={tr("搜索 Cookie")} placeholder={tr("搜索 Cookie")} maxLength={200} value={query}
          disabled={busy} onChange={event => { const next = event.target.value; changeView(() => setQuery(next)); }} /></label>
      <button className="quiet-button" aria-label={tr("新增 Cookie")} title={hostname ? tr("新增 Cookie") : tr("请在网站页面中新增 Cookie")}
        disabled={!idle || !data || !hostname} onClick={event => { setValue(null); openEditor({ form: newCookieForm(tab.url) }, event.currentTarget); }}>
        <Plus size={15} />{tr("新增")}</button>
      {!floating && tools}
    </div>
    {error && !editor && <p className="favorites-error cookie-error" role="alert">{tr(error)}</p>}
    {!data ? loading && <div className="favorites-empty"><p>{tr("正在读取 Cookie…")}</p></div>
      : data.total === 0 ? <div className="favorites-empty"><Cookie size={22} /><p>{query ? tr("无匹配的 Cookie") : tr("无 Cookie")}</p></div>
      : <>
        <div className="cookie-list-head">
          <label title={updateNeeded ? tr("需更新环境组件") : pages ? tr("全选当前搜索结果（{0} 条，含所有分页）", selectableKeys.length) : undefined}>
            <input ref={selectAll} type="checkbox" checked={allSelected} disabled={busy || !selectableKeys.length}
              onChange={event => setSelected(new Set(event.target.checked ? selectableKeys : []))} />{tr("全选")}</label>
          <span role="status">{selected.size ? tr("已选 {0} 条", selected.size) : tr("{0} 条", data.total)}</span>
          {selected.size > 0 && <button type="button" className="cookie-delete" disabled={!idle}
            onClick={event => askDeleteSelected(event.currentTarget)}>{tr("删除")}</button>}
        </div>
        <div className="cookie-rows" ref={rows}>
          {data.cookies.map(cookie => {
            const shown = value?.key === cookie.key;
            const selectable = selectableKeys.includes(cookie.key);
            return <div className="cookie-row" key={cookie.key}>
              <input type="checkbox" aria-label={tr("选择 Cookie {0}", name(cookie))} checked={selected.has(cookie.key)}
                disabled={busy || !selectable} title={updateNeeded ? tr("需更新环境组件") : cookie.partitionKeyOpaque ? partitionNote : undefined}
                onChange={event => {
                  const checked = event.target.checked;
                  setSelected(previous => {
                    const next = new Set(previous);
                    if (checked) next.add(cookie.key); else next.delete(cookie.key);
                    return next;
                  });
                }} />
              <div className="cookie-row-copy">
                <strong title={name(cookie)}>{name(cookie)}</strong>
                <small title={cookie.session ? undefined : new Date(cookie.expires * 1000).toLocaleString(activeInterfaceLanguage())}>
                  {cookie.domain} · {cookie.path} · {expiry(cookie)}</small>
                {shown && <pre className="cookie-value" data-sensitive="true">{value.value || tr("（空值）")}</pre>}
              </div>
              <div className="cookie-row-actions">
                <button type="button" className="icon-button" aria-label={shown ? tr("隐藏值") : tr("查看值")} title={shown ? tr("隐藏值") : tr("查看值")}
                  aria-pressed={shown} disabled={busy} onClick={() => shown ? setValue(null) : run("details", cookie.key)}>
                  {shown ? <EyeOff size={15} /> : <Eye size={15} />}</button>
                <button type="button" className="icon-button" aria-label={tr("更多")} title={tr("更多")} aria-haspopup="menu"
                  aria-expanded={menu?.cookie?.key === cookie.key || undefined} onClick={event => toggleMenu({ kind: "row", cookie }, event)}>
                  <MoreHorizontal size={15} /></button>
              </div>
            </div>;
          })}
        </div>
        {pages && <footer className="cookie-pager">
          <span>{data.page * PAGE_SIZE + 1}–{Math.min(data.total, (data.page + 1) * PAGE_SIZE)} / {data.total}</span>
          <span>
            <button type="button" className="icon-button" aria-label={tr("上一页")} title={tr("上一页")} disabled={!idle || data.page === 0}
              onClick={() => setPage(data.page - 1)}><ChevronLeft size={16} /></button>
            <button type="button" className="icon-button" aria-label={tr("下一页")} title={tr("下一页")}
              disabled={!idle || (data.page + 1) * PAGE_SIZE >= data.total} onClick={() => setPage(data.page + 1)}><ChevronRight size={16} /></button>
          </span>
        </footer>}
      </>}
    {menu?.kind === "clear" && <PopupMenu anchor={menu.anchor} label={tr("更多")} className="vault-menu cookie-menu" onClose={() => setMenu(null)}>
      {hostname && <button type="button" role="menuitem" className="popup-menu-item vault-menu-danger" disabled={!idle}
        onClick={() => askClear("site", menu.anchor)}><Trash2 size={16} /><span>{tr("清空 {0}", hostname)}</span></button>}
      <button type="button" role="menuitem" className="popup-menu-item vault-menu-danger" disabled={!idle}
        onClick={() => askClear("all", menu.anchor)}><Trash2 size={16} /><span>{tr("清空所有网站")}</span></button>
    </PopupMenu>}
    {rowMenu}
    {editor && <CookieEditor key={editor.key || "new"} editor={editor} busy={busy} error={error}
      anchor={floating ? anchorRef?.current : opener.current} onChange={form => setEditor({ ...editor, form })} onClose={closeEditor}
      onSave={() => run("set", editor.key || undefined, { cookie: cookieFromForm(editor.form) })} />}
    {question && <CookieQuestion question={question} onAnswer={answer} />}
  </div>;
}
