import { AccountBrowserRows, DesktopList } from "./account-desktops";
import { HostPluginsNav, HostPluginsSidebar, PluginPagesNav } from "./host-plugins";
import { rememberDragRelease, reorderedTap } from "./reordered-tap.mjs";
import React, { useEffect, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import {
  CircleAlert,
  CircleStop,
  Eraser,
  FileCode2,
  Folder,
  Globe2,
  ListChecks,
  Monitor,
  MoreHorizontal,
  Network,
  Palette,
  Pencil,
  PencilLine,
  Pin,
  PinOff,
  Plus,
  Power,
  RefreshCw,
  Server,
  SquareTerminal,
  Trash2,
  UsersRound,
} from "lucide-react";
import { CageLogo } from "./cage-logo.jsx";
import claudeLogo from "./claude-logo.svg";
import { dropAfter, isClientProjectPath, moveItem, orderedProjects as sortProjects, projectAppearance, projectName } from "./workspace-state.mjs";
import { ProjectAppearanceDialog, ProjectIcon } from "./project-appearance";
import { WorkspaceTabs } from "./workspace-tabs";
import { SidebarMark } from "./sidebar-mark";
import { SidebarToggle } from "./sidebar-toggle";
import { NewTerminalIcon, PressIcon } from "./press-icon.jsx";
import { strongestAttention } from "./session-attention.mjs";
import { SESSION_PREVIEW_LIMIT, endedTerminalTargets, previewSessionRows, projectSessionRows, runningTerminalTargets, sessionKey, unassignedTerminalTabs } from "./session-order.mjs";
import { MenuGroup, PopupMenu, SwitchItem } from "./popup-menu";
import { AccountMenu } from "./account";
import { networkDot, networkHealthy } from "./safety-state.mjs";
import { useListMotion } from "./list-motion.mjs";
import { onCloseCommand, onCloseMenus } from "./menu-placement.mjs";
import { isInert } from "./inert.mjs";
import { typingIn, useTypingBack } from "./typing-focus.js";
import { useSSHNavigation } from "./remote-hosts";
import { useTranslation } from "./interface-language.mjs";
import { ProductName } from "./product-name.jsx";
import { DesktopRowStatus } from "./desktop-row-status";
import {
  canAddProject, canDesktopAction, canManageTerminals, canNewTerminal, canOpenBrowserPage, canOpenDesktopPage, canOpenEditor, canReadSessions,
  canRefreshProjectFiles, canRenameDesktop, canShowDesktop, canUseBrowser, projectMenuItems,
} from "./action-availability.mjs";

// 终端 in the 项目 heading: the two actions over every listed terminal, each
// with how many it would touch, and 本机 Claude 退出后关闭标签. Choosing an
// action closes the menu first; 停止全部终端 then asks for confirmation.
function TerminalsMenu({ anchor, tabs, disabled, autoDismiss, onClose, onDismissEnded, onStopRunning, onAutoDismiss }) {
  const tr = useTranslation();
  const ended = endedTerminalTargets(tabs).length;
  const running = runningTerminalTargets(tabs).length;
  const run = (action) => () => { onClose(); action(); };
  return <PopupMenu anchor={anchor} label={tr("终端")} align="start" className="sidebar-terminals-menu" onClose={onClose}>
    <MenuGroup label={tr("终端")}>
      <button type="button" role="menuitem" className="popup-menu-item" disabled={disabled || !ended} onClick={run(onDismissEnded)}>
        <Eraser size={16} aria-hidden="true" /><span>{tr("清除已结束的终端")}</span>
        {ended > 0 && <small className="popup-menu-hint">{ended}</small>}
      </button>
      <button type="button" role="menuitem" className="popup-menu-item" disabled={disabled || !running} onClick={run(onStopRunning)}>
        <CircleStop size={16} aria-hidden="true" /><span>{tr("停止全部终端")}</span>
        {running > 0 && <small className="popup-menu-hint">{running}</small>}
      </button>
    </MenuGroup>
    <div className="popup-menu-separator" role="separator" />
    <SwitchItem checked={autoDismiss} disabled={disabled} label={tr("本机 Claude 退出后关闭标签")} onChange={onAutoDismiss} />
  </PopupMenu>;
}

// The menu opens always; each item asks its rule (action-availability.mjs
// projectMenuItems): 置顶 and 外观 stay on this computer, the rest wait for
// what the backend needs for them (button audit B2).
function ProjectActionMenu({
  menu,
  project,
  pinned,
  clientShare,
  availability,
  onClose,
  onEditor,
  onPin,
  onRename,
  onAppearance,
  onEdit,
  onRemove,
}) {
  const tr = useTranslation();
  const items = projectMenuItems(availability, { clientShare });
  const node = useRef(null);
  const closeRef = useRef(onClose);
  closeRef.current = onClose;
  useTypingBack(true, node, menu.anchor);
  const [position, setPosition] = useState(() => ({
    left: menu.point?.x ?? 8,
    top: menu.point?.y ?? 8,
    ready: false,
  }));

  useLayoutEffect(() => {
    const element = node.current;
    const anchor = menu.anchor;
    if (!element || !anchor?.isConnected) {
      closeRef.current();
      return;
    }
    const rect = element.getBoundingClientRect();
    const width = rect.width || 184;
    const height = rect.height || 210;
    const clamp = (value, min, max) => Math.max(min, Math.min(value, Math.max(min, max)));
    let left;
    let top;
    if (menu.point) {
      left = clamp(menu.point.x, 8, window.innerWidth - width - 8);
      top = clamp(menu.point.y, 8, window.innerHeight - height - 8);
    } else {
      const box = anchor.getBoundingClientRect();
      left = clamp(box.right - width, 8, window.innerWidth - width - 8);
      top = box.bottom + 4 + height <= window.innerHeight - 8
        ? box.bottom + 4
        : Math.max(8, box.top - height - 4);
    }
    setPosition({ left, top, ready: true, above: !menu.point && top < anchor.getBoundingClientRect().top });
    const dismiss = (restoreFocus = false) => {
      if (restoreFocus && anchor.isConnected) anchor.focus();
      closeRef.current();
    };
    const outside = (event) => {
      if (!element.contains(event.target) && !anchor.contains(event.target)) dismiss();
    };
    const keydown = (event) => {
      if (event.defaultPrevented || isInert(element)) return;
      if (event.key === "Escape" || event.key === "Tab") {
        if (event.key === "Escape") event.preventDefault();
        event.stopPropagation();
        dismiss(event.key === "Escape");
      } else if (["ArrowDown", "ArrowUp", "Home", "End"].includes(event.key)) {
        event.preventDefault();
        const items = [...element.querySelectorAll("button:not(:disabled)")];
        if (!items.length) return;
        const index = items.indexOf(document.activeElement);
        const next = event.key === "Home" ? 0
          : event.key === "End" ? items.length - 1
          : event.key === "ArrowUp" && index < 0 ? items.length - 1
          : (index + (event.key === "ArrowDown" ? 1 : -1) + items.length) % items.length;
        items[next]?.focus();
      }
    };
    const closeCommand = () => dismiss(true);
    const onScroll = (event) => {
      if (!element.contains(event.target)) dismiss();
    };
    document.addEventListener("click", outside, true);
    document.addEventListener("keydown", keydown);
    document.addEventListener("scroll", onScroll, true);
    window.addEventListener("resize", closeCommand);
    const stopListening = onCloseMenus(closeCommand);
    const stopCommand = onCloseCommand(closeCommand);
    return () => {
      stopListening();
      stopCommand();
      document.removeEventListener("click", outside, true);
      document.removeEventListener("keydown", keydown);
      document.removeEventListener("scroll", onScroll, true);
      window.removeEventListener("resize", closeCommand);
    };
  }, [menu]);

  // A hidden menu cannot take focus, so wait until the position is applied.
  useEffect(() => {
    if (position.ready) node.current?.querySelector("button:not(:disabled)")?.focus();
  }, [position.ready, menu]);

  const act = (handler) => {
    onClose();
    handler?.();
  };

  return createPortal(
    <div
      ref={node}
      id="project-action-menu"
      className="menu project-action-menu"
      role="menu"
      aria-label={tr("{0} 的操作", project)}
      style={{
        left: position.left,
        top: position.top,
        visibility: position.ready ? "visible" : "hidden",
        "--popover-from": position.above ? "4px" : undefined,
      }}
    >
      <button
        type="button"
        role="menuitem"
        title={tr("在 code-server 中打开项目目录")}
        disabled={!items.editor}
        onClick={() => act(onEditor)}
      >
        <FileCode2 size={15} aria-hidden="true" />
        {tr("打开文件")}
      </button>
      <button
        type="button"
        role="menuitem"
        disabled={!items.pin || !onPin}
        onClick={() => act(onPin)}
      >
        {pinned ? <PinOff size={15} aria-hidden="true" /> : <Pin size={15} aria-hidden="true" />}
        {pinned ? tr("取消置顶") : tr("置顶")}
      </button>
      <button
        type="button"
        role="menuitem"
        disabled={!items.rename || !onRename}
        onClick={() => act(onRename)}
      >
        <Pencil size={15} aria-hidden="true" />
        {tr("重命名")}
      </button>
      <button
        type="button"
        role="menuitem"
        disabled={!items.appearance || !onAppearance}
        onClick={() => act(onAppearance)}
      >
        <Palette size={15} aria-hidden="true" />
        {tr("外观")}
      </button>
      <button
        type="button"
        role="menuitem"
        disabled={!items.edit || !onEdit}
        onClick={() => act(onEdit)}
      >
        <PencilLine size={15} aria-hidden="true" />
        {tr("编辑项目")}
      </button>
      <div className="menu-separator" role="separator" />
      <button
        type="button"
        role="menuitem"
        className="menu-item-danger"
        disabled={!items.remove || !onRemove}
        onClick={() => act(onRemove)}
      >
        <Trash2 size={15} aria-hidden="true" />
        {tr("移除项目")}
      </button>
    </div>,
    document.body,
  );
}

// 收起侧栏, or 展开侧栏 while the sidebar floats. Floating, it comes over the
// page's own tab or corner with the pointer still there: a click in the empty
// corner around the button shows the sidebar as one on the button does.
function TopToggle({ toggle }) {
  return <>
    {toggle.state !== "docked" && <span className="sidebar-top-corner" data-sidebar-peek="" onClick={toggle.onClick} />}
    <SidebarToggle className="icon-button sidebar-toggle" {...toggle} />
  </>;
}

export function WorkspaceSidebar({
  workspace,
  projects,
  projectGroups = [],
  projectOrder = [],
  pinnedProjects = [],
  projectAppearances = {},
  tabs,
  sessions = [],
  sessionError,
  sessionRefreshing,
  onSessionRefresh,
  onProjectRefresh,
  projectRefreshing,
  onSessionOpen,
  openingSession,
  sessionOpenError,
  onSessionOpenTool,
  onSessionAccount,
  onSessionArchive,
  onSessionPin,
  onSessionRename,
  saved,
  active,
  home,
  // availability: the workbench's state; every control here asks its
  // action's rule of it (action-availability.mjs), as the keys, the native
  // menu and the other pages do.
  availability,
  ready,
  running,
  runtimeLabel,
  network,
  onHome,
  onOpenProject,
  onProjectSelect,
  onProjectReorder,
  onProjectPin,
  onProjectRename,
  onProjectAppearance,
  onProjectEdit,
  onProjectRemove,
  onSelect,
  onClose,
  onRename,
  onPin,
  onDismissEndedTerminals,
  onStopRunningTerminals,
  autoDismissHostTerminals = false,
  onAutoDismissHostTerminals,
  onSessionReorder,
  splitDrag,
  onNewTerminal,
  terminalMenuAt,
  onBrowser,
  onTailscale,
  tailscaleOpen,
  plugins,
  onClaudeAccounts,
  claudeAccountsOpen,
  onClaudeWeb,
  claudeWebOpening = false,
  onClaudeDesktop,
  defaultDesktopRunning,
  defaultDesktopOpening = "",
  onDefaultDesktopStop,
  accountDesktops,
  onDesktopRename,
  desktopOpen,
  onEditor,
  onSettings,
  onAccountStatus,
  toggle,
  updateAction,
  screenTerminals = [],
  attention = {},
}) {
  const tr = useTranslation();
  const ssh = useSSHNavigation();
  const [collapsed, setCollapsed] = useState({});
  const [allSessionsShown, setAllSessionsShown] = useState({});
  const [projectMenu, setProjectMenu] = useState(null);
  const [terminalsMenu, setTerminalsMenu] = useState(null);
  const [appearanceFor, setAppearanceFor] = useState("");
  const sessionBaseline = useRef(new Map());
  const scroll = useRef(null);
  const projectPointer = useRef(null);
  const suppressProjectClick = useRef(false);
  const [projectDrag, setProjectDrag] = useState(null);
  const pinnedSet = new Set(pinnedProjects);
  const orderedProjects = sortProjects(projects, projectOrder, pinnedProjects);
  useListMotion(scroll, orderedProjects, { rows: (node) => [...node.querySelectorAll(":scope > [data-sidebar-project]")], height: false });
  const moveProject = (from, to, after) => {
    if (pinnedSet.has(from) !== pinnedSet.has(to)) return;
    const order = moveItem(orderedProjects, from, to, after);
    if (order !== orderedProjects) onProjectReorder(order);
  };
  const projectDrop = (event, from) => {
    const section = document.elementFromPoint(event.clientX, event.clientY)?.closest("[data-sidebar-project]");
    const to = section?.dataset.sidebarProject;
    if (!to || to === from || pinnedSet.has(from) !== pinnedSet.has(to) || !scroll.current?.contains(section)) return null;
    return { to, after: dropAfter(section.querySelector(".project-heading"), event.clientY) };
  };
  const endProjectDrag = (event, commit = false) => {
    const current = projectPointer.current;
    if (!current || current.pointerId !== event.pointerId) return;
    projectPointer.current = null;
    if (!current.moved) return;
    suppressProjectClick.current = true;
    setProjectDrag(null);
    const drop = commit && projectDrop(event, current.path);
    if (drop) moveProject(current.path, drop.to, drop.after);
  };
  const openProjectMenu = (path, anchor, point = null) => {
    setProjectMenu((current) => !point && current?.path === path ? null : { path, anchor, point });
  };
  useEffect(() => {
    if (projectMenu && !projects.includes(projectMenu.path)) setProjectMenu(null);
    if (appearanceFor && !projects.includes(appearanceFor)) setAppearanceFor("");
  }, [projectMenu, appearanceFor, projects]);
  const closeAppearance = () => {
    const path = appearanceFor;
    setAppearanceFor("");
    // Return focus to the row's "..." button, unless the terminal has it back; compare datasets instead of building a selector from the path.
    requestAnimationFrame(() => typingIn() || [...document.querySelectorAll("[data-sidebar-project]")]
      .find(node => node.dataset.sidebarProject === path)?.querySelector(".project-more-button")?.focus());
  };
  useEffect(() => {
    if (!projectDrag) return;
    const cancel = event => {
      if (event.key !== "Escape") return;
      event.preventDefault();
      event.stopImmediatePropagation();
      endProjectDrag(projectPointer.current);
    };
    document.addEventListener("keydown", cancel, true);
    return () => document.removeEventListener("keydown", cancel, true);
  }, [Boolean(projectDrag)]);
  const activeFolder = tabs.find((tab) => tab.id === active)?.workspace;
  const activeWorkspace = projectGroups.find(group => group.folders.includes(activeFolder))?.workspace || activeFolder;
  useEffect(() => {
    if (activeWorkspace)
      setCollapsed((previous) => ({ ...previous, [activeWorkspace]: false }));
  }, [active, activeWorkspace]);
  const healthy = networkHealthy(network, ready);
  // Terminals whose project was removed still count toward the host limit and must stay closable.
  const otherTerminals = projectSessionRows(unassignedTerminalTabs(tabs, projects, projectGroups), [], saved, undefined, sessionBaseline.current);
  const submenu = Boolean(plugins?.open || ssh?.expanded);
  const mainSidebar = (
    <aside className="workspace-sidebar" aria-label={tr("项目与终端")} inert={submenu}>
      {/* The same row floating over the page (sidebar-peek.mjs): its button
          then covers the page's own 展开侧栏, in the same place. */}
      <div className="sidebar-top">
        <TopToggle toggle={toggle} />
        <button
          type="button"
          className={`sidebar-brand ${home ? "selected" : ""}`}
          onClick={onHome}
          aria-label={tr("首页")}
          aria-current={home ? "page" : undefined}
          title={tr("首页")}
        >
          <CageLogo className="brand-logo" />
          <ProductName />
        </button>
      </div>
      <nav className="sidebar-navigation" aria-label={tr("主导航")}>
        {ssh && <button className="sidebar-link ssh-navigation" onClick={ssh.open} aria-label={tr("SSH 主机")}><Server size={17} />SSH</button>}
        <div className={`sidebar-browser-row ${!desktopOpen && !home && tabs.some((tab) => tab.id === active && tab.kind !== "terminal") ? "selected" : ""}`}>
          <button
            className="sidebar-link"
            onClick={onBrowser}
            disabled={!canOpenBrowserPage(availability)}
            aria-label={tr("打开浏览器")}
            title={tr("打开浏览器")}
          >
            <Globe2 size={17} />
            {tr("浏览器")}
          </button>
          <button
            className="icon-button sidebar-claude-shortcut"
            onClick={onClaudeWeb}
            disabled={!canUseBrowser(availability)}
            aria-label="claude.ai"
            aria-busy={claudeWebOpening || undefined}
            title={tr("打开 claude.ai")}
          >
            <PressIcon busy={claudeWebOpening} size={18}><img src={claudeLogo} width="18" height="18" alt="" /></PressIcon>
          </button>
        </div>
        {accountDesktops && <AccountBrowserRows
          model={accountDesktops}
          selected={desktopOpen}
          showable={canShowDesktop(availability)}
          disabled={!canDesktopAction(availability)}
        />}
        {accountDesktops ? (
          <DesktopList
            model={accountDesktops}
            disabled={!canDesktopAction(availability)}
            openable={canOpenDesktopPage(availability)}
            showable={canShowDesktop(availability)}
            renamable={canRenameDesktop(availability)}
            selected={desktopOpen}
            defaultRunning={defaultDesktopRunning}
            defaultOpening={defaultDesktopOpening}
            onDefault={onClaudeDesktop}
            onDefaultStop={onDefaultDesktopStop}
            onRename={onDesktopRename}
          />
        ) : (
          <div className={`account-desktop-row ${desktopOpen ? "active" : ""}`}>
            <button
              className="sidebar-link"
              onClick={onClaudeDesktop}
              disabled={!canOpenDesktopPage(availability)}
            >
              <Monitor size={17} />
              Claude Desktop
              <DesktopRowStatus working={defaultDesktopOpening === "opening"} failed={defaultDesktopOpening === "failed"} running={defaultDesktopRunning} />
            </button>
            {defaultDesktopRunning && onDefaultDesktopStop && (
              <div className="terminal-row-actions" role="group" aria-label={tr("{0} 的操作", "Claude Desktop")}>
                <button
                  type="button"
                  className="icon-button"
                  aria-label={tr("关闭应用")}
                  title={tr("关闭应用")}
                  disabled={!canDesktopAction(availability)}
                  onClick={(event) => onDefaultDesktopStop(null, event.currentTarget)}
                >
                  <Power size={14} />
                </button>
              </div>
            )}
          </div>
        )}
        <button className={`sidebar-link ${claudeAccountsOpen ? "selected" : ""}`} onClick={onClaudeAccounts}
          aria-current={claudeAccountsOpen ? "page" : undefined}>
          <UsersRound size={17} />{tr("Claude 账号管理")}
        </button>
        {(plugins || onTailscale) && (
          <>
            <div className="sidebar-nav-divider" aria-hidden="true" />
            {plugins && <HostPluginsNav open={plugins.open} onOpen={plugins.onOpen} />}
            {onTailscale && <button className={`sidebar-link ${tailscaleOpen ? "selected" : ""}`} aria-current={tailscaleOpen ? "page" : undefined} onClick={onTailscale} aria-label={tr("打开 Tailscale")}><Network size={17} />Tailscale</button>}
            {plugins?.pages?.length > 0 && <PluginPagesNav pages={plugins.pages} selected={plugins.pageOpen} floatingOpen={plugins.floatingOpen}
              running={plugins.running} openings={plugins.openings} closing={plugins.closing} onOpen={plugins.onView} onStop={plugins.onStopApp} onData={plugins.onAppData} />}
          </>
        )}
      </nav>
      <div className="sidebar-scroll" ref={scroll}>
        <div className="sidebar-section-heading">
          <span>{tr("项目")}</span>
          <span className="sidebar-section-actions">
            {onProjectRefresh && (
              <button
                className="icon-button"
                onClick={onProjectRefresh}
                aria-label={tr("刷新项目文件")}
                title={tr("刷新项目文件：让环境立即看到在本机上所做的改动")}
                disabled={!canRefreshProjectFiles(availability) || projectRefreshing}
              >
                <RefreshCw size={14} className={projectRefreshing ? "spin" : undefined} />
              </button>
            )}
            {onStopRunningTerminals && (
              <button
                className="icon-button"
                onClick={(event) => setTerminalsMenu(terminalsMenu ? null : event.currentTarget)}
                aria-label={tr("终端")}
                title={tr("终端")}
                aria-haspopup="menu"
                aria-expanded={Boolean(terminalsMenu)}
              >
                <ListChecks size={15} />
              </button>
            )}
            <button
              className="icon-button"
              onClick={() => onOpenProject()}
              aria-label={tr("添加项目")}
              title={tr("添加项目")}
              disabled={!canAddProject(availability)}
            >
              <Plus size={15} />
            </button>
          </span>
        </div>
        {terminalsMenu && <TerminalsMenu anchor={terminalsMenu} tabs={tabs} disabled={!canManageTerminals(availability)}
          autoDismiss={autoDismissHostTerminals} onClose={() => setTerminalsMenu(null)}
          onDismissEnded={onDismissEndedTerminals} onStopRunning={onStopRunningTerminals} onAutoDismiss={onAutoDismissHostTerminals} />}
        {sessionError && (
          <div className="sidebar-session-error">
            <div role="alert">
              <div className="sidebar-session-error-heading">
                <CircleAlert size={16} aria-hidden="true" />
                <strong>{tr("会话列表暂未更新")}</strong>
              </div>
              <p>{sessionError}</p>
            </div>
            <button
              onClick={onSessionRefresh}
              disabled={sessionRefreshing || !canReadSessions(availability)}
              aria-busy={sessionRefreshing || undefined}
            >
              <RefreshCw size={14} aria-hidden="true" />
              {sessionRefreshing ? tr("正在读取…") : tr("重新读取会话")}
            </button>
          </div>
        )}
        {orderedProjects.map((path, index) => {
          const group = projectGroups.find(group => group.workspace === path);
          const folders = group?.folders || [path];
          const project = projectName(path, projectGroups);
          const pinned = pinnedSet.has(path);
          const appearance = projectAppearance(projectAppearances, path);
          const rows = projectSessionRows(tabs.filter(tab => tab.kind === "terminal" && folders.includes(tab.workspace)),
            sessions.filter(session => folders.includes(session.workspace)), saved, saved.sessionOrder?.[path], sessionBaseline.current);
          const rowMetadata = { ...saved };
          for (const row of rows) rowMetadata[row.id] = { ...saved[row.id], pinned: row.sessionPinned };
          const expanded = !collapsed[path];
          const showAllSessions = Boolean(allSessionsShown[path]);
          const visibleRows = previewSessionRows(rows, active, showAllSessions);
          // The project the home page works on. Only the home page shows it:
          // elsewhere the highlight belongs to what the main area shows.
          const current = home && folders.includes(workspace);
          // A collapsed project still marks the terminal on screen.
          const holdsScreen = !expanded && tabs.some(tab => screenTerminals.includes(tab.id) && folders.includes(tab.workspace));
          // So does one whose sessions wait for the user, for the rows it
          // does not show.
          const hiddenMark = strongestAttention(attention, rows.filter(row => !expanded || !visibleRows.includes(row)).map(row => row.id));
          const setExpanded = open => {
            setCollapsed((previous) => ({ ...previous, [path]: !open }));
            if (!open) setAllSessionsShown((previous) => ({ ...previous, [path]: false }));
          };
          return (
            <section
              className="sidebar-project"
              key={path}
              aria-label={tr("项目 {0}", (project))}
              data-sidebar-project={path}
              data-project-pinned={pinned || undefined}
              data-project-color={appearance.color || undefined}
              data-project-icon={appearance.icon || undefined}
              data-drop-position={projectDrag?.drop?.to === path ? projectDrag.drop.after ? "after" : "before" : undefined}
              data-project-dragging={projectDrag?.from === path || undefined}
            >
              <div
                className={`project-heading ${current ? "current-project" : ""}`}
              >
                <button
                  className="project-disclosure"
                  title={folders.join("\n")}
                  aria-expanded={expanded}
                  aria-current={current || undefined}
                  aria-keyshortcuts={projects.length > 1 ? "Alt+ArrowUp Alt+ArrowDown" : undefined}
                  onContextMenu={event => {
                    event.preventDefault();
                    const more = event.currentTarget.parentElement?.querySelector(".project-more-button") || event.currentTarget;
                    openProjectMenu(path, more, { x: event.clientX, y: event.clientY });
                  }}
                  onPointerDown={event => {
                    if (event.button !== 0 || !event.isPrimary) return;
                    suppressProjectClick.current = false;
                    if (projects.length < 2 || reorderedTap(event)) return;
                    projectPointer.current = { path, pointerId: event.pointerId, x: event.clientX, y: event.clientY };
                    event.currentTarget.setPointerCapture(event.pointerId);
                  }}
                  onPointerMove={event => {
                    const current = projectPointer.current;
                    if (!current || current.pointerId !== event.pointerId) return;
                    if (!event.buttons) return endProjectDrag(event);
                    if (!current.moved && Math.hypot(event.clientX - current.x, event.clientY - current.y) < 5) return;
                    current.moved = true;
                    setProjectDrag({ from: path, drop: projectDrop(event, path) });
                  }}
                  onPointerUpCapture={rememberDragRelease}
                  onPointerUp={event => endProjectDrag(event, true)}
                  onPointerCancel={endProjectDrag}
                  onLostPointerCapture={endProjectDrag}
                  onKeyDown={event => {
                    if ((event.key === "F10" && event.shiftKey) || event.key === "ContextMenu") {
                      event.preventDefault();
                      const more = event.currentTarget.parentElement?.querySelector(".project-more-button") || event.currentTarget;
                      openProjectMenu(path, more);
                      return;
                    }
                    if (!event.altKey && (event.key === "ArrowRight" || event.key === "ArrowLeft")) {
                      if ((event.key === "ArrowRight") === expanded) return;
                      event.preventDefault();
                      setExpanded(event.key === "ArrowRight");
                      return;
                    }
                    if (!event.altKey || !["ArrowUp", "ArrowDown"].includes(event.key)) return;
                    event.preventDefault();
                    const after = event.key === "ArrowDown";
                    const target = orderedProjects[index + (after ? 1 : -1)];
                    if (target && pinnedSet.has(target) === pinned) {
                      moveProject(path, target, after);
                      const button = event.currentTarget;
                      requestAnimationFrame(() => button.focus());
                    }
                  }}
                  onClick={event => {
                    if (event.detail && suppressProjectClick.current) {
                      suppressProjectClick.current = false;
                      return;
                    }
                    // Home: another project becomes the one home works on;
                    // the current one opens or closes. Elsewhere a project
                    // only opens or closes.
                    if (home && !current) {
                      onProjectSelect(path);
                      return;
                    }
                    setExpanded(!expanded);
                  }}
                >
                  <ProjectIcon icon={appearance.icon} expanded={expanded} />
                  <span>{project}</span>
                  {holdsScreen && <i className="project-screen-dot" aria-hidden="true" />}
                  <SidebarMark kind={hiddenMark} />
                  {pinned && <Pin size={11} className="project-pin" aria-label={tr("已置顶")} />}
                </button>
                <button
                  className="icon-button"
                  aria-label={tr("在 {0} 新建终端", (project))}
                  title={tr("新建终端")}
                  aria-haspopup="menu"
                  data-terminal-location={path}
                  disabled={!canNewTerminal(availability)}
                  onClick={(event) => {
                    setProjectMenu(null);
                    setCollapsed((previous) => ({
                      ...previous,
                      [path]: false,
                    }));
                    onNewTerminal(path, event.currentTarget);
                  }}
                >
                  <NewTerminalIcon location={path} size={15}><SquareTerminal size={15} /></NewTerminalIcon>
                </button>
                <button
                  type="button"
                  className="icon-button project-more-button"
                  aria-label={tr("{0} 的操作", (project))}
                  title={tr("{0} 的操作", (project))}
                  aria-haspopup="menu"
                  aria-expanded={projectMenu?.path === path}
                  aria-controls={projectMenu?.path === path ? "project-action-menu" : undefined}
                  onClick={(event) => openProjectMenu(path, event.currentTarget)}
                >
                  <MoreHorizontal size={15} />
                </button>
              </div>
              {terminalMenuAt(path)}
              {expanded && folders.length > 1 && <div className="sidebar-project-folders" aria-label={tr("{0} 的文件夹", (project))}>
                {folders.map((folder, index) => <button key={folder} title={folder} disabled={!canOpenEditor(availability)} onClick={() => onEditor(folder)} aria-label={tr("打开文件夹 {0} 的编辑器", (projectName(folder)))}><Folder size={13} /><span>{projectName(folder)}</span>{index === 0 && <small>{tr("默认")}</small>}</button>)}
              </div>}
              <div
                className={`project-children ${expanded ? "expanded" : ""}`}
                inert={!expanded}
              >
                <div>
                  {!!rows.length && (
                    <WorkspaceTabs
                      tabs={visibleRows}
                      saved={rowMetadata}
                      attention={attention}
                      openingSession={openingSession}
                      sessionOpenError={sessionOpenError}
                      onSessionOpenTool={onSessionOpenTool}
                      onSessionAccount={onSessionAccount}
                      active={home || desktopOpen ? "" : active}
                      label={tr("{0} 的终端", (project))}
                      availability={availability}
                      onSelect={(id, ...args) => {
                        const row = rows.find(row => row.id === id);
                        if (row?.historySession) onSessionOpen(row.historySession);
                        else onSelect(id, ...args);
                      }}
                      onClose={(row, anchor) => row.historySession ? onSessionArchive(row.historySession, anchor) : onClose(row, anchor)}
                      onRename={row => row.historySession ? onSessionRename(row.historySession) : onRename(row)}
                      onPin={id => {
                        const row = rows.find(row => row.id === id);
                        if (row?.historySession) onSessionPin(row.historySession);
                        else onPin(id);
                      }}
                      onSidebarReorder={(from, to, after) => {
                        const keys = rows.map(sessionKey);
                        const keyFor = id => {
                          const row = rows.find(row => row.id === id);
                          return row && sessionKey(row);
                        };
                        const order = moveItem(keys, keyFor(from), keyFor(to), after);
                        if (order !== keys) onSessionReorder(path, order);
                      }}
                      splitDrag={splitDrag}
                    />
                  )}
                  {(showAllSessions ? rows.length > SESSION_PREVIEW_LIMIT : rows.length > visibleRows.length) && (
                    <button
                      className="project-session-toggle"
                      aria-expanded={showAllSessions}
                      onClick={() => setAllSessionsShown((previous) => ({
                        ...previous,
                        [path]: !showAllSessions,
                      }))}
                    >
                      {showAllSessions ? tr("收起显示") : tr("展开显示")}
                    </button>
                  )}
                  {!rows.length && !running && (
                    <p className="sidebar-empty">{tr("启动后可新建终端")}</p>
                  )}
                </div>
              </div>
            </section>
          );
        })}
        {!!otherTerminals.length && (
          <section className="sidebar-project sidebar-other-terminals" aria-label={tr("其他终端")}>
            <div className="sidebar-section-heading"><span>{tr("其他终端")}</span></div>
            <WorkspaceTabs
              tabs={otherTerminals}
              saved={saved}
              active={home || desktopOpen ? "" : active}
              label={tr("其他终端")}
              attention={attention}
              availability={availability}
              onSelect={onSelect}
              onClose={onClose}
              onRename={onRename}
              onPin={onPin}
              splitDrag={splitDrag}
            />
          </section>
        )}
        {!projects.length && (
          <p className="sidebar-empty sidebar-empty-projects">{tr("打开本地文件夹开始工作")}</p>
        )}
      </div>
      <div className="sidebar-bottom">
        <div className="sidebar-footer-actions">
          <AccountMenu onSettings={onSettings} onStatus={onAccountStatus}
            environment={{ mode: networkDot(network), label: healthy ? tr("环境运行正常") : ready && network.warning ? tr(network.label) : runtimeLabel }} />
          {updateAction}
        </div>
      </div>
    </aside>
  );
  const activeProjectMenu = projectMenu && projects.includes(projectMenu.path) ? (
    <ProjectActionMenu
      menu={projectMenu}
      project={projectName(projectMenu.path, projectGroups)}
      pinned={pinnedSet.has(projectMenu.path)}
      clientShare={isClientProjectPath(projectMenu.path)}
      availability={availability}
      onClose={() => setProjectMenu(null)}
      onEditor={() => onEditor(projectMenu.path)}
      onPin={onProjectPin ? () => onProjectPin(projectMenu.path) : undefined}
      onRename={onProjectRename ? () => onProjectRename(projectMenu.path) : undefined}
      onAppearance={onProjectAppearance ? () => setAppearanceFor(projectMenu.path) : undefined}
      onEdit={onProjectEdit ? () => onProjectEdit(projectMenu.path) : undefined}
      onRemove={onProjectRemove ? () => onProjectRemove(projectMenu.path) : undefined}
    />
  ) : null;
  return (
    <div className="workspace-sidebar-stack">
      {mainSidebar}
      {activeProjectMenu}
      {appearanceFor && onProjectAppearance && projects.includes(appearanceFor) && createPortal(
        <ProjectAppearanceDialog
          key={appearanceFor}
          path={appearanceFor}
          project={projectName(appearanceFor, projectGroups)}
          saved={projectAppearances}
          onClose={closeAppearance}
          onSave={value => {
            if (onProjectAppearance(appearanceFor, value)) closeAppearance();
          }}
        />,
        document.body,
      )}
      {/* The floating sidebar's button stays where it is over 插件 and SSH's
          list, whose 返回 is beside it there. */}
      {toggle.state !== "docked" && <div className="sidebar-submenu-corner" data-open={submenu} inert={!submenu}><TopToggle toggle={toggle} /></div>}
      {plugins && <HostPluginsSidebar visible={plugins.open} model={plugins.model} page={plugins.page} onPage={plugins.onPage}
        onBack={plugins.onBack} />}
      {ssh && <div ref={ssh.setSlot} className="sidebar-submenu-slot" />}
    </div>
  );
}
