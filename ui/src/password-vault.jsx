import React, { useEffect, useId, useRef, useState } from "react";
import { Check, CircleAlert, Copy, Eye, EyeOff, KeyRound, MoreHorizontal, Pencil, Plus, Search, Trash2 } from "lucide-react";
import { api, writeClipboard } from "./api";
import "./password-vault.css";
import { useTranslation } from "./interface-language.mjs";
import { AccountProof, onThisComputer, useAccount, useProof } from "./account";
import { Modal } from "./modal";
import { PopupMenu } from "./popup-menu";
import { ActionButton, useAction, usePhase } from "./action-button";
import { localizeBackendMessage } from "./backend-message.mjs";

const emptyBrowser = { available: false, entries: [], candidates: [] };
export function usePasswordVault(ready, tab) {
  const [state, setState] = useState(emptyBrowser);
  const refresh = useRef(null), mutation = useRef(0);
  useEffect(() => {
    let cancelled = false, timer, running = false;
    setState(emptyBrowser);
    const poll = async () => {
      if (running || cancelled || !ready) return;
      running = true;
      const revision = mutation.current;
      clearTimeout(timer);
      try {
        const value = await api("/vault/browser", { action: "status", tab });
        if (!cancelled && revision === mutation.current) setState({ ...emptyBrowser, ...value,
          entries: value?.entries || [], candidates: value?.candidates || [], tab });
      } catch (error) {
        if (!cancelled) setState({ ...emptyBrowser, message: error.message });
      } finally {
        running = false;
        if (!cancelled && ready) timer = setTimeout(poll, 2000);
      }
    };
    refresh.current = poll;
    void poll();
    return () => { cancelled = true; clearTimeout(timer); refresh.current = null; };
  }, [ready, tab]);
  const act = async input => {
    await api("/vault/browser", input);
    mutation.current++;
    if (input.candidate) setState(previous => ({ ...previous, candidates: previous.candidates.filter(value => value.id !== input.candidate) }));
    await refresh.current?.();
  };
  return { state, act };
}

export function BrowserVaultBar({ tab, vault, onManage, ready, menu = false }) {
  const tr = useTranslation();
  const [open, setOpen] = useState(false), [busy, setBusy] = useState(false), [message, setMessage] = useState("");
  const { state, act } = vault;
  const entries = state.tab === tab.id ? state.entries : [];
  const candidate = state.candidates.find(value => value.tab === tab.id);
  useEffect(() => { setOpen(false); setMessage(""); }, [tab.id, tab.url]);
  const run = async (input, success) => {
    setBusy(true); setMessage("");
    try { await act(input); setMessage(success); }
    catch (error) { setMessage(error.message); }
    finally { setBusy(false); }
  };
  return <div className="vault-browser" onKeyDown={event => {
    if (event.key === "Escape" && open) { event.stopPropagation(); setOpen(false); event.currentTarget.querySelector("button").focus(); }
  }}>
    <div className="vault-browser-heading">
      <button className={menu ? "browser-menu-item" : "text-button"} role={menu ? "menuitem" : undefined}
        aria-expanded={open} onClick={() => setOpen(!open)}>
        <KeyRound size={16} /><span>{tr("密码")}{entries.length ? " · " + tr("{0} 个账号", entries.length) : ""}</span>
      </button>
      {message && <span role="status">{message}</span>}
    </div>
    {candidate && <div className="vault-save" role="region" aria-label={tr("保存网站密码")}>
      <div><strong>{candidate.update ? tr("更新此账号的密码？") : tr("保存此账号密码？")}</strong>
        <span>{candidate.origin} · {candidate.username || tr("未填写用户名")}</span>
        </div>
      <div className="vault-actions">
        <button className="primary" disabled={busy} onClick={() => run({ action: "save", candidate: candidate.id }, tr("密码已保存"))}>{candidate.update ? tr("更新密码") : tr("保存密码")}</button>
        <button disabled={busy} onClick={() => run({ action: "dismiss", candidate: candidate.id }, "")}>{tr("暂不保存")}</button>
        <button className="text-button" disabled={busy} onClick={() => run({ action: "never", candidate: candidate.id }, tr("此网站不再提示保存"))}>{tr("此网站不再提示")}</button>
      </div>
    </div>}
    {open && <div className="vault-picker" role="region" aria-label={tr("当前网站的密码")}>
      {!ready ? <p>{tr("请先启动环境")}</p> : !state.available ? <p>{state.message || tr("正在连接浏览器密码功能…")}</p> :
        entries.length ? entries.map(entry => <button className="vault-account-choice" key={entry.id} disabled={busy}
          onClick={() => run({ action: "fill", tab: tab.id, id: entry.id, document: state.document }, tr("已填写，请在网页中提交登录"))}>
          <span>{entry.username || tr("未填写用户名")}</span><span>{tr("填入账号密码")}</span>
        </button>) : <p>{tr("此网站尚未保存账号密码。")}</p>}
      <button className="text-button" onClick={onManage}>{tr("管理密码保险箱")}</button>
    </div>}
  </div>;
}

// 设置 › 密码保险箱 (user 12-13): names and states only. The records are
// rows of a settings card: 查看密码 and 复制密码 as icons, 编辑 and 删除
// under 更多. Adding, editing and the verification before 查看 or 复制 are
// dialogs; a failure shows where it happened (the field, the button, the
// row), never at the top of the page.
const REVEAL_SHOWN_MS = 30000;
const COPIED_MS = 1200;
// "{操作}失败，原因是{事实}" (failure-messages-concrete): template, then the error.
const failedBecause = (tr, template, error) => tr(template, localizeBackendMessage(error?.message || String(error), tr));
export function PasswordVaultSettings({ onConfirm }) {
  const tr = useTranslation();
  const { account } = useAccount();
  // An account without a password (受信任的本机) shows and copies with the
  // system's sign-in, in this computer's window only (D3).
  const trustedLocal = Boolean(account?.trusted_local);
  const elsewhere = trustedLocal && !onThisComputer();
  const [store, setStore] = useState(null), [loadError, setLoadError] = useState("");
  const [search, setSearch] = useState("");
  const [editing, setEditing] = useState(null), [verify, setVerify] = useState(null), [menu, setMenu] = useState(null);
  const [revealed, setRevealed] = useState(null), [copied, setCopied] = useState(null);
  // A failure of one row's action, said under its name: { id, text }.
  const [rowFailure, setRowFailure] = useState(null);
  const alive = useRef(true);
  // After a verification the same window shows or copies again without
  // asking for a minute (D1). Kept in memory only; losing the focus,
  // leaving the page or locking ends it at once.
  const grace = useRef(null);
  const unlocked = useRef(Boolean(account?.unlocked));
  unlocked.current = Boolean(account?.unlocked);
  const forget = () => {
    const held = grace.current;
    grace.current = null;
    if (held && unlocked.current) api("/vault", { action: "forget", grace: held.token }).catch(() => {});
  };
  const refresh = async () => {
    const data = await api("/vault");
    // A missing or null list reads as empty instead of failing the page (12-13).
    if (alive.current) { setStore({ entries: data?.entries || [], blocked: data?.blocked || [] }); setLoadError(""); }
  };
  // Read quietly: the list or the empty state comes when it is read.
  const load = () => refresh().catch(error => { if (alive.current) setLoadError(error.message); });
  useEffect(() => {
    alive.current = true;
    void load();
    const hide = () => { setRevealed(null); forget(); };
    const hidden = () => { if (document.hidden) hide(); };
    window.addEventListener("blur", hide);
    document.addEventListener("visibilitychange", hidden);
    return () => {
      alive.current = false;
      forget();
      window.removeEventListener("blur", hide);
      document.removeEventListener("visibilitychange", hidden);
    };
  }, []);
  useEffect(() => { if (!account?.unlocked) { grace.current = null; setRevealed(null); } }, [account?.unlocked]);
  useEffect(() => {
    if (!revealed) return;
    const timer = setTimeout(() => setRevealed(null), REVEAL_SHOWN_MS);
    return () => clearTimeout(timer);
  }, [revealed]);
  useEffect(() => {
    if (!copied) return;
    const timer = setTimeout(() => setCopied(null), COPIED_MS);
    return () => clearTimeout(timer);
  }, [copied]);
  // Shows or copies a revealed password; a clipboard that refuses is said on
  // the copy button.
  const perform = async (entry, mode, password) => {
    if (mode === "view") { setRevealed({ id: entry.id, password }); return; }
    try { await writeClipboard(password); if (alive.current) setCopied(entry.id); }
    catch (error) { if (alive.current) setRowFailure({ id: entry.id, copy: true, text: failedBecause(tr, "复制密码失败，原因是{0}", error) }); }
  };
  const ask = async (entry, mode) => {
    setRowFailure(null);
    const held = grace.current;
    if (held && Date.now() < held.until) {
      try {
        const result = await api("/vault", { action: "reveal", id: entry.id, grace: held.token });
        if (alive.current) await perform(entry, mode, result.password);
        return;
      } catch { grace.current = null; }
    }
    if (alive.current) setVerify({ entry, mode });
  };
  const verified = async (entry, mode, result) => {
    if (result.grace) grace.current = { token: result.grace, until: Date.now() + Math.max(0, (Number(result.grace_seconds) || 0) - 2) * 1000 };
    setVerify(null);
    await perform(entry, mode, result.password);
  };
  const remove = async entry => {
    setRowFailure(null);
    const body = entry.username
      ? tr("{0} 的账号 {1} 的密码将从密码保险箱删除，无法恢复。", entry.origin, entry.username)
      : tr("{0} 的密码将从密码保险箱删除，无法恢复。", entry.origin);
    if (!(await onConfirm({ title: "删除密码记录？", body, confirm: "删除", danger: true }))) return;
    try { await api("/vault", { action: "delete", id: entry.id }); if (revealed?.id === entry.id) setRevealed(null); await refresh(); }
    catch (error) { if (alive.current) setRowFailure({ id: entry.id, text: failedBecause(tr, "删除密码记录失败，原因是{0}", error) }); }
  };
  const unblock = async origin => {
    setRowFailure(null);
    try { await api("/vault", { action: "unblock", origin }); await refresh(); }
    catch (error) { if (alive.current) setRowFailure({ id: origin, text: failedBecause(tr, "恢复提示失败，原因是{0}", error) }); }
  };
  const entries = (store?.entries || []).filter(entry => `${entry.origin} ${entry.username}`.toLowerCase().includes(search.toLowerCase()));
  const rowError = id => rowFailure?.id === id && !rowFailure.copy && <small className="account-row-error" role="alert">{rowFailure.text}</small>;
  return <section className="vault-settings">
    <div className="section-title"><h3>{tr("密码保险箱")}</h3></div>
    {!store && loadError && <div className="vault-load-failed">
      <p className="account-error" role="alert">{failedBecause(tr, "读取密码保险箱失败，原因是{0}", loadError)}</p>
      <button type="button" className="quiet-button" onClick={load}>{tr("重试")}</button>
    </div>}
    {store && <>
      <div className="vault-toolbar">
        {store.entries.length > 0 && <div className="vault-search">
          <Search size={15} aria-hidden="true" />
          <input type="search" className="vault-search-input" aria-label={tr("搜索")} value={search} onChange={event => setSearch(event.target.value)} />
        </div>}
        <button type="button" className="quiet-button vault-add" onClick={() => { setRowFailure(null); setEditing({ origin: "", username: "" }); }}><Plus size={15} aria-hidden="true" />{tr("添加密码")}</button>
      </div>
      {entries.length ? <div className="settings-card vault-list">{entries.map(entry => {
        const shown = revealed?.id === entry.id;
        const copyFailed = rowFailure?.id === entry.id && rowFailure.copy;
        const lockedOut = elsewhere ? tr("仅限在本机操作") : undefined;
        return <div className="settings-row vault-row" key={entry.id}>
          <div className="settings-row-copy">
            <strong>{entry.origin}</strong>
            <small>{entry.username || tr("无用户名")}</small>
            {shown && <output className="vault-secret" aria-label={tr("已保存的网站密码")}>{revealed.password}</output>}
            {rowError(entry.id)}
          </div>
          <div className="vault-row-actions">
            <button type="button" className="icon-button" disabled={elsewhere} title={lockedOut}
              aria-label={shown ? tr("隐藏密码") : tr("查看密码")}
              onClick={() => shown ? setRevealed(null) : ask(entry, "view")}>
              {shown ? <EyeOff size={16} aria-hidden="true" /> : <Eye size={16} aria-hidden="true" />}
            </button>
            <button type="button" className={`icon-button${copied === entry.id ? " vault-copied" : ""}${copyFailed ? " vault-copy-failed" : ""}`} disabled={elsewhere}
              title={lockedOut || (copyFailed ? rowFailure.text : undefined)}
              aria-label={copied === entry.id ? tr("已复制") : tr("复制密码")}
              onClick={() => ask(entry, "copy")}>
              {copied === entry.id ? <Check size={16} aria-hidden="true" /> : copyFailed ? <CircleAlert size={16} aria-hidden="true" /> : <Copy size={16} aria-hidden="true" />}
            </button>
            <button type="button" className="icon-button" aria-label={tr("更多")} aria-haspopup="menu"
              aria-expanded={menu?.entry.id === entry.id || undefined}
              onClick={event => setMenu(menu?.entry.id === entry.id ? null : { entry, anchor: event.currentTarget })}>
              <MoreHorizontal size={16} aria-hidden="true" />
            </button>
          </div>
        </div>;
      })}</div> : <div className="vault-empty"><KeyRound size={24} aria-hidden="true" /><p>{search ? tr("无匹配的记录") : tr("无密码记录")}</p></div>}
      {/* Said once a password is copied; the copy button shows it too. */}
      <span className="sr-only" role="status">{copied ? tr("已复制") : ""}</span>
      {store.blocked.length > 0 && <section className="vault-blocked" aria-label={tr("不再提示保存的网站")}>
        <h4>{tr("不再提示保存的网站")}</h4>
        <div className="settings-card">{store.blocked.map(origin => <div className="settings-row" key={origin}>
          <div className="settings-row-copy"><strong>{origin}</strong>{rowError(origin)}</div>
          <div className="settings-row-control"><button type="button" className="quiet-button" onClick={() => unblock(origin)}>{tr("恢复提示")}</button></div>
        </div>)}</div>
      </section>}
    </>}
    {menu && <PopupMenu anchor={menu.anchor} label={tr("更多")} className="vault-menu" onClose={() => setMenu(null)}>
      <button type="button" role="menuitem" className="popup-menu-item" onClick={() => { const { entry } = menu; setMenu(null); setRowFailure(null); setEditing(entry); }}>
        <Pencil size={14} aria-hidden="true" /><span>{tr("编辑")}</span>
      </button>
      <button type="button" role="menuitem" className="popup-menu-item vault-menu-danger" onClick={() => { const { entry } = menu; setMenu(null); void remove(entry); }}>
        <Trash2 size={14} aria-hidden="true" /><span>{tr("删除")}</span>
      </button>
    </PopupMenu>}
    {editing && <VaultEntryDialog entry={editing} onConfirm={onConfirm} onClose={() => setEditing(null)}
      onSaved={async () => { setEditing(null); setRevealed(null); await refresh().catch(error => { if (alive.current) setLoadError(error.message); }); }} />}
    {verify && <VaultVerifyDialog entry={verify.entry} mode={verify.mode} systemOnly={trustedLocal}
      onClose={() => setVerify(null)} onVerified={result => verified(verify.entry, verify.mode, result)} />}
  </section>;
}

// VaultEntryDialog adds a record or edits one. With something typed, a
// click beside it keeps it open, and Escape or × asks first.
function VaultEntryDialog({ entry, onConfirm, onClose, onSaved }) {
  const tr = useTranslation();
  const editing = Boolean(entry.id);
  const [draft, setDraft] = useState({ id: entry.id, origin: entry.origin || "", username: entry.username || "", password: "" });
  const [visible, setVisible] = useState(false);
  const [error, setError] = useState("");
  const { phase, run } = useAction(() => api("/vault", { action: "save", entry: draft }));
  const ids = { origin: useId(), username: useId(), password: useId() };
  const dirty = editing
    ? draft.origin !== entry.origin || draft.username !== (entry.username || "") || Boolean(draft.password)
    : Boolean(draft.origin || draft.username || draft.password);
  const close = async () => {
    if (phase === "busy") return;
    if (dirty && !(await onConfirm({ title: "放弃尚未保存的修改？", body: "填写的内容将丢失。", confirm: "放弃修改" }))) return;
    onClose();
  };
  const submit = async event => {
    event.preventDefault();
    if (phase === "busy") return;
    setError("");
    try { await run(); }
    catch (failure) { setError(failedBecause(tr, "保存密码记录失败，原因是{0}", failure)); return; }
    await onSaved();
  };
  const set = (field) => event => setDraft({ ...draft, [field]: event.target.value });
  return <Modal title={editing ? tr("编辑密码") : tr("添加密码")} onClose={close} scrimCloses={!dirty}>
    <form className="account-password-dialog vault-dialog" onSubmit={submit}>
      <div className="account-field">
        <label htmlFor={ids.origin}>{tr("网站地址")}</label>
        <input id={ids.origin} type="url" required autoFocus placeholder="https://mail.example.com" value={draft.origin} onChange={set("origin")} />
      </div>
      <div className="account-field">
        <label htmlFor={ids.username}>{tr("账号或邮箱")}</label>
        <input id={ids.username} autoComplete="off" maxLength={1024} value={draft.username} onChange={set("username")} />
      </div>
      <div className="account-field">
        <label htmlFor={ids.password}>{tr("网站密码")}</label>
        <span className="password-input">
          <input id={ids.password} type={visible ? "text" : "password"} autoComplete="new-password" required={!editing} maxLength={8192}
            placeholder={editing ? tr("不修改") : undefined} value={draft.password} onChange={set("password")} />
          <button type="button" className="icon-button" aria-label={tr(visible ? "隐藏{0}" : "显示{0}", tr("网站密码"))} onClick={() => setVisible(!visible)}>
            {visible ? <EyeOff size={16} /> : <Eye size={16} />}
          </button>
        </span>
      </div>
      {error && <p className="account-error" role="alert">{error}</p>}
      <div className="account-password-actions">
        <button type="button" className="quiet-button" onClick={close}>{tr("取消")}</button>
        <ActionButton type="submit" className="primary" phase={phase} busyLabel={tr("保存")}>{tr("保存")}</ActionButton>
      </div>
    </form>
  </Modal>;
}

// VaultVerifyDialog asks for the account password, or the system's sign-in
// in its place, before 查看 or 复制. Verified by the system, it shows or
// copies at once. systemOnly: an account without a password.
function VaultVerifyDialog({ entry, mode, systemOnly, onClose, onVerified }) {
  const tr = useTranslation();
  const { proof, setProof, refusals, refuse } = useProof();
  const [error, setError] = useState("");
  const pending = useRef(false);
  // The main button turns while it asks and says 失败 for a failure; a
  // refused password or proof is said in its own control only.
  const { phase, start, finish, reset } = usePhase();
  const reveal = async input => {
    if (pending.current) return;
    pending.current = true;
    setError("");
    start();
    try {
      const result = await api("/vault", { action: "reveal", id: entry.id, ...input });
      await onVerified(result);
    } catch (failure) {
      if (refuse(failure)) reset();
      else { finish(false); setError(failedBecause(tr, mode === "copy" ? "复制密码失败，原因是{0}" : "查看密码失败，原因是{0}", failure)); }
    } finally { pending.current = false; }
  };
  const change = value => {
    setProof(value);
    if (value.system_proof) void reveal({ system_proof: value.system_proof });
  };
  return <Modal title={mode === "copy" ? tr("复制密码") : tr("查看密码")} onClose={() => { if (!pending.current) onClose(); }}>
    <form className="account-password-dialog vault-dialog" onSubmit={event => { event.preventDefault(); if (proof.password) void reveal({ account_password: proof.password }); }}>
      <p className="account-step-who vault-dialog-who">{entry.origin} · {entry.username || tr("无用户名")}</p>
      <AccountProof label={tr("账户密码")} value={proof} onChange={change} systemOnly={systemOnly} byName={false}
        purpose={mode === "copy" ? "复制保存的密码" : "查看保存的密码"} {...refusals} />
      {error && <p className="account-error" role="alert">{error}</p>}
      <div className="account-password-actions">
        <button type="button" className="quiet-button" onClick={onClose}>{tr("取消")}</button>
        {!systemOnly && <ActionButton type="submit" className="primary" phase={phase} disabled={!proof.password && phase === "idle"}>
          {mode === "copy" ? tr("复制") : tr("查看")}</ActionButton>}
      </div>
    </form>
  </Modal>;
}
