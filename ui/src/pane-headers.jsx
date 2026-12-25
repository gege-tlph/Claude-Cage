import React, { useEffect, useRef, useState } from "react";
import { Columns2, Rows2, Archive, ArrowLeft, ArrowRight, ChevronRight, FolderOpen,
  Globe2, Cookie, Settings, Puzzle, ScanEye, MoreHorizontal, Plus, RefreshCw, X } from "lucide-react";
import { BrowserPasswordKey, BrowserPasswordMenuItem } from "./password-vault";
import { WorkspaceTabs } from "./workspace-tabs";
import { BrowserFavorites } from "./browser-favorites";
import { BrowserDownloads } from "./browser-downloads";
import { BrowserCookiesPanel } from "./browser-cookies";
import { BrowserHistory } from "./browser-history";
import { BrowserAddressBar } from "./browser-address-bar";
import { tabName } from "./workspace-state.mjs";
import { isMac, shortcut } from "./platform.mjs";
import { SidebarToggle } from "./sidebar-toggle";
import { NewTerminalIcon } from "./press-icon.jsx";
import { SidebarMark, markText } from "./sidebar-mark";
import { useTranslation } from "./interface-language.mjs";
import { canNewTerminal, canOpenEditor, canUseBrowser, tabActions } from "./action-availability.mjs";

export const ExpandSidebar = ({ onClick, peek, floating, mark }) => { const tr = useTranslation(); return <SidebarToggle className="icon-button sidebar-toggle sidebar-expand"
  state={floating ? "floating" : "collapsed"} label={tr("展开侧栏")} aria-description={markText(mark, tr)} {...peek} onClick={onClick}>
  <SidebarMark kind={mark} />
</SidebarToggle>; };

// 退出分屏 and 移出分屏 (split-buttons.jsx), shared with Claude Desktop's
// split. 移出分屏 leaves the terminal open in the sidebar.
export { ExpandPane, LeavePane } from "./split-buttons";

// account: the Claude terminal's account control (session-account.jsx) in
// place of the plain terminalDetail. availability: the workbench's state for
// the rules of closing the tab and of a split, a new terminal
// (action-availability.mjs); progress draws the line under the header (not
// for a Claude Desktop install, update or opening, desktop-install-job.mjs).
export function TerminalHeader({ tab, contentWorkspace, project, metadata, terminalDetail, terminalDetailHint, account,
  onHome, canSplit, onSplit, availability, progress, onClose, sidebarButton, exitButton, location, triggerRef, menu }) {
  const tr = useTranslation();
  const closable = Boolean(tab) && tabActions(availability, tab).close;
  const splittable = canNewTerminal(availability);
  // Matches closeTab: only a running conversation terminal is archived; an ended one is just closed.
  const archives = tab?.cli_session_id && !tab.closed;
  const name = tab && tabName(tab, metadata, project, tr);
  // The panel has no close button at its right (12-03 mock-up, item 9 A):
  // the title is a tab block that carries its own close or archive.
  const closeLabel = tr(archives ? "归档当前会话" : "关闭当前标签");
  return <header className="chrome terminal-chrome">
    <div className="content-heading">
      {sidebarButton}
      <div className="content-breadcrumb">
        <button
          onClick={onHome}
          title={contentWorkspace}
          data-terminal-location={location}
          ref={triggerRef}
        >
          <NewTerminalIcon location={location} size={15}><FolderOpen size={15} /></NewTerminalIcon>
          <span>{project}</span>
        </button>
        {tab && (
          <>
            <ChevronRight size={13} />
            <span className="current-tab">
              <span className="current-title" title={name}>{name}</span>
              <button type="button" className="icon-button current-tab-close" aria-label={closeLabel}
                title={`${closeLabel} ${shortcut(isMac ? "⌘W" : "⌘⇧W")}`} onClick={onClose} disabled={!closable}>
                {archives ? <Archive size={13} /> : <X size={13} />}
              </button>
            </span>
            {account || terminalDetail && <span className="terminal-detail" title={terminalDetailHint}>{terminalDetail}</span>}
          </>
        )}
      </div>
      <div className="heading-actions">
        {canSplit && <>
          <button type="button" className="icon-button" title={tr("向右拆分")} aria-label={tr("向右拆分")}
            aria-haspopup="menu" data-terminal-location={location + "-right"} disabled={!splittable}
            onClick={event => onSplit("right", event.currentTarget)}><NewTerminalIcon location={location + "-right"} size={15}><Columns2 size={15} /></NewTerminalIcon></button>
          <button type="button" className="icon-button" title={tr("向下拆分")} aria-label={tr("向下拆分")}
            aria-haspopup="menu" data-terminal-location={location + "-bottom"} disabled={!splittable}
            onClick={event => onSplit("bottom", event.currentTarget)}><NewTerminalIcon location={location + "-bottom"} size={15}><Rows2 size={15} /></NewTerminalIcon></button>
        </>}
        {exitButton}
      </div>
    </div>
    {menu}
    {progress && <div className="progress-line" />}
  </header>;
}

// The selected title is primary; tab actions and the add button use the existing
// muted/hover tokens, 8px spacing and browser-tab typography in either layout.
export function BrowserTabRail({ tabs, metadata, active, availability, splitDrag, sidebarButton,
  onSelect, onClose, onCloseMany, onRename, onPin, onReorder, onNew }) {
  const tr = useTranslation();
  return <aside className="chrome browser-tab-rail" aria-label={tr("竖排标签栏")}>
    <div className="browser-tab-rail-heading">
      {sidebarButton}<strong>{tr("标签页")}</strong>
      <button className="icon-button browser-new-tab" aria-label={tr("新建网页")} title={`${tr("新建网页")} ${shortcut("⌘T")}`}
        disabled={!canUseBrowser(availability)} onClick={onNew}><Plus size={17} /></button>
    </div>
    <WorkspaceTabs tabs={tabs} saved={metadata} active={active} label={tr("浏览器标签页")} vertical
      availability={availability} splitDrag={splitDrag} onSelect={onSelect} onClose={onClose} onCloseMany={onCloseMany}
      onRename={onRename} onPin={onPin} onReorder={onReorder} />
  </aside>;
}

// availability: the workbench's state for the browser's rule, which every
// request here asks: the browser answers and no job stops or restarts it
// (action-availability.mjs canUseBrowser, B1); 恢复编辑器 also waits for the
// lock. progress draws the line under the header (a job other than a Claude
// Desktop install, update or opening, desktop-install-job.mjs). loginReturn:
// 返回登录窗口 (login-return.jsx), where 返回授权页 is.
export function BrowserHeader({ loginReturn, vault, onManageVault, tab, tabs, metadata, availability, progress, focused, compact, triggerRef, vertical,
  sidebarButton, exitButton, splitDrag, onSelect, onClose, onCloseMany, onRename, onPin, onReorder, onNew,
  location, menu, back, forward, action, onNavigate, onOpen, onNewPrivate, onNewRegular, onCloseBrowser, onSettings, onReload, downloads, onStatus, onEditor, onRecover, recoveringEditor, onPageFocus }) {
  const tr = useTranslation();
  const usable = canUseBrowser(availability);
  const [toolsOpen, setToolsOpen] = useState(false);
  const [cookiesOpen, setCookiesOpen] = useState(false);
  // The passwords panel under the address bar's key: "user" when asked for
  // (focus goes in), "auto" when a save prompt opened it (the page keeps it).
  // One popup at a time: it and the ⋯ menu close each other.
  const [passwordsOpen, setPasswordsOpen] = useState(false);
  const passwords = vault && !tab.login && !tab.incognito && tab.kind === "web";
  const toolsTrigger = useRef(), toolsMenu = useRef();
  useEffect(() => { setToolsOpen(false); setCookiesOpen(false); setPasswordsOpen(false); }, [tab.id]);
  useEffect(() => { if (toolsOpen) setPasswordsOpen(false); }, [toolsOpen]);
  const openPasswords = how => { setToolsOpen(false); setPasswordsOpen(how); };
  useEffect(() => {
    if (!toolsOpen) return;
    toolsMenu.current?.querySelector('[role="menuitem"]:not(:disabled)')?.focus();
    const dismiss = event => {
      if (!toolsMenu.current?.contains(event.target) && !toolsTrigger.current?.contains(event.target)) setToolsOpen(false);
    };
    document.addEventListener("pointerdown", dismiss);
    return () => document.removeEventListener("pointerdown", dismiss);
  }, [toolsOpen]);
  const menuKey = event => {
    // React also sends the menu the keys of a panel opened from it, which is
    // elsewhere in the document and handles its own.
    if (!toolsMenu.current?.contains(event.target)) return;
    if (event.key === "Tab") {
      setTimeout(() => {
        if (!toolsMenu.current?.contains(document.activeElement) && document.activeElement !== toolsTrigger.current) setToolsOpen(false);
      }, 0);
      return;
    }
    if (event.key === "Escape") {
      event.preventDefault(); event.stopPropagation(); setToolsOpen(false); toolsTrigger.current?.focus();
      return;
    }
    if (event.target.getAttribute("role") !== "menuitem") return;
    const items = [...toolsMenu.current.querySelectorAll('[role="menuitem"]:not(:disabled)')];
    const index = items.indexOf(event.target);
    const next = event.key === "ArrowDown" ? (index + 1) % items.length :
      event.key === "ArrowUp" ? (index - 1 + items.length) % items.length :
      event.key === "Home" ? 0 : event.key === "End" ? items.length - 1 : -1;
    if (next >= 0) { event.preventDefault(); items[next].focus(); }
  };
  // No close button at the panel's right (12-03 mock-up, item 9 A): 关闭浏览器
  // is the tools menu's last item, after 设置, in every pane's menu.
  return <header className={`chrome browser-chrome ${compact ? "split-chrome" : ""}`} data-browser-tab={tab.id}>
    {!vertical && <div className="browser-tab-bar">
      {sidebarButton}
      <WorkspaceTabs
        tabs={tabs}
        saved={metadata}
        active={tab.id}
        label={tr("浏览器标签页")}
        horizontal
        availability={availability}
        onSelect={onSelect}
        onClose={onClose}
        onCloseMany={onCloseMany}
        onRename={onRename}
        onPin={onPin}
        splitDrag={splitDrag}
        onReorder={onReorder}
        afterTabs={
          <button
            className="icon-button browser-new-tab"
            ref={triggerRef}
            data-terminal-location={location}
            aria-label={tr("新建网页")}
            title={`${tr("新建网页")} ${shortcut("⌘T")}`}
            disabled={!usable}
            onClick={onNew}
          >
            <NewTerminalIcon location={location} size={17}><Plus size={17} /></NewTerminalIcon>
          </button>
        }
      />
      {exitButton && <div className="browser-window-actions">{exitButton}</div>}
    </div>}
    <div className="navigation-row">
      <div className="nav-actions">
        <button
          className="icon-button"
          aria-label={tr("后退")}
          disabled={!usable || !back}
          onClick={() =>
            action("/browser/back", { id: tab.id })
          }
        >
          <ArrowLeft size={17} />
        </button>
        <button
          className="icon-button"
          aria-label={tr("前进")}
          disabled={!usable || !forward}
          onClick={() =>
            action("/browser/forward", { id: tab.id })
          }
        >
          <ArrowRight size={17} />
        </button>
        <button
          className="icon-button"
          aria-label={tr("重新加载网页")}
          disabled={!usable}
          onClick={onReload || (() => action("/browser/reload", { id: tab.id }))}
        >
          <RefreshCw size={15} />
        </button>
      </div>
      {loginReturn}
      {tab.resumeAuthorization && <button type="button" disabled={!usable}
        onClick={() => action("/browser/resume-authorization", { id: tab.id })}>{tr("返回授权页")}</button>}
      <BrowserAddressBar tab={tab} tabs={tabs} ready={usable} onNavigate={onNavigate} onSelect={onSelect}
        trailing={passwords && <BrowserPasswordKey tab={tab} vault={vault} ready={usable} open={passwordsOpen}
          onOpen={openPasswords} onClose={() => setPasswordsOpen(false)} onManage={onManageVault} fallbackFocus={toolsTrigger}
          onPageFocus={onPageFocus} />} />
      <BrowserFavorites current={tab} shortcuts={focused} ready={usable} onOpen={onOpen} />
      <BrowserDownloads downloads={downloads} ready={usable} onStatus={onStatus} fallbackFocusRef={toolsTrigger} />
      {/* Lit while Cookie 管理 hangs under it too. */}
      <button className={`icon-button browser-more-trigger${cookiesOpen ? " panel-open" : ""}`} aria-label={tr("浏览器菜单")} title={tr("浏览器菜单")}
        ref={toolsTrigger} aria-haspopup="menu"
        aria-expanded={toolsOpen} aria-controls={`browser-menu-${tab.id}`}
        onKeyDown={event => {
          if (event.key === "ArrowDown") {
            event.preventDefault(); setToolsOpen(true);
            if (toolsOpen) toolsMenu.current?.querySelector('[role="menuitem"]:not(:disabled)')?.focus();
          }
        }}
        onClick={() => { setCookiesOpen(false); setToolsOpen(!toolsOpen); }}><MoreHorizontal size={17} /></button>
      {vertical && exitButton}
    <div className="browser-more-menu" hidden={!toolsOpen} ref={toolsMenu}
      id={`browser-menu-${tab.id}`} role="menu" aria-label={tr("浏览器菜单")} onKeyDown={menuKey}
      onClick={event => {
        const item = event.target.closest('[role="menuitem"]');
        // Closing the browser hides this header: focus goes with the view.
        if (item) {
          setToolsOpen(false);
          // 关闭浏览器 hides this header; 密码 sends the focus into its panel.
          if (!item.classList.contains("browser-close-item") && !item.classList.contains("browser-passwords-item")) toolsTrigger.current?.focus();
        }
      }}>
      <div className="browser-more-actions">
        <button className="browser-menu-item" role="menuitem" disabled={!usable} onClick={onNewPrivate}><ScanEye size={16} />{tr("新建无痕标签")}</button>
        {tab.incognito && <button className="browser-menu-item" role="menuitem" disabled={!usable} onClick={onNewRegular}><Globe2 size={16} />{tr("新建普通标签")}</button>}
        {!tab.login && tab.kind !== "browser-settings" && <button className="browser-menu-item" role="menuitem" disabled={!usable} onClick={() => setCookiesOpen(true)}><Cookie size={16} />{tr("管理 Cookie")}</button>}
        <button className="browser-menu-item" role="menuitem" disabled={!usable} onClick={() => onSettings('extensions')}><Puzzle size={16} />{tr("扩展")}</button>
        <BrowserHistory menu shortcuts={focused} ready={usable} onOpen={onOpen} returnFocusRef={toolsTrigger} />
        <BrowserDownloads menu anchorRef={toolsTrigger} downloads={downloads} ready={usable} onStatus={onStatus} />
        {passwords && <BrowserPasswordMenuItem tab={tab} vault={vault} onOpen={openPasswords} />}
        {tab.kind === "editor" && <button className="browser-menu-item" role="menuitem" aria-label={tr("恢复编辑器")} title={tr("单独重启编辑器")}
          disabled={!canOpenEditor(availability) || recoveringEditor} onClick={onRecover}>
          <RefreshCw size={16} className={recoveringEditor ? "spin" : ""} /><span>{tr("恢复编辑器")}</span>
        </button>}
      </div>
      <div className="browser-settings-menu-row"><button className="browser-menu-item" role="menuitem" disabled={!usable} onClick={() => onSettings('general')}><Settings size={16} />{tr("设置")}</button>
        {onCloseBrowser && <button className="browser-menu-item browser-close-item" role="menuitem" title={tr("关闭浏览器并返回之前的页面")}
          onClick={onCloseBrowser}><X size={16} />{tr("关闭浏览器")}</button>}</div>
    </div>
    </div>
    {/* Floats under ⋯ (browser-cookies.jsx); the page keeps its height. */}
    {cookiesOpen && <BrowserCookiesPanel key={tab.id} tab={tab} anchorRef={toolsTrigger} onClose={() => setCookiesOpen(false)} />}
    {tab.incognito && null}
    {menu}
    {progress && <div className="progress-line" />}
  </header>;
}
