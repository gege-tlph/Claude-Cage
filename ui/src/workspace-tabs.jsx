import { shortcut } from "./platform.mjs";
import { rememberDragRelease, reorderedTap } from "./reordered-tap.mjs";
import React, { useEffect, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import {
  ArrowDownToLine,
  ArrowLeftToLine,
  ArrowRightToLine,
  ArrowUpToLine,
  ListX,
  FileCode2,
  Archive,
  Laptop,
  LoaderCircle,
  Monitor,
  Search,
  Globe2,
  Settings,
  Pencil,
  Pin,
  PinOff,
  TerminalSquare,
  UsersRound,
  X,
} from "lucide-react";
import { batchCloseRows, dropAfter, tabName } from "./workspace-state.mjs";
import { sessionKey } from "./session-order.mjs";
import { useListMotion } from "./list-motion.mjs";
import { AgentIcon } from "./agent-icon";
import { FailureTools } from "./failure-card";
import { onCloseMenus } from "./menu-placement.mjs";
import { PopupMenu } from "./popup-menu";
import { composingKey } from "./ime-key.mjs";
import { isInert } from "./inert.mjs";
import { useTranslation } from "./interface-language.mjs";
import { tabActions } from "./action-availability.mjs";
import { SidebarMark, markText } from "./sidebar-mark";
import { reducedMotion } from "./status-phase.mjs";

const batchIcons = {
  others: ListX,
  before: ArrowLeftToLine,
  after: ArrowRightToLine,
  above: ArrowUpToLine,
  below: ArrowDownToLine,
};

// Terminals are drawn at 20 in the tab strip; in the sidebar they take the
// project folder's 16 (a row under a project no bigger than the
// project's own icon), passed as terminalSize. A web page that is loading
// shows a turning arc in place of its icon, as Chrome's tab strip does.
export function TabIcon({ kind, favicon, loading = false, agent, accountNumber, size = 16, terminalSize }) {
  const [failed, setFailed] = useState("");
  const terminal = terminalSize ?? Math.max(20, size);
  if (kind === "terminal" && agent) return <AgentIcon accountNumber={accountNumber} size={terminal} />;
  if (kind === "terminal") return <TerminalSquare size={terminal} />;
  if (kind === "editor") return <FileCode2 size={size} />;
  if (kind === "browser-settings") return <Settings size={size} />;
  if (loading) return <svg className="tab-loading" viewBox="0 0 16 16" width={size} height={size} aria-hidden="true">
    <circle cx="8" cy="8" r="6" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeDasharray="26 12" />
  </svg>;
  if (typeof favicon === "string" && favicon.length <= 8192 &&
      /^data:image\/png;base64,[A-Za-z0-9+/=]+$/.test(favicon) && failed !== favicon)
    return <img src={favicon} className="tab-favicon" alt="" width={size} height={size}
      draggable={false} onError={() => setFailed(favicon)} />;
  return <Globe2 size={size} />;
}

function TerminalAction({ label, icon: Icon, disabled, onClick }) {
  return (
    <button className="icon-button" aria-label={label} disabled={disabled} onClick={onClick}>
      <Icon size={14} />
    </button>
  );
}

// Active content carries the strongest emphasis; titles and actions use the
// existing paper/selected/muted tokens, 14px type and 8px spacing in both layouts.
export function WorkspaceTabs({
  tabs,
  saved,
  active,
  label,
  horizontal = false,
  vertical = false,
  // availability: the workbench's state; what a tab or row offers (show it,
  // close, pin, rename, 用其他账号继续) is tabActions of it
  // (action-availability.mjs), the same answer as the keys and the menus.
  availability,
  onSelect,
  onClose,
  onCloseMany,
  onRename,
  onPin,
  onReorder,
  onSidebarReorder,
  splitDrag,
  openingSession,
  sessionOpenError,
  onSessionOpenTool,
  onSessionAccount,
  afterTabs,
  attention = {},
}) {
  const tr = useTranslation();
  const allowed = tab => tabActions(availability, tab);
  const [menu, setMenu] = useState(null);
  const [drag, setDrag] = useState(null);
  // The 搜索标签页 button while its popup is open.
  const [allAnchor, setAllAnchor] = useState(null);
  const [query, setQuery] = useState("");
  const [width, setWidth] = useState(0);
  const pointer = useRef(null);
  const suppressClick = useRef(false);
  const trigger = useRef();
  const list = useRef();
  const strip = useRef();
  // In a tab strip the rows that come or go move by their own rules, and a
  // horizontal drag has already taken them where they go.
  useListMotion(list, tabs.map((tab) => sessionKey(tab)), {
    rows: (node) => [...node.querySelectorAll(":scope > [data-tab-id]")],
    height: !horizontal && !vertical, reorderOnly: horizontal || vertical, still: horizontal && drag ? "drag" : "",
  });
  // Tabs share the strip with what follows them (新建网页), which stays
  // right after the last tab: their room is the strip less those buttons.
  useEffect(() => {
    if (!horizontal || !strip.current) return;
    const observer = new ResizeObserver(([entry]) => {
      const rest = [...entry.target.children]
        .filter((child) => child !== list.current)
        .reduce((sum, child) => sum + child.getBoundingClientRect().width + 4, 0);
      setWidth(Math.max(0, entry.contentRect.width - rest));
    });
    observer.observe(strip.current);
    return () => observer.disconnect();
  }, [horizontal]);
  const gap = tabs.length > 20 ? 1 : 4;
  const available = Math.max(0, width - gap * Math.max(0, tabs.length - 1));
  const regularWidth = Math.min(220, available / Math.max(1, tabs.length));
  const activeWidth =
    tabs.length > 1 && tabs.some((tab) => tab.id === active)
      ? Math.min(220, Math.max(regularWidth, Math.min(160, available * 0.4)))
      : regularWidth;
  const otherWidth = Math.max(
    0,
    (available - activeWidth) / Math.max(1, tabs.length - 1),
  );
  const tabWidth = (id) =>
    id === active ? activeWidth : Math.min(220, otherWidth);
  // A tab that closes narrows and fades where it was (browser-tab-leaving)
  // while the others widen into its room; one closing with many others
  // just goes. It takes no input and is not one of the tabs.
  const [leaving, setLeaving] = useState([]);
  const before = useRef({ tabs: [], widths: {} });
  const leaveTimers = useRef(new Set());
  useLayoutEffect(() => {
    const last = before.current;
    before.current = { tabs, widths: Object.fromEntries(tabs.map((tab) => [tab.id, tabWidth(tab.id)])) };
    if (!(horizontal || vertical) || drag || reducedMotion()) return;
    const ids = new Set(tabs.map((tab) => tab.id));
    const gone = last.tabs.map((tab, index) => ({ tab, index, width: last.widths[tab.id] })).filter(({ tab }) => !ids.has(tab.id));
    if (!gone.length || gone.length > 3) return;
    setLeaving((previous) => [...previous.filter((item) => !gone.some((left) => left.tab.id === item.tab.id)), ...gone]);
    const timer = setTimeout(() => {
      leaveTimers.current.delete(timer);
      setLeaving((previous) => previous.filter((item) => !gone.includes(item)));
    }, 180);
    leaveTimers.current.add(timer);
  });
  useEffect(() => () => leaveTimers.current.forEach(clearTimeout), []);
  const leavingRow = ({ tab, width }) => <div key={"leaving:" + tab.id} className="browser-tab-leaving" aria-hidden="true"
    style={{ "--tab-gap": `${gap}px`, ...(horizontal && width ? { width } : {}) }}>
    <span className="browser-tab-leaving-face">
      <TabIcon kind={tab.kind} favicon={tab.favicon} size={15} />
      <span>{tabName(tab, saved, undefined, tr)}</span>
    </span>
  </div>;
  const leavingAt = (index) => leaving.filter((item) => Math.min(item.index, tabs.length) === index).map(leavingRow);
  const matchingTabs = tabs.filter((tab) =>
    `${tabName(tab, saved, undefined, tr)} ${tab.url || ""}`
      .toLowerCase()
      .includes(query.toLowerCase()),
  );
  const firstFocusable = tabs.findIndex(tab => allowed(tab).select &&
    (!tab.historySession || openingSession !== tab.cli_session_id && !tab.sessionRunningElsewhere));
  const sidebarDrop = (clientX, clientY, from) => {
    const row = document.elementFromPoint(clientX, clientY)?.closest("[data-tab-id]");
    const to = row?.dataset.tabId;
    if (!to || to === from || row.parentElement !== list.current) return null;
    return { to, after: dropAfter(row, clientY) };
  };
  const finishDrag = (commit, event) => {
    const current = pointer.current;
    if (event && current?.pointerId !== event.pointerId) return;
    pointer.current = null;
    setDrag(null);
    splitDrag.clear();
    if (!current?.moved) return;
    suppressClick.current = true;
    if (!commit) return;
    const { clientX, clientY } = event;
    if (!tabs.find(tab => tab.id === current.id)?.historySession && splitDrag.drop(current.id, clientX, clientY)) return;
    if (onSidebarReorder) {
      const drop = sidebarDrop(clientX, clientY, current.id);
      if (drop) onSidebarReorder(current.id, drop.to, drop.after);
      return;
    }
    const over = document.elementFromPoint(clientX, clientY);
    if (!list.current?.contains(over)) return;
    if (horizontal) onReorder(current.id, null, current.order);
    else {
      const target = over?.closest("[data-tab-id]")?.dataset.tabId;
      if (target && target !== current.id) onReorder(current.id, target);
    }
  };
  useEffect(() => {
    if (!drag) return;
    const cancel = (event) => {
      if (event.key !== "Escape") return;
      event.preventDefault();
      event.stopImmediatePropagation();
      finishDrag(false);
    };
    document.addEventListener("keydown", cancel, true);
    return () => document.removeEventListener("keydown", cancel, true);
  }, [Boolean(drag)]);
  useEffect(() => () => splitDrag.clear(), []);
  const startDrag = (event, tab) => {
    suppressClick.current = false;
    // A terminal or a session row only moves here; a page is shown once dropped.
    if ((tab.kind !== "terminal" && !allowed(tab).select) || event.button !== 0 ||
        !event.isPrimary || event.target.closest(".tab-close, .terminal-row-actions, .session-owner")) return;
    const button = event.target.closest("button");
    if (reorderedTap(event, button)) return;
    const items = [...list.current.querySelectorAll(":scope > [data-tab-id]")].map((node) => ({
      id: node.dataset.tabId,
      left: node.offsetLeft,
      width: node.getBoundingClientRect().width,
    }));
    const group = horizontal || vertical ? items.filter(item =>
      Boolean(saved[item.id]?.pinned) === Boolean(saved[tab.id]?.pinned)) : items;
    pointer.current = {
      id: tab.id, pointerId: event.pointerId, startX: event.clientX, startY: event.clientY,
      items, group, order: items.map(item => item.id), moved: false,
    };
    (button || event.currentTarget).setPointerCapture(event.pointerId);
  };
  const moveDrag = (event) => {
    const current = pointer.current;
    // Captured WebKit drags may report buttons=0 before pointerup.
    if (current?.pointerId !== event.pointerId) return;
    let dx = event.clientX - current.startX;
    if (!current.moved && Math.hypot(dx, event.clientY - current.startY) < 5) return;
    current.moved = true;
    const dropSide = tabs.find(tab => tab.id === current.id)?.historySession ? null : splitDrag.hover(current.id, event.clientX, event.clientY);
    // Off the strip the tab itself stays put; a copy of it follows the pointer.
    const ghost = { x: event.clientX, y: event.clientY };
    if (!horizontal || dropSide) {
      const drop = onSidebarReorder && !dropSide ? sidebarDrop(event.clientX, event.clientY, current.id) : null;
      setDrag({ id: current.id, drop, offsets: {}, widths: {}, ghost });
      return;
    }
    const item = current.items.find(item => item.id === current.id);
    // Clamp the tab's drawing to its group, but let the pointer cross the last tab's center.
    const center = item.left + item.width / 2 + dx;
    dx = Math.max(
      current.group[0].left - item.left,
      Math.min(
        dx,
        current.group.at(-1).left +
          current.group.at(-1).width -
          item.left -
          item.width,
      ),
    );
    const rest = current.group.filter((other) => other.id !== item.id);
    const target = rest.filter(
      (other) => center > other.left + other.width / 2,
    ).length;
    const groupOrder = rest.map((other) => other.id);
    groupOrder.splice(target, 0, item.id);
    let at = 0;
    current.order = current.items.map((other) =>
      current.group.includes(other) ? groupOrder[at++] : other.id,
    );
    let left = current.items[0].left;
    const offsets = {};
    for (const id of current.order) {
      const original = current.items.find((other) => other.id === id);
      offsets[id] = id === item.id ? dx : left - original.left;
      left += original.width + gap;
    }
    setDrag({
      id: item.id,
      offsets,
      widths: Object.fromEntries(
        current.items.map((item) => [item.id, item.width]),
      ),
    });
  };
  const showMenu = (tab, event) => {
    event.preventDefault();
    if (!horizontal && !vertical) {
      // The keyboard's menu key goes to the row's actions; the mouse has them
      // in sight, and a focus it did not move would press one with Space.
      if (event.button === 2) return;
      event.currentTarget.focus();
      event.currentTarget.parentElement.querySelector(".terminal-row-actions button:not(:disabled)")?.focus();
      return;
    }
    trigger.current = event.currentTarget;
    const rect = event.currentTarget.getBoundingClientRect();
    // Room for the three batch rows and their divider below the first three.
    const height = onCloseMany ? 272 : 152;
    setMenu({
      tab,
      left: Math.max(8, Math.min(rect.left, window.innerWidth - 224)),
      top: Math.max(8, Math.min(rect.bottom + 4, window.innerHeight - height)),
    });
  };
  useEffect(() => {
    if (horizontal) return;
    list.current
      ?.querySelector('[aria-selected="true"]')
      ?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [active, horizontal, tabs.length]);
  useEffect(() => {
    if (!menu) return;
    const dismiss = (event) => {
      if (event.key === "Escape" && !isInert(trigger.current)) {
        event.stopPropagation();
        setMenu(null);
        trigger.current?.focus();
      }
    };
    document.addEventListener("keydown", dismiss);
    const stopListening = onCloseMenus(() => setMenu(null));
    return () => {
      stopListening();
      document.removeEventListener("keydown", dismiss);
    };
  }, [menu]);
  const actions = menu && (
    <div className="menu workspace-tab-menu"
      style={{ top: menu.top, left: menu.left }}
      role="menu" aria-label={tr("标签操作")}>
              <button
                role="menuitem"
                disabled={!allowed(menu.tab).rename}
                onClick={() => {
                  setMenu(null);
                  onRename(menu.tab);
                }}
              >
                <Pencil size={14} />
                {tr("重命名标签")}
              </button>
              <button
                role="menuitem"
                disabled={!allowed(menu.tab).pin}
                onClick={() => {
                  setMenu(null);
                  onPin(menu.tab.id);
                }}
              >
                {saved[menu.tab.id]?.pinned ? <PinOff size={14} /> : <Pin size={14} />}
                {saved[menu.tab.id]?.pinned ? tr("取消置顶") : tr("置顶标签")}
              </button>
              <button
                role="menuitem"
                disabled={!allowed(menu.tab).close}
                onClick={() => {
                  setMenu(null);
                  onClose(menu.tab);
                }}
              >
                <X size={15} />
                {tr("关闭标签")}<kbd>{shortcut("⌘W")}</kbd>
              </button>
              {onCloseMany && <>
                <div className="popup-menu-separator" role="separator" />
                {batchCloseRows(tabs, menu.tab, saved, vertical).map(([key, text, list]) => {
                  const Icon = batchIcons[key];
                  return <button key={key} role="menuitem" disabled={!list.length || !allowed(menu.tab).close}
                    onClick={() => { setMenu(null); onCloseMany(list, menu.tab); }}>
                    <Icon size={14} />
                    {tr(text)}
                  </button>;
                })}
              </>}
    </div>
  );
  const ghostTab = drag?.ghost && tabs.find(tab => tab.id === drag.id);
  const ghost = ghostTab && createPortal(
    <div className="split-ghost" aria-hidden="true" style={{
      transform: `translate(${Math.min(drag.ghost.x + 14, window.innerWidth - 236)}px, ${Math.min(drag.ghost.y + 12, window.innerHeight - 36)}px)`,
    }}>
      <TabIcon kind={ghostTab.kind} favicon={ghostTab.favicon} loading={ghostTab.loading} size={15}
        agent={ghostTab.terminalKind === "claude" || ghostTab.terminalKind === "claude-login" || Boolean(ghostTab.cli_session_id) || Boolean(ghostTab.claude_account_id)}
        accountNumber={ghostTab.claudeAccountNumber} />
      <span>{tabName(ghostTab, saved, undefined, tr)}</span>
    </div>,
    document.body,
  );
  const tabList = (
    <div
      ref={list}
      role="tablist"
      aria-label={label}
      aria-orientation={horizontal ? "horizontal" : "vertical"}
      className={
        horizontal || vertical
          ? `browser-tabs ${vertical ? "browser-tabs-vertical" : ""} ${drag ? "is-dragging" : ""}`
          : "sidebar-tabs"
      }
      style={
        horizontal
          ? {
              gap,
              width: tabs.length * 220 + gap * Math.max(0, tabs.length - 1),
              flex: "0 1 auto",
            }
          : undefined
      }
    >
      {tabs.map((tab, index) => {
        const title = tabName(tab, saved, undefined, tr);
        const opening = Boolean(openingSession) && openingSession === tab.cli_session_id;
        const runningElsewhere = tab.sessionRunningElsewhere;
        const runningNotice = tr(tab.sessionClaudeDesktop
          ? "Claude Desktop 占用中，请先在 Claude Desktop 中退出此会话再接续"
          : "其他窗口占用中，退出原会话后可接续");
        const OwnerIcon = tab.sessionClaudeDesktop ? Monitor : TerminalSquare;
        const openError = tab.historySession && sessionOpenError?.id === tab.cli_session_id ? sessionOpenError.message : "";
        const errorID = `session-open-error-${tab.cli_session_id}`;
        const actions = allowed(tab);
        return (
          <React.Fragment key={tab.id}>
          {leavingAt(index)}
          <div
            data-tab-id={tab.id}
            data-drop-position={drag?.drop?.to === tab.id ? drag.drop.after ? "after" : "before" : undefined}
            className={`${horizontal || vertical ? "browser-tab" : "sidebar-tab"} ${runningElsewhere ? "session-occupied" : ""} ${tab.id === active ? "active" : ""} ${tab.closed ? "ended" : ""} ${drag?.id === tab.id ? "dragging" : ""} ${horizontal && tabWidth(tab.id) < 96 ? "compact" : ""} ${horizontal && tabWidth(tab.id) < 40 ? "tiny" : ""} ${horizontal && tabWidth(tab.id) < 24 ? "sliver" : ""}`}
            style={
              horizontal
                ? {
                    width: drag?.widths[tab.id] ?? tabWidth(tab.id),
                    transform: drag
                      ? `translateX(${drag.offsets[tab.id] || 0}px)`
                      : undefined,
                  }
                : undefined
            }
            onPointerDown={(event) => startDrag(event, tab)}
            onPointerUpCapture={rememberDragRelease}
            // The middle button closes a page's tab, as × does; pressed, it
            // would start the browser's own scrolling.
            onMouseDown={(event) => { if (event.button === 1 && (horizontal || vertical)) event.preventDefault(); }}
            onAuxClick={(event) => {
              if (event.button !== 1 || !(horizontal || vertical) || event.detail > 1 || !actions.close) return;
              event.preventDefault();
              onClose(tab);
            }}
            onPointerMove={moveDrag}
            onPointerUp={(event) => finishDrag(true, event)}
            onPointerCancel={event => finishDrag(false, event)}
            onLostPointerCapture={event => finishDrag(false, event)}
            onClickCapture={(event) => {
              if (event.detail && suppressClick.current) {
                event.preventDefault();
                event.stopPropagation();
                suppressClick.current = false;
              }
            }}
          >
            <button
              role={tab.historySession ? undefined : "tab"}
              className={tab.historySession ? "sidebar-session" : undefined}
              aria-busy={opening || undefined}
              aria-describedby={openError ? errorID : undefined}
              aria-description={tab.sessionPaused ? tr("已暂停") : tab.sessionUnverified ? tr("无法确认") : runningElsewhere ? runningNotice : markText(!horizontal && !vertical && attention[tab.id], tr)}
              aria-label={tab.claudeLabel ? `${title} · ${tab.claudeLabel}` : title}
              aria-selected={tab.historySession ? undefined : tab.id === active}
              aria-keyshortcuts={[
                !horizontal && !vertical && "F2",
                onSidebarReorder && tabs.length > 1 && "Alt+ArrowUp Alt+ArrowDown",
              ].filter(Boolean).join(" ") || undefined}
              tabIndex={
                tab.id === active ||
                (!tabs.some((t) => t.id === active) && index === firstFocusable)
                  ? 0
                  : -1
              }
              disabled={!actions.select || (tab.historySession && (opening || runningElsewhere))}
              title={runningElsewhere ? `${title}\n${runningNotice}` : tab.url ? `${title}\n${tab.url}` : [title, tab.claudeAccountNumber && tr("账号 {0}", tab.claudeAccountNumber), tab.claudeLabel, tab.sessionWorktree && tr("工作树 {0}", tab.sessionWorktree)].filter(Boolean).join(" · ")}
              onClick={() => onSelect(tab.id)}
              onContextMenu={(event) => showMenu(tab, event)}
              onKeyDown={(event) => {
                if (onSidebarReorder && event.altKey && ["ArrowUp", "ArrowDown"].includes(event.key)) {
                  event.preventDefault();
                  const after = event.key === "ArrowDown";
                  const target = tabs[index + (after ? 1 : -1)];
                  if (target) {
                    onSidebarReorder(tab.id, target.id, after);
                    const button = event.currentTarget;
                    requestAnimationFrame(() => button.focus());
                  }
                  return;
                }
                // F2 renames the focused sidebar row through the same handler
                // as its pencil. Only this row button listens, so terminals,
                // browser pages, editors and form fields keep their own F2.
                if (event.key === "F2" && !horizontal && !vertical && !event.repeat &&
                    !event.altKey && !event.ctrlKey && !event.metaKey && !event.shiftKey) {
                  event.preventDefault();
                  if (actions.rename) onRename(tab);
                  return;
                }
                if (event.key === "F10" && event.shiftKey) {
                  showMenu(tab, event);
                  return;
                }
                const prev = horizontal ? "ArrowLeft" : "ArrowUp";
                const next = horizontal ? "ArrowRight" : "ArrowDown";
                if (![prev, next, "Home", "End"].includes(event.key)) return;
                event.preventDefault();
                const buttons = [...list.current.querySelectorAll('[role="tab"], .sidebar-session')];
                const enabled = buttons.map((button, at) => ({button, at})).filter(item => !item.button.disabled);
                const from = enabled.findIndex(item => item.at === index);
                const target = enabled[
                  event.key === "Home"
                    ? 0
                    : event.key === "End"
                      ? enabled.length - 1
                      : (from +
                          (event.key === prev ? -1 : 1) +
                          enabled.length) %
                        enabled.length];
                target?.button.focus();
                if (target && !tabs[target.at].historySession) onSelect(tabs[target.at].id, false);
              }}
            >
              <TabIcon kind={tab.kind} favicon={tab.favicon} loading={tab.loading} size={15} terminalSize={horizontal || vertical ? undefined : 16}
                agent={tab.terminalKind === "claude" || tab.terminalKind === "claude-login" || Boolean(tab.cli_session_id) || Boolean(tab.claude_account_id)}
                accountNumber={tab.claudeAccountNumber} />
              <span>{title}</span>
              {tab.claudeLabel && <small className="claude-tab-profile">{tab.claudeLabel}</small>}
              {tab.sessionWorktree && <small className="session-worktree-label">{tr("工作树 {0}", tab.sessionWorktree)}</small>}
              {saved[tab.id]?.pinned && <Pin size={11} className="tab-pin" />}
              {tab.sessionPaused && <small className="session-paused-label">{tr("已暂停")}</small>}
              {tab.kind === "terminal" && !tab.historySession && !tab.closed && tab.stopping && <small className="session-paused-label">{tr("正在结束")}</small>}
              {!tab.sessionPaused && tab.sessionUnverified && <small className="session-paused-label">{tr("无法确认")}</small>}
              {!tab.sessionPaused && !horizontal && !vertical && (opening || tab.sessionActive && !runningElsewhere) &&
                <LoaderCircle size={13} className="spin session-activity" role="img" aria-label={opening ? tr("正在打开会话") : tr("会话正在运行")} />}
              {!horizontal && !vertical && <SidebarMark kind={attention[tab.id]} />}
            </button>
            {!horizontal && !vertical && runningElsewhere &&
              <span className="session-owner" role="img" aria-label={runningNotice} tabIndex={0}>
                <OwnerIcon size={15} aria-hidden="true" />
              </span>}
            {/* Typed into from a terminal on this computer (host_input), until that terminal detaches. */}
            {!horizontal && !vertical && tab.kind === "terminal" && !tab.historySession && !tab.closed && tab.host_input &&
              <span className="session-owner terminal-host-mark" role="img" aria-label={tr("本机控制")} tabIndex={0}>
                <Laptop size={15} aria-hidden="true" />
              </span>}
            {horizontal || vertical ? (
              <button
                className="tab-close icon-button"
                aria-label={tr("关闭 {0}", (title))}
                disabled={!actions.close}
                onClick={(event) => {
                  // The second click of a double click would close the tab
                  // that moved under the pointer; separate clicks each close one.
                  if (event.detail > 1) return;
                  onClose(tab);
                }}
              >
                <X size={14} />
              </button>
            ) : (
              <div className="terminal-row-actions" role="group" aria-label={tr("{0} 的操作", (title))}>
                {tab.historySession && !runningElsewhere && onSessionAccount && tab.historySession.account_id && (
                  <TerminalAction label={tr("用其他账号继续")} icon={UsersRound} disabled={!actions.account || opening} onClick={() => onSessionAccount(tab.historySession)} />
                )}
                <TerminalAction label={saved[tab.id]?.pinned ? tr("取消置顶") : tr("置顶")}
                  icon={saved[tab.id]?.pinned ? PinOff : Pin} disabled={!actions.pin} onClick={() => onPin(tab.id)} />
                <TerminalAction label={tr("重命名")} icon={Pencil} disabled={!actions.rename} onClick={() => onRename(tab)} />
                <TerminalAction label={tab.cli_session_id && !tab.closed ? tr("归档") : tr("关闭终端")} icon={tab.cli_session_id && !tab.closed ? Archive : X} disabled={!actions.close} onClick={event => onClose(tab, event.currentTarget)} />
              </div>
            )}
          </div>
          {openError && <p id={errorID} className="sidebar-session-open-error" role="alert">{openError}
            {onSessionOpenTool && <FailureTools tools={sessionOpenError.tools} busy={Boolean(availability?.job?.running)}
              onTool={name => onSessionOpenTool(name, sessionOpenError.session || tab.historySession)} />}</p>}
          </React.Fragment>
        );
      })}
      {leavingAt(tabs.length)}
    </div>
  );
  return (
    <>
      {horizontal ? <div className="browser-tab-strip" ref={strip}>{tabList}{afterTabs}</div> : tabList}
      {ghost}
      {horizontal && (
        <div className="browser-all-tabs">
          <button
            className="icon-button"
            aria-label={tr("搜索标签页")}
            title={tr("搜索标签页")}
            aria-haspopup="dialog"
            aria-expanded={Boolean(allAnchor)}
            onClick={(event) => {
              setAllAnchor(allAnchor ? null : event.currentTarget);
              setQuery("");
            }}
          >
            <Search size={16} />
          </button>
          {allAnchor && (
            <PopupMenu anchor={allAnchor} label={tr("搜索标签页")} role="dialog"
              className="all-tabs-menu" onClose={() => setAllAnchor(null)}>
              <input
                data-autofocus
                aria-label={tr("搜索已打开的标签页")}
                placeholder={tr("搜索标签页")}
                value={query}
                onChange={(event) => setQuery(event.target.value)}
                onKeyDown={(event) => {
                  // Enter opens the first match, as clicking it; while an
                  // input method composes, Enter commits its letters instead.
                  if (event.key !== "Enter" || composingKey(event.nativeEvent)) return;
                  event.preventDefault();
                  const first = matchingTabs.find(tab => allowed(tab).select);
                  if (!first) return;
                  setAllAnchor(null);
                  onSelect(first.id);
                }}
              />
              <div className="all-tabs-results">
                {matchingTabs.length === 0 && (
                  <p className="favorites-empty">{tr("没有匹配的标签页")}</p>
                )}
                {matchingTabs.map((tab) => (
                  <button
                    key={tab.id}
                    type="button"
                    className="popup-menu-item"
                    title={tab.url}
                    disabled={!allowed(tab).select}
                    onClick={() => {
                      setAllAnchor(null);
                      onSelect(tab.id);
                    }}
                  >
                    <TabIcon kind={tab.kind} favicon={tab.favicon} loading={tab.loading}
                      agent={tab.terminalKind === "claude" || tab.terminalKind === "claude-login" || Boolean(tab.cli_session_id) || Boolean(tab.claude_account_id)}
                      accountNumber={tab.claudeAccountNumber} />
                    <span>{tabName(tab, saved, undefined, tr)}</span>
                    {tab.id === active && (
                      <span className="current-tab-marker">{tr("当前")}</span>
                    )}
                  </button>
                ))}
              </div>
            </PopupMenu>
          )}
        </div>
      )}
      {menu &&
        createPortal(
          <>
            <div className="menu-dismiss" onClick={() => setMenu(null)} />
            {actions}
          </>,
          document.body,
        )}
    </>
  );
}
