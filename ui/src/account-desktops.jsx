import React, { useRef, useState, useEffect, useCallback, useMemo, forwardRef, useImperativeHandle } from "react";
import {
  ChevronDown,
  ChevronRight,
  ExternalLink,
  Globe2,
  GlobeX,
  Monitor,
  MonitorX,
  Columns2,
  Pencil,
  Power,
  Plus,
  RefreshCw,
  Trash2,
  Undo2,
} from "lucide-react";
import RFB from "../.generated/novnc/core/rfb.js";
import { InlineSelect } from "./inline-select";
import { Fold } from "./fold";
import { api, native, nativeAvailable } from "./api";
import { AccountIconNumber } from "./agent-icon";
import { BrowserUploads } from "./browser-uploads";
import { BrowserDownloads } from "./browser-downloads";
import { ProjectDialog } from "./project-dialog";
import { sendFiles } from "./file-transfer";
import { clipboardMemory, shareClipboard } from "./shared-clipboard.mjs";
import { copiedByHand } from "./guest-hand.mjs";
import { accountTextInput } from "./desktop-text-input.mjs";
import { desktopInputChannel } from "./desktop-input-channel.mjs";
import { installRemoteInput } from "./remote-input";
import { sendComposition } from "./composition-begin.mjs";
import { F11, guestKeys } from "./guest-keys.mjs";
import { DESKTOP_MIN_WIDTH, followDisplaySize } from "./remote-display.mjs";
import { clientStorageKey, isRemoteClient, runtimeSocketURL } from "./client-context.mjs";
import { translate, useTranslation } from "./interface-language.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { Veil } from "./environment-veil.jsx";
import { PopupMenu } from "./popup-menu";
import { ferryNode, nodeName, viaUsable } from "./account-exit.mjs";
import {
  addDesktopBeside,
  canDeleteDesktop,
  desktopAlone,
  desktopClipboardState,
  desktopDialogTitles,
  desktopInstances,
  desktopLabel,
  desktopMergeNoticeTarget,
  desktopTitle,
  desktopToolbarStorageKey,
  flatDesktopTooltip,
  hasDefaultDesktop,
  isMultiDesktopMode,
  pasteActiveDesktopPane,
  reconcileAccountDesktopPanes,
  removeDesktopPane,
  saveDesktopToolbarPinned,
  soleDesktopInstance,
} from "./account-desktop-state.mjs";
import { privacyMasked, usePrivacyMask } from "./privacy-mask.mjs";
import {
  anyOpening, beginOpening, catalogWithOpenings, endOpening, failOpening, isAccountBrowser, isProvisional, keepsPane,
  moveOpening, openingAttempt, panesAfterClose, provisionalID, windowState,
} from "./desktop-opening.mjs";
import { isReopen, windowFailure, withCrashes } from "./window-failure.mjs";
import { closedFailure, closeFailures, useClosedFailures } from "./closed-failures";
import { FailureCard } from "./failure-card";
import { DesktopRowStatus, rowState } from "./desktop-row-status";
import { DesktopNotStarted, ScreenCover, useKeptOnHead, useRemoteScreen, useScreenWanted } from "./remote-screen.jsx";
import { createMotionQuality, STILL_QUALITY, watchMotion } from "./display-quality.mjs";
import { canCloseTerminal, canDesktopAction, canOpenDesktopPage, canShowDesktop } from "./action-availability.mjs";
import { DesktopManage } from "./desktop-manage.jsx";
import { AppPage, AppPageHeader, AppScreen, BarDownloads } from "./app-page-header.jsx";
import { DesktopTitleBar, useDesktopToolbar } from "./desktop-title-bar.jsx";
import { ExpandPane, LeavePane } from "./split-buttons";

// Titles follow the privacy mask (#836); components that show them subscribe
// with usePrivacyMask so they redraw when it changes.
const title = (a) => desktopTitle(a, privacyMasked());

const entry = (id) => "/desktop-instances/" + id;
// Each pane's title bar is pinned or not per instance and per viewer
// (desktop-title-bar.jsx).
const toolbarKey = (id) => desktopToolbarStorageKey(id, clientStorageKey);
// Focus that lands on a title bar button stays there instead of jumping back
// into the remote display, like focus in the workbench chrome.
const keepsFocus = ".chrome, .desktop-title-bar";

// A Desktop split as a terminal split: 向右拆分 on the title bar
// of a Desktop shown alone floats the other Desktops under it, and the one
// chosen opens on the right; in a split each half has 移出分屏 and 退出分屏
// (split-buttons.jsx). Two halves at most, side by side. They change only
// this window's layout (button audit B4).
function DesktopSplitRight({ choices, disabled, onChoose }) {
  const tr = useTranslation();
  const [anchor, setAnchor] = useState(null);
  // With no other Desktop it stays, greyed.
  const none = choices.length === 0;
  return <>
    <button type="button" className="icon-button desktop-split-right" aria-label={tr("向右拆分")} title={tr(none ? "没有其他 Desktop" : "向右拆分")}
      aria-haspopup="menu" aria-expanded={Boolean(anchor)} disabled={disabled || none}
      onClick={(event) => { const next = event.currentTarget; setAnchor((current) => current ? null : next); }}>
      <Columns2 size={15} aria-hidden="true" />
    </button>
    {anchor && <PopupMenu anchor={anchor} label={tr("向右拆分")} onClose={() => setAnchor(null)} className="desktop-split-menu">
      {choices.map(({ account, enabled }) => <button key={account.id} type="button" role="menuitem" className="popup-menu-item"
        aria-label={title(account) + (account.running ? " " + tr("· 运行中") : "")}
        disabled={!enabled} onClick={() => { setAnchor(null); onChoose(account); }}>
        <DesktopAccountLabel account={account} />
        {account.running && <span className="account-desktop-status" aria-hidden="true">●</span>}
      </button>)}
    </PopupMenu>}
  </>;
}

// A running pane's leading icon is its close button: on hover or focus it
// turns into the same icon with a cross; its confirmation floats under it.
// close: { label, disabled, onClose(anchor) }.
function TitleCloseIcon({ icon, cross: Cross, label, disabled, onClose }) {
  const tr = useTranslation();
  return <button type="button" className="desktop-title-close" aria-label={tr(label)} title={tr(label)}
    disabled={disabled} onClick={(event) => onClose(event.currentTarget)}>
    <span className="desktop-title-close-idle">{icon}</span>
    <Cross size={20} strokeWidth={1.75} className="desktop-title-close-cross" aria-hidden="true" />
  </button>;
}

function DesktopAccountLabel({ account, close }) {
  const masked = usePrivacyMask();
  const icon = <Monitor size={20} strokeWidth={1.75} aria-hidden="true">
    {account.number > 0 && <AccountIconNumber number={account.number} y={10} />}
  </Monitor>;
  return <>
    {close ? <TitleCloseIcon icon={icon} cross={MonitorX} {...close} /> : icon}
    <span className="account-desktop-label">{desktopLabel(account, masked) || desktopTitle(account, masked)}</span>
  </>;
}

// A plugin desktop application's title: its name after the icon that
// closes it (plugin-desktop-app.jsx).
export function DesktopNameLabel({ name, close }) {
  const icon = <Monitor size={20} strokeWidth={1.75} aria-hidden="true" />;
  return <>
    {close ? <TitleCloseIcon icon={icon} cross={MonitorX} {...close} /> : icon}
    <span className="account-desktop-label">{name}</span>
  </>;
}

function DesktopRowAction({ label, icon: Icon, disabled, className = "", onClick, ...props }) {
  return (
    <button
      type="button"
      className={`icon-button ${className}`.trim()}
      aria-label={label}
      title={label}
      disabled={disabled}
      onClick={onClick}
      {...props}
    >
      <Icon size={14} />
    </button>
  );
}

// onRestore: 恢复默认 Desktop on a row of its own under the form (upstream
// 5f976a4e, version A of the 12-03 mock-up), while the default is deleted or
// merged and this is the local window.
function DesktopCreateForm({ catalog, accountID, onAccountChange, disabled, pending, onSubmit, onCancel, onRestore, flat = false }) {
  const tr = useTranslation();
  return (
    <div
      className={`desktop-create-fields ${flat ? "desktop-create-flat" : ""}`.trim()}
      onKeyDown={(event) => {
        if (event.key === "Escape" && !event.defaultPrevented) {
          event.preventDefault();
          onCancel();
        }
      }}
    >
      <label>
        {tr("所属账号")}
        {/* The list floats under its button, never pushes the form down. */}
        <InlineSelect aria-label={tr("Desktop 所属账号")} value={accountID} onValueChange={onAccountChange}>
          <option value="">{tr("在此实例中登录")}</option>
          {(catalog?.accounts || []).map((a) => (
            <option key={a.id} value={a.id}>{title(a)}</option>
          ))}
        </InlineSelect>
      </label>
      <div className="desktop-create-actions">
        <button type="button" className="primary" disabled={disabled || Boolean(pending)} onClick={onSubmit}>
          {tr("打开 Desktop")}
        </button>
        {flat && (
          <button type="button" className="quiet-button" disabled={Boolean(pending)} onClick={onCancel}>
            {tr("取消")}
          </button>
        )}
        {onRestore && (
          <button type="button" className="desktop-create-restore" disabled={disabled || Boolean(pending)} onClick={(event) => onRestore(event.currentTarget)}>
            {tr("恢复默认 Desktop")}
          </button>
        )}
      </div>
    </div>
  );
}

// page: the workbench's page under a window: read() is { home, desktopOpen,
// managementPage } now, restore(back, shown) goes back to one (shown: the
// window is on view; else only what lies under another page changes).
// running: the environment runs; what was being opened ends with it.
export function useAccountDesktops(onShow, onHide, notify, confirm, visible, revision, onDefaultRemoved, preload = false, page = null, running = true) {
  const [expanded, setExpanded] = useState(false);
  const [catalog, setCatalog] = useState(null);
  const [panes, setPanes] = useState([]);
  const [pending, setPending] = useState("");
  // The windows being opened and those that did not open (desktop-opening.mjs).
  const [opened, setOpeningsState] = useState({});
  const openingsRef = useRef(opened);
  const setOpenings = useCallback((change) => {
    openingsRef.current = change(openingsRef.current);
    setOpeningsState(openingsRef.current);
  }, []);
  // With them, those that ended by themselves and have no card closed for it.
  const closedCards = useClosedFailures();
  const openings = useMemo(() => running ? withCrashes(opened, catalog, (id) => closedFailure(closedCards, id).run) : opened,
    [opened, catalog, closedCards, running]);
  const provisional = useRef(0);
  // A window's first id, kept as its pane's key once the controller names its
  // display, so the pane stays mounted.
  const paneKeys = useRef(new Map());
  useEffect(() => { setOpenings(() => ({})); }, [running, setOpenings]);
  const lock = useRef(false);
  const generation = useRef(0);
  const panesRef = useRef(panes);
  panesRef.current = panes;
  const visibleRef = useRef(visible);
  visibleRef.current = visible;
  const pageRef = useRef(page);
  pageRef.current = page;
  const catalogRef = useRef(catalog);
  catalogRef.current = catalog;
  const previousDefaultRedirect = useRef(null);
  const notifyRef = useRef(notify);
  notifyRef.current = notify;
  const onHideRef = useRef(onHide);
  onHideRef.current = onHide;
  const onDefaultRemovedRef = useRef(onDefaultRemoved);
  onDefaultRemovedRef.current = onDefaultRemoved;
  const refresh = useCallback(async (background = false, silent = false) => {
    const g = ++generation.current;
    try {
      const next = await api("/desktop-instances");
      if (g !== generation.current) return;
      const nextDefaultRedirect = next?.redirects?.default || "";
      if (previousDefaultRedirect.current !== null) {
        const merged = desktopMergeNoticeTarget(previousDefaultRedirect.current, next);
        if (merged) {
          notifyRef.current(translate("默认 Desktop 与 {0} 为同一账号，已合并到该实例。", title(merged)));
        }
      }
      previousDefaultRedirect.current = nextDefaultRedirect;
      setCatalog(next);
      catalogRef.current = next;
      if (Boolean(visibleRef.current) && panesRef.current.length === 0 && next?.default_removed) {
        onDefaultRemovedRef.current?.();
        onHideRef.current?.();
      }
      setPanes((old) => reconcileAccountDesktopPanes(old, next, Boolean(visibleRef.current), keepsPane(openingsRef.current)));
      return next;
    } catch (e) {
      if (g === generation.current && !silent && !(background && e.status === 409)) notifyRef.current(e.message);
    }
  }, []);
  // Guest login and window lifecycle events advance the revision in the
  // normal workbench status response. Idle panes need no extra SSH polling.
  useEffect(() => {
    if (expanded || visible) void refresh(true);
    else if (preload) void refresh(true, true);
  }, [expanded, visible, preload, revision, refresh]);
  // quiet: only where the keyboard is in no other part of the workbench, such
  // as the other half of a split.
  const focus = (id, quiet = false) => requestAnimationFrame(() => {
    const pane = document.getElementById("desktop-pane-" + id);
    const at = document.activeElement;
    if (!quiet || !at || at === document.body || pane?.contains(at)) pane?.querySelector("canvas")?.focus();
  });
  const paneAdded = (account, beside) => (old) => {
    if (old.some((pane) => pane.id === account.id)) return old;
    if (!beside) return [account];
    const defaultEntry = hasDefaultDesktop(catalogRef.current)
      ? catalogRef.current?.instances?.find(item => item.id === "default") || { id: "default", label: translate("默认 Desktop") }
      : null;
    return addDesktopBeside(old, account, defaultEntry);
  };
  const currentPage = () => ({ ...pageRef.current?.read(), panes: panesRef.current });
  const showing = (id) => Boolean(visibleRef.current) && panesRef.current.some((pane) => pane.id === id);
  // 关闭 on a window that did not open. A browser's goes back to the page it
  // came from, and its row goes; a Desktop's page stays, with 未启动. Over a
  // picture that still runs only the card goes, as on one that ended by itself.
  function dismiss(id) {
    const opening = openingsRef.current[id];
    if (!opening) {
      if (openings[id]?.crash) closeFailures(id, { run: openings[id].crash });
      return;
    }
    const account = catalogRef.current?.instances?.find((item) => item.id === id);
    setOpenings((old) => endOpening(old, id));
    if (account?.running || opening.kind !== "browser" && !isProvisional(id)) return;
    if (!panesRef.current.some((pane) => pane.id === id)) return;
    const shown = showing(id);
    setPanes((old) => panesAfterClose(old, id, opening.back, openingsRef.current));
    pageRef.current?.restore(opening.back, shown);
  }
  // Opening a window: its page shows now and waits, and stays the page it is
  // until the user leaves it. work(named) sends the request and returns its
  // job, if any; it calls named(account) once the controller names the
  // display. The end changes that page where it is, shown or not.
  // show: false leaves the user on their page, with the row alone. once: the
  // request cannot be sent twice, so a failure has no 重新打开.
  async function openWindow(account, kind, work, { beside = false, show = true, once = false } = {}) {
    let id = account.id || provisionalID(++provisional.current);
    // The catalog knows whether it runs already: then its picture shows.
    const known = catalogRef.current?.instances?.find((item) => item.id === id);
    const pane = known || { ...account, id, ...(kind === "browser" ? { browser_profile: true } : {}) };
    setOpenings((old) => beginOpening(old, id, { kind, account: pane, back: currentPage(), work: once ? null : work }));
    const attempt = openingAttempt(openingsRef.current, id);
    if (show) {
      setPanes(paneAdded(pane, beside));
      onShow();
    }
    const named = (next) => {
      if (!next?.id || next.id === id) return;
      const from = id;
      id = next.id;
      paneKeys.current.set(id, paneKeys.current.get(from) || from);
      setOpenings((old) => moveOpening(old, from, next));
      setPanes((old) => old.some((pane) => pane.id === id) ? old.filter((pane) => pane.id !== from) : old.map((pane) => pane.id === from ? next : pane));
    };
    try {
      let job = await work(named);
      // Its row has its name and place at once.
      if (!catalogRef.current?.instances?.some((item) => item.id === id)) void refresh(true, true);
      while (job?.running) {
        await new Promise((resolve) => setTimeout(resolve, 500));
        job = await api("/agent/jobs/" + job.id);
      }
      if (job?.error || job?.canceled) throw Object.assign(new Error(job.error || translate("操作已取消")), { failure: job.failure, canceled: !job.error });
      // The catalog says it runs before the wait ends, also when a newer read
      // overtakes this one.
      await refresh(true) || await refresh(true);
      setOpenings((old) => endOpening(old, id, attempt));
      focus(id, true);
      return true;
    } catch (e) {
      await refresh(true, true);
      if (e.canceled) {
        if (openingAttempt(openingsRef.current, id) !== attempt) return undefined;
        notify(e.message, "info");
        dismiss(id);
        return undefined;
      }
      setOpenings((old) => failOpening(old, id, windowFailure(e, kind, !once, old[id]?.account), attempt));
      return undefined;
    }
  }
  // 重新打开 on a failure's card: the same page waits again.
  async function reopen(id) {
    const ended = openings[id];
    if (ended?.crash && !openingsRef.current[id]) return void await act(ended.account, ended.kind === "browser" ? "browser" : "start");
    const { account, kind, work } = openingsRef.current[id] || {};
    if (!work || lock.current) return;
    lock.current = true;
    try {
      await openWindow(account, kind, work);
    } finally {
      lock.current = false;
    }
  }
  // A window whose request was refused, or that another operation opens on its
  // way and could not: its page says why. retry is that operation's work.
  function failed(account, kind, error, { show = true, retry = null } = {}) {
    const id = account?.id || provisionalID(++provisional.current);
    const pane = { ...account, id, ...(kind === "browser" ? { browser_profile: true } : {}) };
    setOpenings((old) => failOpening(beginOpening(old, id, { kind, account: pane, back: currentPage(), work: retry }), id,
      windowFailure(error, kind, Boolean(retry), pane)));
    if (!show) return;
    setPanes(paneAdded(pane, false));
    onShow();
  }
  // A Desktop alone on its display hides its window when it is closed there
  // (Ctrl+W) and runs on, over an empty picture. Shown again, it is started
  // again, which only brings the window back. With its window there nothing
  // is sent.
  async function bringBack(account) {
    const { hidden } = await api(entry(account.id) + "/window").catch(() => ({}));
    if (hidden && showing(account.id)) await act(account, "start");
  }
  // action: "show" (an entry named after the Desktop: its row, 向右拆分, the
  // guest's callback) shows its pane and starts nothing, a stopped one
  // showing 未启动 and 打开; "start" (打开, 打开 Desktop, 打开 ▾ ›
  // Claude Desktop) and "browser", "browser-ip", "browser-claude",
  // "browser-resume" show it and open the Desktop or the account browser
  // (openWindow); "focus" shows a running one after a refresh; "stop".
  async function act(account, action, beside = false, create = false, anchor = null) {
    if (action === "show" || action === "focus") {
      setPanes(account.id === "default" && !beside ? () => [] : paneAdded(account, beside));
      onShow();
      if (action === "focus") await refresh();
      focus(account.id);
      if (action === "show" && account.id !== "default" && desktopAlone(account)) void bringBack(account);
      return true;
    }
    if (lock.current) return undefined;
    lock.current = true;
    try {
      if (action !== "stop") {
        // A unit with the account browser only starts its Desktop on 「Claude
        // Desktop」 (upstream 3fef1ebc); one that runs comes to the front.
        // create: a Desktop of the account account.id, or of none yet. Made
        // once, also when its start is asked for again.
        let target = account, made = account;
        if (create) {
          target = { label: "", ...account, id: "", account_id: account.id };
          made = null;
          setExpanded(true);
        }
        const send = async (named) => {
          if (!made) {
            made = await api("/desktop-instances", { account_id: account.id });
            named(made);
          }
          return api(entry(made.id) + "/" + action, {});
        };
        return await openWindow(target, action === "start" ? "desktop" : "browser", send, { beside });
      }
      if (!(await confirm({
        ...desktopDialogTitles("关闭 {0}？", account, privacyMasked()),
        body: translate(account.running && account.browser_only
          ? "账号浏览器将关闭，请确认你的工作已保存。"
          : "Claude Desktop 里未保存的工作将丢失，请确认你的工作已保存。"),
        confirm: translate(account.browser_profile ? "关闭" : "关闭实例"),
        anchor,
      }))) return undefined;
      setPending(account.id);
      let job = await api(entry(account.id) + "/stop", {});
      while (job.running) {
        await new Promise((resolve) => setTimeout(resolve, 500));
        job = await api("/agent/jobs/" + job.id);
      }
      if (job.error || job.canceled) throw new Error(job.error || translate("操作已取消"));
      // 关闭实例 keeps the panel where it is, under 未启动 and 打开, as the
      // default Desktop's 关闭 keeps its page (#2 used to jump home).
      await refresh();
      setOpenings((old) => endOpening(old, account.id));
      return true;
    } catch (e) {
      notify(e.message, "error");
      return undefined;
    } finally {
      lock.current = false;
      setPending("");
    }
  }
  async function rename(account, label) {
    const updated = await api(entry(account.id) + "/metadata", { label });
    setPanes((old) => old.map((pane) => pane.id === account.id ? { ...pane, label: updated.label } : pane));
    await refresh();
    return updated;
  }
  // The host brings back a deleted or merged default Desktop for paired
  // phones (upstream 5f976a4e); the old app data in the environment is
  // archived, and an account's own Desktop stays (4f1aeefd).
  async function restoreDefault(anchor = null) {
    if (lock.current) return false;
    const confirmed = await confirm({
      title: translate("恢复默认 Desktop？"),
      body: translate("默认 Desktop 将重新创建，并且需要重新登录，旧的应用资料将移到归档文件夹。"),
      confirm: translate("恢复"),
      pendingLabel: translate("正在恢复…"),
      anchor,
      submit: async () => {
        if (lock.current) throw new Error(translate("另一个操作仍在进行，请稍候"));
        lock.current = true;
        setPending("restore-default");
        try {
          await api("/desktop-instances/restore-default", { confirm: true });
          await refresh();
        } finally {
          lock.current = false;
          setPending("");
        }
      },
    });
    return Boolean(confirmed);
  }
  async function remove(account, anchor = null) {
    if (lock.current) return false;
    const confirmed = await confirm({
      ...desktopDialogTitles("删除 {0}？", account, privacyMasked()),
      body: account.browser_profile
        ? translate("删除会清除此 Desktop 的资料，账号浏览器的登录和网站数据保留。")
        : account.running
        ? translate("删除会先关闭此 Desktop 实例，并清除该实例在环境内的本地应用数据与登录状态。不会删除 Claude 账号或 Claude Code 会话历史。")
        : translate("删除会移除此 Desktop 实例，并清除该实例在环境内的本地应用数据与登录状态。不会删除 Claude 账号或 Claude Code 会话历史。"),
      confirm: translate("删除实例"),
      pendingLabel: translate("正在删除…"),
      danger: true,
      anchor,
      submit: async () => {
        if (lock.current) throw new Error(translate("另一个操作仍在进行，请稍候"));
        lock.current = true;
        setPending(account.id);
        try {
          await api(entry(account.id), undefined, "DELETE");
          setOpenings((old) => endOpening(old, account.id));
          saveDesktopToolbarPinned(toolbarKey(account.id), false);
          if (account.id === "default") {
            const viewingDefault = Boolean(visibleRef.current) && panesRef.current.length === 0;
            onDefaultRemovedRef.current?.();
            if (viewingDefault) onHideRef.current?.();
          } else {
            const closingOnly = panesRef.current.length === 1 && panesRef.current[0].id === account.id;
            setPanes((old) => removeDesktopPane(old, account.id));
            if (closingOnly) onHideRef.current?.();
          }
          await refresh();
        } finally {
          lock.current = false;
          setPending("");
        }
      },
    });
    return Boolean(confirmed);
  }
  const shownCatalog = catalogWithOpenings(catalog, openings);
  const opening = anyOpening(openings);
  return {
    expanded,
    catalog,
    // shownCatalog: the catalog with the windows being opened, for the rows.
    shownCatalog,
    panes,
    // pending: the Desktop being closed or deleted; busy: that, or a window
    // being opened. Rows show their pages all the same.
    pending,
    busy: Boolean(pending) || opening,
    openings,
    paneKey: (id) => paneKeys.current.get(id) || id,
    showing,
    openWindow,
    reopen,
    failed,
    dismiss,
    act,
    rename,
    restoreDefault,
    remove,
    refresh,
    hidePane: (id) => setPanes((old) => removeDesktopPane(old, id)),
    // 退出分屏: this pane alone; the default Desktop alone is no split.
    onlyPane: (id) => setPanes((old) => id === "default" ? [] : old.filter((pane) => pane.id === id)),
    clear: () => setPanes([]),
    // Account browsers: running with their browser only, being opened, or not
    // opened. They are listed under 浏览器, not under Claude Desktop.
    accountBrowsers: (shownCatalog?.instances || []).filter((a) => isAccountBrowser(a, openings[a.id])),
    isAccountBrowser: (a) => isAccountBrowser(a, openings[a.id]),
    expand: () => setExpanded(true),
    toggle: () => {
      setExpanded(!expanded);
    },
  };
}

// openable: the default Desktop's row and 向右拆分 only show its page, as
// a numbered row does, so they wait like showable (canOpenDesktopPage): the
// page shows the veil, the install bar or 未启动 and starts nothing (12-13).
// renamable: 重命名 changes only the Desktop's record, which needs no running
// environment (action-availability.mjs canRenameDesktop, button audit B4).
// The privacy mask turns it off: the rename box shows the name, which can be
// an email (renameUnderMask).
// showable: a numbered Desktop's row and 向右拆分 only show it, and wait
// for nothing but the backend (canShowDesktop).
// AccountBrowserRows: the open account browsers, under 浏览器 in the
// sidebar (before, they had no row of their own and the pane lit Claude
// Desktop). A row shows while its browser opens and runs, and after it did not
// open until 关闭; 关闭 closes it. No arrow:
// the claude.ai shortcut keeps its place on 浏览器's row.
export function AccountBrowserRows({ model, selected, showable = true, disabled = false }) {
  const tr = useTranslation();
  usePrivacyMask();
  const { panes, pending, busy, openings } = model;
  const browsers = model.accountBrowsers || [];
  if (!browsers.length) return null;
  // For the keyboard: the mouse has the row's actions in sight.
  const focusRowActions = (event) => {
    event.preventDefault();
    if (event.button === 2) return;
    event.currentTarget.parentElement?.querySelector(".terminal-row-actions button:not(:disabled)")?.focus();
  };
  return <div className="account-desktop-list account-browser-list" role="group" aria-label={tr("账号浏览器")}>
    {browsers.map((a) => {
      const active = Boolean(selected) && panes.some((p) => p.id === a.id);
      const name = title(a) || tr("账号浏览器");
      const failed = openings[a.id]?.phase === "failed", crashed = Boolean(openings[a.id]?.crash);
      const working = pending === a.id || openings[a.id]?.phase === "opening";
      return <div className={`account-desktop-row ${active ? "active" : ""}`} key={model.paneKey(a.id)}>
        <button type="button" className="sidebar-link" title={name}
          aria-label={name + rowState(tr, { working, failed, crashed })} aria-pressed={active}
          disabled={Boolean(pending) || !showable} onClick={() => model.act(a, "show")}
          onContextMenu={focusRowActions}
          onKeyDown={(event) => { if (event.key === "F10" && event.shiftKey) focusRowActions(event); }}>
          <Globe2 size={20} strokeWidth={1.75} aria-hidden="true" />
          <span className="account-desktop-label">{name}</span>
          <DesktopRowStatus working={working} failed={failed} />
        </button>
        <div className="terminal-row-actions" role="group" aria-label={tr("{0} 的操作", name)}>
          <DesktopRowAction label={tr("关闭")} icon={Power} disabled={a.running ? busy || disabled : working}
            onClick={(event) => a.running ? model.act(a, "stop", false, false, event.currentTarget) : model.dismiss(a.id)} />
        </div>
      </div>;
    })}
  </div>;
}

export function DesktopList({ model, disabled, openable = false, showable = !disabled, renamable = !disabled, selected, defaultRunning = false, defaultOpening = "", onDefault, onDefaultStop, onRename }) {
  const tr = useTranslation();
  const masked = usePrivacyMask();
  const { shownCatalog: catalog, expanded, panes, pending, busy, openings } = model;
  const [creating, setCreating] = useState(false);
  const [accountID, setAccountID] = useState("");
  const instances = desktopInstances(catalog);
  const multiMode = isMultiDesktopMode(catalog);
  const showDefault = hasDefaultDesktop(catalog);
  const showDelete = canDeleteDesktop(catalog);
  const canCreate = catalog ? Boolean(catalog.supported && Array.isArray(catalog.instances)) : true;
  const original = instances.find((a) => a.id === "default");
  const defaultEntry = original || { id: "default", label: tr("默认 Desktop") };
  const isDefaultRunning = Boolean(defaultEntry.running || defaultRunning);
  // Side by side (#883), the default Desktop can show with other panes.
  const defaultSelected = selected && (!panes.length || panes.some((p) => p.id === "default"));
  const otherInstances = catalog?.supported ? instances.filter((a) => a.id !== "default" && !model.isAccountBrowser?.(a)) : [];
  // Lit only while a Desktop shows: an account browser's pane lights its row
  // under 浏览器 (AccountBrowserRows).
  const browserIDs = new Set((model.accountBrowsers || []).map((a) => a.id));
  const desktopShown = selected && (!panes.length || panes.some((p) => !browserIDs.has(p.id)));
  useEffect(() => {
    setCreating(false);
    setAccountID("");
  }, [multiMode]);
  // For the keyboard: the mouse has the row's actions in sight.
  const focusRowActions = (event) => {
    event.preventDefault();
    if (event.button === 2) return;
    event.currentTarget.focus();
    event.currentTarget.parentElement?.querySelector(".terminal-row-actions button:not(:disabled)")?.focus();
  };
  const toggleCreate = () => {
    const next = !creating;
    setCreating(next);
    if (next) void model.refresh(true);
  };
  const cancelCreate = () => {
    setCreating(false);
    setAccountID("");
  };
  // Phones open the default Desktop only; the local window can bring it back.
  const restore = !showDefault && !isRemoteClient() ? async (anchor) => {
    if (await model.restoreDefault(anchor)) cancelCreate();
  } : undefined;
  // Its page shows at once and waits there (useAccountDesktops openWindow).
  const choose = () => {
    const account = catalog?.accounts?.find((a) => a.id === accountID);
    void model.act({ ...(account ? { number: account.number, label: account.label || account.email } : { label: "待登录 Desktop" }), id: accountID }, "start", false, true);
    cancelCreate();
  };
  if (!multiMode) {
    const sole = soleDesktopInstance(catalog);
    const isDefaultSole = !sole || sole.id === "default";
    const isSoleRunning = isDefaultSole ? isDefaultRunning : Boolean(sole.running);
    // The default Desktop opens in the workbench's job (defaultOpening).
    const soleOpening = isDefaultSole ? defaultOpening : openings[sole.id]?.phase;
    const soleCrashed = !isDefaultSole && Boolean(openings[sole.id]?.crash);
    const isSolePending = Boolean(pending && pending === (sole?.id || "default")) || soleOpening === "opening";
    const flatSelected = Boolean(desktopShown);
    const hasCustomDefault = Boolean(
      isDefaultSole &&
        sole &&
        (sole.number > 0 || (sole.label && sole.label !== tr("默认 Desktop") && sole.label !== "默认 Desktop")),
    );
    const showStop = isSoleRunning && (isDefaultSole ? Boolean(onDefaultStop) : true);
    const openSole = () => {
      setCreating(false);
      if (isDefaultSole) onDefault();
      else void model.act(sole, "show");
    };
    const stopSole = (event) => {
      if (isDefaultSole) onDefaultStop(hasCustomDefault ? sole : null, event.currentTarget);
      else void model.act(sole, "stop", false, false, event.currentTarget);
    };
    return (
      <div className="account-desktop-nav">
        <div className={`account-desktop-row ${flatSelected ? "active" : ""}`}>
          <button
            type="button"
            className="sidebar-link"
            title={flatDesktopTooltip(sole, tr("默认 Desktop"), masked)}
            aria-current={flatSelected ? "page" : undefined}
            disabled={Boolean(pending) || (isDefaultSole ? disabled && !openable : !showable)}
            onClick={openSole}
            onContextMenu={focusRowActions}
            onKeyDown={(event) => {
              if (event.key === "F10" && event.shiftKey) focusRowActions(event);
            }}
            aria-label={soleOpening === "failed" ? "Claude Desktop" + rowState(tr, { failed: true, crashed: soleCrashed }) : undefined}
          >
            <Monitor size={17} />
            Claude Desktop
            <DesktopRowStatus working={isSolePending} failed={soleOpening === "failed"} running={isSoleRunning} />
          </button>
          {(showStop || canCreate) && (
            <div className="terminal-row-actions" role="group" aria-label={tr("{0} 的操作", "Claude Desktop")}>
              {showStop && (
                <DesktopRowAction
                  label={tr("关闭应用")}
                  icon={Power}
                  disabled={busy || disabled}
                  onClick={stopSole}
                />
              )}
              {canCreate && (
                <DesktopRowAction
                  label={tr("新建 Desktop")}
                  icon={Plus}
                  aria-expanded={creating}
                  disabled={busy || disabled}
                  onClick={toggleCreate}
                />
              )}
            </div>
          )}
        </div>
        <Fold key="create" open={creating && canCreate}>
          <DesktopCreateForm
            catalog={catalog}
            accountID={accountID}
            onAccountChange={setAccountID}
            disabled={disabled}
            pending={busy}
            onSubmit={choose}
            onCancel={cancelCreate}
            onRestore={restore}
            flat
          />
        </Fold>
      </div>
    );
  }
  const anyChildActive =
    (showDefault && defaultSelected) ||
    otherInstances.some((a) => selected && panes.some((p) => p.id === a.id));
  const headerSelected = desktopShown && (!expanded || !anyChildActive);
  const defaultState = { working: pending === "default" || defaultOpening === "opening", failed: defaultOpening === "failed", running: isDefaultRunning };
  return (
    <div className="account-desktop-nav">
      <button
        type="button"
        className={`sidebar-link ${headerSelected ? "selected" : ""}`.trim()}
        aria-expanded={expanded}
        onClick={model.toggle}
      >
        <Monitor size={17} />
        Claude Desktop{" "}
        {expanded ? <ChevronDown size={14} className="sidebar-disclosure" /> : <ChevronRight size={14} className="sidebar-disclosure" />}
        {/* Folded, the list's header says that one of them did not open. */}
        {!expanded && <DesktopRowStatus failed={showDefault && defaultOpening === "failed" || otherInstances.some((a) => openings[a.id]?.phase === "failed")} />}
      </button>
      <Fold key="list" open={expanded}>
        <div className="account-desktop-list">
          {showDefault && (
            <div className={`account-desktop-row ${defaultSelected ? "active" : ""}`}>
              <button
                type="button"
                className="sidebar-link"
                title={title(defaultEntry)}
                aria-label={title(defaultEntry) + rowState(tr, { ...defaultState, running: false })}
                aria-pressed={defaultSelected}
                disabled={Boolean(pending) || (disabled && !openable)}
                onClick={onDefault}
                onContextMenu={focusRowActions}
                onKeyDown={(event) => {
                  if (event.key === "F10" && event.shiftKey) focusRowActions(event);
                }}
              >
                <DesktopAccountLabel account={defaultEntry} />
                <DesktopRowStatus {...defaultState} />
              </button>
              {((isDefaultRunning && onDefaultStop) || (catalog?.supported && (onRename || showDelete))) && (
                <div className="terminal-row-actions" role="group" aria-label={tr("{0} 的操作", title(defaultEntry))}>
                  {isDefaultRunning && onDefaultStop && (
                    <DesktopRowAction
                      label={tr("关闭")}
                      icon={Power}
                      disabled={busy || disabled}
                      onClick={(event) => onDefaultStop(defaultEntry, event.currentTarget)}
                    />
                  )}
                  {catalog?.supported && onRename && (
                    <DesktopRowAction
                      label={tr("重命名")}
                      icon={Pencil}
                      disabled={busy || !renamable || masked}
                      onClick={() => onRename(defaultEntry)}
                    />
                  )}
                  {showDelete && (
                    <DesktopRowAction
                      label={tr("删除")}
                      icon={Trash2}
                      className="desktop-delete-action"
                      disabled={busy || disabled}
                      onClick={(event) => model.remove({ ...defaultEntry, running: isDefaultRunning }, event.currentTarget)}
                    />
                  )}
                </div>
              )}
            </div>
          )}
          {otherInstances.map((a) => {
              const active = selected && panes.some((p) => p.id === a.id);
              const failed = openings[a.id]?.phase === "failed";
              const working = pending === a.id || openings[a.id]?.phase === "opening";
              const state = " " + tr(working ? "· 处理中" : failed ? openings[a.id].crash ? "· 意外退出" : "· 打开失败" : a.running ? "· 运行中" : "· 未启动");
              return (
                <div className={`account-desktop-row ${active ? "active" : ""}`} key={model.paneKey(a.id)}>
                  <button
                    type="button"
                    title={title(a) + state}
                    aria-label={title(a) + state}
                    aria-pressed={active}
                    className="sidebar-link"
                    disabled={Boolean(pending) || !showable}
                    onClick={() => model.act(a, "show")}
                    onContextMenu={focusRowActions}
                    onKeyDown={(event) => {
                      if (event.key === "F10" && event.shiftKey) focusRowActions(event);
                    }}
                  >
                    <DesktopAccountLabel account={a} />
                    <DesktopRowStatus working={working} failed={failed} running={a.running} />
                  </button>
                  {/* A Desktop not made yet has nothing to act on. */}
                  {!isProvisional(a.id) && <div className="terminal-row-actions" role="group" aria-label={tr("{0} 的操作", title(a))}>
                    {a.running && (
                      <DesktopRowAction
                        label={tr("关闭")}
                        icon={Power}
                        disabled={busy || disabled}
                        onClick={(event) => model.act(a, "stop", false, false, event.currentTarget)}
                      />
                    )}
                    {onRename && (
                      <DesktopRowAction
                        label={tr("重命名")}
                        icon={Pencil}
                        disabled={busy || !renamable || masked}
                        onClick={() => onRename(a)}
                      />
                    )}
                    {showDelete && (
                      <DesktopRowAction
                        label={tr("删除")}
                        icon={Trash2}
                        className="desktop-delete-action"
                        disabled={busy || disabled}
                        onClick={(event) => model.remove(a, event.currentTarget)}
                      />
                    )}
                  </div>}
                </div>
              );
            })}
          {canCreate && (
            <div className="desktop-create">
              <button
                type="button"
                className="sidebar-link"
                disabled={disabled || busy}
                aria-expanded={creating}
                onClick={toggleCreate}
              >
                <Plus size={16} />
                {tr("新建 Desktop")}
              </button>
              <Fold open={creating}>
                <DesktopCreateForm
                  catalog={catalog}
                  accountID={accountID}
                  onAccountChange={setAccountID}
                  disabled={disabled}
                  pending={busy}
                  onSubmit={choose}
                  onCancel={cancelCreate}
                  onRestore={restore}
                />
              </Fold>
            </div>
          )}
        </div>
      </Fold>
    </div>
  );
}

// DesktopPane is one Desktop's screen with its title bar. A plugin desktop
// application (plugin-desktop-app.jsx) uses it too: path is where its display,
// clipboard and input are served, name its title.
export function DesktopPane({
  account,
  path: servedAt,
  name,
  inputLabel = "Claude Desktop 输入",
  heading,
  headerActions,
  closeLabel = "关闭实例",
  // splitActions: 向右拆分 alone, 移出分屏 and 退出分屏 in a split.
  splitActions,
  // header: the page's header, where the pane is a page of its own
  // (app-page-header.jsx); a plugin's application has it around the pane.
  header = null,
  // manage: draws Claude Desktop's 管理, on the title bar of a running Desktop
  // (true) or beside 打开 of a stopped one (false).
  manage,
  ready = true,
  visible,
  windowVisible = true,
  focused,
  onFocus,
  keyboard,
  systemClipboard = true,
  onStatus,
  onFallback,
  onControl,
  close,
  busy,
  split = false,
  // A stopped instance: 未启动 and 打开 (remote-screen.jsx), no screen
  // connection. onOpen starts it; opening: what of its opening to show
  // (desktop-opening.mjs: the wait, or the failure with onTool for its
  // buttons and onClose); openable: 打开 can be sent now
  // (action-availability.mjs canDesktopAction).
  // environment: the environment runs. Without it no instance runs, whatever
  // the list read before it stopped says; the environment's veil covers the
  // panel then, and no screen connection is tried under it.
  onOpen,
  opening = null,
  onTool,
  onClose,
  openable = true,
  environment = true,
  // keepsFullscreen: the application's windows stay in full screen
  // (linux-app-desktop.sh), so F11 does not reach them.
  keepsFullscreen = false,
  // icon: the application's picture on the screen's veils, in place of the crab.
  icon = "",
  // onDrop: the screen's connection ended (the page may read why at once).
  onDrop,
}) {
  const tr = useTranslation();
  usePrivacyMask();
  const base = servedAt || entry(account.id);
  const paneName = name ?? title(account);
  const state = windowState(account, opening, environment);
  const running = state.show === "screen";
  const failure = opening?.phase === "failed" && <FailureCard failure={opening.failure} compact={state.card} busy={!openable}
    onTool={(tool) => onTool?.(tool, opening.failure)} onClose={onClose} />;
  const closeIcon = running ? { label: closeLabel, disabled: busy, onClose: close } : undefined;
  const box = useRef(null);
  // Read at each resize: entering or leaving a split resizes the pane.
  const splitRef = useRef(split);
  splitRef.current = split;
  const rfb = useRef(null);
  const input = useRef(null);
  const clipboardRef = useRef(null);
  const clipboardReady = useRef(false);
  const screenVisible = visible && windowVisible;
  const clipboardState = desktopClipboardState({
    ready: ready && running,
    focused,
    visible,
    windowVisible,
    native: nativeAvailable(),
  });
  const clipboardVisibleRef = useRef(clipboardState.pollingVisible);
  clipboardVisibleRef.current = clipboardState.pollingVisible;
  const current = useRef({ visible: screenVisible && focused, keyboard, systemClipboard, onStatus, onFallback, onDrop });
  current.current = { visible: screenVisible && focused, keyboard, systemClipboard, onStatus, onFallback, onDrop };
  // The size the screen could not take: the request's error, until one
  // succeeds. Closed, its veil stays away until the next 重试调整 or success.
  const [sizeError, setSizeError] = useState("");
  const [sizeClosed, setSizeClosed] = useState(false);
  // The screen's connection, frozen frame and veils are the Desktop page's
  // (remote-screen.jsx), so all three places look and behave alike.
  // Another app session (a restarted instance, a browser unit's
  // Desktop) starts over with a new connection. No 重新打开 here: a panel has
  // no reopen action of its own.
  const screen = useRemoteScreen({ rfb, visible: screenVisible, focused, keepsFocus, onStatus });
  const { attempt } = screen;
  // The guest counts viewers for an account's browser only (desktopVNC).
  const keptOnHead = useKeptOnHead(screen, visible, windowVisible, Boolean(account.browser_only));
  const streamWanted = (screenVisible || keptOnHead) && running;
  useScreenWanted(screen, streamWanted, `${account.generation}:${!account.browser_only}`);
  const sizingRef = useRef(null);
  const toolbar = useDesktopToolbar(toolbarKey(account.id));
  useEffect(() => {
    if (!focused) input.current?.deactivate();
  }, [focused]);
  useEffect(() => {
    if (!clipboardState.connected) return;
    clipboardReady.current = false;
    const clipboard = shareClipboard({
      connect: () => new WebSocket(runtimeSocketURL(base + "/clipboard")),
      native,
      onStatus: (...said) => current.current.onStatus?.(...said),
      byHand: copiedByHand,
      setActive: (active) => { clipboardReady.current = Boolean(active); },
      memory: clipboardMemory(runtimeSocketURL(base + "/clipboard")),
      isVisible: () => clipboardVisibleRef.current,
    });
    clipboardRef.current = clipboard;
    return () => {
      clipboardReady.current = false;
      clipboardRef.current = null;
      clipboard.dispose();
    };
  }, [account.id, account.generation, base, clipboardState.connected]);
  useEffect(() => {
    clipboardRef.current?.setVisible(clipboardState.pollingVisible);
  }, [clipboardState.pollingVisible]);
  useEffect(() => {
    onControl(account.id, {
      focus: () => screen.focus(),
      edit: (action) => (input.current?.focused() ? input.current.edit(action) : false),
      pasteText: (text) => Boolean(input.current?.paste(text)),
    });
    return () => onControl(account.id, null);
  }, [account.id, onControl]);
  useEffect(() => {
    if (!streamWanted || !screen.wants(attempt)) return;
    const container = box.current;
    if (!container) return;
    const link = screen.link(attempt, container);
    let live = true,
      client,
      stopMotion,
      keys,
      channel,
      sizing;
    const valid = () => live && current.current.visible;
    setSizeError("");
    setSizeClosed(false);
    const path = base;
    const stopSizing = () => {
      sizing?.dispose();
      sizing = undefined;
      sizingRef.current = null;
    };
    // A hidden or unmounted screen drops its unanswered credentials request:
    // only the next connection's answer opens a session.
    const credentials = new AbortController();
    api(path + "/vnc-credentials", undefined, "GET", {}, { signal: credentials.signal })
      .then(({ password, native_input, display_scale, dynamic_scale }) => {
        if (!live) return;
        client = new RFB(container, runtimeSocketURL(path + "/vnc"), {
          credentials: { password },
        });
        rfb.current = client;
        keys = guestKeys(client.sendKey.bind(client), globalThis, keepsFullscreen ? new Set([F11]) : undefined);
        client.sendKey = keys.sendKey;
        client.scaleViewport = true;
        client.background = "var(--paper)";
        // The workbench sizes the display in screen pixels and sets its density;
        // noVNC's own request would use CSS pixels at 96 DPI.
        client.resizeSession = false;
        client.focusOnClick = true;
        client.compressionLevel = 2;
        // 优先流畅 (configured density 1.5) also lowers JPEG quality while the
        // viewer scrolls or types; the still picture keeps full quality.
        stopMotion?.();
        stopMotion = display_scale === 1.5
          ? watchMotion(container, createMotionQuality({ apply: (quality) => { client.qualityLevel = quality; } }))
          : undefined;
        if (!stopMotion) client.qualityLevel = STILL_QUALITY;
        client.addEventListener("connect", () => {
          if (!live) return;
          link.connected(client);
          stopSizing();
          // A session started by an earlier version keeps 96 DPI and reports
          // display_scale 1: its pane is sized in CSS pixels as before.
          sizing = followDisplaySize({
            client, container, desktop: true, density: display_scale ?? 1, follow: dynamic_scale === true,
            minWidth: () => splitRef.current ? DESKTOP_MIN_WIDTH : 0,
            resize: (size) => api(path + "/resize", size),
            onError: (error) => { if (live) setSizeError(localizeBackendMessage(error?.message, tr) || tr("画面尺寸未同步")); },
            onSuccess: () => { if (live) { setSizeError(""); setSizeClosed(false); } },
          });
          sizingRef.current = sizing;
          input.current?.dispose();
          channel?.dispose();
          const connection = desktopInputChannel(() => new WebSocket(runtimeSocketURL(path + "/input")));
          channel = connection;
          const request = async (value) => {
            if (value.mode !== "cancel" && !valid()) throw new Error("输入实例已切换，请重新点击输入框");
            const result = await connection.request(value);
            if (value.mode !== "cancel" && !valid()) throw new Error("输入实例已切换，请重新点击输入框");
            return result;
          };
          input.current = installRemoteInput(
            {
              events: client,
              setKeyboardTarget: (target) => client.cageSetKeyboardTarget(target),
              sendKey: (...key) => client.sendKey(...key),
              focus: () => client.focus(),
              pasteText: (text) => client.cagePasteText(text),
              runKeyAction: (action) => client.cageRunInput(action),
            },
            container,
            {
              systemClipboard: () => current.current.systemClipboard,
              clipboardActive: () => clipboardReady.current,
              syncClipboard: async () => {
                const clipboard = clipboardRef.current;
                if (!clipboard || !clipboardReady.current) throw new Error("剪贴板连接尚未就绪");
                await clipboard.sync();
                if (!valid() || clipboard !== clipboardRef.current) throw new Error("粘贴实例已切换");
              },
              caretRect: native_input ? (session) => request({ mode: "status", session }) : undefined,
              insertComposition: native_input
                ? (_id, value) => client.cageRunInput(() => sendComposition(async (value) => {
                    const result = await request(value);
                    if (value.mode !== "cancel" && !result.available) {
                      throw new Error("输入位置已失去焦点，请重新点击输入框");
                    }
                    return result;
                  }, value), value)
                : undefined,
              // A confirmed batch may finish after another pane gains focus.
              // Both transports here belong to this account and connection.
              // A display without an input relay (a plugin app, a session of
              // an earlier version) types through its clipboard; text typed
              // into an account's browser never does.
              insertText: native_input || account.browser_profile || account.browser_only
                ? accountTextInput(client, connection.request, committed => live && (committed || current.current.visible))
                : (text, { committed = false } = {}) =>
                    client.cagePasteContent(Promise.resolve({ text }), undefined, committed ? () => live : valid),
              pasteContent: (content) => client.cagePasteContent(
                content,
                (payload) => {
                  if (!valid()) throw new Error("输入目标已切换，请重新传递文件");
                  if (payload.files || payload.fileSelection) {
                    return sendFiles(payload, "desktop", undefined, {
                      valid,
                      desktop: account.id,
                    });
                  }
                  throw new Error("请从本机复制图片后，在此实例按粘贴快捷键，或以文件方式拖入图片");
                },
                valid,
              ),
              inputLabel,
              tabId: () => `desktop:${account.id}`,
              mode: () => current.current.keyboard,
              isActive: valid,
              onStatus: (...said) => current.current.onStatus?.(...said),
              onFallback: (...args) => current.current.onFallback?.(...args),
            },
          );
          if (valid() && link.focusNow()) client.focus();
        });
        client.addEventListener("disconnect", () => {
          keys?.stop();
          if (!live) return;
          current.current.onDrop?.();
          link.drop({
            inputFocused: Boolean(input.current?.focused()),
            release: () => {
              stopSizing();
              input.current?.dispose();
              input.current = null;
              channel?.dispose();
              channel = undefined;
            },
          });
        });
        client.addEventListener("securityfailure", link.fail);
      })
      .catch(link.fail);
    return () => {
      live = false;
      credentials.abort();
      link.close();
      stopSizing();
      input.current?.dispose();
      input.current = null;
      channel?.dispose();
      keys?.stop();
      stopMotion?.();
      rfb.current = null;
      client?.disconnect();
    };
  }, [account.id, base, streamWanted, attempt]);
  return (
    <section
      className="account-desktop-pane"
      id={"desktop-pane-" + account.id}
      aria-label={paneName}
      data-focused={focused}
      onPointerDownCapture={onFocus}
      onFocusCapture={onFocus}
    >
      {header}
      <DesktopTitleBar toolbar={toolbar} name={paneName} split={split} className={headerActions ? "account-browser-header" : undefined}>
        <strong className="account-desktop-title" title={paneName}>
          {/* A stopped instance has nothing to close: its icon stays an icon. */}
          {typeof heading === "function" ? heading(closeIcon) : heading ?? <DesktopAccountLabel account={account} close={closeIcon} />}
        </strong>
        {headerActions}
        {running && manage?.(true)}
        <BarDownloads />
        {splitActions}
      </DesktopTitleBar>
      {/* Over a picture that still runs the failure stays at the top. */}
      {state.card && <div className="desktop-failure">{failure}</div>}
      {/* The screen keeps its place among the children, so collapsing never
          remounts it: the remote session stays connected. */}
      <div className="account-desktop-screen" {...screen.rootProps}>
        <div className="remote-canvas" ref={box} />
        <AppScreen on={running} shown={screen.shown} />
        {running ? <ScreenCover screen={screen} icon={icon} />
          : <DesktopNotStarted opening={state.show === "waiting"} browser={state.browser} card={state.show === "failed" ? failure : null}
            disabled={!openable} onOpen={onOpen} control={state.browser ? null : manage?.(false)} />}
        {sizeError && !sizeClosed && screen.shown.shown && !screen.shown.veil && (
          <Veil key="size" trouble title={tr("画面尺寸未同步")} detail={sizeError} icon={icon} className="screen-veil"
            action={<button type="button" className="primary" onClick={() => { setSizeClosed(false); sizingRef.current?.retry(); }}>
              <RefreshCw size={16} aria-hidden="true" />{tr("重试调整")}
            </button>}
            control={<button type="button" className="quiet-button" onClick={() => setSizeClosed(true)}>{tr("关闭")}</button>} />
        )}
      </div>
    </section>
  );
}

export const DesktopPanes = forwardRef(function DesktopPanes(
  {
    model,
    ready = true,
    // availability: the workbench's state (action-availability.mjs). A
    // Desktop's or account browser's actions start a job or take the lock.
    availability,
    visible,
    windowVisible = true,
    keyboard,
    systemClipboard = true,
    uploads = [],
    // downloads: the Desktops' files saved to this computer (useDesktopFiles),
    // each naming its Desktop ("default" or an instance's id).
    downloads = [],
    status,
    onProjectOpened,
    onStatus,
    onConfirm,
    // onSubmitted: a job was sent from here; the workbench reads its status.
    onSubmitted,
    onFallback,
    renderDefault,
    // The default Desktop runs (ClaudeDesktop's report) and how to close it
    // (main.jsx stopDefaultDesktop: its confirmation, the job).
    defaultRunning = false,
    onDefaultStop,
    // headerButton: 展开侧栏 for the leftmost pane's header; onHeaderAway: told
    // whether that header is away (app-page-header.jsx).
    headerButton = null,
    onHeaderAway,
    defaultControl,
    onActivePane,
    proxySources = [],
    ferryOff = false,
    ferryVia = "",
    authorizeAccount,
    enrollmentID,
    enrollmentAccountID,
    // onTool: a failure card's tools but 重新打开 (main.jsx failureTool).
    onTool,
    // loginBrowsers: the browser displays a Code sign-in runs in.
    loginBrowsers = [],
    cancelLogin,
  },
  ref,
) {
  const tr = useTranslation();
  const [focusedID, setFocusedID] = useState("");
  // The account browser's 「打开」 menu: { id, anchor }. One open at a time.
  const [openMenu, setOpenMenu] = useState(null);
  const [closedChooser, setClosedChooser] = useState("");
  const desktopUpdating = Boolean(status?.job?.running && (status.job.kind === "claude-desktop-update" || status.job.kind === "claude-desktop-repair"));
  const controls = useRef(new Map());
  const setControl = useCallback((id, control) => {
    if (control) controls.current.set(id, control);
    else controls.current.delete(id);
  }, []);
  const panes = model.panes.length ? model.panes : [{ id: "default", label: translate("默认 Desktop") }];
  // The default Desktop has a title bar like every instance, alone or in a
  // split.
  const defaultToolbar = useDesktopToolbar(toolbarKey("default"));
  const activePaneID = panes.some((pane) => pane.id === focusedID)
    ? focusedID
    : panes[panes.length - 1].id;
  useEffect(() => onActivePane?.(activePaneID), [activePaneID, onActivePane]);
  useImperativeHandle(
    ref,
    () => ({
      edit: (action) => {
        const target = activePaneID === "default" ? defaultControl?.current : controls.current.get(activePaneID);
        return target?.edit(action) || false;
      },
      pasteText: (text) => pasteActiveDesktopPane({
        activePaneID,
        defaultControl: defaultControl?.current,
        controls: controls.current,
        text,
        onUnavailable: () => onStatus?.(translate("粘贴连接未就绪，请重新连接画面后重试"), "error"),
      }),
    }),
    [activePaneID, defaultControl, onStatus],
  );
  const accountBrowserName = (a) => [a.number > 0 && `#${String(a.number).padStart(2, "0")}`, desktopLabel(a, privacyMasked())].filter(Boolean).join(" ") || tr("账号浏览器");
  // An account browser's pane (upstream 3fef1ebc, version B of the mock-up):
  // the account's number and its route, 前置 → 出口, as a chip; 打开 ▾ floats
  // a menu under its button; 授权 Code while the account has no sign-in.
  const accountBrowserHeader = (a) => {
    const exit = a.proxy_node_id ? nodeName(proxySources, a.proxy_node_id) : "";
    const node = a.proxy_node_id && proxySources.flatMap((source) => source.nodes).find((item) => item.id === a.proxy_node_id);
    const ferry = ferryNode(proxySources, a.proxy_node_id);
    const viaID = ferry ? "" : a.proxy_via_id || "";
    const viaOK = !viaID || viaUsable(proxySources, a.proxy_node_id, viaID);
    const via = ferry ? ferryVia : viaID ? (viaOK ? nodeName(proxySources, viaID) : tr("前置节点不可用")) : "";
    // Signed out of Ferry, its exits answer nobody (status.network_hold).
    const stopped = ferry && ferryOff;
    const route = !a.proxy_node_id ? tr(a.dedicated ? "已有手动网络" : "跟随环境出口") : stopped ? tr("Ferry 出口已停用") : !exit ? tr("已绑定节点不可用") : via ? `${via} → ${exit}` : exit;
    // A route that cannot be used opens nothing on another one.
    const blocked = Boolean(a.proxy_node_id && (!node || node.blocked_reason || !viaOK || stopped));
    const run = model.busy || !ready || !canDesktopAction(availability);
    const enrolling = Boolean(enrollmentID && a.account_id) && enrollmentAccountID === a.account_id;
    // A sign-in runs in this browser: from the accounts page, or a terminal's
    // (upstream b1b9c671). 返回授权页 opens its page again.
    const authorizing = enrolling || loginBrowsers.includes(a.id);
    const items = [
      ["browser", tr("浏览器窗口"), Globe2],
      ["browser-ip", tr("查询出口 IP"), ExternalLink],
      ["browser-claude", "claude.ai", ExternalLink],
      ...(authorizing ? [["browser-resume", tr("返回授权页"), Undo2]] : []),
      // 普通终端's browser has no Desktop and no Code sign-in of its own: the
      // terminals sign in, and their pages open here.
      ...((a.browser_only || a.running) && !a.terminal_browser ? [["start", "Claude Desktop", Monitor]] : []),
    ];
    // Starting Desktop restarts the browser and takes the route; one that
    // runs only comes to the front.
    const startWaits = !(a.running && !a.browser_only) && (blocked || Boolean(enrollmentID) || authorizing);
    const name = accountBrowserName(a);
    // Not tr("打开"): the Chinese key 「打开」 is already a switch's 「Turn on」
    // in en.json, and one key has one translation. 「打开 {0}」 is 「Open {0}」;
    // with an empty {0} and the space trimmed it reads 「打开」 / 「Open」.
    const openLabel = tr("打开 {0}", "").trim();
    return {
      closeLabel: "关闭",
      heading: (close) => <span className="account-browser-heading">
        {close ? <TitleCloseIcon icon={<Globe2 size={18} strokeWidth={1.75} aria-hidden="true" />} cross={GlobeX} {...close} />
          : <Globe2 size={18} strokeWidth={1.75} aria-hidden="true" />}
        <span className="account-desktop-label">{name}</span>
        <span className={`account-browser-route${blocked ? " blocked" : ""}`} title={tr("账号出口")}>
          <Globe2 size={12} aria-hidden="true" />{route}
        </span>
      </span>,
      // Until the controller names its display there is nothing to act on.
      headerActions: isProvisional(a.id) ? null : <span className="account-browser-actions">
        <button type="button" aria-haspopup="menu" aria-expanded={openMenu?.id === a.id} disabled={run}
          onClick={(event) => {
            const anchor = event.currentTarget;
            setOpenMenu((current) => current?.id === a.id ? null : { id: a.id, anchor });
          }}>
          {openLabel}<ChevronDown size={13} aria-hidden="true" />
        </button>
        {openMenu?.id === a.id && <PopupMenu anchor={openMenu.anchor} label={openLabel} onClose={() => setOpenMenu(null)} className="account-browser-menu">
          {items.map(([action, label, Icon]) => <button key={action} type="button" role="menuitem" className="popup-menu-item"
            disabled={run || (action === "start" ? startWaits : action !== "browser" && blocked)}
            onClick={() => { setOpenMenu(null); void model.act(a, action); }}>
            <Icon size={14} aria-hidden="true" /><span>{label}</span>
          </button>)}
        </PopupMenu>}
        {!a.account_bound && !a.terminal_browser && (enrolling
          ? <button type="button" disabled={model.busy || !canCloseTerminal(availability, { kind: "terminal" })}
            onClick={() => cancelLogin?.().catch((error) => onStatus?.(error.message, "error"))}>{tr("取消授权")}</button>
          : <button type="button" disabled={run || blocked || Boolean(enrollmentID) || authorizing}
            onClick={() => authorizeAccount?.(a.account_id, undefined, undefined, true).catch((error) => onStatus?.(error.message, "error"))}>{tr("授权 Code")}</button>)}
      </span>,
    };
  };
  // 向右拆分 offers the Desktops not shown, as their rows do: the default one
  // waits like its row (canOpenDesktopPage), a numbered one like its row
  // (canShowDesktop); a Desktop alone has nothing to split with.
  const catalog = model.catalog;
  const instances = catalog?.instances ?? [];
  const choices = panes.length > 1 || !catalog?.supported ? [] : [
    ...(hasDefaultDesktop(catalog) && panes[0].id !== "default"
      ? [{ account: instances.find((item) => item.id === "default") || { id: "default", label: translate("默认 Desktop") }, enabled: canOpenDesktopPage(availability) }]
      : []),
    // A browser's own display that is not running has nothing to show.
    ...instances.filter((item) => item.id !== "default" && item.id !== panes[0].id && (!item.browser_standalone || item.running))
      .map((account) => ({ account, enabled: canShowDesktop(availability) })),
  ];
  const splitActions = (id) => panes.length > 1
    ? <><LeavePane onClick={() => model.hidePane(id)} /><ExpandPane onClick={() => model.onlyPane(id)} /></>
    : catalog?.supported && <DesktopSplitRight choices={choices} disabled={model.busy}
      onChoose={(account) => void model.act(account, "show", true)} />;
  // A Desktop's 下载 button is always on its title bar, with the warning dot
  // while one of its files needs handling. Its panel lists only this
  // Desktop's files, those saved on this computer too once they left its
  // list, and holds the Save As switch every Desktop shares.
  const desktopDownloads = (id) => <BrowserDownloads desktop={id} always label="Desktop 下载" prompt="desktop" ready={ready}
    downloads={downloads.filter((item) => item.desktop === id)} onStatus={onStatus} />;
  const manage = (bar) => <DesktopManage bar={bar} disabled={model.busy || !canDesktopAction(availability)}
    onConfirm={onConfirm} onStatus={onStatus} onSubmitted={onSubmitted} />;
  // Each pane is a page with a header of its own while it shows no picture,
  // under the name its entry in the sidebar has.
  const environment = availability?.running !== false;
  const pageOf = (a, index) => ({
    name: a.browser_profile ? accountBrowserName(a) : isMultiDesktopMode(catalog) ? title(a) : "Claude Desktop",
    button: index === 0 ? headerButton : null,
    running: environment && (a.id === "default" ? defaultRunning || Boolean(a.running) : windowState(a, model.openings[a.id], environment).show === "screen"),
    downloads: a.browser_profile ? null : desktopDownloads(a.id),
    actions: splitActions(a.id),
    onAway: index === 0 ? onHeaderAway : undefined,
  });
  const paneIDs = new Set(model.panes.filter((pane) => pane.id !== "default").map((pane) => pane.id));
  const paneUploads = uploads.filter((item) => item.desktop && paneIDs.has(item.desktop));
  const directoryRequest = paneUploads.find((item) => item.directory && item.id !== closedChooser);
  return (
    <div className="account-desktop-shell">
      {/* The default pane shows its own progress (ClaudeDesktop). */}
      {desktopUpdating && !panes.some((pane) => pane.id === "default") && (
        <div className="desktop-progress" role="status">
          <RefreshCw size={16} className="spin" />
          {localizeBackendMessage(status.job.message, tr)}
        </div>
      )}
      <div className="account-desktop-panes">
        {!nativeAvailable() && <BrowserUploads requests={paneUploads} onStatus={onStatus} />}
        {directoryRequest && status && (
          <ProjectDialog
            key={directoryRequest.id}
            status={status}
            activate={false}
            onClose={() => {
              setClosedChooser(directoryRequest.id);
              void api("/input/files/cancel", {
                target: "desktop",
                id: directoryRequest.id,
                desktop: directoryRequest.desktop,
              }).catch((e) => onStatus?.(e.message, "error"));
            }}
            onOpened={async (workspace) => {
              await api("/input/files/directory", {
                target: "desktop",
                id: directoryRequest.id,
                desktop: directoryRequest.desktop,
                multiple: !!directoryRequest.multiple,
                workspace,
              });
              setClosedChooser(directoryRequest.id);
              await onProjectOpened?.(workspace);
            }}
          />
        )}
        {panes.map((a, index) => a.id === "default" ? (
          <AppPage key={a.id} {...pageOf(a, index)}>
            <section id="desktop-pane-default"
              className="account-desktop-pane split-default-pane"
              onPointerDownCapture={() => setFocusedID(a.id)} onFocusCapture={() => setFocusedID(a.id)}>
              <AppPageHeader />
              <DesktopTitleBar toolbar={defaultToolbar} name={title(a)} split={panes.length > 1} className="split-default-header">
                <span className="account-desktop-title"><DesktopAccountLabel account={a}
                  close={defaultRunning && onDefaultStop ? { label: "关闭实例", disabled: !canDesktopAction(availability),
                    onClose: (anchor) => void onDefaultStop(null, anchor) } : undefined} /></span>
                {/* Closed, its page has 管理 beside 打开. */}
                {defaultRunning && manage(true)}
                <BarDownloads />
                {splitActions(a.id)}
              </DesktopTitleBar>
              {renderDefault?.(activePaneID === a.id, panes.length > 1)}
            </section>
          </AppPage>
        ) : (
          <AppPage key={model.paneKey(a.id)} {...pageOf(a, index)}>
            <DesktopPane
              header={<AppPageHeader />}
              account={a}
              {...(a.browser_profile ? accountBrowserHeader(a) : {})}
              splitActions={splitActions(a.id)}
              // A display that runs a browser alone has no Claude Desktop to manage.
              manage={isAccountBrowser(a, model.openings[a.id]) || isProvisional(a.id) ? undefined : manage}
              ready={ready && !(desktopUpdating && !a.browser_only)}
              visible={visible}
              windowVisible={windowVisible}
              focused={activePaneID === a.id}
              split={panes.length > 1}
              onFocus={() => setFocusedID(a.id)}
              keyboard={keyboard}
              systemClipboard={systemClipboard}
              onStatus={onStatus}
              onFallback={onFallback}
              onControl={setControl}
              busy={model.busy || !canDesktopAction(availability)}
              close={(anchor) => model.act(a, "stop", false, false, anchor)}
              onOpen={() => model.act(a, a.browser_standalone ? "browser" : "start")}
              opening={model.openings[a.id]}
              onTool={(tool, failure) => isReopen(tool) ? model.reopen(a.id)
                : onTool?.(tool, failure, { reopen: () => model.reopen(a.id) })}
              onClose={() => model.dismiss(a.id)}
              openable={!model.busy && canDesktopAction(availability)}
              environment={environment}
            />
          </AppPage>
        ))}
      </div>
    </div>
  );
});
