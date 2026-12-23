import React, { useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Check, CircleAlert, Copy, Eye, EyeOff, KeyRound, MoreHorizontal, Pencil, Plus, Search, Settings, Trash2 } from "lucide-react";
import { api, native, writeClipboard } from "./api";
import "./password-vault.css";
import { useTranslation } from "./interface-language.mjs";
import { AccountProof, onThisComputer, useAccount, useProof } from "./account";
import { Modal } from "./modal";
import { useListMotion } from "./list-motion.mjs";
import { PopupMenu } from "./popup-menu";
import { ActionButton, useAction, usePhase } from "./action-button";
import { localizeBackendMessage } from "./backend-message.mjs";
import { withHttps } from "./web-address.mjs";

const emptyBrowser = { available: false, entries: [], candidates: [] };
export function usePasswordVault(ready, tab) {
  const [state, setState] = useState(emptyBrowser);
  const refresh = useRef(null), mutation = useRef(0);
  useEffect(() => {
    let cancelled = false, timer, running = false, waiting = false;
    setState(emptyBrowser);
    const poll = async () => {
      if (running || cancelled || !ready) return;
      running = true;
      const revision = mutation.current;
      clearTimeout(timer);
      try {
        const value = await api("/vault/browser", { action: "status", tab }, undefined, {}, { read: true });
        waiting = Boolean(value?.candidates?.some(candidate => candidate.provisional));
        if (!cancelled && revision === mutation.current) setState({ ...emptyBrowser, ...value,
          entries: value?.entries || [], candidates: value?.candidates || [], tab });
      } catch (error) {
        waiting = false;
        if (!cancelled) setState({ ...emptyBrowser, message: error.message });
      } finally {
        running = false;
        // A sign-in waiting to be confirmed is read more often: the prompt
        // opens soon after the sign-in form goes.
        if (!cancelled && ready) timer = setTimeout(poll, waiting ? 700 : 2000);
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

// The browser's passwords: a key at
// the end of the address bar, shown while the site has saved accounts or a
// password waits to be saved, opens a panel under it. Click an account to
// fill it and the panel goes: the page shows it filled. After a sign-in the
// save / update prompt opens by itself, once, when the sign-in form has gone
// (provisional until then) and the site was not declined three times
// (quiet); closed, or not opened, the key keeps a dot.
// The ⋯ menu keeps one 密码 item that opens the same panel.
const siteHost = (tab, origin) => {
  try { return new URL(tab.url || origin).host; } catch { return origin || ""; }
};
const accountName = (tr, value) => value || tr("未填写用户名");
// fallbackFocus: where the focus goes when the panel closes and the key goes
// with it (no account, nothing to save): the ⋯ menu's button. onPageFocus:
// focuses the page's screen (RemoteView); called after a request of the
// panel succeeds.
export function BrowserPasswordKey({ tab, vault, ready, open, onOpen, onClose, onManage, fallbackFocus, onPageFocus }) {
  const tr = useTranslation();
  const { state, act } = vault;
  const entries = state.tab === tab.id ? state.entries : [];
  const candidate = state.candidates.find(value => value.tab === tab.id);
  const [busy, setBusy] = useState(false), [failure, setFailure] = useState(null);
  const key = useRef(null), panel = useRef(null), seen = useRef(new Set()), running = useRef(false);
  const headingId = useId();
  // The panel hangs under the address bar, outside its form: inside, its
  // focus would light the bar up as if the address were being typed.
  const [host, setHost] = useState(null);
  useLayoutEffect(() => { setHost(key.current?.closest(".address-bar-wrap") || null); });
  // A new save / update prompt opens the panel by itself, once; the page keeps the focus.
  const opens = Boolean(candidate && !candidate.provisional && !candidate.quiet);
  useEffect(() => {
    if (!opens || seen.current.has(candidate.id)) return;
    seen.current.add(candidate.id);
    onOpen("auto");
  }, [candidate?.id, opens]);
  useEffect(() => { setFailure(null); }, [open, tab.id, candidate?.id]);
  useEffect(() => {
    if (!open) return;
    const dismiss = event => { if (!key.current?.contains(event.target) && !panel.current?.contains(event.target)) onClose(); };
    document.addEventListener("pointerdown", dismiss);
    return () => document.removeEventListener("pointerdown", dismiss);
  }, [open]);
  useEffect(() => {
    if (open === "user" && host) panel.current?.querySelector("button:not(:disabled)")?.focus();
  }, [open, Boolean(host)]);
  // Under the key's end of the bar, kept 8px inside the window (narrow panes).
  useLayoutEffect(() => {
    if (!open || !host || !panel.current) return;
    const bar = host.getBoundingClientRect(), width = panel.current.offsetWidth;
    const right = Math.max(Math.min(0, bar.right - width - 8), bar.right - window.innerWidth + 8);
    panel.current.style.right = `${right}px`;
  }, [open, host]);
  if (!open && !entries.length && !candidate) return null;
  const close = () => {
    const stays = entries.length > 0 || Boolean(candidate);
    onClose();
    setTimeout(() => (stays ? key.current : fallbackFocus?.current)?.focus(), 0);
  };
  // Buttons are not disabled while a request runs: a disabled button drops
  // the focus, and Esc would no longer reach the panel. A second click waits.
  // The panel unmounts with the focused button, which leaves the focus on
  // the body: move it to the page's screen, or to the key (the ⋯ button)
  // when the screen is not shown.
  const backToPage = () => setTimeout(() => {
    onPageFocus?.();
    const active = document.activeElement;
    if (!active || active === document.body) (key.current || fallbackFocus?.current)?.focus();
  }, 0);
  const run = async (input, where) => {
    if (running.current) return;
    running.current = true; setBusy(true); setFailure(null);
    try { await act(input); onClose(); backToPage(); }
    catch (error) { setFailure({ where, text: localizeBackendMessage(error.message, tr) }); }
    finally { running.current = false; setBusy(false); }
  };
  const avatar = name => <span className="vault-key-avatar" aria-hidden="true">{(name || "?").slice(0, 1).toUpperCase()}</span>;
  let body;
  if (candidate) {
    const name = accountName(tr, candidate.username);
    body = <>
      <div className="vault-key-account static">{avatar(candidate.username)}
        <span className="vault-key-name"><b>{name}</b><small aria-hidden="true">••••••••</small></span></div>
      {failure && <p className="vault-key-failure" role="alert">{failure.text}</p>}
      <div className="vault-key-actions">
        <button type="button" className="text-button" onClick={() => run({ action: "never", candidate: candidate.id }, "never")}>{tr("此网站不再提示")}</button>
        <button type="button" onClick={() => run({ action: "dismiss", candidate: candidate.id }, "dismiss")}>{tr("暂不保存")}</button>
        <button type="button" className="primary" onClick={() => run({ action: "save", candidate: candidate.id }, "save")}>{candidate.update ? tr("更新") : tr("保存")}</button>
      </div>
    </>;
  } else {
    body = <>
      {!ready ? <p className="vault-key-state">{tr("请先启动环境")}</p>
        : !state.available ? <p className="vault-key-state">{state.message || tr("正在连接浏览器密码功能…")}</p>
        : entries.length ? entries.map(entry => {
          const failed = failure?.where === entry.id;
          return <button type="button" key={entry.id} className={`vault-key-account ${failed ? "failed" : ""}`}
            title={tr("填入账号密码")} onClick={() => run({ action: "fill", tab: tab.id, id: entry.id, document: state.document }, entry.id)}>
            {avatar(entry.username)}
            <span className="vault-key-name"><b>{accountName(tr, entry.username)}</b>
              {failed ? <small role="alert">{failure.text}</small> : <small aria-hidden="true">••••••••</small>}</span>
          </button>;
        }) : <p className="vault-key-state">{tr("无已保存的账号")}</p>}
      <div className="vault-key-foot">
        <button type="button" className="vault-key-account vault-key-manage" onClick={() => { onClose(); onManage(); }}>
          <Settings size={16} aria-hidden="true" /><span>{tr("管理密码")}</span></button>
      </div>
    </>;
  }
  return <>
    <button type="button" ref={key} className={`vault-key ${candidate ? "pending" : ""}`} aria-label={tr("密码")} title={tr("密码")}
      aria-haspopup="dialog" aria-expanded={Boolean(open)} onClick={() => open ? onClose() : onOpen("user")}>
      <KeyRound size={15} />
    </button>
    {open && host && createPortal(<div className="vault-key-panel" ref={panel} role="dialog" aria-labelledby={headingId} aria-busy={busy} onKeyDown={event => {
      if (event.key === "Escape") { event.preventDefault(); event.stopPropagation(); close(); return; }
      if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
      const buttons = [...panel.current.querySelectorAll(".vault-key-account:not(.static):not(:disabled)")];
      const index = buttons.indexOf(document.activeElement);
      if (index < 0) return;
      event.preventDefault();
      buttons[(index + (event.key === "ArrowDown" ? 1 : buttons.length - 1)) % buttons.length].focus();
    }}>
      <div className="vault-key-head"><strong id={headingId}>{candidate ? (candidate.update ? tr("更新密码") : tr("保存密码")) : tr("密码")}</strong>
        <span>{siteHost(tab, state.origin)}</span></div>
      {body}
    </div>, host)}
  </>;
}

// The ⋯ menu's 密码: the count of the site's accounts at the end, a dot while
// a password waits to be saved; it opens the key's panel.
export function BrowserPasswordMenuItem({ tab, vault, onOpen }) {
  const tr = useTranslation();
  const { state } = vault;
  const count = state.tab === tab.id ? state.entries.length : 0;
  const pending = state.candidates.some(value => value.tab === tab.id);
  return <button className="browser-menu-item browser-passwords-item" role="menuitem" onClick={() => onOpen("user")}>
    <KeyRound size={16} /><span>{tr("密码")}</span>
    {pending && <span className="vault-menu-dot" aria-hidden="true" />}
    {/* A separate key for one, as 1 行: English has a singular. */}
    {count > 0 && <span className="browser-menu-shortcut">{count === 1 ? tr("1 个账号") : tr("{0} 个账号", count)}</span>}
  </button>;
}

// 设置 › 密码保险箱: names and states only. The records are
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
  // Without the system's sign-in (Linux) such an account cannot verify at
  // all: the two buttons wait for an account password (contract audit 12-14).
  const [noSystemSignIn, setNoSystemSignIn] = useState(false);
  useEffect(() => {
    if (!trustedLocal || elsewhere) { setNoSystemSignIn(false); return; }
    let live = true;
    native("verifySystemAccount", { operation: "status" })
      .then((result) => { if (live) setNoSystemSignIn(result?.available === false); })
      .catch(() => {});
    return () => { live = false; };
  }, [trustedLocal, elsewhere]);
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
  const list = useRef(null);
  useListMotion(list, entries.map(entry => entry.id), { still: search });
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
      {entries.length ? <div ref={list} className="settings-card vault-list">{entries.map(entry => {
        const shown = revealed?.id === entry.id;
        const copyFailed = rowFailure?.id === entry.id && rowFailure.copy;
        const lockedOut = elsewhere ? tr("仅限在本机操作") : noSystemSignIn ? tr("需先设置账户密码") : undefined;
        return <div className="settings-row vault-row" key={entry.id}>
          <div className="settings-row-copy">
            <strong>{entry.origin}</strong>
            <small>{entry.username || tr("无用户名")}</small>
            {shown && <output className="vault-secret" aria-label={tr("已保存的网站密码")}>{revealed.password}</output>}
            {rowError(entry.id)}
          </div>
          <div className="vault-row-actions">
            <button type="button" className="icon-button" disabled={elsewhere || noSystemSignIn} title={lockedOut}
              aria-label={shown ? tr("隐藏密码") : tr("查看密码")}
              onClick={() => shown ? setRevealed(null) : ask(entry, "view")}>
              {shown ? <EyeOff size={16} aria-hidden="true" /> : <Eye size={16} aria-hidden="true" />}
            </button>
            <button type="button" className={`icon-button${copied === entry.id ? " vault-copied" : ""}${copyFailed ? " vault-copy-failed" : ""}`} disabled={elsewhere || noSystemSignIn}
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
  // A bare host is taken as an HTTPS site: the vault keeps HTTPS sites only
  // (vault_store.go vaultOrigin), and the browser's own check of a URL field
  // would refuse "mail.example.com" in a bubble of its own (UI scan 12-14).
  const { phase, run } = useAction(() => api("/vault", { action: "save", entry: { ...draft, origin: withHttps(draft.origin) } }));
  const ready = Boolean(draft.origin.trim()) && (editing || Boolean(draft.password));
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
    if (phase === "busy" || !ready) return;
    setError("");
    try { await run(); }
    catch (failure) { setError(failedBecause(tr, "保存密码记录失败，原因是{0}", failure)); return; }
    await onSaved();
  };
  const set = (field) => event => setDraft({ ...draft, [field]: event.target.value });
  return <Modal title={editing ? tr("编辑密码") : tr("添加密码")} onClose={close} scrimCloses={!dirty}>
    <form className="account-password-dialog vault-dialog" noValidate onSubmit={submit}>
      <div className="account-field">
        <label htmlFor={ids.origin}>{tr("网站地址")}</label>
        <input id={ids.origin} type="text" inputMode="url" spellCheck={false} autoCapitalize="off" autoFocus placeholder="https://mail.example.com" value={draft.origin} onChange={set("origin")} />
      </div>
      <div className="account-field">
        <label htmlFor={ids.username}>{tr("账号或邮箱")}</label>
        <input id={ids.username} autoComplete="off" maxLength={1024} value={draft.username} onChange={set("username")} />
      </div>
      <div className="account-field">
        <label htmlFor={ids.password}>{tr("网站密码")}</label>
        <span className="password-input">
          <input id={ids.password} type={visible ? "text" : "password"} autoComplete="new-password" maxLength={8192}
            placeholder={editing ? tr("不修改") : undefined} value={draft.password} onChange={set("password")} />
          <button type="button" className="icon-button" aria-label={tr(visible ? "隐藏{0}" : "显示{0}", tr("网站密码"))} onClick={() => setVisible(!visible)}>
            {visible ? <EyeOff size={16} /> : <Eye size={16} />}
          </button>
        </span>
      </div>
      {error && <p className="account-error" role="alert">{error}</p>}
      <div className="account-password-actions">
        <button type="button" className="quiet-button" onClick={close}>{tr("取消")}</button>
        <ActionButton type="submit" className="primary" phase={phase} busyLabel={tr("保存")} disabled={phase === "idle" && !ready}>{tr("保存")}</ActionButton>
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
    <form className="account-password-dialog vault-dialog" noValidate onSubmit={event => { event.preventDefault(); if (proof.password) void reveal({ account_password: proof.password }); }}>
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
