import { StartupStage } from "./startup-splash.jsx";
import { TerminalSplitView } from "./terminal-split-view";
import { rememberDragRelease, reorderedTap } from "./reordered-tap.mjs";
import { adjacentTerminal, containsPane, removeTerminalPanes, replaceTerminals, resizeTerminalSplit, splitTerminal, treePanes } from "./terminal-splits.mjs";
import { remainingTerminals, succeedLayout, terminalSuccessors, withTerminal } from "./terminal-succession.mjs";
import { canPlaceTerminalSplit, terminalLayoutScope } from "./workspace-layout-state.mjs";
import { savedLayoutTab, useWorkspaceLayout } from "./workspace-layout.js";
import { isMac, shortcut } from "./platform.mjs";
import { resolveWorkbenchShortcut } from "./workbench-shortcuts.mjs";
import {
  DEFAULT_SIDEBAR_WIDTH,
  MIN_SIDEBAR_WIDTH,
  SIDEBAR_WIDTH_STEP,
  clampSidebarWidth,
  maxSidebarWidth,
  nextSidebarWidth,
} from "./sidebar-width.mjs";
import { CageLogo } from "./cage-logo.jsx";
import { homeMood } from "./crab-motion.mjs";
import { HolidayScene } from "./holiday-scene.jsx";
import { HomeGreeting, HomeProgress, RecentSessions, recentLift, recentRows, useEnvironmentInstalled, useRecentSessionPrefs } from "./home-greeting.jsx";
import { StepCount, StepEdge, StepTook, openJobDetails } from "./job-steps.jsx";
import { aboutJob } from "./job-steps.mjs";
import { installingDisplay } from "./home-progress.mjs";
import React, { useCallback, useContext, useEffect, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import {
  FolderOpen,
  Globe2,
  LoaderCircle,
  Power,
  RefreshCw,
  Shield,
  TerminalSquare,
  X,
} from "lucide-react";
import { useWorkbenchReady } from "./use-workbench-ready";
import {
  resolveDesktopEditTarget,
  resolveTextTransferTarget,
  supersedeDialog,
} from "./workbench-dialog-state.mjs";
import { api, followConnection, normalizeURL, native, nativeAvailable } from "./api";
import { clientKeyboard, clientStorageKey, getClientContext, isRemoteClient, runtimeURL, runtimeSocketURL } from "./client-context.mjs";
import { clipboardMemory, shareClipboard } from "./shared-clipboard.mjs";
import { copiedByHand } from "./guest-hand.mjs";
import { ProductName } from "./product-name.jsx";
import { RemoteView, TerminalView, Modal, terminalAccountRequest } from "./views";
import { usePasswordVault } from "./password-vault";
import { SettingsPanel } from "./settings";
import { useUnseenFailure } from "./settings-apply.mjs";
import { SetupProgress } from "./setup-progress";
import { GuestSystemPicker, readGuestChoice, validGuestChoice } from "./guest-system-picker";
import { restartDialog } from "./restart-pending.mjs";
import { createRefreshReporter } from "./display-refresh.mjs";
import { hostRefresh, watchHostRefresh } from "./host-refresh.mjs";
import { AppearanceProvider } from "./appearance";
import { EnvironmentShield } from "./environment-shield";
import { closeMenus } from "./menu-placement.mjs";
import { modalOpen } from "./modal";
import { typingIn } from "./typing-focus.js";
import { barNetwork, environmentState, trayNetwork } from "./tray-state.mjs";
import { useTrayState } from "./tray-page";
import { TailscalePanel } from "./tailscale";
import { HostPluginsPanel, pluginPages, pluginPageTitle, useHostPlugins } from "./host-plugins";
import { HostApprovalOverlay } from "./host-approval-modal";
import { hostModeActive, hostModeAlways } from "./host-grants.mjs";
import { PluginView, FloatingPluginView } from "./plugin-view";
import { PluginDesktopApp } from "./plugin-desktop-app";
import { AppPage, AppPageHeader } from "./app-page-header.jsx";
import { appConfirm, appSupported, desktopAppPath } from "./plugin-desktop-app-state.mjs";
import { AppDataMenu } from "./app-data-menu";
import { useDesktopAppsRunning } from "./desktop-apps-running.js";
import { WorkspaceSidebar } from "./workspace-sidebar";
import { useCLISessions, desktopSessionRequest, sessionsChanged } from "./cli-sessions";
import { SessionAccount } from "./session-account";
import { TerminalMenu } from "./terminal-menu";
import { HostListInSidebar } from "./remote-hosts";
import { TERMINAL_LIMIT, archiveLeavesRunning, endedTerminalTargets, liveTerminalCount, runningTerminalTargets, terminalResultMatches } from "./session-order.mjs";
import { InitializationGate } from "./initialization";
import { EnvironmentStorage } from "./environment-storage";
import { ProjectRecovery } from "./project-recovery";
import { DesktopPanes, useAccountDesktops } from "./account-desktops";
import {
  CLAUDE_DESKTOP_UPDATE_CONFIRM,
  claudeDesktopUpdateEventAction,
  desktopAlone,
  desktopDialogTitles,
  desktopLabel,
  fallbackDesktopInstance,
  workbenchAudioEnabled,
  workbenchClipboardEnabled,
} from "./account-desktop-state.mjs";
import { ClaudeDesktop } from "./claude-desktop";
import { ClaudeAccountsPanel, accountRouteDialog, useClaudeAccounts } from "./claude-accounts";
import { startLoginOnRoute } from "./account-exit.mjs";
import { AccountProvider, AccountGate, useAccount } from "./account";
import { useAccountLocked } from "./account-lock.js";
import { PageLayer } from "./page-layer.js";
import { BrowserHeader, BrowserTabRail, TerminalHeader, ExpandSidebar, ExpandPane, LeavePane } from "./pane-headers";
import { LoginReturn } from "./login-return";
import { useDownloadNotifications, useDesktopFiles } from "./browser-downloads";
import { BrowserUploads } from "./browser-uploads";
import { BrowserSettingsPage } from "./browser-settings";
import { AudioControls, MicrophoneIndicator, useAudioInput, useAudioOutput } from "./audio";
import { EnvironmentClock } from "./environment-clock";
import { ProjectDialog } from "./project-dialog";
import {
  readLocal,
  orderedTabs,
  unplacedOpened,
  splitTab,
  paneDropSide,
  halfDropSide,
  projectName,
  projectGroups,
  orderedProjects,
  togglePinnedProject,
  readProjectAppearances,
  persistProjectAppearance,
  tabName,
  sameState,
  liveBrowserSnapshot,
  precedesTabChoice,
  TAB_CHOICE_SETTLE,
  mergeTabs,
  mergeBrowserTabs,
  shouldShowBrowserError,
} from "./workspace-state.mjs";
import { SafetyPanel } from "./safety";
import { FoldedText, SafetyChecklistButton, SafetyChecklistContext, SafetyMessage, withoutRepeatedLead } from "./safety-message";
import { automaticRecheck, networkDot, networkHealthy, networkState, isGuestLocalURL, outageReason, outageRecheck, recheckLine, recheckResult, welcomeNotice, welcomeStatus } from "./safety-state.mjs";
import { checkedNetwork, promptPage } from "./network-pause.mjs";
import { useNetworkResume, usePausedTime } from "./network-resume.js";
import { HomePaused, PausedPrompt } from "./paused-network";
import { STARTING_JOBS, environmentVeil, VEIL_TITLES, veilDetail, vmEndReason } from "./environment-veil.mjs";
import { useEnvironmentTrouble } from "./environment-trouble.mjs";
import { desktopPageJob, pageJob, sharedLockJob } from "./desktop-install-job.mjs";
import {
  canCheckNetwork, canNewTerminal, canOpenProject, canOpenSession, canRecoverBrowser, canRestartNow, canSaveName, canStart,
  canStop, canSwitchSessionAccount, canTestLatency, canUseBrowser, homeAction, startRoute, tabActions,
} from "./action-availability.mjs";
import { EnvironmentVeil, Veil } from "./environment-veil.jsx";
import { ANSWER_WITHIN, RETRY_AFTER, SILENT_AFTER, unreachable, workbenchConnection } from "./workbench-connection.mjs";
import { WorkbenchLost } from "./workbench-lost.jsx";
import { reportDiagnostic } from "./diagnostics.mjs";
import { needsProxySetup } from "./onboarding-state.mjs";
import { statusExitLines } from "./status-exit.mjs";
import { StatusActivity, StatusBarHost, operationLogOpen } from "./status-activity";
import { Notice, useNotices } from "./notice.jsx";
import { FailureCard } from "./failure-card";
import { catalogWindow } from "./desktop-opening.mjs";
import { isBrowserFailure } from "./window-failure.mjs";
import { desktopOpening } from "./app-page-failure.mjs";
import { closedFailure, useClosedFailures } from "./closed-failures.js";
import { desktopInstallConfirm } from "./desktop-install-confirm.mjs";
import { TOOL_CANCELED, desktopFlow, autoInterface, enableClientHelloSplit, enableInstallTLS12, openSettingsSection, reapplyNode, recheckNetwork, refreshSource, restoreFerry, updateEnvironmentTools, waitForJob } from "./failure-flows.mjs";
import { accountName, accountRedactor, dialogBody, dialogTitle, renameUnderMask, setPrivacyMasked, usePrivacyMask } from "./privacy-mask.mjs";
import { NetworkLatency, useLatencySampler } from "./network-latency";
import { NetworkSpeed, useSpeedSampler } from "./network-speed";
import { GpuAccelerationButton, HostModeButton, NetworkChip, PrivacyMaskButton, RestartButton, StatusBarMenu, statusMenuX, useFold, useStatusItems } from "./status-bar";
import { isWindowFocused, useWindowVisibility } from "./window-visibility";
import {
  createNotificationDeduplicator,
  defaultNotificationPreferences,
  dispatchDesktopNotification,
  normalizeNotificationPreferences,
} from "./notifications.mjs";
import { AppUpdateButton, AppUpdateDialog, useAppUpdates } from "./app-updates";
import "./appearance.css";
import "./motion.css";
import { installDetailsMotion } from "./details-motion.mjs";
import { installPickedMotion } from "./picked-motion.mjs";
import { useGuideReturn } from "./host-permissions.mjs";
import "./sidebar-peek.css";
import { useSidebarPeek } from "./sidebar-peek.mjs";
import { SidebarCorner } from "./sidebar-corner";
import { keepAttention, markAttention, strongestAttention } from "./session-attention.mjs";
import { stopAndExit } from "./quit";
import { oneRead } from "./one-read.mjs";
import { atMost, SILENCE_MS } from "./press-once.mjs";
import { stepFailure } from "./error-message.mjs";
import { usePress } from "./use-press.js";
import { NewTerminalAt, NewTerminalIcon, PressIcon } from "./press-icon.jsx";
import { useTranslation } from "./interface-language.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";

// What the web view of macOS does not move by itself; nothing on Windows.
installDetailsMotion();
installPickedMotion();

function readStoredProjectAppearances(key) {
  try { return readProjectAppearances(key); }
  catch { return {}; }
}

// The header of the browser's page id, with its address bar (pane-headers.jsx).
const browserHeaderOf = (id) => [...document.querySelectorAll("[data-browser-tab]")].find((node) => node.dataset.browserTab === id);

// What a dialog's list of checks has ticked: each check's default until
// changed, and one whose required check is not ticked counts as not ticked.
function dialogTicks(dialog) {
  const ticks = {};
  for (const item of dialog.checks || []) ticks[item.key] = Boolean(dialog.ticks?.[item.key] ?? item.checked);
  for (const item of dialog.checks || []) if (item.requires && !ticks[item.requires]) ticks[item.key] = false;
  return ticks;
}

// For a field shown with an old name: selected as it comes up. Not select(),
// which takes the focus before the dialog has noted where it came from.
const selectOldName = (node) => node?.setSelectionRange(0, node.value.length);

function App() {
  const tr = useTranslation();
  const { account } = useAccount();
  const [, refreshClientPreferences] = useState(0);
  useEffect(() => {
    const refresh = () => refreshClientPreferences((value) => value + 1);
    window.addEventListener("cage-client-preferences", refresh);
    return () => window.removeEventListener("cage-client-preferences", refresh);
  }, []);
  useEffect(() => {
    const timers = new WeakMap();
    const onScroll = (event) => {
      const target = event.target === document ? document.documentElement : event.target;
      if (!(target instanceof Element)) return;
      target.dataset.scrolling = "true";
      const prev = timers.get(target);
      if (prev) clearTimeout(prev);
      timers.set(target, setTimeout(() => {
        delete target.dataset.scrolling;
        timers.delete(target);
      }, 800));
    };
    document.addEventListener("scroll", onScroll, { capture: true, passive: true });
    return () => document.removeEventListener("scroll", onScroll, { capture: true });
  }, []);
  const claudeProfiles = useClaudeAccounts();
  const [managementPage, setManagementPage] = useState("");
  const [pluginPage, setPluginPage] = useState(null);
  const [pluginSidebar, setPluginSidebar] = useState(false);
  // pluginView is the plugin page open in the workspace: "<plugin>/<view id>".
  const [pluginView, setPluginView] = useState("");
  // floatingPluginViews holds open floating plugin view keys in z-order (last is topmost).
  const [floatingPluginViews, setFloatingPluginViews] = useState([]);
  const [tailnetLogin, setTailnetLogin] = useState(null);
  const [desktopOpen, setDesktopOpen] = useState(false);
  const [defaultDesktopRunning, setDefaultDesktopRunning] = useState(false);
  const [defaultDesktopSignal, setDefaultDesktopSignal] = useState(0);
  const [defaultDesktopClosing, setDefaultDesktopClosing] = useState(false);
  // Whether the header of the Desktop page and of a plugin application's page
  // is away (app-page-header.jsx): 展开侧栏 is then in the page's corner.
  const [desktopHeaderAway, setDesktopHeaderAway] = useState(false);
  const [appHeaderAway, setAppHeaderAway] = useState(false);
  // Each click that asks for the default Desktop (claude-desktop.jsx openSignal).
  const [defaultDesktopAsked, setDefaultDesktopAsked] = useState(0);
  const [terminalChoice, setTerminalChoice] = useState(null);
  const [openingSession, setOpeningSession] = useState("");
  const [sessionAccount, setSessionAccount] = useState(null);
  const [sessionOpenError, setSessionOpenError] = useState(null);
  // The sessions being opened, by their id (openSessionTerminal).
  const sessionOpenings = useRef(new Map());
  useEffect(() => () => {
    const requests = [...sessionOpenings.current.values()];
    sessionOpenings.current.clear();
    for (const request of requests) request.controller.abort();
  }, []);
  const terminalTrigger = useRef(null);
  const appUpdates = useAppUpdates();
  const [recoveringEditor, setRecoveringEditor] = useState(false);
  const windowVisible = useWindowVisibility();
  const privacyMask = usePrivacyMask();
  const windowVisibleRef = useRef(windowVisible);
  windowVisibleRef.current = windowVisible;
  const [serverStatus, setStatus] = useState(null),
    [settings, setSettings] = useState(null),
    [proxy, setProxy] = useState(null),
    [tabs, setTabs] = useState([]),
    [terminalTabsScope, setTerminalTabsScope] = useState(""),
    [browser, setBrowser] = useState({ tabs: [] }),
    [browserSettingsRevision, setBrowserSettingsRevision] = useState(0),
    [settingsOpen, setSettingsOpen] = useState(false),
    [guestSystem, setGuestSystem] = useState(undefined),
    [startRequest, setStartRequest] = useState(null),
    [settingsSection, setSettingsSection] = useState("keyboard"),
    [settingsRequest, setSettingsRequest] = useState(0),
    [home, setHome] = useState(true),
    [sidebarCollapsed, setSidebarCollapsed] = useState(
      readLocal(clientStorageKey("cage-sidebar-collapsed"), false),
    ),
    [sidebarWidth, setSidebarWidth] = useState(() =>
      clampSidebarWidth(
        readLocal(clientStorageKey("cage-sidebar-width"), DEFAULT_SIDEBAR_WIDTH),
        0,
      ),
    ),
    [sidebarResizing, setSidebarResizing] = useState(false),
    sidebarDrag = useRef(null),
    [browserTabLayout, setBrowserTabLayout] = useState(
      readLocal(clientStorageKey("cage-browser-tab-layout"), "horizontal"),
    ),
    [selectedProject, setSelectedProject] = useState(""),
    [savedProjectOrder, setSavedProjectOrder] = useState(() =>
      readLocal(clientStorageKey("cage-sidebar-project-order"), {})),
    [savedProjectPins, setSavedProjectPins] = useState(() =>
      readLocal(clientStorageKey("cage-sidebar-project-pins"), {})),
    [savedProjectAppearance, setSavedProjectAppearance] = useState(() =>
      readStoredProjectAppearances(clientStorageKey("cage-sidebar-project-appearance"))),
    [savedTabs, setSavedTabs] = useState(readLocal(clientStorageKey("cage-tab-layout"), {})),
    [privateTabMetadata, setPrivateTabMetadata] = useState({}),
    [projectDialog, setProjectDialog] = useState(null),
    [rename, setRename] = useState(null),
    [projectRefreshing, setProjectRefreshing] = useState(false),
    [fatal, setFatal] = useState(""),
    [connectionError, setConnectionError] = useState(""),
    [browserError, setBrowserError] = useState(""),
    [dialog, setDialog] = useState(null),
    // The question before quitting is apart from dialog and above every other
    // dialog. Those keep waiting for their answers, and one that cannot close
    // does not keep Cage from quitting.
    [quitDialog, setQuitDialog] = useState(null),
    [transfer, setTransfer] = useState(null),
    [safetyOpen, setSafetyOpen] = useState(false),
    // An address asked for while the network was paused: { id: its page, url,
    // anchor: the address bar the prompt floats under, null while it waits for
    // the environment to come back, known: the browser's pages }.
    [pausedPrompt, setPausedPrompt] = useState(null),
    // The repairs of its failure card that have not ended.
    [promptRepairs, setPromptRepairs] = useState(0),
    // The browser's pages were read since the environment is ready.
    [pagesRead, setPagesRead] = useState(false),
    [quitting, setQuitting] = useState(null);
  // The account whose settings Claude 账号管理 opens (账号出口 on a failure).
  const [accountSettings, setAccountSettings] = useState("");
  const clearAccountSettings = useCallback(() => setAccountSettings(""), []);
  // The mask closes an open Desktop rename box (renameUnderMask).
  useEffect(() => { setRename((current) => renameUnderMask(current, privacyMask)); }, [privacyMask]);
  const shownRename = renameUnderMask(rename, privacyMask);
  const { card: notice, turn: noticeTurn, spoken, notify: setToast, leave: leaveNotice, close: closeNotice } = useNotices();
  const toast = spoken.text, toastCount = spoken.count;
  // The state keeps the chosen width. A narrow window only limits
  // what is shown, so the choice comes back when the window grows again.
  const [viewportWidth, setViewportWidth] = useState(() => window.innerWidth);
  useEffect(() => {
    const onResize = () => setViewportWidth(window.innerWidth);
    window.addEventListener("resize", onResize);
    return () => window.removeEventListener("resize", onResize);
  }, []);
  const appearanceStorageKey = clientStorageKey("cage-sidebar-project-appearance");
  useEffect(() => {
    const sync = (event) => {
      if (event && event.key !== null && event.key !== appearanceStorageKey && !event.key.startsWith(appearanceStorageKey + "/")) return;
      setSavedProjectAppearance(readStoredProjectAppearances(appearanceStorageKey));
    };
    window.addEventListener("storage", sync);
    return () => window.removeEventListener("storage", sync);
  }, [appearanceStorageKey]);
  const shownSidebarWidth = clampSidebarWidth(sidebarWidth, viewportWidth);
  // Keep feedback continuous until polling observes the accepted start job.
  const clientStatus = serverStatus && { ...serverStatus, keyboard: clientKeyboard(serverStatus.keyboard) };
  const status = clientStatus && startRequest
    ? { ...clientStatus, job: { running: true, kind: "start", message: "正在启动环境…" } }
    : clientStatus;
  // What became of opening the default Desktop, for its row in the sidebar.
  const defaultDesktopOpening = desktopOpening(status?.job, closedFailure(useClosedFailures(), "default").job);
  const layoutScope = terminalLayoutScope(status, clientStorageKey("cage-terminal-splits"));
  const layoutScopeRef = useRef(layoutScope);
  layoutScopeRef.current = layoutScope;
  const terminalTabsScopeRef = useRef(terminalTabsScope);
  terminalTabsScopeRef.current = terminalTabsScope;
  const terminalListRevision = useRef(0);
  // Browser tabs whose close was sent: gone from the tab bar at once, and not
  // brought back by browser state until the close has answered and a state
  // without them has arrived (or 10 s after the answer): a state sent before
  // the close took effect can arrive later than its answer. The state without
  // the tab usually comes first (the target's destruction is quicker than the
  // HTTP answer); the entry records it as gone and ends with the answer.
  const closingTabs = useRef(new Map());
  const closingHidden = (id) => { const closing = closingTabs.current.get(id); return Boolean(closing && !closing.keep); };
  const layoutTabsRef = useRef(tabs);
  layoutTabsRef.current = tabs;
  const { layout, active, setLayout, setActive, layoutRef, activeRef, terminalGroups, setTerminalGroups,
    terminalGroupsRef, rememberActive, canEditTerminalLayout, layoutStorageError } = useWorkspaceLayout({
    tabs, scope: layoutScope, tabsScope: terminalTabsScope, ready: status?.ready,
  });
  useEffect(() => {
    if (layoutStorageError) setToast(tr("保存分屏布局失败，原因是界面的本地存储无法写入。解决建议：重新打开 Cage lite。"), "error");
  }, [layoutStorageError, tr]);

  const workspaceBox = useRef(null);
  const [dropTarget, setDropTarget] = useState(null);
  const [dropZone, setDropZone] = useState(false);
  // The hint stays mounted: it fades in where it first shows, glides from
  // one place to the next, and fades out where it was.
  const lastDrop = useRef(null);
  const dropWasShown = useRef(false);
  const dropGlides = Boolean(dropTarget) && dropWasShown.current;
  if (dropTarget) lastDrop.current = dropTarget;
  useEffect(() => { dropWasShown.current = Boolean(dropTarget); });
  const terminalControls = useRef(new Map());
  const remote = useRef(),
    lastBrowserTab = useRef(""),
    readyRef = useRef(false),
    browserIds = useRef(new Set()),
    initialized = useRef(false),
    browserStreamReady = useRef(false),
    browserRecheck = useRef(false),
    browserSnapshot = useRef({ tabs: [] }),
    // The page chosen last here, until a browser state names it: states sent
    // before that still name the page shown earlier (precedesTabChoice).
    tabChoice = useRef(null),
    refreshStatus = useRef(null),
    connection = useRef(null),
    lastJob = useRef(""),
    quitAfterStop = useRef(null);
  readyRef.current = Boolean(status?.ready);
  // Locked, the workbench stays beneath the lock's veil (account.jsx): it
  // reads nothing and holds no connection until unlocked.
  const locked = useAccountLocked();
  // A new recovery key covers the page as the lock does, over a workbench
  // that goes on.
  const { covered } = useContext(PageLayer);
  const lockedRef = useRef(locked);
  lockedRef.current = locked;
  const liveReady = Boolean(status?.ready) && !locked;
  const storageRecovery = status?.storage_recovery?.required;
  const current = tabs.find((t) => t.id === active),
    terminal = !desktopOpen && current?.kind === "terminal",
    busy = Boolean(status?.job?.running);
  // busy: a job holds the backend's one slot. Whether an action is offered
  // is its rule in action-availability.mjs (availability, below), which also
  // knows what a Claude Desktop install lets run (op_shared.go; cage-6d
  // 12-12). environmentBusy: busy, except for a Claude Desktop install,
  // update or opening, whose progress the Desktop page alone shows
  // (desktop-install-job.mjs): the progress line, the veil's step
  // and the home page's 正在处理 follow it.
  const installRunning = sharedLockJob(status?.job);
  const desktopPageBusy = busy && desktopPageJob(status.job);
  // A plugin desktop application's job is its page's in the same way.
  const environmentBusy = busy && !pageJob(status.job);
  // The browser and Claude Desktop pages keep their place while the
  // environment stops, starts or checks the network: a veil names that state
  // instead of a jump to the home page (environment-veil.mjs, 10a). The
  // browser page holds on while it has no tab to show: the page that was on
  // screen, or the one the sidebar opened, until the user goes elsewhere.
  const veilNetwork = connectionError ? { mode: "unknown" } : networkState(status);
  const browserVeil = environmentVeil(status, veilNetwork, { browser: true, disconnected: Boolean(connectionError) });
  // Why the environment is not there, as one card for the home, browser and
  // Desktop pages; put away on one of them, it stays away on all.
  const { trouble, away: troubleAway } = useEnvironmentTrouble({ status, job: status?.job, connection: getClientContext().connection_id, tr });
  const desktopVeil = environmentVeil(status, veilNetwork, { disconnected: Boolean(connectionError), failed: Boolean(trouble) });
  const browserPageRef = useRef(false);
  const browserPage = Boolean(browserVeil) && !storageRecovery && !home && !desktopOpen &&
    browserPageRef.current && current?.kind !== "terminal";
  const showHome = storageRecovery || !desktopOpen && !browserPage && (home || !status?.vm_running || !current);
  // An environment that went away leaves home in front for good, not over the
  // terminal that ended with it: the start that brings it back ends there.
  const leftForHome = Boolean(status && !status.vm_running && showHome && !home);
  useEffect(() => { if (leftForHome) setHome(true); }, [leftForHome]);
  const setupProgress = status?.job?.setup_progress && !pageJob(status.job) && (busy || status.job.error);
  // A failed Claude Desktop install, update or opening is the Desktop page's
  // own: it shows there (claude-desktop.jsx), and home stays quiet. So is a
  // plugin desktop application's, on its page (plugin-desktop-app.jsx), and a
  // numbered Desktop's and an account browser's, on theirs. An install or
  // update also has 失败 in the status bar and the red dot on 操作日志; a
  // window that did not open has its mark on its row (openingJob).
  // A step of an apply that failed after settings was left shows as a failed
  // job does, until a later job (settings-apply.mjs).
  const unseenFailure = useUnseenFailure(status);
  const endedJob = unseenFailure && !busy ? unseenFailure : status?.job;
  const desktopJobFailed = Boolean(endedJob?.error && !endedJob.running && !endedJob.canceled && pageJob(endedJob));
  const failureCard = !storageRecovery && !setupProgress && Boolean(endedJob?.error) && !desktopJobFailed && endedJob.id !== troubleAway && !trouble?.ended && !outageRecheck(status, endedJob);
  const cliSessions = useCLISessions(Boolean(status && !busy && !storageRecovery), windowVisible);
  useEffect(() => {
    if (storageRecovery) {
      setDesktopOpen(false);
      setHome(true);
      setStartRequest(null);
    }
  }, [storageRecovery]);
  const other = tabs.find(tab => tab.id === layout.other);
  const split = Boolean(other && current && !showHome && !desktopOpen);
  const panes = !split ? [current].filter(Boolean)
    : layout.side === "left" ? [current, other] : [other, current];
  const visibleTerminalTree = !split && terminal && !showHome
    ? terminalGroups.find(tree => containsPane(tree, active)) : null;
  // Terminals the main area shows; the sidebar marks a collapsed project
  // holding one of them.
  const screenTerminals = showHome || desktopOpen || managementPage ? []
    : visibleTerminalTree ? treePanes(visibleTerminalTree)
      : panes.filter(tab => tab.kind === "terminal").map(tab => tab.id);
  const webPanes = panes.filter(tab => tab.kind !== "terminal");
  const passwordVault = usePasswordVault(liveReady, browser.active);
  const dualBrowser = split && webPanes.length === 2;
  const leftId = dualBrowser ? panes[0].id : "";
  const rightId = dualBrowser ? panes[1].id : "";
  const nativeSplit = browser.split;
  const splitReady = dualBrowser
    ? nativeSplit?.left === leftId && nativeSplit?.right === rightId
    : !nativeSplit;
  const liveBrowser = webPanes.find(tab => tab.id === browser.active) || webPanes[0];
  const liveBrowserVisible = !managementPage && !desktopOpen && !showHome && status?.ready &&
    liveBrowser && splitReady && (!split || browser.active === liveBrowser.id);
  const viewBeforeBrowser = useRef(null);
  const browserDismissed = useRef(false);
  const browserVisible = !desktopOpen && !showHome && webPanes.length > 0;
  const browserWasVisible = useRef(false);
  useEffect(() => {
    // Preserve the return destination until the last tab's removal is handled,
    // including removals received through events or fallback polling.
    if (browserWasVisible.current && !tabs.some(tab => tab.kind !== "terminal") && !browserVeil) closeBrowser();
    else if (!browserVisible) viewBeforeBrowser.current = {
      layout, home: showHome, desktopOpen, selectedProject,
    };
    browserWasVisible.current = browserVisible;
  }, [browserVisible, layout, showHome, desktopOpen, selectedProject, tabs, browserVeil]);
  useEffect(() => { browserPageRef.current = browserVisible || browserPage; });
  const closeBrowser = () => {
    const previous = viewBeforeBrowser.current;
    browserDismissed.current = true;
    setBrowserError("");
    const available = id => tabs.some(tab => tab.id === id);
    const restored = previous?.layout;
    const id = [restored?.active, restored?.other].find(available);
    setLayout(id ? { ...restored, active: id,
      other: restored.other !== id && available(restored.other) ? restored.other : undefined,
    } : { active });
    setHome(Boolean(previous?.home || !previous?.desktopOpen && !id));
    setDesktopOpen(Boolean(previous?.desktopOpen));
    if (previous?.selectedProject) setSelectedProject(previous.selectedProject);
  };
  const splitQueue = useRef(Promise.resolve());
  const requestedSplit = useRef(false);
  const nativeSplitRef = useRef(null);
  nativeSplitRef.current = nativeSplit;
  useEffect(() => {
    if (!status?.ready) { requestedSplit.current = false; return; }
    if (!leftId && !requestedSplit.current && !nativeSplitRef.current) return;
    requestedSplit.current = Boolean(leftId);
    let cancelled = false;
    const apply = async () => {
      if (cancelled) return;
      const id = activeRef.current;
      try {
        const result = await api("/browser/split", { left: leftId, right: rightId,
          id: leftId ? (id === rightId ? rightId : leftId) : id });
        if (!cancelled) setBrowser(previous => ({ ...previous, split: result.split }));
      } catch {
        if (!cancelled) {
          setToast(tabs.some(tab => [leftId, rightId].includes(tab.id) && tab.incognito)
            ? "无痕标签可与终端分屏；两个网页分屏目前仅支持普通标签。"
            : "无法调整浏览器分屏。请确认环境组件已更新，两个网页属于同一浏览器配置，且环境里的 Chromium 为 155 或更高版本。", "error");
          setLayout(previous => ({ active: previous.active }));
        }
      }
    };
    splitQueue.current = splitQueue.current.then(apply);
    return () => { cancelled = true; };
  }, [leftId, rightId, status?.ready, Boolean(!leftId && nativeSplit)]);
  useEffect(() => {
    if (!layout.other) return;
    if (!status?.vm_running || !other || !current) {
      const survivor = current || other;
      setLayout({ active: survivor?.id || "" });
      if (!current && survivor && survivor.kind !== "terminal" && status?.ready) {
        api("/browser/activate", { id: survivor.id }).catch(error => setToast(error.message, "error"));
      }
    }
  }, [layout, other, current, status?.vm_running, status?.ready]);
  const paneSide = id => !split ? "" : id === active ? layout.side :
    layout.side === "left" ? "right" : "left";
  const running = Boolean(status?.vm_running);
  // The browser that does not answer: the browser area's veil names it, the
  // way the environment's own states are named there.
  const browserLost = shouldShowBrowserError({ browserError, browserVisible, managementPage, running, connectionError });
  // QEMU outlived its host agent: not running, but only a stop ends it (#508).
  const orphaned = !running && Boolean(status?.vm_orphaned);
  const currentClient = getClientContext();
  const remotePluginsSupported = isRemoteClient() && Boolean(currentClient.connection?.manifest?.capabilities?.remote_plugins);
  const pluginsAvailable = Boolean(status?.local_vm_storage) || remotePluginsSupported;
  // The plugin list stays current, slowly, so plugin pages can sit in the main sidebar.
  const hostPlugins = useHostPlugins(pluginsAvailable && (pluginSidebar || managementPage === "plugins" ? true : "light"));
  const pages = pluginPages(hostPlugins).filter(page => page.kind !== "desktop-app" || appSupported(status));
  const openPage = pages.find(page => page.key === pluginView);
  // A plugin desktop application's page is open (plugin-desktop-app.jsx).
  const appPageOpen = managementPage === "plugin-view" && openPage?.kind === "desktop-app";
  // Which applications run, for their entries' ● and 关闭 in the sidebar.
  const appsRunning = useDesktopAppsRunning(pages.filter(page => page.kind === "desktop-app").map(page => `${page.plugin}/${page.app.id}`),
    Boolean(status?.vm_running && status?.ready));
  // The application page the browser stepped in front of: a page the
  // application opened (its sign-in) shows the browser, and the
  // application taking the sign-in link back shows its page again.
  const appPageShown = useRef("");
  appPageShown.current = appPageOpen ? pluginView : "";
  const appBeforeBrowser = useRef("");
  const floatingPages = floatingPluginViews
    .map(key => pages.find(page => page.key === key && page.floating))
    .filter(Boolean);
  const clientConnectionId = currentClient.connection_id || "local";
  useEffect(() => {
    setFloatingPluginViews([]);
  }, [clientConnectionId]);
  const openPluginView = (page) => {
    if (page.floating) {
      setFloatingPluginViews(current =>
        current.includes(page.key)
          ? current.filter(key => key !== page.key)
          : [...current, page.key],
      );
      if (window.matchMedia("(max-width: 520px)").matches) setSidebarCollapsed(true);
      return;
    }
    setPluginView(page.key); setManagementPage("plugin-view");
    if (window.matchMedia("(max-width: 520px)").matches) setSidebarCollapsed(true);
  };
  const focusFloatingPluginView = (key) => {
    setFloatingPluginViews(current => {
      if (current.at(-1) === key || !current.includes(key)) return current;
      return [...current.filter(item => item !== key), key];
    });
  };
  const closeFloatingPluginView = (key) => {
    setFloatingPluginViews(current => current.filter(item => item !== key));
  };
  // Plugin pages belong to the plugin sidebar: they open from it and close
  // with it. Opening the sidebar alone leaves the workspace as it was.
  const openPluginPage = (page) => {
    if (!page) {
      setPluginPage(null);
      setManagementPage((current) => current === "plugins" ? "" : current);
      return;
    }
    setPluginPage(page); setManagementPage("plugins");
    if (window.matchMedia("(max-width: 520px)").matches) setSidebarCollapsed(true);
  };
  const cameBack = useRef(false);
  useGuideReturn(pluginsAvailable, (name) => { cameBack.current = true; setPluginSidebar(true); openPluginPage({ kind: "plugin", name }); });
  // Host mode lets Claude act on the computer: while it is in effect, the
  // status bar says so and opens its page.
  const hostModeOn = hostModeActive(hostPlugins.view);
  // Allowed for good, nobody is asked: the status bar says that too.
  const hostModeUnasked = hostModeOn && hostModeAlways(hostPlugins.view);
  const openHostMode = () => {
    setSettingsOpen(false);
    setSafetyOpen(false);
    if (sidebarCollapsed) persist("cage-sidebar-collapsed", false, setSidebarCollapsed);
    setPluginSidebar(true);
    openPluginPage({ kind: "plugin", name: "commands" });
  };
  const leavePlugins = () => {
    openPluginPage(null);
    setPluginSidebar(false);
    // Not from the terminal it went back to (useTypingBack).
    requestAnimationFrame(() => { if (!typingIn()) document.querySelector(".host-plugins-entry")?.focus(); });
  };
  const mixedBrowserId = split && !dualBrowser ? webPanes[0]?.id : null;
  useEffect(() => {
    if (status?.ready && mixedBrowserId && mixedBrowserId !== browser.active)
      api("/browser/activate", { id: mixedBrowserId }).catch(error => setToast(error.message, "error"));
  }, [mixedBrowserId, status?.ready, browser.active]);
  const accountLogin = useRef("");
  const loginAccount = useRef("");
  // The sign-in that runs in an account's own browser (upstream 3fef1ebc):
  // its end does not move the page to 账号管理.
  const accountBrowserLogin = useRef("");
  // The sign-in whose account browser showed in front, and where it began
  // ("terminal", "accounts" or "browser"): when it ends while that browser
  // still shows, the view goes back there (upstream b1b9c671).
  const loginReturn = useRef(null);
  // The browser displays of the sign-ins without a tab (account page, host).
  const [backgroundBrowsers, setBackgroundBrowsers] = useState([]);
  const tabsBeforeLogin = useRef("");
  const [enrollmentID, setEnrollmentID] = useState("");
  const [enrollmentAccountID, setEnrollmentAccountID] = useState("");
  const lastHostCLIFocus = useRef("");
  const terminalAccounts = [...new Set(tabs.map(t=>t.claude_account_id).filter(Boolean))].sort().join(",");
  useEffect(() => {
    if (terminalAccounts && terminalAccounts.split(",").some(id => !claudeProfiles.accounts?.some(a => a.id === id))) {
      void claudeProfiles.load();
    }
  }, [terminalAccounts, claudeProfiles.load]);
  const finishedLogins = useRef(new Set());
  useEffect(() => {
    // Removing an ended login must not refresh accounts for another login
    // that was already closed. A replacement can reuse the same tab ID.
    const closed = tabs.filter(tab => tab.terminalKind === "claude-login" && tab.closed)
      .map(tab => `${tab.id}:${tab.generation ?? 0}`);
    const newlyClosed = closed.some(id => !finishedLogins.current.has(id));
    finishedLogins.current = new Set(closed);
    if (newlyClosed) void claudeProfiles.load();
  }, [tabs, claudeProfiles.load]);
  const notify = setToast;
  // What a press sent is held until its answer, and the status read after it,
  // are on screen (press-once.mjs); longer only while nothing answers.
  const readStatus = () => atMost(refreshStatus.current?.(), 5000);
  const pausePress = usePress(), stopPress = usePress(), restartPress = usePress(),
    terminalPress = usePress(), claudeWebPress = usePress();
  // For a request that nothing answered (press-once.mjs): it may still be
  // carried out, and the status read now shows how far it got.
  const silent = (name, say = (text) => notify(text, "error")) => () => {
    void refreshStatus.current?.();
    return say(tr("{0}：后台 {1} 秒没有回答，操作可能仍在进行", tr(name), SILENCE_MS / 1000));
  };
  // What 网络与隔离检查 asked for and did not get is said in the window that is
  // open then, and as a notice when none is.
  const [safetyError, setSafetyError] = useState("");
  const sayOnSafety = (text) => {
    if (!notificationViewRef.current.safetyOpen) return notify(text, "error");
    setSafetyError(text);
    return () => setSafetyError((current) => current === text ? "" : current);
  };
  useEffect(() => { if (!safetyOpen) setSafetyError(""); }, [safetyOpen]);
  // Ferry signed this computer out of an account limited to some computers
  // (internal/workbench/ferry_revoke.go): said once, wherever the user is.
  const ferryRevoked = Number(status?.ferry_revoked) || 0;
  useEffect(() => {
    if (!ferryRevoked) return;
    const key = "cage.ferry-revoked-seen";
    let seen = 0;
    try { seen = Number(sessionStorage.getItem(key)) || 0; } catch { /* Not kept: said again at most. */ }
    if (ferryRevoked <= seen) return;
    try { sessionStorage.setItem(key, String(ferryRevoked)); } catch { /* As above. */ }
    setToast(tr(status.network_hold ? "这台电脑已被 Ferry 注销 · 外网已暂停" : "这台电脑已被 Ferry 注销"), "error");
  }, [ferryRevoked, tr]);
  // The organisation turned its report on after the sign-in, or for more
  // (internal/workbench/ferry_telemetry.go): said once too.
  const ferryReport = Number(status?.ferry_telemetry) || 0;
  useEffect(() => {
    if (!ferryReport) return;
    const key = "cage.ferry-report-seen";
    let seen = 0;
    try { seen = Number(sessionStorage.getItem(key)) || 0; } catch { /* Not kept: said again at most. */ }
    if (ferryReport <= seen) return;
    try { sessionStorage.setItem(key, String(ferryReport)); } catch { /* As above. */ }
    setToast(tr("公司已更新企业上报的内容，可在「网络与代理」查看"));
  }, [ferryReport, tr]);
  const handleDefaultDesktopRemoved = useCallback(() => {
    setDefaultDesktopRunning(false);
    setDefaultDesktopSignal((n) => n + 1);
  }, []);
  // Where the user is, for what ends later: it goes to its own page only while
  // they are still there. The page on top alone counts: the tabs under it
  // change by themselves, as when the browser lists its pages. A terminal's
  // successor is the same place.
  const standing = () => {
    const at = () => {
      const view = notificationViewRef.current;
      return view.settingsOpen ? "settings" : view.managementPage || (view.showHome ? "home"
        : view.desktopOpen ? [view.activeDesktopID] : view.layout);
    };
    const name = (place) => JSON.stringify(place.active === undefined ? place : succeedLayout(place, succeeded.current));
    const from = at();
    return () => name(at()) === name(from);
  };
  // A reading of the terminal list takes nobody away from a terminal they wait
  // in. keepTerminals holds these on the page though the list loses them, once
  // for each wait; the function it gives back ends this one, after what
  // follows the answer. Without it they stay until closed or replaced.
  const keptTerminals = useRef(new Map());
  const keepTerminals = (ids) => {
    const kept = keptTerminals.current;
    for (const id of ids) kept.set(id, (kept.get(id) || 0) + 1);
    return () => {
      setTimeout(() => {
        for (const id of ids) {
          if (kept.get(id) > 1) kept.set(id, kept.get(id) - 1);
          else kept.delete(id);
        }
      });
    };
  };
  // 换账号继续 in a terminal's title bar: the backend ends the terminal before
  // it makes the next one. What is on screen stays until then, and the ended
  // terminal offers no 继续会话 of its own meanwhile.
  const handedOver = useRef(new Set());
  const switchAccount = (tab) => (path, options) => {
    if (options.body.action !== "switch") return terminalAccountRequest(path, options);
    handedOver.current.add(tab.id);
    return terminalAccountRequest(path, options)
      .catch((error) => { handedOver.current.delete(tab.id); throw error; })
      .finally(keepTerminals(screenTerminals));
  };
  // New terminals take the places of those they replace: the pane of a split
  // with its width, and the half of the screen. gone: the replaced ones left,
  // so a user who was there is with the new one.
  const succeeded = useRef(new Map());
  const takePlaces = (successors, gone = true) => {
    if (!successors.size) return;
    for (const [ended, next] of successors) {
      keptTerminals.current.delete(ended);
      if (gone) succeeded.current.set(ended, next);
    }
    setTerminalGroups(previous => replaceTerminals(previous, successors));
    setLayout(previous => succeedLayout(previous, successors));
  };
  // An account's browser that was refused, or that a sign-in opens on its way
  // and could not: its own page says why (desktop-opening.mjs). account: whose
  // it is, where the caller knows; else the failure says. retry: opens it
  // again. show: false leaves the user where they are.
  const showBrowserFailure = (error, { account, retry, show = true } = {}) => {
    const { accountDesktops: model } = notificationViewRef.current;
    const named = error.failure?.account;
    const display = model.catalog?.instances?.find(item => item.browser_profile && account && item.account_id === account.id && !item.terminal_browser)
      || catalogWindow(model.catalog, named)
      || { account_id: account?.id, number: named?.number || account?.number, label: named?.label || account?.label || account?.email || "", browser_standalone: true };
    model.failed(display, "browser", error, { retry, show });
  };
  const accountDesktops = useAccountDesktops(
    () => {setManagementPage(""); setHome(false); setDesktopOpen(true);},
    () => {setDesktopOpen(false); setHome(true);},
    notify,
    (...args) => confirm(...args),
    desktopOpen && running && status?.account_desktops_supported && !managementPage,
    status?.desktop_catalog_revision,
    handleDefaultDesktopRemoved,
    Boolean(status?.account_desktops_supported && (!running || status?.ready)),
    {
      read: () => ({ home, desktopOpen, managementPage }),
      // Under another page only what lies beneath it changes.
      restore: (back, shown) => {
        if (shown) setManagementPage(back?.managementPage || "");
        setDesktopOpen(open => open && Boolean(back?.desktopOpen));
        if (shown || desktopOpen) setHome(Boolean(back?.home));
      },
    },
    running,
  );
  useEffect(() => {
    if (!running) setDefaultDesktopRunning(false);
  }, [running]);
  const handleDefaultDesktopRunning = useCallback((isRunning) => {
    setDefaultDesktopRunning(isRunning);
    if (status?.account_desktops_supported) void accountDesktops.refresh(true);
  }, [status?.account_desktops_supported, accountDesktops.refresh]);
  const stopDefaultDesktop = async (entry, anchor = null) => {
    if (!(await confirm({
      ...(entry?.label ? desktopDialogTitles("关闭 {0}？", entry, privacyMask) : { title: "关闭 Claude Desktop？" }),
      body: "Claude Desktop 里未保存的工作将丢失，请确认你的工作已保存。",
      confirm: "关闭应用",
      anchor,
    }))) return;
    setDefaultDesktopClosing(true);
    try {
      let job = await api("/claude-desktop/stop", {});
      while (job?.running) {
        await new Promise((resolve) => setTimeout(resolve, 500));
        job = await api("/agent/jobs/" + job.id);
      }
      if (job?.error || job?.canceled) throw new Error(job.error || tr("操作已取消"));
      setDefaultDesktopRunning(false);
      setDefaultDesktopSignal((n) => n + 1);
      if (status?.account_desktops_supported) void accountDesktops.refresh(true);
      await refreshStatus.current?.();
    } catch (e) {
      notify(e.message, "error");
    } finally {
      setDefaultDesktopClosing(false);
    }
  };
  const [activeDesktopPane, setActiveDesktopPane] = useState("");
  const desktopPanes = accountDesktops.panes;
  const activeDesktopID = desktopPanes.some(pane => pane.id === activeDesktopPane)
    ? activeDesktopPane : desktopPanes.at(-1)?.id || "default";
  const viewingAccountDesktop = desktopOpen && activeDesktopID !== "default";
  // Sessions waiting for the user, marked until they are on screen in a
  // focused window (session-attention.mjs).
  const [attention, setAttention] = useState({});
  const seenTerminals = settingsOpen || viewingAccountDesktop ? "" : screenTerminals.join("\n");
  const terminalIDs = tabs.filter(tab => tab.kind === "terminal").map(tab => tab.id).join("\n");
  useEffect(() => {
    const look = () => setAttention(marks => keepAttention(marks, isWindowFocused() ? seenTerminals.split("\n") : [], terminalIDs.split("\n")));
    look();
    window.addEventListener("focus", look);
    return () => window.removeEventListener("focus", look);
  }, [seenTerminals, terminalIDs]);
  const sidebarPeek = useSidebarPeek(sidebarCollapsed, settingsOpen);
  // Guest audio is shared by every Desktop: a numbered one in front keeps it (upstream #1290).
  const audioEnabled = workbenchAudioEnabled({
    running,
    ready: liveReady,
    storageRecovery,
    environmentUpdateRequired: status?.environment_update_required,
    connectionError,
  });
  const audio = useAudioOutput(audioEnabled);
  const mic = useAudioInput(audioEnabled);
  useEffect(() => {
    if (audio.error) setToast(audio.error, "error");
  }, [audio.error]);
  const groups = projectGroups(status);
  const projects = groups.map(group => group.workspace);
  const selectedWorkspace = selectedProject || status?.workspace;
  const workspace = groups.find(group => group.folders.includes(selectedWorkspace))?.workspace || selectedWorkspace;
  const contentWorkspace =
    terminal && !showHome ? current.workspace : workspace;
  const setupProxy = needsProxySetup(settings, status, proxy);
  // What each action may do now (action-availability.mjs): one rule per
  // action, which every entry point of it asks (button audit, cage-6d 12-12).
  // guestChoiceReady: the choice read for the next start is a valid one. Not
  // read yet (the home page's picker reads it, and forgets it while the
  // environment runs) is not a refusal: startHere reads it then (P0 12-12).
  const guestChoiceReady = validGuestChoice(guestSystem);
  const availability = {
    job: status?.job, running, orphaned, ready: Boolean(status?.ready), connectionLost: Boolean(connectionError),
    storageRecovery: Boolean(storageRecovery), setupProxy: Boolean(setupProxy), guestChoiceReady, startRequest: Boolean(startRequest),
  };
  const readNetwork = connectionError
    ? { mode: "unknown", label: "外网状态待确认" }
    : networkState(status);
  // 恢复外网, one action for the home card, the status bar's popup, an
  // address opened in the browser and 网络与隔离检查 (network-resume.js).
  const networkResume = useNetworkResume({ status, network: readNetwork,
    confirm: (question) => confirm(question), refresh: readStatus, onSilence: (name, say) => silent(name, say)() });
  const resuming = networkResume.phase === "busy";
  const network = checkedNetwork(readNetwork, resuming);
  const pausedSince = usePausedTime(network.ferry ? network.ferry.at : network.pausedAt, settings?.clock_12_hour,
    !network.ferry ? undefined : network.ferry.own ? "{0} 退出" : "{0} 被注销");
  // Signed out of Ferry, the network waits for one of two things.
  const ferryWays = network.ferry ? { onSignIn: () => openSettings("network:ferry"), onChangeRelay: () => openSettings("network:relay") } : null;
  // Why 恢复外网 waits, "" when it can be sent.
  const resumeHeld = canCheckNetwork(availability) ? "" : connectionError ? "工作台连接中断" : "另一个操作仍在进行";
  const resumeNetwork = () => networkResume.run().catch((error) => notify(error.message, "error"));
  // The sidebar, the start card and the tray name the same state.
  const runtime = environmentState(status, { disconnected: Boolean(connectionError || fatal), networkMode: network.mode, outage: network.outage, pause: network.label });
  const runtimeLabel = tr(runtime.status);
  // Home page greeting and recent sessions (home-greeting.jsx, 12-08).
  const [recentPrefs] = useRecentSessionPrefs();
  // Paused by the user, the home page is as it is with the network open: the
  // environment card says it, on a row of its own that also shows the check
  // resuming it (HomePaused). homeBusy: any other job of the environment.
  const homeOnline = network.mode === "open" || network.paused || resuming;
  // A recheck of a closed network is part of that state: the page keeps it.
  const homeBusy = environmentBusy && !(resuming && status.job.kind === "safety") && !network.rechecking;
  const homeReady = Boolean(status?.vm_running && status.ready && (!busy || resuming) && homeOnline && !storageRecovery && !status.storage_missing && !connectionError);
  // The user's stop, or a restart on its way down: the terminals end with it.
  const environmentStopping = Boolean(status?.job?.running && (status.job.kind === "stop" || status.job.stage === "停止环境"));
  // The greeting stays through stopping, starting, connecting and the exit
  // check: the line under it shows that state instead of the quip, so the
  // title does not change four times in one start. First use
  // (no proxy yet, or no environment installed) keeps the 1-2-3 steps and
  // the state titles; so do storage problems, the install progress and a
  // lost connection to the backend, which want the user's attention.
  const localEnvironment = Boolean(status?.local_vm_storage && !isRemoteClient());
  const environmentInstalled = useEnvironmentInstalled(status, localEnvironment);
  const firstUse = Boolean(setupProxy || (localEnvironment && !environmentInstalled));
  const greeting = Boolean(status && !firstUse && !storageRecovery && !status.storage_missing && !connectionError && !setupProgress);
  const homeTransit = Boolean(status && (homeBusy || (status.vm_running && (!status.ready || !homeOnline))));
  const homeTransitTitle = !homeTransit ? "" : homeBusy
    ? ({ stop: "正在停止环境", safety: "正在检查网络", storage: "正在调整环境存储", project: "正在打开项目", "environment-tools": "正在更新环境工具", "environment-update": "正在更新环境组件" })[status.job.kind] || "正在准备环境"
    : !status.ready ? "环境正在连接" : "";
  const homeTransitDetail = homeTransit ? welcomeStatus(status, homeBusy, network, tr) : { message: "" };
  // How the last recheck of an outage ended, kept while the next one runs.
  const recheckFailure = useRef(null);
  if (!network.outage) recheckFailure.current = null;
  else if (!busy && outageRecheck(status, status.job)) recheckFailure.current = recheckResult(status.job);
  // The welcome line names the state; its sentence is a card under the
  // environment card, unless a failure's card is there.
  const homeNotice = status && !failureCard && !trouble ? welcomeNotice(status, environmentBusy || resuming, network, tr,
    { failure: recheckFailure.current, clock12Hour: settings?.clock_12_hour }) : null;
  // The block rises by what the recent list below it needs, only while the
  // list shows: stopped, it sits in the middle; once running and read, it
  // glides up as the rows fade in.
  // Read once, it stays while the check resumes the network, during which the
  // sessions are not read (useCLISessions).
  const recentRead = useRef(false);
  recentRead.current = homeReady && (recentRead.current || cliSessions.loaded);
  const recentShown = recentRead.current && !cliSessions.error;
  const recentNow = recentShown ? recentRows(cliSessions.sessions, recentPrefs).length : 0;
  const homeLift = greeting && recentPrefs.show ? recentLift(recentNow) : 0;
  // An update started on 设置 › 关于 shows its steps there; the home card
  // says the step, n/m and the time, and 查看详情 goes there.
  const homeDetails = environmentBusy && aboutJob(status?.job);
  // The display components going in have their row and bar in the card
  // (HomeProgress), in place of the edge; the greeting names the job only.
  const homeDisplay = environmentBusy && installingDisplay(status?.job);
  // A new quip each time the home page comes into view: pages such as SSH
  // and settings cover it without unmounting it, so count the returns.
  const homeVisible = Boolean(showHome && !managementPage && !settingsOpen);
  // The environment's state on the home page, and so its crab's mood
  // (crab-motion.mjs): asleep while stopped, working while busy or
  // connecting, awake when ready.
  const homeEnvironment = !status ? "" : homeBusy ? "busy" : !running ? "stopped" : status.ready ? "ready" : "connecting";
  const homeCrab = trouble ? "alarm" : homeMood(homeEnvironment);
  // A start says its step in the line under the greeting, and its button
  // spins: the rest of the page and the status bar do not say it again. An
  // installation has its card for that.
  const homeStarting = homeVisible && homeBusy && !setupProgress && STARTING_JOBS.has(status.job.kind);
  // The page on screen under the environment's veil, with its card (trouble).
  const veiled = !settingsOpen && Boolean(managementPage ? appPageOpen && desktopVeil : desktopOpen ? desktopVeil
    : (browserPage || browserVisible) && browserVeil);
  // What the page on screen says, for the status bar not to repeat.
  const pageSays = homeStarting ? "step"
    : homeVisible && (failureCard || setupProgress && status.job.error) || veiled && trouble && trouble.id === endedJob?.id ? "failure" : "";
  const [homeVisit, setHomeVisit] = useState(0);
  // Elsewhere the status bar names the step only, and the operation log has
  // no job to say why.
  useEffect(() => { if (unseenFailure && !homeVisible) notify(unseenFailure.error, "error"); }, [unseenFailure]);
  const homeWasVisible = useRef(homeVisible);
  useEffect(() => {
    if (homeVisible && !homeWasVisible.current) setHomeVisit(visit => visit + 1);
    homeWasVisible.current = homeVisible;
  }, [homeVisible]);
  // Until everything below is loaded, and on the page that says loading it
  // failed, there is no workbench to take the tray's commands.
  const workbenchUp = Boolean(status && settings && !fatal);
  // Locked, the lock holds the tray (已锁定) and takes no commands.
  useTrayState(locked ? null : {
    ...runtime,
    ...(fatal && { status: "连接失败" }),
    network: trayNetwork(runtime, network, status?.ready),
    workbench: workbenchUp,
  });
  // A Linux environment keeps what it learned about project files for a while.
  const projectFilesCached = settings?.project_file_cache === true;
  const refreshProjectFiles = async () => {
    setProjectRefreshing(true);
    try {
      await api("/projects/refresh", {});
      setToast("项目文件已刷新", "quiet");
    } catch (error) {
      setToast(error.message, "error");
    } finally {
      setProjectRefreshing(false);
    }
  };
  const clipboardConnection = getClientContext().connection_id;
  const clipboardRef = useRef(null);
  const accountDesktopControl = useRef(null);
  const pluginDesktopControl = useRef(null);
  const handlePluginDesktopControl = useCallback((control) => {
    pluginDesktopControl.current = control;
  }, []);
  // dialogRef is the dialog on screen: a newer one answers the one it covers
  // with false, and a late answer of a covered one changes nothing.
  const dialogRef = useRef(null);
  useEffect(() => {
    if (!workbenchClipboardEnabled({ ready: liveReady, native: nativeAvailable(), viewingAccountDesktop, viewingDesktopApp: appPageOpen })) return;
    const clipboard = shareClipboard({
      connect: () => new WebSocket(runtimeSocketURL("/clipboard")), native,
      onStatus: setToast,
      // In a terminal in use, what copies is a program: always shown.
      byHand: () => copiedByHand() && !document.activeElement?.closest(".terminal-view"),
      setActive: active => { window.cageSharedClipboardActive = active; },
      memory: clipboardMemory(runtimeSocketURL("/clipboard")),
      isVisible: () => windowVisibleRef.current,
    });
    clipboardRef.current = clipboard;
    window.cageSyncClipboard = () => clipboard.sync();
    return () => { clipboardRef.current = null; clipboard.dispose(); delete window.cageSyncClipboard; };
  }, [liveReady, viewingAccountDesktop, appPageOpen, clipboardConnection]);
  useEffect(() => {
    clipboardRef.current?.setVisible(windowVisible);
  }, [windowVisible]);
  // The computer's file chooser answers a Desktop's request while the Desktop
  // page shows, or a plugin desktop application's while its page does.
  const desktopFiles = useDesktopFiles(liveReady, notify,
    (desktopOpen && !managementPage || appPageOpen) && !settingsOpen && !storageRecovery && windowVisible, windowVisible,
    appPageOpen ? openPage.app.title || openPage.app.id : "");
  // Every download reaches the notices and 自动另存为; each 下载 list shows
  // only its own: the browser's on its toolbar, a Desktop's on its title bar.
  const browserDownloads = browser.downloads || [];
  const downloads = [...browserDownloads, ...desktopFiles.downloads];
  useDownloadNotifications(downloads, notify, Boolean(browser.uploads?.length || desktopFiles.uploads.length));
  // poll: the status poll reads them after a job. What it cannot read stays
  // as it was, without a word, and false is returned to read it again.
  const refreshSettings = async (options) => {
    const poll = options?.poll === true;
    const read = (path) => api(path, undefined, undefined, {}, poll ? { signal: AbortSignal.timeout(ANSWER_WITHIN), direct: true } : {});
    const [saved, core] = await Promise.allSettled([read("/settings"), read("/proxy")]);
    if (saved.status === "fulfilled") setSettings(saved.value);
    else if (!poll) notify(saved.reason.message, "error");
    const missed = poll && unreachable(core.reason);
    if (core.status === "fulfilled") setProxy(core.value);
    else if (!missed) setProxy(null);
    return saved.status === "fulfilled" && !missed;
  };
  const displayDialog = (next) => {
    dialogRef.current = next;
    setDialog(next);
  };
  const openDialog = (next) => displayDialog(supersedeDialog(dialogRef.current, next));
  const confirm = (options) =>
    new Promise((resolve) => openDialog({ ...options, resolve }));
  // 关闭 on a desktop application's entry in the sidebar: the same question
  // as on its page, floating under the button; its page, open or not,
  // follows the closing through the application's status.
  // The applications closed from the sidebar, until their close returns:
  // their page covers the screen meanwhile.
  const [closingApps, setClosingApps] = useState([]);
  const stopAppFromSidebar = async (page, anchor) => {
    if (!(await confirm({ ...appConfirm("stop", page.title, true), anchor }))) return;
    const key = `${page.plugin}/${page.app.id}`;
    setClosingApps((keys) => [...keys, key]);
    const path = desktopAppPath(page.plugin, page.app.id);
    try {
      await api(path + "/stop", {});
      // The close runs on after the reply: the entry keeps 关闭 away until
      // the application's status says it ended (at most a minute).
      for (let waited = 0; waited < 60000; waited += 800) {
        await new Promise((resolve) => setTimeout(resolve, 800));
        const now = await api(path + "/status").catch(() => null);
        if (!now?.busy) break;
      }
    }
    catch (error) { notify(error.message, "error"); }
    finally { setClosingApps((keys) => keys.filter((item) => item !== key)); }
    appsRunning.refresh();
  };
  // 数据管理 on an application's entry: the popup under its button.
  const [appDataMenu, setAppDataMenu] = useState(null);
  const openAppData = (page, anchor) => setAppDataMenu((current) => current?.anchor === anchor ? null : { page, anchor });
  // Settings saved while the environment runs that apply at its next start
  // (下次启动生效): the status bar's 待重启 is the reminder; asked only from it.
  const restartPending = status?.vm_running ? status.restart_pending ?? [] : [];
  const askRestart = async (pending) => {
    if (restartPress.pressed() || !(await confirm(restartDialog(pending, tr)))) return;
    await sendRestart("pending");
  };
  const sendRestart = (from) => restartPress.run(async (answered) => {
    const job = await action("/environment/restart", {}, "重启环境失败，原因是{0}");
    answered();
    if (job) await readStatus();
  }, from, silent("重启环境"));
  // 放弃修改: the saved settings go back to what the environment runs with.
  const discardRestart = async () => {
    try {
      await api("/environment/restart/discard", {});
      await Promise.all([refreshStatus.current?.(), refreshSettings()]);
    } catch (error) { notify(error.message, "error"); }
  };
  // The status bar's GPU 加速 while the running environment uses the GPU
  // display (status gpu_acceleration: the GPU, the API, the rate), on this
  // computer's window only. Turning it off applies at the next start;
  // 待重启 then takes its place.
  const gpuAcceleration = isRemoteClient() ? null : status?.gpu_acceleration ?? null;
  // 重启环境 from GPU 加速 while its display does not answer.
  const restartEnvironment = async () => {
    if (restartPress.pressed() || !(await confirm({ title: "重启环境？", body: "停止环境时终端里正在运行的命令和 Claude Code 会话、浏览器、编辑器、Claude Desktop 将结束运行，请确认你的工作已保存。", confirm: "重启环境" }))) return;
    await sendRestart("gpu");
  };
  const turnOffGpuAcceleration = async () => {
    try {
      await api("/display/gpu", { on: false });
      await Promise.all([refreshStatus.current?.(), refreshSettings()]);
    } catch (error) { notify(tr("未能关闭 GPU 加速：{0}", error.message), "error"); }
  };
  // The refresh rate of the screen under this window goes to the running
  // environment, whose GPU outputs run at it (display-refresh.mjs). A remote
  // client's screen does not show those outputs.
  const refreshReporter = useRef(null);
  useEffect(() => {
    if (isRemoteClient()) return undefined;
    const reporter = createRefreshReporter({ send: (hz) => api("/display/refresh", { hz }) });
    refreshReporter.current = reporter;
    reporter.rate(hostRefresh());
    const stop = watchHostRefresh((hz) => reporter.rate(hz));
    return () => { stop(); reporter.dispose(); refreshReporter.current = null; };
  }, []);
  const environmentUp = Boolean(status?.vm_running && status.ready);
  useEffect(() => { refreshReporter.current?.environment(environmentUp); }, [environmentUp]);
  const [settingsCarryOn, setSettingsCarryOn] = useState("");
  const openSettings = (section = "keyboard") => {
    // Here, not in the page: by then the buttons behind it take no focus.
    closeMenus("settings");
    setSafetyOpen(false);
    setPausedPrompt(null);
    setSettingsSection(section);
    setSettingsRequest(request => request + 1);
    setSettingsOpen(true);
  };
  // 查看详情 on the home card opens 设置 › 关于 (job-steps.jsx).
  const openSettingsLatest = useRef(openSettings);
  openSettingsLatest.current = openSettings;
  useEffect(() => {
    const show = () => openSettingsLatest.current("about");
    window.addEventListener("cage-open-about", show);
    return () => window.removeEventListener("cage-open-about", show);
  }, []);
  // Every state read from the browser, by event or by poll, comes through here.
  const readBrowserState = (state) => {
    const snapshot = liveBrowserSnapshot(state, browserSnapshot.current.active);
    const choice = tabChoice.current;
    if (precedesTabChoice(snapshot, choice, browserIds.current)) {
      choice.held = snapshot.active;
      return { ...snapshot, active: choice.id };
    }
    tabChoice.current = null;
    return snapshot;
  };
  // A page this window just opened is its choice too, unless the browser's
  // state named it before the answer came.
  const chooseOpened = (id) => {
    browserIds.current.add(id);
    tabChoice.current = browserSnapshot.current.active === id ? null : { id, until: Date.now() + TAB_CHOICE_SETTLE, held: "" };
  };
  const select = async (id, focusContent = true) => {
    setTailnetLogin(null);
    setManagementPage("");
    const tab = tabs.find((t) => t.id === id);
    if (tab && tab.kind !== "terminal") {
      browserDismissed.current = false;
      if (browserError || !browserStreamReady.current) refreshStatus.current?.();
    }
    setDesktopOpen(false);
    setHome(false);
    if (tab?.kind === "browser-settings") setLayout({ active: id });
    else setActive(id);
    if (tab?.kind === "terminal") {
      setSelectedProject(tab.workspace);
      if (focusContent) terminalControls.current.get(id)?.focus();
    }
    tabChoice.current = null;
    if (tab && tab.kind !== "terminal") {
      const choice = tabChoice.current = { id, until: Infinity, held: "" };
      browserIds.current.add(id);
      try {
        await api("/browser/activate", { id });
        choice.until = Date.now() + TAB_CHOICE_SETTLE;
        setBrowserError("");
        if (activeRef.current === id) {
          setBrowser(previous => ({ ...previous, active: id }));
          if (focusContent) remote.current?.focus();
        }
      } catch (e) {
        // Not shown by the browser: back to the page it named meanwhile.
        if (tabChoice.current === choice) {
          tabChoice.current = null;
          if (choice.held && activeRef.current === id && !closingHidden(choice.held) &&
              browserSnapshot.current.tabs.some(item => item.id === choice.held)) {
            browserSnapshot.current = { ...browserSnapshot.current, active: choice.held };
            setBrowser(previous => ({ ...previous, active: choice.held }));
            setActive(choice.held);
          }
        }
        // 409: the browser answered, e.g. the tab closed meanwhile. Only a
        // failure to reach it means the browser view is disconnected (#948).
        if (e.status !== 409) setBrowserError(e.message);
        notify(e.message, "error");
      }
    }
  };
  // shown: the hint on screen now, so the middle and the meeting of two
  // edges keep it instead of flickering.
  // Whether the dragged tab can go anywhere on the workbench now; while it
  // can, the workbench shows where (the zone), before any hint.
  const dropPossible = id => {
    const dragged = tabs.find(tab => tab.id === id);
    if (!workspaceBox.current || !dragged || busy || !running || desktopOpen || tabs.length < 2 ||
        dragged.kind === "browser-settings" || current?.kind === "browser-settings") return false;
    return panes.some(tab => tab.id !== id) ||
      dragged.kind === "terminal" && screenTerminals.some(pane => pane !== id);
  };
  const destination = (id, x, y, shown = null) => {
    const box = workspaceBox.current?.getBoundingClientRect();
    const dragged = tabs.find(tab => tab.id === id);
    if (!box || !dropPossible(id) ||
        x < box.left || x > box.right || y < box.top || y > box.bottom) return null;

    const underPointer = document.elementFromPoint(x, y);
    if (underPointer?.closest(".chrome, .terminal-divider")) return null;
    const target = underPointer?.closest("[data-terminal-pane]");
    if (dragged.kind === "terminal" && target) {
      if (target.dataset.terminalPane === id) return null;
      const pane = target.getBoundingClientRect();
      const side = paneDropSide((x - pane.left) / pane.width, (y - pane.top) / pane.height,
        shown?.pane === target.dataset.terminalPane ? shown.side : null);
      if (!side) return null;
      const horizontal = side === "left" || side === "right";
      const width = horizontal ? pane.width / 2 : pane.width;
      const height = horizontal ? pane.height : pane.height / 2;
      return { side, pane: target.dataset.terminalPane, style: {
        inset: "auto", width, height,
        left: pane.left - box.left + (side === "right" ? width : 0),
        top: pane.top - box.top + (side === "bottom" ? height : 0),
      }};
    }
    // Beside what the screen shows: with only the dragged tab on screen there
    // is nothing to put it beside, so no drop and no hint (12-11).
    if (!panes.some(tab => tab.id !== id)) return null;
    const line = dualBrowser && nativeSplit?.fraction || 0.5;
    const side = halfDropSide((x - box.left) / box.width, line, shown && !shown.pane ? shown.side : null);
    // Measured like a pane's, so a move from one place to another can glide.
    return side ? { side, style: {
      inset: "auto", top: 0, height: box.height,
      left: side === "left" ? 0 : box.width * line,
      width: box.width * (side === "left" ? line : 1 - line),
    }} : null;
  };
  // The drop does what the last hint showed; no hint, no drop. It used to
  // measure again on release and could split where no hint had been.
  const shownDrop = useRef(null);
  const placeTerminal = (target, pane, side, pendingPane = "") => {
    if (!canEditTerminalLayout || layoutScopeRef.current !== layoutScope ||
      (layoutScope && terminalTabsScopeRef.current !== layoutScope) ||
      !canPlaceTerminalSplit(layoutTabsRef.current, target, pane, pendingPane)) return false;
    const divider = crypto.randomUUID();
    setTerminalGroups(previous => splitTerminal(previous, target, pane, side, divider));
    setLayout({ active: pane });
    return true;
  };
  const splitDrag = {
    clear: () => { setDropTarget(null); setDropZone(false); },
    hover(id, x, y) {
      const target = destination(id, x, y, shownDrop.current?.id === id ? shownDrop.current.target : null);
      shownDrop.current = target && { id, target };
      setDropTarget(target);
      setDropZone(dropPossible(id));
      return target?.side;
    },
    drop(id) {
      const shown = shownDrop.current;
      shownDrop.current = null;
      if (layoutScopeRef.current !== layoutScope || shown?.id !== id) return false;
      const { target } = shown;
      if (target.pane) {
        if (!placeTerminal(target.pane, id, target.side)) return false;
      } else {
        const pair = splitTab(layout, panes.map(tab => tab.id), id, target.side);
        if (id.startsWith("terminal:") && pair.other?.startsWith("terminal:")) {
          if (!placeTerminal(pair.other, id, target.side)) return false;
        } else {
          setLayout(pair);
        }
      }
      void select(id);
      return true;
    },
  };
  // failed: how its failure reads, as 「停止环境失败，原因是{0}」.
  const action = async (path, body = {}, failed = "") => {
    try {
      return await api(path, body);
    } catch (e) {
      notify(failed ? stepFailure(failed, path, e.message, tr) : e.message, "error");
      return null;
    }
  };
  const starting = useRef(false);
  const startEnvironment = async (options = {}) => {
    if (starting.current) return;
    starting.current = true;
    setStartRequest({ id: null });
    try {
      const result = await action("/start", options);
      setStartRequest(result ? { id: result.id } : null);
      if (result) refreshStatus.current?.();
    } finally {
      starting.current = false;
    }
  };
  const openBrowserPage = async (
    url = settings?.browser_home_url || "https://www.bing.com/",
    incognito = Boolean(current?.incognito),
    failed,
  ) => {
    setTailnetLogin(null);
    browserDismissed.current = false;
    const result = await action("/browser/new", { url, incognito }, failed);
    if (result) {
      setManagementPage("");
      setDesktopOpen(false);
      setHome(false);
      setTabs((list) =>
        list.some((t) => t.id === result.id)
          ? list
          : [
              ...list,
              {
                id: result.id,
                incognito,
                kind: "web",
                url,
                title: "新标签页",
              },
            ],
      );
      chooseOpened(result.id);
      setActive(result.id);
    }
    return result;
  };
  const newPage = () => openBrowserPage();
  const openClaudeWeb = () => claudeWebPress.run(async (answered) => {
    const tab = await openBrowserPage("https://claude.ai/", undefined, "打开 claude.ai 失败，原因是{0}");
    answered();
    if (tab) await readStatus();
  }, "", silent("打开 claude.ai"));
  const showBrowserResult = result => {
    if (!result?.id) return;
    browserDismissed.current = false;
    setTailnetLogin(null);
    setManagementPage(""); setDesktopOpen(false); setHome(false);
    setTabs(previous => previous.some(tab => tab.id === result.id)
      ? previous.map(tab => tab.id === result.id ? { ...tab, ...result } : tab)
      : [...previous, result]);
    chooseOpened(result.id);
    setLayout({ active: result.id });
  };
  const openBrowserSettings = async (section = "general") => {
    const result = await action("/browser/settings", { mode: section });
    if (result) showBrowserResult(result);
  };
  const openInternalPage = async (mode, id) => {
    const result = await action("/browser/internal-page", { mode, id });
    if (result) showBrowserResult(result);
  };
  // The account's own browser shows its sign-in (upstream 3fef1ebc): its page
  // at once, waiting for the job that opens it. The link opens once, so a
  // failure there has no 重新打开. shown: false leaves the user where they are.
  const showLoginTab = async (result, shown = true) => {
    const id = result.desktop_instance_id;
    if (id) {
      const desktops = notificationViewRef.current.accountDesktops;
      const listed = catalog => catalog?.instances?.find(item => item.id === id);
      const entry = listed(desktops.catalog) || listed(await desktops.refresh(true)) || { id, account_id: result.account_id, browser_standalone: true };
      if (result.job) await desktops.openWindow(entry, "browser", async () => result.job, { show: shown, once: true });
      else await desktops.act(entry, "focus");
      return;
    }
    showBrowserResult({
      id: result.id, kind: "web", login: true, incognito: result.incognito !== false, title: "账号授权",
    });
  };
  const openSettingsPageResult = result => result.id ? showBrowserResult(result) : openBrowserPage(result.url, false);
  const openBrowser = () => {
    const tab =
      tabs.find(
        (t) => t.id === lastBrowserTab.current && t.kind !== "terminal",
      ) ||
      tabs.find((t) => t.id === browser.active && t.kind !== "terminal") ||
      tabs.find((t) => t.kind !== "terminal");
    if (browserVeil) {
      // Stopped, starting or checking: the page opens with its veil, and
      // shows the browser's own tabs once the environment is up.
      browserPageRef.current = true;
      if (!tab || !status?.ready) {
        setManagementPage(""); setDesktopOpen(false); setHome(false);
        // An ended terminal still chosen would keep home in front.
        if (current?.kind === "terminal") setActive(tab?.id || "");
        return undefined;
      }
    }
    return tab ? select(tab.id) : newPage();
  };
  const newTerminal = (path = workspace, anchor = terminalTrigger.current) => {
    if (terminalPress.pressed()) return;
    if (!path) { setProjectDialog({}); return; }
    setTerminalChoice((previous) =>
      previous?.anchor === anchor ? null : { path, anchor },
    );
  };
  const newSplit = (tab, side, anchor) => {
    if (terminalPress.pressed()) return;
    setTerminalChoice(previous => previous?.anchor === anchor ? null
      : { path: tab.workspace, anchor, split: { target: tab.id, side } });
  };
  // location: the button its menu opened under, which turns meanwhile. One is
  // made at a time (terminal_service.go createTerminal takes the lock alone).
  // It shows only to a user who still waits where it was asked for; elsewhere
  // it is in the sidebar.
  const createTerminal = async (path, kind, accountId, autoHandoff, split, worktree, location) => {
    setTerminalChoice(null);
    const here = standing(), done = keepTerminals(screenTerminals);
    const result = await terminalPress.run(() => api("/terminals", {
      workspace: path, kind,
      ...(accountId && { claude_account_id: accountId }),
      ...(autoHandoff !== undefined && { auto_handoff: autoHandoff }),
      ...(kind === "claude" && typeof worktree === "string" && { worktree }),
    }), location, silent("新建终端")).finally(done);
    if (!result) return;
    const waits = here();
    showTerminal(result, split, waits);
    void refreshStatus.current?.();
    // A sign-in first: it opens in the account's own browser.
    if (result.browser_instance_id) await showAccountLogin(result, "terminal", () => waits);
    sessionsChanged();
    if (kind === "claude" && result.claude_account_id &&
        !claudeProfiles.accounts?.some((profile) => profile.id === result.claude_account_id)) {
      claudeProfiles.load();
    }
  };
  // The account browser (upstream 3fef1ebc): an account's own Chromium in
  // the environment, on its route. A card without one gets it here.
  // A sign-in's account browser shows in front, for a user who still waits
  // where the sign-in was asked for (here).
  const showAccountLogin = async (result, origin, here = () => true) => {
    const id = result.browser_instance_id;
    const pending = { id, session: result.id, origin };
    loginReturn.current = pending;
    const catalog = await accountDesktops.refresh(true);
    if (loginReturn.current !== pending || !here()) return;
    const entry = catalog?.instances?.find(item => item.id === id);
    if (entry) await accountDesktops.act(entry, "focus");
  };
  const openAccountBrowser = (profile) => {
    const display = profile.account_id ? profile.id : profile.browser_profile ? profile.browser_instance_id || profile.desktop_instance_id : "";
    if (display) return accountDesktops.act({ ...profile, id: display, account_id: profile.account_id || profile.id }, "browser");
    // A card without one gets it here.
    let made = null;
    return accountDesktops.openWindow({ account_id: profile.id, number: profile.number, label: profile.label || profile.email, browser_standalone: true }, "browser", async (named) => {
      if (!made) {
        made = await api("/claude-account-browsers", { account_id: profile.id });
        named(made);
      }
      return api("/desktop-instances/" + made.id + "/browser", {});
    });
  };
  // An account card's Claude Desktop: a running one shows, in front of the
  // account's browser where that shares its display; a stopped one, or none
  // yet, starts on the account's display, as 新建 Desktop does (the start
  // registers the account's browser by the same rules). The default Desktop
  // shows its own page.
  const openAccountDesktop = async (profile) => {
    if (profile.desktop_instance_id === "default") {
      accountDesktops.clear();
      setManagementPage(""); setHome(false); setDesktopOpen(true);
      setDefaultDesktopAsked((n) => n + 1);
      return;
    }
    const entry = accountDesktops.catalog?.instances?.find(item => item.id === profile.desktop_instance_id);
    if (entry) return accountDesktops.act(entry, desktopAlone(entry) ? "show" : "start");
    return accountDesktops.act({ id: profile.id, number: profile.number, label: profile.label || profile.email }, "start", false, true);
  };
  // A Desktop window that listed its local sessions before 更换绑定账号
  // imported more restarts, that window only (upstream d9349f03).
  const reopenImportedDesktop = async (entry) => {
    const accepted = await api("/desktop-instances/reopen-imported", {
      id: entry.id, account_id: entry.account_id, generation: entry.generation,
    });
    const job = await waitForJob(api, accepted.id);
    if (entry.id === "default") setDefaultDesktopSignal(n => n + 1);
    await accountDesktops.refresh(true);
    if (!job) throw new Error(tr("操作已被其他任务替代，请查看当前状态"));
    if (job.error || job.canceled) throw new Error(job.error || tr("操作已取消"));
  };
  const cancelAccountLogin =() => api("/terminals/" + enrollmentID, undefined, "DELETE");
  // browserProfile: the sign-in opens in the account's own browser; no
  // browser tab of Cage's is shown for it. The browser is one step of it, after
  // the route and the terminal: the page the sign-in was asked for on waits,
  // and the browser's shows once it opened or could not.
  const authorizeAccount = async (id, proxyNode, proxyVia, browserProfile = false) => {
    const here = standing();
    try {
      return await signInAccount(here, id, proxyNode, proxyVia, browserProfile);
    } catch (error) {
      if (!isBrowserFailure(error)) throw error;
      showBrowserFailure(error, { account: claudeProfiles.accounts?.find(account => account.id === id), show: here(),
        // Again on the browser's own page, which then is where the user waits.
        retry: async () => void await signInAccount(standing(), id, proxyNode, proxyVia, browserProfile) });
      return null;
    }
  };
  const signInAccount = async (here, id, proxyNode, proxyVia, browserProfile) => {
    browserDismissed.current = false;
    const start = () => api("/terminals", {
      kind: "claude-login", background_login: true,
      ...(id ? { claude_account_id: id } : { login_proxy_node: proxyNode || "", ...(proxyNode ? { login_proxy_via: proxyVia || "" } : {}) }),
    });
    const result = id ? await start() : await startLoginOnRoute({
      start,
      send: (input) => api("/claude-accounts", { action: "login_exit", proxy_node_id: proxyNode, proxy_via_id: proxyVia || "", ...input }),
      confirm: (recovery) => confirm(accountRouteDialog(recovery)),
      waitJob: (job) => waitForJob(api, job),
    });
    if (!result) return null;
    terminalListRevision.current++;
    accountLogin.current = result.id;
    loginAccount.current = result.claude_account_id || id || "";
    // Where account browsers exist, every sign-in opens in its account's
    // (upstream b1b9c671): the controller names it.
    const inAccountBrowser = browserProfile || Boolean(result.browser_instance_id);
    accountBrowserLogin.current = inAccountBrowser ? result.id : "";
    setEnrollmentID(result.id);
    setEnrollmentAccountID(result.claude_account_id || id || "");
    if (result.browser_instance_id) await showAccountLogin(result, browserProfile ? "browser" : "accounts", here);
    if (inAccountBrowser) return result.id;
    const tab = browserSnapshot.current?.tabs?.find(t => t.id === browserSnapshot.current.active && t.login);
    if (tab) showBrowserResult(tab);
    return result.id;
  };
  // shown: false brings nothing to the front, for a user who went elsewhere.
  // It takes the place of its session's terminal before it, or of ended, the
  // tab a plain one was asked for in.
  const showTerminal = (result, split, shown = true, ended = "") => {
    // A creation/open response belonging to a previous environment must not
    // replace the current environment's terminal catalog or layout.
    if (layoutScopeRef.current !== layoutScope) return;
    const tab = {
      ...result, id: "terminal:" + result.id, sessionId: result.id,
      terminalKind: result.kind, kind: "terminal",
    };
    terminalListRevision.current++;
    const replacingScope = terminalTabsScopeRef.current !== layoutScope;
    if (replacingScope) {
      terminalTabsScopeRef.current = layoutScope;
      setTerminalTabsScope(layoutScope);
    }
    keptTerminals.current.delete(tab.id);
    if (!split && !replacingScope) {
      const replaced = layoutTabsRef.current.filter((t) => t.id !== tab.id &&
        (t.id === ended || tab.cli_session_id && t.cli_session_id === tab.cli_session_id));
      takePlaces(new Map(replaced.map((t) => [t.id, tab.id])), Boolean(tab.cli_session_id));
    }
    setTabs((list) => withTerminal(replacingScope ? list.filter((t) => t.kind !== "terminal") : list, tab));
    if (!shown) return;
    setTailnetLogin(null);
    setManagementPage("");
    setSelectedProject(result.workspace);
    setDesktopOpen(false);
    setHome(false);
    if (!split || replacingScope || !placeTerminal(split.target, tab.id, split.side, tab.id)) setActive(tab.id);
  };
  // asked: whether the user still is where they asked, given by the session's
  // ended terminal (reopenEnded), which shows the wait itself and is thrown why
  // it failed. The sidebar's row does neither. A row gives up the row before
  // it: the user went on to that session. Ended terminals side by side each
  // get theirs.
  const openSessionTerminal = async (session, asked = null) => {
    if (session.running && !session.paused) return;
    const openings = sessionOpenings.current;
    if (openings.has(session.id)) return;
    const controller = new AbortController();
    const request = { asked, controller };
    if (!asked) for (const [id, other] of openings) if (!other.asked) {
      openings.delete(id);
      other.controller.abort();
    }
    openings.set(session.id, request);
    const current = () => openings.get(session.id) === request;
    if (!asked) setOpeningSession(session.id);
    setSessionOpenError((error) => asked && error?.id !== session.id ? error : null);
    // Its ended terminal, with what it says, stays until the new one is in its
    // place; when that fails, until it is closed. The one on screen stays too
    // while it is waited for: its leaving the list is not the user's going.
    keepTerminals(tabs.filter((tab) => tab.closed && tab.cli_session_id === session.id).map((tab) => tab.id));
    const done = keepTerminals(screenTerminals);
    const here = asked || standing();
    const timer = setTimeout(() => controller.abort(new Error("打开会话超时，历史已保留。请重新打开；若仍失败，请在设置中导出诊断包。")), 60000);
    try {
      const view = await api("/cli/sessions/" + session.id + "/open", {}, undefined, {}, { signal: controller.signal });
      const terminals = await api("/terminals", undefined, undefined, {}, { signal: controller.signal });
      if (!current()) return;
      const terminal = terminals.find(item => item.id === view.desktop_terminal_id && item.cli_session_id === session.id);
      if (!terminal) throw new Error("终端状态已变化，请重新打开会话");
      showTerminal(terminal, undefined, here());
      sessionsChanged();
    } catch (error) {
      if (current() && error.code !== "connection_changed") {
        if (asked) throw controller.signal.aborted ? controller.signal.reason : error;
        const message = (controller.signal.aborted ? controller.signal.reason : error).message;
        // The failure's tools (更新环境工具 when Claude Code is missing) go
        // under the text; after one of them the session opens again.
        const tools = controller.signal.aborted ? [] : error.failure?.tools || [];
        setSessionOpenError({ id: session.id, message, tools, session });
      }
    } finally {
      clearTimeout(timer);
      done();
      if (current()) {
        openings.delete(session.id);
        if (!asked) setOpeningSession("");
      }
    }
  };
  // 继续会话 or 新建终端 under a terminal that ended (views.jsx EndedNote): the
  // session's terminal takes its place, or a plain one in its project does,
  // and the ended one stays in the sidebar. Why it failed is thrown, to be
  // said there. The answer comes to the front only while the user still waits
  // for it.
  const reopenEnded = async (tab) => {
    // The other half of a split is another place too: pressing the button does
    // not make this one active, so only the keyboard tells.
    const still = standing(), here = () => {
      // A page's half has no terminal to name.
      const lane = document.activeElement?.closest(".pane-lane"), pane = lane?.dataset.terminalPane;
      return still() && (!lane || Boolean(pane) && [tab.id, succeeded.current.get(tab.id)].includes(pane));
    };
    if (tab.cli_session_id) return openSessionTerminal({ id: tab.cli_session_id }, here);
    keepTerminals([tab.id]);
    // Its button comes free as the others do (press-once.mjs). A terminal the
    // backend still makes after that shows in the sidebar.
    const limit = new AbortController();
    const timer = setTimeout(silent("新建终端", (text) => limit.abort(new Error(text))), SILENCE_MS);
    const result = await api("/terminals", { workspace: tab.workspace, kind: "shell" }, undefined, {}, { signal: limit.signal })
      .catch((error) => { throw limit.signal.aborted ? limit.signal.reason : error; })
      .finally(() => clearTimeout(timer));
    showTerminal(result, undefined, here(), tab.id);
    sessionsChanged();
  };
  // The home page's recent sessions: one still open in a terminal is shown
  // there, as its sidebar row does; openSessionTerminal ignores a running
  // session, so the row did nothing (12-09).
  const openRecentSession = session => {
    const tab = tabs.find(item => item.kind === "terminal" && !item.closed && item.cli_session_id === session.id);
    if (tab) void select(tab.id);
    else void openSessionTerminal(session);
  };
  const archiveSession = async (session, anchor) => {
    const body = archiveLeavesRunning(session, tabs) ? "会话仍在其他窗口运行，归档后不会停止，可在 设置 › 已归档会话 中恢复。"
      : "此关联的终端将会关闭，归档的会话可在 设置 › 已归档会话 中恢复。";
    await confirm({title:"归档这段会话？", body, confirm:"归档会话", pendingLabel:"正在归档…", anchor,
      submit: async () => {
        await api("/cli/sessions/" + session.id + "/archive", {});
        terminalListRevision.current++;
        // Its terminal leaves like a closed one (closeTab): a shown one gives
        // way to its neighbour, or to the home page.
        const shown = tabs.find(tab => tab.cli_session_id === session.id && (tab.id === active || split && tab.id === other?.id));
        if (shown) await leaveClosedTab(shown);
        setTabs(list => list.filter(tab => tab.cli_session_id !== session.id));
        sessionsChanged();
        refreshStatus.current?.();
      },
    });
  };
  const pinSession = async session => {
    try {
      await api("/cli/sessions/" + session.id + "/metadata", {pinned:!session.pinned});
      sessionsChanged();
    } catch (error) { notify(error.message, "error"); }
  };
  const newTerminalHere = (event) =>
    newTerminal(contentWorkspace, event?.currentTarget?.tagName === "BUTTON"
      ? event.currentTarget : terminalTrigger.current);
  // The start card's button belongs to no project, so its menu lists them in
  // the sidebar's order; picking one also selects it in the sidebar.
  const startMenuProjects = () => orderedProjects(projects, savedProjectOrder[tabLayoutKey], savedProjectPins[tabLayoutKey] || [])
    .map(path => ({ path, name: tr(projectName(path, groups, tr("新项目"))) }));
  const terminalMenuAt = (location) => terminalChoice?.anchor?.dataset.terminalLocation === location && (
    <TerminalMenu choice={terminalChoice} busy={!canNewTerminal(availability)} installRunning={installRunning} profiles={claudeProfiles}
      {...(location === "start" ? {
        projects: startMenuProjects(),
        onProject: path => { setSelectedProject(path); setTerminalChoice(previous => previous && { ...previous, path }); },
      } : {})}
      atLimit={liveTerminalCount(tabs) + (enrollmentID ? 1 : 0) >= TERMINAL_LIMIT}
      usesOfficialCLI={(settings?.claude_terminal_command?.trim() || "claude") === "claude"}
      onClose={() => setTerminalChoice(null)}
      onSelect={(kind, accountId, autoHandoff, worktree) => {
        const { path, split: beside } = terminalChoice;
        const create = () => createTerminal(path, kind, accountId, autoHandoff, beside, worktree, location);
        const here = standing();
        create().catch((e) => {
          // The account signs in first, and its browser did not open.
          if (isBrowserFailure(e)) showBrowserFailure(e, { account: claudeProfiles.accounts?.find(account => account.id === accountId), retry: create, show: here() });
          else notify(stepFailure("新建终端失败，原因是{0}", "/terminals", e.message, tr), "error");
        });
      }} />
  );
  const openEditor = async (path = workspace) => {
    if (!path) { setProjectDialog({}); return; }
    browserDismissed.current = false;
    setTailnetLogin(null);
    const result = await action("/browser/editor", { workspace: path });
    if (result) {
      setManagementPage("");
      setDesktopOpen(false);
      setHome(false);
      setTabs((list) =>
        list.some((t) => t.id === result.id)
          ? list
          : [
              ...list,
              {
                id: result.id,
                kind: "editor",
                workspace: path,
                url: `http://127.0.0.1:18080/?folder=${encodeURIComponent(path)}`,
                title: "文件编辑器",
              },
            ],
      );
      chooseOpened(result.id);
      setActive(result.id);
    }
  };
  // 关闭其他/左侧/右侧标签 (browser tab menu): browser pages only, never the
  // pinned ones (WorkspaceTabs picks them) and never the tab the menu is on,
  // so the browser keeps a page. Editors in the batch share ONE save
  // confirm. Afterwards 已关闭 N 个标签 with 恢复, which opens the same pages
  // again (their back/forward history is not kept).
  const closeTabs = async (list, keep) => {
    const closing = list.filter(tab => tab.kind !== "terminal" && tab.id !== keep.id);
    if (!closing.length) return;
    if (closing.some(tab => tab.kind === "editor") && !(await confirm({
      title: tr("关闭 {0} 个标签？", closing.length),
      body: "编辑器里未保存的修改将丢失，请确认你的工作已保存。",
      confirm: "关闭标签",
    }))) return;
    const gone = new Set(closing.map(tab => tab.id));
    if (split && (gone.has(active) || gone.has(other.id))) {
      setLayout({ active: keep.id });
      await select(keep.id);
    } else if (gone.has(active)) await select(keep.id);
    for (const tab of closing) await closeTab(tab, undefined, true);
    const reopen = closing.map(tab => ({ kind: tab.kind, url: tab.url, workspace: tab.workspace, incognito: Boolean(tab.incognito) }));
    notify(tr("已关闭 {0} 个标签", closing.length), "info", { action: { label: "恢复", run: () => void reopenTabs(reopen) } });
  };
  const reopenTabs = async (list) => {
    let last = "";
    for (const item of list) {
      let result = null, tab = null;
      if (item.kind === "editor" && item.workspace) {
        result = await action("/browser/editor", { workspace: item.workspace });
        tab = { kind: "editor", workspace: item.workspace, url: item.url, title: "文件编辑器" };
      } else if (item.kind === "browser-settings") {
        await openBrowserSettings();
        continue;
      } else if (item.url) {
        result = await action("/browser/new", { url: item.url, incognito: item.incognito });
        tab = { kind: "web", incognito: item.incognito, url: item.url, title: "新标签页" };
      }
      if (!result?.id) continue;
      last = result.id;
      setTabs(previous => previous.some(t => t.id === result.id) ? previous : [...previous, { ...tab, id: result.id }]);
    }
    // Each open made its page the browser's; the bar follows the last one.
    if (last) await select(last);
  };
  const closeTab = async (tab, anchor, batch = false) => {
    // An ended conversation terminal only holds its output; closing it keeps the conversation.
    if (tab.cli_session_id && !tab.closed) return archiveSession({id:tab.cli_session_id, title:tab.title}, anchor);
    if (tab.kind === "terminal") {
      if (
        !tab.closed &&
        !(await confirm({
          title: "关闭这个终端会话？",
          body: "终端里正在运行的命令将结束，请确认你的工作已保存。",
          confirm: "关闭终端",
        }))
      )
        return;
      try {
        await api("/terminals/" + tab.sessionId, undefined, "DELETE");
        terminalListRevision.current++;
      } catch (e) {
        notify(e.message, "error");
        return;
      }
    } else {
      if (
        tab.kind === "editor" && !batch &&
        !(await confirm({
          title: "关闭文件编辑器？",
          body: "编辑器里未保存的修改将丢失，请确认你的工作已保存。",
          confirm: "关闭编辑器",
        }))
      )
        return;
      // The guest runs browser operations one at a time: a close can wait
      // behind a slow one. The tab leaves the bar now; a second click on it
      // sends nothing more; a failed close brings it back.
      if (closingTabs.current.has(tab.id)) return;
      // The last page stays until browser state drops it: leaving the bar
      // empty exits the browser, which a failed close could not undo.
      const last = !tabs.some(item => item.id !== tab.id && item.kind !== "terminal");
      const at = tabs.findIndex(item => item.id === tab.id);
      const closing = { answered: false, gone: false, keep: last };
      closingTabs.current.set(tab.id, closing);
      // Only this close's entry: a later close of the same id has its own.
      const settle = () => { if (closingTabs.current.get(tab.id) === closing) closingTabs.current.delete(tab.id); };
      const next = closedTabSuccessor(tab);
      void action("/browser/close", { id: tab.id, ...(next ? { next } : {}) }).then(async (result) => {
        if (result) {
          // The last page leaves now that its close took effect, and is held
          // back from late states like any other.
          if (closing.keep) {
            closing.keep = false;
            setTabs((list) => list.filter((t) => t.id !== tab.id));
          }
          if (closing.gone) settle();
          else {
            closing.answered = true;
            setTimeout(settle, 10000);
          }
          if (tab.id === tailnetLogin?.tabId) setTailnetLogin(null);
          return;
        }
        settle();
        const current = await api("/browser/tabs").catch(() => null);
        if (current?.tabs) setTabs((previous) => mergeBrowserTabs(previous, current.tabs.filter(item => !closingHidden(item.id))));
        // The browser cannot say what it holds (not ready, or out of reach):
        // the refused close leaves the page where it was (button audit A5).
        else setTabs(previous => {
          if (previous.some(item => item.id === tab.id)) return previous;
          const next = [...previous];
          next.splice(Math.min(at < 0 ? next.length : at, next.length), 0, tab);
          return next;
        });
      });
    }
    if (!closingTabs.current.get(tab.id)?.keep) setTabs((list) => list.filter((t) => t.id !== tab.id));
    if (tab.incognito) setPrivateTabMetadata(previous => Object.fromEntries(Object.entries(previous).map(([key, value]) => [key,
      Object.fromEntries(Object.entries(value).filter(([id]) => id !== tab.id).map(([id, item]) =>
        [id, id === "order" ? item.filter(id => id !== tab.id) : item])),
    ])));
    // The browser visibility effect restores the previous view for an empty
    // browser. Do not overwrite it when a close response follows its event.
    if (tab.kind !== "terminal" && !tabs.some(item => item.id !== tab.id && item.kind !== "terminal")) return;
    // A batch chose the page to stay on before closing (closeTabs).
    if (batch) return;
    await leaveClosedTab(tab);
  };
  // The page after the shown tab closed (closedTabSuccessor): the other half
  // of a split, else the next tab of its group (the project's terminals, or
  // the browser's pages); the close asks the browser to show it as well.
  // With none left the home page, set as such: an empty selection was filled
  // by the next browser state with the browser's own page, which then came
  // up over the home page a moment later.
  // gone: other tabs leaving with it, never chosen in its place.
  const closedTabSuccessor = (tab, gone = new Set()) => {
    if (split && (tab.id === active || tab.id === other.id)) return tab.id === active ? other.id : active;
    if (active !== tab.id || terminalGroups.some(tree => containsPane(tree, tab.id))) return "";
    const group = displayTabs.filter((item) => (item.id === tab.id || !gone.has(item.id)) && (
      tab.kind === "terminal"
        ? item.kind === "terminal" && item.workspace === tab.workspace
        : item.kind !== "terminal"),
    );
    const at = group.findIndex((item) => item.id === tab.id);
    return (group[at + 1] || group[at - 1])?.id || "";
  };
  const leaveClosedTab = async (tab, gone = new Set()) => {
    if (split && (tab.id === active || tab.id === other.id)) {
      const remaining = closedTabSuccessor(tab, gone);
      setLayout({ active: remaining });
      await select(remaining);
    } else if (active === tab.id && !terminalGroups.some(tree => containsPane(tree, tab.id))) {
      const next = closedTabSuccessor(tab, gone);
      if (next) await select(next);
      else {
        if (tab.kind === "terminal") setHome(true);
        setActive("");
      }
    }
  };
  // 清除已结束的终端 (the sidebar's terminals menu): only tabs whose process
  // has ended. The host checks each again and keeps one that runs again,
  // waits for the terminal that replaces its login, or was replaced.
  const dismissEndedTerminals = async () => {
    const terminals = endedTerminalTargets(tabs);
    if (!terminals.length) return;
    try {
      const result = await api("/terminals/dismiss-ended", { terminals });
      terminalListRevision.current++;
      const dismissed = result.dismissed || [];
      const wasDismissed = terminalResultMatches(terminals, dismissed);
      const gone = tabs.filter(tab => tab.closed && wasDismissed(tab));
      const shown = gone.find(tab => tab.id === active || split && tab.id === other?.id);
      if (shown) await leaveClosedTab(shown, new Set(gone.map(tab => tab.id)));
      setTabs(list => list.filter(tab => !(tab.closed && wasDismissed(tab))));
      if (result.kept?.length) notify(tr("已清除 {0} 个已结束的终端；{1} 个状态已变化，留在列表里", dismissed.length, result.kept.length), "info");
    } catch (error) {
      notify(error.message, "error");
    }
    refreshStatus.current?.();
  };
  // 停止全部终端: the running terminals listed now, after one confirmation.
  // Tabs, output, conversation history and archives stay; the host gives all
  // of them one deadline and names those still closing when it passes.
  const stopRunningTerminals = async () => {
    const terminals = runningTerminalTargets(tabs);
    if (!terminals.length) return;
    let result = null;
    const confirmed = await confirm({
      title: tr("停止全部终端？"),
      body: tr("{0} 个终端里正在运行的命令和 Claude Code 会话将结束运行，请确认你的工作已保存。", terminals.length),
      confirm: "停止全部终端", pendingLabel: "正在停止…",
      submit: async () => { result = await api("/terminals/stop-running", { terminals }); },
    });
    if (!confirmed || !result) return;
    terminalListRevision.current++;
    const stopped = result.stopped || [];
    const wasStopped = terminalResultMatches(terminals, stopped);
    const failed = result.failed || [], skipped = result.skipped || [];
    // Those still closing at the deadline show 正在结束 and are not offered
    // to 停止全部终端 again.
    const stillClosing = terminalResultMatches(terminals, failed);
    setTabs(list => list.map(tab => wasStopped(tab) ? { ...tab, closed: true, host_input: false, login_pending: false, claude_running: false }
      : stillClosing(tab) ? { ...tab, stopping: true } : tab));
    if (failed.length) {
      const names = tabs.filter(stillClosing).map(tab => `「${tabName({ ...tab, incognito: false }, metadata, project, tr)}」`).join("");
      notify(stopped.length
        ? tr("停止全部终端失败，原因是{0}在 {1} 秒内没有结束，其余 {2} 个已停止，标签和输出都已保留。解决建议：稍等它们结束；一直不结束时停止环境。", names, result.wait_seconds, stopped.length)
        : tr("停止全部终端失败，原因是{0}在 {1} 秒内没有结束，标签和输出都已保留。解决建议：稍等它们结束；一直不结束时停止环境。", names, result.wait_seconds), "error");
    } else if (skipped.length) {
      notify(tr("已停止 {0} 个终端；{1} 个状态已变化，没有处理", stopped.length, skipped.length), "info");
    }
    sessionsChanged();
    refreshStatus.current?.();
  };
  // 本机 Claude 退出后关闭标签, saved on its own (POST /terminals/auto-dismiss).
  const setAutoDismissHostTerminals = async (on) => {
    try {
      const result = await api("/terminals/auto-dismiss", { on });
      setSettings(previous => previous && { ...previous, ...result });
    } catch (error) {
      notify(error.message, "error");
    }
  };
  // bar: the address bar it was asked for in.
  const navigate = async (id, address, bar = null) => {
    try {
      const internal = /^cage:\/\/settings(?:#(general|appearance|privacy|extensions|about))?\/?$/.exec(address.trim());
      if (internal) { await openBrowserSettings(internal[1] || "general"); return; }
      const url = normalizeURL(address);
      if ((network.paused || resuming) && bar && !isGuestLocalURL(url)) {
        setPausedPrompt({ id, url, anchor: bar, known: browserTabIds });
        return;
      }
      if (network.mode !== "open" && !isGuestLocalURL(url)) {
        setSafetyOpen(true);
        if (network.ferry) return;
        notify("请先完成关键检查，再访问外部网站。", "info");
        return;
      }
      await action("/browser/navigate", { id, url });
      remote.current?.focus();
    } catch (error) {
      notify(error.message, "error");
    }
  };
  // The prompt stays with its page (network-pause.mjs promptPage), also
  // through a restart it asked for: while the environment is down the page's
  // veil says so, and the prompt comes back under the bar of the page that
  // came back. Before the next frame: its bar may have gone with the page.
  const promptShown = Boolean(pausedPrompt?.anchor);
  const browserTabIds = tabs.filter((tab) => tab.kind !== "terminal").map((tab) => tab.id);
  useLayoutEffect(() => {
    if (!pausedPrompt) return;
    const read = Boolean(status?.ready && pagesRead);
    const id = promptPage(pausedPrompt, { here: (browserVisible || browserPage) && !managementPage && !settingsOpen,
      tabs: browserTabIds, shown: webPanes.map((tab) => tab.id), read, status, waits: promptRepairs > 0 || Boolean(startRequest) });
    if (!id) { setPausedPrompt(null); return; }
    const down = status.ready ? !read : status.job?.running;
    const anchor = down ? null : browserHeaderOf(id)?.querySelector(".address-bar") || null;
    if (id !== pausedPrompt.id || anchor !== pausedPrompt.anchor)
      setPausedPrompt({ ...pausedPrompt, id, anchor, known: id === pausedPrompt.id ? pausedPrompt.known : browserTabIds });
  });
  const repairForPrompt = async (name) => {
    setPromptRepairs((count) => count + 1);
    try { return await failureTool(name); }
    finally { setPromptRepairs((count) => count - 1); }
  };
  const closePausedPrompt = () => {
    const field = pausedPrompt.anchor.querySelector("input");
    setPausedPrompt(null);
    // After the dialog has given back the focus: the address is still there.
    setTimeout(() => field?.focus(), 0);
  };
  const openPausedAddress = async () => {
    const { id, url } = pausedPrompt;
    setPausedPrompt(null);
    await action("/browser/navigate", { id, url });
    remote.current?.focus();
  };
  // The two buttons of 网络与隔离检查.
  const pauseNetwork = () => {
    setSafetyError("");
    return pausePress.run(async (answered) => {
      try {
        await api("/safety/close", {});
        answered();
        await readStatus();
      } catch (error) {
        sayOnSafety(stepFailure("暂停外网失败，原因是{0}", "/safety/close", error.message, tr));
      }
    }, "", silent("暂停外网", sayOnSafety));
  };
  const checkNetwork = () => {
    setSafetyError("");
    return networkResume.run({ say: sayOnSafety }).catch((error) => { sayOnSafety(error.message); });
  };
  const stop = async () => {
    if (stopPress.pressed()) return undefined;
    if (
      !(await confirm({
        title: setupProgress ? "停止安装环境？" : "停止当前环境？",
        body: setupProgress ? "下次可从停下的地方继续安装，确认停止当前安装吗？" : "停止环境时终端里正在运行的命令和 Claude Code 会话、浏览器、编辑器、Claude Desktop 将结束运行，请确认你的工作已保存。",
        confirm: setupProgress ? "停止安装" : "停止环境",
      }))
    )
      return TOOL_CANCELED;
    await stopPress.run(async (answered) => {
      const job = await action("/stop", {}, "停止环境失败，原因是{0}");
      answered();
      if (job) await readStatus();
    }, "", silent("停止环境"));
  };
  // Starting as the main button does: with the chosen system while it is not
  // yet installed.
  const startOptions = () => (!running && guestSystem ? { guest_system: guestSystem.guest_system } : {});
  // 启动环境 from home, the veil and the tray: one path (startRoute). With no
  // proxy yet it opens 设置 › 网络与代理, while the storage needs recovering
  // 设置 › 环境与恢复; a guest system still to choose is not started.
  // The choice is read here when no picker has: an installation that cannot
  // go on, or nothing installed yet, goes home, where the picker or the first
  // steps show it.
  const readingGuestChoice = useRef(false);
  const startHere = async () => {
    const route = startRoute(availability);
    if (route === "project" || route === "network") return openSettings(route);
    if (route !== "start") return;
    if (guestSystem !== undefined || !status?.local_vm_storage || isRemoteClient()) return startEnvironment(startOptions());
    if (readingGuestChoice.current) return;
    readingGuestChoice.current = true;
    let read;
    try {
      read = await readGuestChoice();
    } catch (e) {
      notify(e.message, "error");
      return;
    } finally {
      readingGuestChoice.current = false;
    }
    // On home already, a new environment starts as its picker would start it
    // (a click before the picker has answered; review cage-ec 12-12).
    const onHome = showHome && !managementPage;
    if (!(read.fresh && onHome) && (read.fresh || !validGuestChoice(read.choice))) {
      setManagementPage(""); setDesktopOpen(false); setHome(true);
      return;
    }
    return startEnvironment(read.choice ? { guest_system: read.choice.guest_system } : {});
  };
  // The tool buttons of a failure card (failure-card.jsx). Each carries the
  // whole flow through: a start runs every stage to a ready environment, and
  // 重启环境 stops, waits for the stop to end, then starts.
  // reopen: opens the window the card is about again, where that is not the
  // default Desktop.
  const failureTool = async (name, failure = status.job?.failure, { reopen } = {}) => {
    if (name === "account-exit") {
      setAccountSettings(failure?.target || "");
      setManagementPage("claude-accounts");
      return;
    }
    if (name === "start" || name === "continue-install") return startEnvironment(startOptions());
    if (name === "stop") return stop();
    if (name === "restart") {
      if (!(await confirm({ title: "重启环境？", body: "停止环境时终端里正在运行的命令和 Claude Code 会话、浏览器、编辑器、Claude Desktop 将结束运行，请确认你的工作已保存。", confirm: "重启环境" }))) return TOOL_CANCELED;
      const stopping = await action("/stop");
      // action has shown why; the button shows 失败.
      if (!stopping?.id) throw new Error("stop");
      void refreshStatus.current?.();
      for (;;) {
        const current = await api("/status");
        if (current.job?.id !== stopping.id || !current.job.running) {
          // A failed or canceled stop shows its own card; nothing to start.
          if (current.job?.id === stopping.id && (current.job.error || current.job.canceled)) throw new Error(current.job.error || "stop");
          break;
        }
        await new Promise((resolve) => setTimeout(resolve, 800));
      }
      return startEnvironment(startOptions());
    }
    // A failed start goes on from settings: its submit button becomes
    // 保存并启动环境 (settings.jsx carryOn).
    if (name.startsWith("settings:")) setSettingsCarryOn(["start", "setup"].includes(status.job?.kind) && !status.vm_running ? "start" : "");
    if (name === "settings:network") return openSettings("network");
    if (name === "settings:ferry") return openSettings("network:ferry");
    if (name === "settings:ferry-relay") return openSettings("network:relay");
    if (name === "settings:dns") { openSettings("network"); return openSettingsSection("dns"); }
    if (name === "settings:project" || name === "settings:resources") return openSettings("project");
    if (name === "settings:about") return openSettings("about");
    if (name === "update-tools") return updateEnvironmentTools(api, confirm);
    if (name === "reapply") return reapplyNode(api);
    if (name === "recheck") return recheckNetwork(api);
    if (name === "refresh" || name === "refresh-host" || name === "refresh-node") {
      // A dropped chain (not paired again): a node is chosen in 网络与代理.
      try {
        const job = await refreshSource(api, status.job?.failure?.target, name === "refresh-host", name === "refresh-node", (options) => confirm({ ...options, title: tr(options.title) }));
        if (job?.routeDropped) openSettings("network");
        return job;
      } catch (error) {
        if (error.routeDropped) openSettings("network");
        throw error;
      }
    }
    if (name === "split-retry") return enableClientHelloSplit(api, () => startEnvironment(startOptions()));
    if (name === "interface-auto") return autoInterface(api, () => startEnvironment(startOptions()));
    if (name === "ferry-restore") return restoreFerry(api, () => startEnvironment(startOptions()));
    if (name === "tls12-retry") return enableInstallTLS12(api, () => startEnvironment(startOptions()));
    if (name === "open-desktop") return desktopFlow(api, "start");
    if (name === "reopen-desktop") return desktopFlow(api, "stop", "start");
    if (name === "install-desktop") {
      // A repair when the guest has the Desktop already; 继续 when that
      // cannot be read.
      const installed = await api("/claude-desktop").then(value => Boolean(value?.installed), () => undefined);
      if (!(await confirm(desktopInstallConfirm(installed)))) return TOOL_CANCELED;
      if (!reopen) return desktopFlow(api, "install", "start");
      await desktopFlow(api, "install");
      return reopen();
    }
    if (name === "update-desktop") return desktopFlow(api, "update", "start");
    if (name === "repair-desktop") return desktopFlow(api, "repair", "start");
  };
  // A tool under a session that did not open carries on to opening it.
  const sessionOpenTool = async (name, session) => {
    const result = await failureTool(name);
    if (result !== TOOL_CANCELED) void openSessionTerminal(session);
    return result;
  };
  const cancelAutomaticExit = () => {
    quitAfterStop.current = null;
    setQuitting(null);
  };
  const quitDesktopOnly = async () => {
    cancelAutomaticExit();
    try {
      await native("quitNow");
    } catch (error) {
      setQuitting({ error: error.message, desktopOnly: true });
    }
  };
  const stopAndQuit = async () => {
    const request = { id: null };
    quitAfterStop.current = request;
    setQuitting({ error: "" });
    try {
      await stopAndExit({
        stop: () => api("/stop", {}),
        readStatus: () => api("/status"),
        // Staying also ends this dialog: the environment has stopped.
        exit: async () => { if (await native("quitNow") === false) cancelAutomaticExit(); },
        isCancelled: () => quitAfterStop.current !== request,
        onStatus: setStatus,
        tr,
      });
    } catch (error) {
      if (quitAfterStop.current === request) {
        quitAfterStop.current = null;
        setQuitting({ error: error.message });
      }
    }
  };
  useEffect(() => {
    let live = true,
      timer;
    // A break shorter than a few seconds only makes this wait; one that lasts
    // is connectionError, which every place that shows a lost connection asks.
    const link = connection.current = workbenchConnection({
      send: (signal) => api("/status", undefined, undefined, {}, { signal, direct: true }),
      onChange: setConnectionError,
      watching: windowVisibleRef.current && !lockedRef.current,
    });
    const unfollow = followConnection(link);
    const poll = oneRead(async () => {
      if (!live) return;
      clearTimeout(timer);
      // Every read is refused while locked; unlocking polls at once.
      if (lockedRef.current) return;
      let jobRunning = false, refreshTerminals = false, answered = false, again = false;
      try {
        const next = await link.read();
        if (!live) return;
        answered = true;
        jobRunning = next.job.running;
        setStatus((previous) => (sameState(previous, next) ? previous : next));
        setStartRequest(pending => pending?.id && pending.id === next.job.id ? null : pending);
        if (
          !next.job.running &&
          next.job.id &&
          lastJob.current !== next.job.id
        ) {
          const before = lastJob.current;
          lastJob.current = next.job.id;
          if (!(await refreshSettings({ poll: true })) && live) lastJob.current = before;
        }
        if (next.ready) {
          const receivedScope = terminalLayoutScope(next, clientStorageKey("cage-terminal-splits"));
          const listRevision = terminalListRevision.current;
          const fetchBrowser = !next.environment_update_required && (!browserStreamReady.current || !initialized.current || browserRecheck.current);
          browserRecheck.current = false;
          const [browserResult, t] = await Promise.all([
            fetchBrowser ? api("/browser/tabs", undefined, undefined, {}, { signal: AbortSignal.timeout(SILENT_AFTER), direct: true }).then(result => {
              if (live) setBrowserError("");
              return result;
            }).catch(error => {
              // A read that did not get through says nothing about the
              // browser: the pages stay, and the next poll reads them.
              if (unreachable(error)) browserRecheck.current = true;
              else if (live) setBrowserError(error.message);
              return null;
            }) : null,
            api("/terminals", undefined, undefined, {}, { signal: AbortSignal.timeout(ANSWER_WITHIN), direct: true }),
          ]);
          if (!live) return;
          const b = browserResult ? readBrowserState(browserResult) : browserSnapshot.current;
          const legacyMetadata = readLocal(clientStorageKey("cage-tab-layout"), {})[next.environment_identity_directory || next.environment_directory || next.workspace] || {};
          for (const item of t) {
            const saved = legacyMetadata["terminal:" + item.id];
            if (!item.cli_session_id || item.metadata_set || !saved || (!saved.title && !saved.pinned)) continue;
            try {
              const updated = await api("/terminals/" + item.id + "/metadata", {
                ...(saved.title ? {title:saved.title} : {}), pinned:Boolean(saved.pinned),
              });
              Object.assign(item, {title:updated.title, custom_title:updated.custom_title, pinned:updated.pinned, metadata_set:true});
            } catch { /* Keep the existing local label until the host accepts it. */ }
          }
          if (!live) return;
          // A local edit confirmed after this GET started already owns newer tabs.
          if (listRevision !== terminalListRevision.current) {
            refreshTerminals = true;
            return;
          }
          browserSnapshot.current = b;
          setBrowser((previous) => (sameState(previous, b) ? previous : b));
          const returning = loginReturn.current;
          if (returning && !t.some(item => item.id === returning.session && item.kind === "claude-login" && !item.closed)) {
            loginReturn.current = null;
            const view = notificationViewRef.current;
            if (view.desktopOpen && !view.managementPage && !view.settingsOpen && view.activeDesktopID === returning.id) {
              if (returning.origin === "terminal") void view.select("terminal:" + returning.session);
              if (returning.origin === "accounts") {
                setDesktopOpen(false);
                setManagementPage("claude-accounts");
              }
            }
          }
          const logins = t.filter(item => item.background_login);
          const loginIDs = logins.filter(item => !item.closed && item.browser_instance_id).map(item => item.browser_instance_id);
          setBackgroundBrowsers(previous => sameState(previous, loginIDs) ? previous : loginIDs);
          const enrollment = accountLogin.current
            ? logins.find(item => item.id === accountLogin.current && (item.claude_account_id || "") === loginAccount.current)
            : logins.length === 1 ? logins[0] : undefined;
          if (enrollment) {
            accountLogin.current = enrollment.id;
            loginAccount.current = enrollment.claude_account_id || "";
            setEnrollmentID(enrollment.id);
            setEnrollmentAccountID(enrollment.claude_account_id || "");
          } else if (accountLogin.current) {
            const usingAccountBrowser = accountBrowserLogin.current === accountLogin.current;
            accountLogin.current = "";
            accountBrowserLogin.current = "";
            setEnrollmentID("");
            setEnrollmentAccountID("");
            void claudeProfiles.load();
            if (!usingAccountBrowser && tabsBeforeLogin.current === activeRef.current) setManagementPage("claude-accounts");
            tabsBeforeLogin.current = "";
          }
          const listed = [
            ...b.tabs,
            ...t.filter(item => !item.background_login).map((item) => ({
              ...item,
              id: "terminal:" + item.id,
              sessionId: item.id,
              terminalKind: item.kind,
              kind: "terminal",
            })),
          ];
          // The page the user reads or waits in stays: an ended terminal is
          // kept, or gives its place to its session's new one.
          const before = receivedScope === terminalTabsScopeRef.current ? layoutTabsRef.current : [];
          const successors = terminalSuccessors(before, listed);
          const all = [...listed, ...remainingTerminals(before, listed, keptTerminals.current, successors)];
          const shownID = successors.get(activeRef.current) || activeRef.current;
          notificationViewRef.current.takePlaces(successors);
          // The legacy client-wide tab remains the fallback when the environment
          // has no saved selection or its saved tab no longer exists.
          const restoredTab = receivedScope && receivedScope !== terminalTabsScopeRef.current
            ? savedLayoutTab(receivedScope, all) : "";
          terminalTabsScopeRef.current = receivedScope;
          const arrived = listed.filter(tab => [...successors.values()].includes(tab.id));
          setTabs((previous) => mergeTabs(arrived.reduce(withTerminal, previous), all.filter(tab => !closingHidden(tab.id))));
          setTerminalTabsScope(receivedScope);
          if (b.tabs.some(t => t.login && t.id === b.active) && !browserIds.current.has(b.active)) setManagementPage("");
          if (!browserDismissed.current && initialized.current && b.active && b.active !== activeRef.current && !browserIds.current.has(b.active)) {
            setDesktopOpen(false);
            setHome(false);
          }
          if (restoredTab) {
            setLayout({ active: restoredTab });
          } else if (
            !activeRef.current ||
            !all.some((item) => item.id === shownID) ||
            (!browserDismissed.current && initialized.current &&
              b.active &&
              !browserIds.current.has(b.active))
          ) {
            // Let split reconciliation promote the remaining pane on close.
            const activeExists = all.some(item => item.id === shownID);
            const splitGroup = terminalGroupsRef.current.find(tree => containsPane(tree, activeRef.current));
            const waitForNeighbor = splitGroup && adjacentTerminal(splitGroup, activeRef.current,
              new Set(t.map(item => "terminal:" + item.id)));
            if (browserDismissed.current && !activeExists && !waitForNeighbor) setHome(true);
            if (activeExists || (!layoutRef.current.other && !waitForNeighbor))
              setActive(b.active || all[0]?.id || "");
          }
          browserIds.current = new Set(b.tabs.map((item) => item.id));
          const focus = next.host_cli_browser;
          if (focus?.id && focus.id !== lastHostCLIFocus.current) {
            const tab = b.tabs.find(item => focus.tab ? item.id === focus.tab : item.id === b.active && item.login);
            if (focus.desktop_instance_id) {
              // A CLI sign-in in an account's own browser (upstream 67548fdf).
              const desktops = notificationViewRef.current.accountDesktops;
              const catalog = await desktops.refresh(true);
              const entry = catalog?.instances?.find(item => item.id === focus.desktop_instance_id);
              if (live && entry?.running && await desktops.act(entry, "focus")) {
                lastHostCLIFocus.current = focus.id;
                accountBrowserLogin.current = enrollment?.id || "";
                setSettingsOpen(false);
              }
            } else if (tab) {
              lastHostCLIFocus.current = focus.id;
              browserDismissed.current = false;
              setSettingsOpen(false);
              setManagementPage("");
              setDesktopOpen(false);
              setHome(false);
              setActive(tab.id);
            }
          }
          // The first list that the browser itself answered: one read from the
          // snapshot of before a stop holds the old tab ids.
          if (browserResult || !fetchBrowser) {
            initialized.current = true;
            setPagesRead(true);
          }
        } else {
          // A start or restart brings the browser's tabs back under new ids:
          // its first list is read as at launch, and opens no browser page
          // over the page the start was asked from (live test L06, 12-12).
          // The environment's scope stays the same across a restart, so the
          // scope change above does not see it.
          initialized.current = false;
          setPagesRead(false);
        }
      } catch (e) {
        // The status: link has named it. The terminals: their list stays as it
        // was and is read again. Anything else is an error of this page.
        again = unreachable(e);
        if (answered && !again && !e.status) reportDiagnostic("frontend", e);
      } finally {
        if (live)
          timer = setTimeout(
            poll,
            refreshTerminals ? 0 : again && windowVisibleRef.current ? RETRY_AFTER : jobRunning ? 1200 : windowVisibleRef.current ? 3000 : 15000,
          );
      }
    });
    (async () => {
      try {
        const token = location.hash.slice(1);
        if (token) {
          await api("/session", { token });
          history.replaceState(null, "", location.pathname);
        }
        const config = await api("/settings");
        window.dispatchEvent(new Event("cage-session-ready"));
        if (!live) return;
        setSettings(config);
        try {
          const proxyState = await api("/proxy");
          if (!live) return;
          setProxy(proxyState);
        } catch {
          // Network settings remain available when the core cannot be read.
        }
        refreshStatus.current = poll;
        await poll();
      } catch (e) {
        if (live) setFatal(e.message);
      }
    })();
    return () => {
      live = false;
      refreshStatus.current = null;
      clearTimeout(timer);
      unfollow();
      link.dispose();
    };
  }, []);
  // Before the reads that follow a window seen again, and unlocking.
  useEffect(() => { connection.current?.watch(windowVisible && !locked); }, [windowVisible, locked]);
  useEffect(() => {
    if (windowVisible) refreshStatus.current?.();
  }, [windowVisible]);
  useWorkbenchReady(Boolean(settings && status && !fatal && !connectionError));
  const notificationPrefsRef = useRef(defaultNotificationPreferences);
  const notificationDedupRef = useRef(null);
  if (!notificationDedupRef.current) notificationDedupRef.current = createNotificationDeduplicator();
  const desktopUpdatePromptingRef = useRef(false);
  const notificationViewRef = useRef({});
  notificationViewRef.current = {
    activeDesktopID,
    settingsOpen,
    managementPage,
    desktopOpen,
    viewingAccountDesktop,
    showHome,
    safetyOpen,
    dialog: dialog || quitDialog,
    job: status?.job,
    layout,
    tabs,
    select,
    takePlaces,
    accountDesktops,
    showLoginTab,
    showBrowserFailure,
    notify,
    tr,
  };
  useEffect(() => {
    const controller = new AbortController();
    api("/client/notifications", undefined, undefined, {}, { signal: controller.signal })
      .then((value) => {
        if (!controller.signal.aborted) {
          notificationPrefsRef.current = normalizeNotificationPreferences(value);
        }
      })
      .catch(() => {});
    const onUpdated = (event) => {
      notificationPrefsRef.current = normalizeNotificationPreferences(event.detail);
    };
    const onClicked = (event) => {
      const detail = event.detail || {};
      if (!detail.terminal_id) return;
      if (detail.connection_id && detail.connection_id !== getClientContext().connection_id) return;
      const state = notificationViewRef.current;
      const tabId = "terminal:" + detail.terminal_id;
      if (!state.tabs.some((item) => item.id === tabId)) return;
      state.accountDesktops.clear();
      setSettingsOpen(false);
      setSafetyOpen(false);
      setManagementPage("");
      setDesktopOpen(false);
      setHome(false);
      void state.select(tabId, true);
    };
    window.addEventListener("cage-notification-preferences", onUpdated);
    window.addEventListener("cage-notification-click", onClicked);
    return () => {
      controller.abort();
      window.removeEventListener("cage-notification-preferences", onUpdated);
      window.removeEventListener("cage-notification-click", onClicked);
    };
  }, []);
  useEffect(() => {
    // Notifications come only from this computer's own environment. A remote
    // host's terminals never raise banners on the client.
    const context = getClientContext();
    if (!liveReady || context.mode !== "local" || context.client_only) return;
    const stream = new EventSource(runtimeURL("/notifications/events"));
    stream.addEventListener("notification", (event) => {
      let detail;
      try {
        detail = JSON.parse(event.data);
      } catch {
        return;
      }
      const state = notificationViewRef.current;
      const overlayOpen = Boolean(
        state.settingsOpen ||
        state.managementPage ||
        state.desktopOpen ||
        state.viewingAccountDesktop ||
        state.showHome ||
        state.safetyOpen ||
        state.dialog,
      );
      const viewingTerminal = !overlayOpen && Boolean(
        detail.tab_id && (state.layout.active === detail.tab_id || state.layout.other === detail.tab_id),
      );
      if (!(isWindowFocused() && viewingTerminal)) setAttention(marks => markAttention(marks, detail));
      void dispatchDesktopNotification(detail, {
        prefs: notificationPrefsRef.current,
        viewState: { windowFocused: isWindowFocused(), viewingTerminal },
        nativeAvailable,
        native,
        tr: state.tr,
        connectionId: getClientContext().connection_id,
        dedup: notificationDedupRef.current,
        onFocus: (target) => {
          window.dispatchEvent(new CustomEvent("cage-notification-click", { detail: target }));
        },
      }).catch(() => {});
    });
    return () => {
      stream.close();
    };
  }, [liveReady, clipboardConnection]);
  useEffect(() => {
    if (!liveReady) return;
    const stream = new EventSource(runtimeURL("/browser/events"));
    stream.addEventListener("clipboard", (event) => {
      remote.current?.receiveCopy?.(JSON.parse(event.data));
    });
    // An account's browser asked to open, for a sign-in link the CLI opened
    // there (desktop-auth-browser.py): only its display's ID comes here.
    stream.addEventListener("account-browser", async (event) => {
      let id = "";
      try { ({ id } = JSON.parse(event.data)); } catch { return; }
      const desktops = notificationViewRef.current.accountDesktops;
      const catalog = await desktops?.refresh(true);
      const entry = catalog?.instances?.find(item => item.id === id && item.browser_profile);
      if (entry) await desktops.act(entry, entry.running ? "focus" : "browser");
    });
    // A sign-in page a program in the environment opened, or a page of a
    // program on an account's route (browser-agent.mjs /open-link): only its
    // ID comes here. It opens in the account's browser, which shows in
    // front; one that cannot open there opens nowhere else, and the browser
    // page says why.
    stream.addEventListener("account-link", async (event) => {
      let id = "";
      try { ({ id } = JSON.parse(event.data)); } catch { return; }
      const state = notificationViewRef.current;
      try {
        await state.showLoginTab(await api("/browser/account-link", { id }));
      } catch (error) {
        // Another window of the workbench took it.
        if (error.status !== 404) notificationViewRef.current.showBrowserFailure(error);
      }
    });
    stream.addEventListener("desktop-update", () => {
      const state = notificationViewRef.current;
      const decision = claudeDesktopUpdateEventAction({
        job: state.job,
        dialogOpen: Boolean(state.dialog),
        prompting: desktopUpdatePromptingRef.current,
      });
      if (decision === "ignore") return;
      if (decision === "busy") {
        notify(state.tr("另一个操作仍在进行，请稍候"), "info");
        return;
      }
      desktopUpdatePromptingRef.current = true;
      void confirm({
        ...CLAUDE_DESKTOP_UPDATE_CONFIRM,
        pendingLabel: "正在更新…",
        submit: async () => {
          await api("/claude-desktop/update", {});
          await refreshStatus.current?.();
        },
      }).finally(() => {
        desktopUpdatePromptingRef.current = false;
      });
    });
    stream.onopen = () => { browserStreamReady.current = true; };
    stream.onerror = () => { browserStreamReady.current = false; };
    stream.onmessage = (event) => {
      const b = readBrowserState(JSON.parse(event.data));
      setBrowserError("");
      if (b.desktopFocus === true) {
        const currentDesktops = notificationViewRef.current.accountDesktops;
        void (async () => {
          // The catalog loads lazily; without it a removed default Desktop
          // would be opened and fail to start.
          const catalog = currentDesktops?.catalog || await currentDesktops?.refresh?.(true);
          const target = fallbackDesktopInstance(catalog);
          if (target) {
            setSettingsOpen(false);
            // Shown, not started: a stopped one shows 未启动.
            void currentDesktops.act(target, "show");
          } else if (!catalog?.default_removed) {
            currentDesktops?.clear();
            setDesktopOpen(true);
            setHome(false);
            setSettingsOpen(false);
          }
        })();
      }
      const previousPair = browserSnapshot.current.split;
      const local = layoutRef.current;
      if (previousPair && !b.split && [local.active, local.other].includes(previousPair.left) &&
          [local.active, local.other].includes(previousPair.right)) {
        const survivor = b.tabs.some(tab => tab.id === local.active) ? local.active : local.other;
        setLayout({ active: survivor });
      }
      browserSnapshot.current = b;
      setBrowser((previous) => {
        const merged = { ...previous, ...b };
        return sameState(previous, merged) ? previous : merged;
      });
      for (const [id, closing] of closingTabs.current) {
        if (b.tabs.some(tab => tab.id === id)) continue;
        if (closing.answered) closingTabs.current.delete(id);
        else closing.gone = true;
      }
      setTabs((previous) => mergeBrowserTabs(previous, b.tabs.filter(tab => !closingHidden(tab.id))));
      const focusLogin = b.focus && b.tabs.some(tab => tab.id === b.active && tab.login);
      if (focusLogin) {
        if (accountLogin.current) tabsBeforeLogin.current = b.active;
        browserDismissed.current = false;
        setManagementPage("");
      }
      // A page an app opened is wanted, also after the browser was closed.
      if (b.active && b.focus && appPageShown.current) browserDismissed.current = false;
      if (!browserDismissed.current && b.active && b.focus) {
        setDesktopOpen(false);
        setHome(false);
        if (appPageShown.current) {
          appBeforeBrowser.current = appPageShown.current;
          setManagementPage("");
        }
      }
      if (b.appFocus && appBeforeBrowser.current) {
        setSettingsOpen(false);
        setPluginView(appBeforeBrowser.current);
        setManagementPage("plugin-view");
        appBeforeBrowser.current = "";
      }
      if (
        b.active && !closingHidden(b.active) &&
        ((!browserDismissed.current && b.focus) ||
          !activeRef.current ||
          (!layoutRef.current.other && !activeRef.current.startsWith("terminal:")))
      )
        setActive(b.active);
      browserIds.current = new Set(b.tabs.map((t) => t.id));
    };
    return () => {
      browserStreamReady.current = false;
      stream.close();
    };
  }, [liveReady]);
  useEffect(() => {
    if (!locked) refreshStatus.current?.();
  }, [locked]);
  useEffect(() => {
    if (current && current.kind !== "terminal")
      lastBrowserTab.current = current.id;
    document.title =
      (current?.title && current.title !== "新标签页"
        ? current.title + " · "
        : "") + "Cage lite";
    if (current && !current.incognito) rememberActive(active);
  }, [current?.id, current?.url, current?.title, current?.incognito, active, rememberActive]);
  useEffect(() => {
    if (!tailnetLogin) return;
    if (!status?.ready || managementPage || showHome || desktopOpen) {
      setTailnetLogin(null);
      return;
    }
    if (settingsOpen) return;
    const controller = new AbortController();
    let timer;
    const check = async () => {
      try {
        const state = await api("/tailscale", undefined, undefined, {}, { signal: controller.signal });
        if (controller.signal.aborted) return;
        if (!state.enabled) { setTailnetLogin(null); return; }
        if (["Running", "NeedsMachineAuth"].includes(state.backend) || state.return_id && state.return_id !== tailnetLogin.returnID) {
          setTailnetLogin(null);
          setManagementPage("tailscale");
          return;
        }
      } catch { /* A temporary connection failure can recover during authorization. */ }
      if (!controller.signal.aborted) timer = setTimeout(check, 1500);
    };
    void check();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [tailnetLogin, managementPage, settingsOpen, desktopOpen, showHome, status?.ready]);
  useEffect(() => {
    if (!managementPage) return;
    // Opened by itself, the page shows no focus ring: nobody pressed a key.
    document.getElementById(managementPage + "-title")?.focus(cameBack.current ? { focusVisible: false } : undefined);
    cameBack.current = false;
    const close = () => {
      if (!document.querySelector('[role="dialog"], .settings-page')) setManagementPage("");
    };
    document.addEventListener("cage-close-modal", close);
    return () => document.removeEventListener("cage-close-modal", close);
  }, [managementPage]);
  useEffect(() => {
    // Locked: no shortcuts, and the native menu and tray find no workbench
    // (desktop-entry.jsx quits at once, as before the workbench opened).
    if (locked) return;
    const key = (event) => {
      if (covered) return;
      // Workbench shortcuts can stop the event before remote input sees it.
      window.dispatchEvent(new Event("cage-input-interrupted"));
      const targetEl = event.target instanceof Element ? event.target : null;
      const inDesktopPane = Boolean(targetEl?.closest(".account-desktop-screen, .desktop-screen"));
      const inTerminal = Boolean(targetEl?.closest(".terminal-view, .xterm"));
      const intent = resolveWorkbenchShortcut(event, {
        isMac,
        inEnvironmentDialog: Boolean(document.querySelector("[data-environment-dialog]")),
        inBrowserDialog: Boolean(document.querySelector("[data-browser-dialog]")),
        hasDialog: Boolean(dialog),
        hasModal: Boolean(
          settingsOpen ||
          managementPage ||
          transfer ||
          operationLogOpen() ||
          safetyOpen ||
          promptShown ||
          projectDialog ||
          terminalChoice ||
          rename,
        ),
        inDesktopPane,
        inTerminal,
        hasProjectDialog: Boolean(projectDialog),
        hasRename: Boolean(rename),
        hasCurrentTab: Boolean(current),
        desktopOpen,
        switchTabCount: switchTabs.length,
      });
      if (!intent) return;
      if (intent.type === "close-modal") {
        event.preventDefault();
        event.stopImmediatePropagation();
        document.dispatchEvent(new Event("cage-close-modal"));
        return;
      }
      if (intent.type === "close-dialog") {
        event.preventDefault();
        event.stopImmediatePropagation();
        void finishDialog(false);
        return;
      }
      if (intent.type === "open-settings") {
        event.preventDefault();
        event.stopImmediatePropagation();
        openSettings();
        return;
      }
      if (intent.type === "show-favorites") {
        event.preventDefault();
        event.stopImmediatePropagation();
        document.dispatchEvent(new Event("cage-show-favorites"));
        return;
      }
      if (intent.type === "open-project") {
        event.preventDefault();
        event.stopImmediatePropagation();
        if (canOpenProject(availability)) setProjectDialog({ path: "" });
        return;
      }
      let handle, allowed = canUseBrowser(availability);
      if (intent.type === "new-page") handle = newPage;
      else if (intent.type === "new-incognito") handle = () => openBrowserPage(undefined, true);
      else if (intent.type === "add-favorite") handle = () => document.dispatchEvent(new Event("cage-add-favorite"));
      else if (intent.type === "show-history") handle = () => document.dispatchEvent(new Event("cage-show-history"));
      else if (intent.type === "new-terminal") {
        handle = newTerminalHere;
        allowed = canNewTerminal(availability);
      } else if (intent.type === "focus-address") {
        handle = () => {
          const input = browserHeaderOf(active)?.querySelector(".address-bar input");
          input?.focus();
          input?.select();
        };
      } else if (intent.type === "close-tab") {
        handle = () => closeTab(current);
        allowed = Boolean(current) && tabActions(availability, current).close;
      } else if (intent.type === "switch-index" || intent.type === "switch-relative") {
        const at = switchTabs.findIndex((t) => t.id === active);
        const tab = intent.type === "switch-index"
          ? intent.digit === 9 ? switchTabs.at(-1) : switchTabs[intent.digit - 1]
          : switchTabs[(at + intent.direction + switchTabs.length) % switchTabs.length];
        if (tab) handle = () => select(tab.id);
        allowed = Boolean(tab) && tabActions(availability, tab).select;
      }
      if (handle) {
        event.preventDefault();
        event.stopImmediatePropagation();
        // Each key asks its action's rule, as its buttons do
        // (action-availability.mjs): the browser's keys the browser's,
        // 新建终端 and closing or switching to a terminal theirs.
        if (allowed) void handle();
      }
    };
    window.addEventListener("keydown", key, true);
    window.cageEditAction = (command) => {
      const blocked = Boolean(
        covered ||
        settingsOpen ||
        transfer ||
        dialog ||
        quitDialog ||
        operationLogOpen() ||
        safetyOpen ||
        promptShown ||
        projectDialog ||
        terminalChoice ||
        rename
      );
      // An application page is a management page whose display takes the
      // native edit commands (select all, copy) like the account Desktop.
      const target = resolveDesktopEditTarget({
        blocked,
        showHome,
        pluginDesktopOpen: appPageOpen,
        managementPage,
        terminal,
        desktopOpen,
        pluginDesktopControl: pluginDesktopControl.current,
        terminalControl: current ? terminalControls.current.get(current.id) : null,
        accountDesktopControl: accountDesktopControl.current,
        remoteControl: remote.current,
      });
      return target?.edit(command) || false;
    };
    window.cageWorkbenchAction = async (command) => {
      window.dispatchEvent(new Event("cage-input-interrupted"));
      if (covered && command !== "quit") return;
      // Quitting still asks: such a dialog may not close.
      if (command !== "quit" && document.querySelector("[data-environment-dialog]")) {
        if (command === "closeTab") document.dispatchEvent(new Event("cage-close-modal"));
        return;
      }
      if (command === "settings" || command === "about") {
        if (command === "about" && !workbenchUp) return;
        if (!projectDialog && !rename && !dialog && !quitDialog) openSettings(command === "about" ? "about" : undefined);
        return;
      }
      // The tray menu: 启动环境 does what the start card's button does;
      // 停止环境 asks first, as the status bar's button does. Both act on the
      // state on screen only: not before it is read, nor once it cannot be.
      // An open dialog is answered first: replaced, what waits for its answer
      // would wait forever.
      if (["startEnvironment", "stopEnvironment"].includes(command) && (!workbenchUp || connectionError || modalOpen())) return;
      if (command === "startEnvironment") {
        void startHere();
        return;
      }
      if (command === "stopEnvironment") {
        if (canStop(availability)) void stop();
        return;
      }
      if (storageRecovery && ["openProject", "newTab", "newTerminal"].includes(command)) {
        openSettings("project");
        return;
      }
      if (command === "openProject") {
        if (
          canOpenProject(availability) &&
          !settingsOpen &&
          !managementPage &&
          !dialog &&
          !quitDialog &&
          !projectDialog &&
          !rename
        )
          setProjectDialog({ path: "" });
        return;
      }
      if (
        (settingsOpen || managementPage || dialog || quitDialog || projectDialog || terminalChoice || rename) &&
        ["newTab", "newTerminal"].includes(command)
      )
        return;
      if (command === "newTab" && canUseBrowser(availability)) await newPage();
      if (command === "newTerminal" && canNewTerminal(availability))
        await newTerminalHere();
      if (command === "closeTab") {
        if (document.querySelector("[data-browser-dialog]")) {
          document.dispatchEvent(new Event("cage-close-modal"));
          return;
        }
        if (dialog) {
          void finishDialog(false);
        } else if (
          settingsOpen ||
          managementPage ||
          transfer ||
          operationLogOpen() ||
          safetyOpen ||
          promptShown ||
          projectDialog ||
          terminalChoice ||
          rename
        )
          document.dispatchEvent(new Event("cage-close-modal"));
        else if (desktopOpen && accountDesktops.openings[activeDesktopID]?.phase === "failed") accountDesktops.dismiss(activeDesktopID);
        else if (desktopOpen) setDesktopOpen(false);
        else if (current && tabActions(availability, current).close) await closeTab(current);
      }
      if (command === "quit") {
        if (quitAfterStop.current) return;
        if (isRemoteClient() || (status && !connectionError && !status.vm_running && !busy)) {
          await quitDesktopOnly();
          return;
        }
        if (connectionError || fatal) {
          setQuitDialog({
            title: "退出 Cage lite",
            body: "工作台连接已中断，退出后环境里正在运行的任务将继续运行。",
            confirm: "仅退出桌面应用",
            resolve: (confirmed) => {
              if (confirmed) void quitDesktopOnly();
            },
          });
          return;
        }
        setQuitDialog({
          title: "退出 Cage lite",
          body: "停止环境时终端里正在运行的命令和 Claude Code 会话、浏览器、编辑器、Claude Desktop 将结束运行，请确认你的工作已保存。",
          confirm: "停止环境并退出",
          secondary: "保留运行并退出",
          resolve: async (result) => {
            if (result === "secondary") {
              await quitDesktopOnly();
            } else if (result) {
              await stopAndQuit();
            }
          },
        });
      }
    };
    return () => {
      window.removeEventListener("keydown", key, true);
      delete window.cageWorkbenchAction;
      delete window.cageEditAction;
    };
  }, [
    status,
    settingsOpen,
    managementPage,
    safetyOpen,
    promptShown,
    transfer,
    dialog,
    quitDialog,
    current,
    tabs,
    busy,
    active,
    accountDesktops.openings,
    activeDesktopID,
    connectionError,
    fatal,
    projectDialog,
    rename,
    showHome,
    savedTabs,
    selectedProject,
    desktopOpen,
    appPageOpen,
    viewingAccountDesktop,
    terminalChoice,
    setupProxy,
    guestSystem,
    orphaned,
    account,
    startRequest,
    workbenchUp,
    locked,
    covered,
  ]);
  const project = tr(projectName(contentWorkspace, groups, tr("新项目")));
  const tabLayoutKey = status?.environment_identity_directory || status?.environment_directory || status?.workspace;
  const metadata = { ...(savedTabs[tabLayoutKey] || {}), ...(privateTabMetadata[tabLayoutKey] || {}) };
  for (const tab of tabs) {
    if (tab.cli_session_id && tab.metadata_set) metadata[tab.id] = {
      ...metadata[tab.id], title:tab.custom_title || tab.title, pinned:Boolean(tab.pinned),
    };
  }
  const claudeLabels = new Map(claudeProfiles.accounts?.map((account) => [account.id, accountName(account, privacyMask)]));
  const claudeNumbers = new Map(claudeProfiles.accounts?.map(account => [account.id, account.number]));
  const terminalAccountName = (tab) => claudeLabels.get(tab.claude_account_id) ||
    (tab.terminalKind === "claude-login" ? "新账号登录" : tab.claude_account_id ? "Claude 账号" : "");
  const displayTabs = orderedTabs(tabs, metadata).map((tab) =>
    tab.claude_account_id || tab.terminalKind === "claude-login" ? { ...tab,
      claudeLabel: terminalAccountName(tab), claudeAccountNumber: claudeNumbers.get(tab.claude_account_id) } : tab);
  const browserTabs = displayTabs.filter((tab) => tab.kind !== "terminal");
  // Keep the ordinary browser view mounted across short terminal/settings
  // visits. Never retain private/login displays or an unhealthy environment.
  const retainBrowser = browserTabs.length > 0 && !browserTabs.some(tab => tab.incognito || tab.login || tab.routeScoped)
    && running && status.ready && !connectionError && !storageRecovery && !status.environment_update_required && !managementPage && !desktopOpen && !showHome;

  const switchTabs =
    terminal && !showHome
      ? displayTabs.filter(
          (tab) =>
            tab.kind === "terminal" && tab.workspace === current.workspace,
        )
      : dualBrowser ? browserTabs.filter(tab => current.id === rightId ? tab.id === rightId : tab.id !== rightId) : browserTabs;
  const renameTab = (tab) =>
    setRename({ id: tab.id, title: tabName({ ...tab, incognito: false }, metadata, project, tr) });
  // 保存名称 asks the rule of what it renames (button audit A4, B4, B5).
  const renameSavable = Boolean(rename) && canSaveName(availability, {
    project: rename.project, desktop: rename.desktop, session: rename.session,
    shared: Boolean(tabs.find(tab => tab.id === rename.id)?.cli_session_id),
  });
  const updateSharedMetadata = async (tab, changes) => {
    const updated = await api("/terminals/" + tab.sessionId + "/metadata", changes);
    terminalListRevision.current++;
    setTabs(list => list.map(item => item.id === tab.id ? {
      ...item, title:updated.title, custom_title:updated.custom_title, pinned:updated.pinned, metadata_set:true,
    } : item));
  };
  const pinTab = (id) => {
    const tab = tabs.find(tab => tab.id === id);
    if (tab?.cli_session_id) {
      void updateSharedMetadata(tab, {pinned:!metadata[id]?.pinned}).catch(error => notify(error.message, "error"));
      return;
    }
    changeTabMetadata({
      ...metadata,
      [id]: { ...metadata[id], pinned: !metadata[id]?.pinned },
    });
  };
  const persist = (key, value, setter) => {
    try {
      localStorage.setItem(clientStorageKey(key), JSON.stringify(value));
      setter(value);
    } catch {
      notify("未能保存界面偏好，请检查本地存储空间。", "error");
    }
  };
  const updateProjectAppearance = (paths, value) => {
    try {
      for (const path of paths) persistProjectAppearance(appearanceStorageKey, tabLayoutKey, path, value);
      setSavedProjectAppearance(readProjectAppearances(appearanceStorageKey));
      return true;
    } catch {
      notify("未能保存界面偏好，请检查本地存储空间。", "error");
      return false;
    }
  };
  const changeTabMetadata = (next) => {
    const currentPrivateIDs = new Set(tabs.filter(tab => tab.incognito).map(tab => tab.id));
    const privateIDs = new Set([...currentPrivateIDs, ...Object.keys(privateTabMetadata[tabLayoutKey] || {}).filter(id => id !== "order" && id !== "sessionOrder")]);
    const persistent = Object.fromEntries(Object.entries(next).filter(([id]) => !privateIDs.has(id)));
    if (next.order) persistent.order = next.order.filter(id => !privateIDs.has(id) && tabs.some(tab => tab.id === id));
    setPrivateTabMetadata(previous => ({ ...previous, [tabLayoutKey]: {
      ...Object.fromEntries(Object.entries(next).filter(([id]) => currentPrivateIDs.has(id))),
      ...(next.order ? { order: next.order } : {}),
    } }));
    persist(
      "cage-tab-layout",
      { ...savedTabs, [tabLayoutKey]: persistent },
      setSavedTabs,
    );
  };
  const reorder = (from, to, scopeOrder) => {
    if (scopeOrder) {
      const ids = new Set(scopeOrder);
      let index = 0;
      const order = displayTabs.map((tab) => ids.has(tab.id) ? scopeOrder[index++] : tab.id);
      changeTabMetadata({ ...metadata, order });
      return;
    }
    if (from === to) return;
    const order = displayTabs.map((tab) => tab.id).filter((id) => id !== from);
    order.splice(order.indexOf(to), 0, from);
    changeTabMetadata({ ...metadata, order });
  };
  const openedProject = async (path) => {
    await refreshSettings();
    await refreshStatus.current?.();
    setSelectedProject(path);
    setProjectDialog(null);
    setHome(true);
  };
  const savedProject = async () => {
    await refreshSettings();
    await refreshStatus.current?.();
    setProjectDialog(null);
  };
  useEffect(() => {
    if (status?.workspace) setSelectedProject(status.workspace);
  }, [status?.workspace]);
  // A tab a page opened keeps the place it first showed in (orderedTabs).
  const unplaced = unplacedOpened(tabs, metadata);
  useEffect(() => {
    if (unplaced) changeTabMetadata({ ...metadata, order: displayTabs.map((tab) => tab.id) });
  }, [unplaced, displayTabs.map((tab) => tab.id).join("\n")]);
  const dialogAnswer = (active) => active.checks ? { checks: dialogTicks(active) }
    : active.check ? { checked: Boolean(active.checked) } : undefined;
  const finishDialog = async (value) => {
    const activeDialog = dialog;
    if (!activeDialog || activeDialog.pending || dialogRef.current !== activeDialog) return;
    if (value === true && activeDialog.submit) {
      const pendingDialog = { ...activeDialog, pending: true, error: "" };
      displayDialog(pendingDialog);
      // The submit gets the answer the dialog resolves with.
      try { await activeDialog.submit(dialogAnswer(activeDialog)); }
      catch (error) {
        if (dialogRef.current === pendingDialog) {
          displayDialog({ ...pendingDialog, pending: false, error: error.message });
        }
        return;
      }
      // A newer dialog has answered this one already.
      if (dialogRef.current !== pendingDialog) return;
    }
    const resolve = activeDialog.resolve;
    displayDialog(null);
    // A dialog with a checkbox answers a confirmation with what was ticked;
    // one with a list of them, with each (a check whose required one is not
    // ticked counts as not ticked).
    resolve(value === true ? dialogAnswer(activeDialog) ?? value : value);
  };
  const finishQuit = (value) => {
    setQuitDialog(null);
    void quitDialog.resolve(value);
  };
  // One veil for the browser and the Desktop page (environment-veil.jsx):
  // the job's step under the state, the start and recover buttons.
  const environmentVeilFor = page => {
    const state = page === "browser" ? browserVeil : desktopVeil;
    const step = environmentBusy && status.job.message ? localizeBackendMessage(status.job.message, tr) : "";
    // 启动环境 here goes the way home and the tray go (startHere, button audit A3).
    return <EnvironmentVeil key={page} state={state}
      busy={state === "stopped" ? !canStart(availability) : !canRecoverBrowser(availability)}
      className={page === "desktop" ? "desktop-veil" : ""}
      detail={state === "stopped" ? vmEndReason(status.vm_end, tr) : veilDetail(tr(VEIL_TITLES[state]), step)}
      trouble={trouble} onTool={failureTool} job={environmentBusy ? status.job : null}
      onStart={() => void startHere()} onRecover={() => startEnvironment({})} />;
  };
  const sidebarButton = side => sidebarCollapsed && side !== "right" &&
    <ExpandSidebar mark={strongestAttention(attention)} peek={sidebarPeek.button} floating={sidebarPeek.open} onClick={() => persist("cage-sidebar-collapsed", false, setSidebarCollapsed)} />;
  const appHeader = appPageOpen ? { name: openPage.app.title || openPage.app.id, page: pluginView, button: sidebarButton(), onAway: setAppHeaderAway,
    running: Boolean(appsRunning.running[`${openPage.plugin}/${openPage.app.id}`]) } : null;
  const expandButton = tab => (split || visibleTerminalTree) && tab && <ExpandPane onClick={() => {
    if (visibleTerminalTree) setTerminalGroups(previous => previous.filter(tree => !containsPane(tree, tab.id)));
    setLayout({ active: tab.id });
    void select(tab.id);
  }} />;
  const leaveButton = tab => visibleTerminalTree && tab && containsPane(visibleTerminalTree, tab.id) && <LeavePane onClick={() => {
    const tree = visibleTerminalTree;
    const next = adjacentTerminal(tree, tab.id, new Set(treePanes(tree).filter(id => id !== tab.id)));
    setTerminalGroups(previous => removeTerminalPanes(previous, new Set([tab.id])));
    if (next && activeRef.current === tab.id) void select(next);
  }} />;
  const focusHeader = tab => {
    if (tab && tab.id !== activeRef.current) void select(tab.id, false);
  };
  const terminalHeader = (tab, firstSplitPane) => {
    const path = tab?.workspace || workspace;
    const account = tab?.claude_account_id && terminalAccountName(tab);
    const accountDetail = tab?.terminalKind === "claude-login" ? tr("登录 · {0}", account || tr("新账号"))
      : account ? tab.claude_account_source === "default" ? tr("Claude · {0}（启动时账号）", account) : `Claude · ${account}` : "";
    // The worktree is a segment of its own, outside the account control.
    const worktreeDetail = tab?.worktree ? tr("工作树 {0}", tab.worktree) : "";
    const detail = [accountDetail, worktreeDetail].filter(Boolean).join(" · ");
    const location = tab ? `heading-${tab.id}` : "heading";
    const accountHint = tab?.claude_account_source === "default"
      ? "此终端按启动时的普通终端登录标记。若普通终端已换号，请重新打开工作会话确认身份。" : accountDetail;
    const hint = accountHint === accountDetail ? detail : accountHint;
    return <TerminalHeader tab={tab} project={tr(projectName(path, groups, tr("新项目")))} metadata={metadata}
      contentWorkspace={path} terminalDetail={detail} terminalDetailHint={hint}
      account={tab?.cli_session_id && tab.terminalKind !== "claude-login" && <><SessionAccount header id={tab.cli_session_id}
        label={accountDetail || tr("Claude 账号")} hint={tr(accountHint)} request={switchAccount(tab)} paused={tab.paused} onConfirm={confirm}
        held={!canSwitchSessionAccount(availability)}
        onChanged={view => { if (view?.desktop_terminal_id && view.desktop_terminal_id !== tab.sessionId) void openSessionTerminal({id:tab.cli_session_id}); }} />
        {worktreeDetail && <span className="terminal-detail terminal-worktree" title={worktreeDetail}>{worktreeDetail}</span>}</>}
      availability={availability} progress={environmentBusy} onHome={() => setHome(true)} canSplit={running && tab && !tab.closed}
      onSplit={(side, anchor) => newSplit(tab, side, anchor)}
      sidebarButton={(!firstSplitPane || tab.id === firstSplitPane) && sidebarButton(paneSide(tab.id))}
      exitButton={<>{leaveButton(tab)}{expandButton(tab)}</>}
      location={location} triggerRef={!tab || tab.id === active ? terminalTrigger : undefined}
      menu={terminalMenuAt(location) || terminalMenuAt(location + "-right") || terminalMenuAt(location + "-bottom")} onClose={() => closeTab(tab)} />;
  };
  const recoverEditor = async tab => {
    if (!(await confirm({ title: "重启编辑器？", body: "编辑器里未保存的修改将丢失，请确认你的工作已保存。", confirm: "重启编辑器" }))) return;
    setRecoveringEditor(true);
    try { await api("/browser/editor-restart", { workspace: tab.workspace || workspace }); notify("编辑器已恢复", "success"); }
    catch (error) { notify(error.message, "error"); }
    finally { setRecoveringEditor(false); }
  };
  const paneTabs = tab => !dualBrowser ? browserTabs : browserTabs.filter(item =>
    item.id === tab.id || (tab.id === leftId && item.id !== rightId));
  // The account browsers Code sign-ins run in: the accounts page's, a host
  // command's and each login terminal's (upstream eeda42c2).
  const loginBrowsers = backgroundBrowsers.concat(tabs.filter(t => t.terminalKind === "claude-login" && !t.closed && t.browser_instance_id)
    .map(t => t.browser_instance_id));
  const loginWindows = (accountDesktops.catalog?.instances || []).filter(entry =>
    entry.running && entry.browser_profile && (loginBrowsers.includes(entry.id) ||
      (enrollmentID && entry.account_id === enrollmentAccountID)));
  const enrollmentWindow = enrollmentID ? loginWindows.find(entry => entry.account_id === enrollmentAccountID) : undefined;
  const browserHeader = tab => <BrowserHeader vault={passwordVault} onManageVault={() => openSettings("vault")} tab={tab} tabs={paneTabs(tab)} metadata={metadata}
    loginReturn={<LoginReturn key={tab.id + ":" + (tab.document || "")} tab={tab} windows={loginWindows} tabs={browserTabs}
      usable={canUseBrowser(availability)} select={select} focus={entry => accountDesktops.act(entry, "focus")}
      onCancelLogin={enrollmentID ? () => cancelAccountLogin().catch(error => notify(error.message, "error")) : undefined} />}
    vertical={browserTabLayout === "vertical"}
    availability={availability} progress={environmentBusy} focused={active === tab.id} compact={split} splitDrag={splitDrag}
    sidebarButton={sidebarButton(paneSide(tab.id))} exitButton={expandButton(tab)}
    triggerRef={tab.id === active ? terminalTrigger : undefined}
    location={split ? `heading-${tab.id}` : "heading"} menu={terminalMenuAt(split ? `heading-${tab.id}` : "heading")}
    back={tab.kind !== "browser-settings" && (browser.split?.history?.[tab.id]?.back ?? (tab.id === browser.active && browser.back))}
    forward={tab.kind !== "browser-settings" && (browser.split?.history?.[tab.id]?.forward ?? (tab.id === browser.active && browser.forward))}
    action={action} onSelect={select} onClose={closeTab} onCloseMany={closeTabs} onRename={renameTab} onPin={pinTab} onReorder={reorder}
    onNew={newPage} onNavigate={(address, bar) => navigate(tab.id, address, bar)} onOpen={openBrowserPage}
    onNewPrivate={() => openBrowserPage(undefined, true)} onNewRegular={() => openBrowserPage(undefined, false)}
    onSettings={openBrowserSettings}
    onReload={() => tab.kind === "browser-settings" ? setBrowserSettingsRevision(value => value + 1) : action("/browser/reload", { id: tab.id })}
    // Every pane's tools menu closes the browser, both panes side by side too.
    onCloseBrowser={closeBrowser}
    downloads={browserDownloads} onStatus={notify}
    onEditor={() => openEditor(tab.workspace || workspace)} recoveringEditor={recoveringEditor}
    onRecover={() => recoverEditor(tab)} onPageFocus={() => remote.current?.focus()} />;
  const dialogs = (
    <>
      <AppUpdateDialog updates={appUpdates} onStatus={setStatus} />
      {dialog && (
        <Modal
          title={dialogTitle(dialog, privacyMask)}
          anchor={dialog.anchor}
          onClose={dialog.pending ? undefined : () => finishDialog(false)}
          footer={
            <>
              <button disabled={dialog.pending} onClick={() => finishDialog(false)}>{tr(dialog.cancel || "取消")}</button>
              {dialog.secondary && (
                <button disabled={dialog.pending} onClick={() => finishDialog("secondary")}>
                  {tr(dialog.secondary)}
                </button>
              )}
              <button className={dialog.danger ? "primary danger" : "primary"} disabled={dialog.pending} onClick={() => finishDialog(true)}>
                {tr(dialog.pending ? dialog.pendingLabel : dialog.confirm)}
              </button>
            </>
          }
        >
          <div className="modal-body">
            {[dialogBody(dialog, privacyMask)].flat().map((line, index) => <p key={index}>{tr(line)}</p>)}
            {dialog.checks?.length > 0 && <div className="modal-checks">
              {dialog.checks.map(item => {
                const ticks = dialogTicks(dialog);
                const held = Boolean(item.requires) && !ticks[item.requires];
                return <label key={item.key} className={`modal-check${held ? " held" : ""}`}>
                  <input type="checkbox" checked={ticks[item.key]} disabled={dialog.pending || held}
                    onChange={event => {
                      if (dialogRef.current === dialog) displayDialog({ ...dialog, ticks: { ...dialog.ticks, [item.key]: event.target.checked } });
                    }} />
                  <span>{tr(item.label)}</span>
                  {item.detail && <span className="modal-check-detail">{item.detail}</span>}
                </label>;
              })}
            </div>}
            {dialog.check && <label className="modal-check">
              <span>{tr(dialog.check)}</span>
              <input type="checkbox" role="switch" checked={Boolean(dialog.checked)} disabled={dialog.pending}
                onChange={event => {
                  if (dialogRef.current === dialog) displayDialog({ ...dialog, checked: event.target.checked });
                }} />
            </label>}
            {dialog.error && <div className="error-message" role="alert"><SafetyMessage message={dialog.privateTitle
              ? accountRedactor({ accounts: claudeProfiles.accounts, detected: claudeProfiles.detected }, privacyMask)(dialog.error)
              : dialog.error} /></div>}
          </div>
        </Modal>
      )}
      {appDataMenu && <AppDataMenu anchor={appDataMenu.anchor} plugin={appDataMenu.page.plugin} app={appDataMenu.page.app}
        title={appDataMenu.page.title} running={Boolean(appsRunning.running[`${appDataMenu.page.plugin}/${appDataMenu.page.app.id}`])}
        onClose={() => setAppDataMenu(null)} onConfirm={confirm} onNotify={notify} />}
      {notice && <Notice key={noticeTurn} card={notice} onLeave={leaveNotice} onClose={closeNotice} />}
      {(quitting || quitDialog) && createPortal(
        // At the end of the page: never inert with it, and the last dialog
        // there. As a browser dialog, the question takes Ctrl+W and no other
        // shortcut. Under the lock it waits with the workbench: its answer
        // would not be sent before unlocking.
        <div className="quit-layer" inert={locked} data-browser-dialog={Boolean(quitDialog) || undefined}>
          {quitting && (
            <Modal
              title={quitting.error ? tr("未能完成退出") : tr("正在停止环境")}
              onClose={cancelAutomaticExit}
              footer={
                <>
                  <button onClick={cancelAutomaticExit}>
                    {quitting.error ? tr("留在 Cage lite") : tr("取消自动退出")}
                  </button>
                  <button onClick={quitDesktopOnly}>{tr("仅退出桌面应用")}</button>
                  {quitting.error && !quitting.desktopOnly && (
                    <button className="primary" onClick={stopAndQuit}>
                      {tr("重试停止并退出")}
                    </button>
                  )}
                </>
              }
            >
              <div
                className="modal-body"
                role={quitting.error ? "alert" : "status"}
              >
                <p>
                  {quitting.error ||
                    (connectionError
                      ? tr("正在恢复工作台连接，恢复后会继续确认停止结果。")
                      : tr("停止完成后 Cage lite 会自动退出。取消自动退出只保留窗口，环境仍会停止。"))}
                </p>
                {!quitting.error && (
                  <p className="spinner-line">
                    <LoaderCircle size={16} className="spin" />
                    {status?.job?.running
                      ? tr(status.job.message)
                      : tr("正在确认环境已停止…")}
                  </p>
                )}
              </div>
            </Modal>
          )}
          {quitDialog && (
            <Modal
              title={quitDialog.title}
              onClose={() => finishQuit(false)}
              footer={
                <>
                  <button onClick={() => finishQuit(false)}>{tr("取消")}</button>
                  {quitDialog.secondary && <button onClick={() => finishQuit("secondary")}>{tr(quitDialog.secondary)}</button>}
                  <button className="primary" onClick={() => finishQuit(true)}>{tr(quitDialog.confirm)}</button>
                </>
              }
            >
              <div className="modal-body"><p>{tr(quitDialog.body)}</p></div>
            </Modal>
          )}
        </div>,
        document.body,
      )}
    </>
  );
  if (fatal)
    return (
      <>
        <div className="boot-screen">
          <Shield size={36} />
          <h1>{tr("连接工作台")}</h1>
          <p>{fatal}</p>
          <p className="muted">
            {tr("请从 Cage lite 应用打开，或在终端运行") + " "}<code>cage desktop</code>。
          </p>
          <button
            className="primary"
            onClick={() =>
              nativeAvailable() ? native("reconnect") : location.reload()
            }
          >
            {tr("重新连接")}
          </button>
        </div>
        {dialogs}
      </>
    );
  if (!status || !settings)
    return (
      <>
        <StartupStage status={tr("正在连接工作区…")} />
        {dialogs}
      </>
    );
  const currentSidebarMax = maxSidebarWidth(typeof window !== "undefined" ? window.innerWidth : 0);
  const startSidebarResize = (event) => {
    if (event.button !== 0 || reorderedTap(event)) return;
    event.preventDefault();
    const rtl = document.documentElement.dir === "rtl";
    sidebarDrag.current = { pointerId: event.pointerId, startX: event.clientX, startWidth: shownSidebarWidth, rtl, latest: shownSidebarWidth };
    setSidebarResizing(true);
    try { event.currentTarget.setPointerCapture(event.pointerId); } catch { /* noop */ }
  };
  const moveSidebarResize = (event) => {
    const drag = sidebarDrag.current;
    if (!drag || drag.pointerId !== event.pointerId) return;
    const width = nextSidebarWidth(drag.startWidth, event.clientX - drag.startX, drag.rtl, window.innerWidth);
    drag.latest = width;
    setSidebarWidth(width);
  };
  const finishSidebarResize = (event) => {
    const drag = sidebarDrag.current;
    if (!drag || drag.pointerId !== event.pointerId) return;
    sidebarDrag.current = null;
    setSidebarResizing(false);
    try {
      if (event.currentTarget.hasPointerCapture?.(event.pointerId)) {
        event.currentTarget.releasePointerCapture(event.pointerId);
      }
    } catch { /* noop */ }
    persist("cage-sidebar-width", drag.latest, setSidebarWidth);
  };
  const resetSidebarWidth = () => {
    persist("cage-sidebar-width", clampSidebarWidth(DEFAULT_SIDEBAR_WIDTH, window.innerWidth), setSidebarWidth);
  };
  const onSidebarResizeKeyDown = (event) => {
    const rtl = document.documentElement.dir === "rtl";
    if (event.key === "ArrowLeft" || event.key === "ArrowRight") {
      event.preventDefault();
      const step = event.key === "ArrowRight" ? SIDEBAR_WIDTH_STEP : -SIDEBAR_WIDTH_STEP;
      const width = nextSidebarWidth(shownSidebarWidth, step, rtl, window.innerWidth);
      persist("cage-sidebar-width", width, setSidebarWidth);
    } else if (event.key === "Home") {
      event.preventDefault();
      persist("cage-sidebar-width", MIN_SIDEBAR_WIDTH, setSidebarWidth);
    } else if (event.key === "End") {
      event.preventDefault();
      persist("cage-sidebar-width", maxSidebarWidth(window.innerWidth), setSidebarWidth);
    } else if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      resetSidebarWidth();
    }
  };
  return (
    <SafetyChecklistContext.Provider value={() => setSafetyOpen(true)}>
    <NewTerminalAt.Provider value={terminalPress.phase === "busy" ? terminalPress.key : ""}>
    <div className={`app ${sidebarCollapsed ? "sidebar-collapsed" : ""}`}>
      <HostListInSidebar collapsed={sidebarCollapsed && !sidebarPeek.open} onExpand={() => persist("cage-sidebar-collapsed", false, setSidebarCollapsed)} />
      <div
        className={`workbench-shell ${sidebarResizing ? "sidebar-resizing" : ""}`}
        style={sidebarWidth === DEFAULT_SIDEBAR_WIDTH ? undefined : { "--sidebar-width": `${shownSidebarWidth}px` }}
        inert={settingsOpen || undefined}
      >
        {/* Collapsed, it stays as it is and floats out from 展开侧栏. */}
        <div className={sidebarPeek.className} inert={sidebarPeek.inert}>
          <WorkspaceSidebar
            attention={attention}
            onClaudeAccounts={() => setManagementPage("claude-accounts")}
            claudeAccountsOpen={managementPage === "claude-accounts"}
            tailscaleOpen={managementPage === "tailscale"}
            plugins={pluginsAvailable ? { model: hostPlugins, open: pluginSidebar, page: managementPage === "plugins" ? pluginPage : null,
              onOpen: () => setPluginSidebar(true), onBack: leavePlugins, onPage: openPluginPage,
              pages, pageOpen: managementPage === "plugin-view" ? pluginView : "",
              floatingOpen: floatingPages.map(page => page.key), onView: openPluginView,
              running: appsRunning.running, openings: appsRunning.openings, closing: closingApps, onStopApp: stopAppFromSidebar,
              onAppData: status?.vm_running && status?.ready ? openAppData : undefined } : null}
            updateAction={<AppUpdateButton updates={appUpdates} />}
            workspace={selectedProject || status.workspace}
            projects={projects}
            projectGroups={groups}
            projectOrder={savedProjectOrder[tabLayoutKey]}
            pinnedProjects={savedProjectPins[tabLayoutKey] || []}
            projectAppearances={savedProjectAppearance[tabLayoutKey] || {}}
            tabs={displayTabs}
            sessions={cliSessions.sessions.map(session => ({ ...session,
              claudeAccountNumber: claudeNumbers.get(session.account_id) }))}
            sessionError={cliSessions.error}
            sessionRefreshing={cliSessions.loading}
            onSessionRefresh={cliSessions.refresh}
            onProjectRefresh={projectFilesCached ? refreshProjectFiles : undefined}
            projectRefreshing={projectRefreshing}
            onSessionOpen={openSessionTerminal}
            openingSession={openingSession}
            sessionOpenError={sessionOpenError}
            onSessionOpenTool={sessionOpenTool}
            onSessionAccount={setSessionAccount}
            onSessionArchive={archiveSession}
            onSessionPin={pinSession}
            onSessionRename={session => setRename({id:session.id, title:session.title, session:true})}
            saved={metadata}
            active={managementPage ? "" : active}
            home={!managementPage && showHome}
            availability={availability}
            ready={status.ready}
            running={running}
            runtimeLabel={runtimeLabel}
            network={network}
            onHome={() => { setManagementPage(""); setDesktopOpen(false); setHome(true); }}
            onOpenProject={(path = "") => setProjectDialog({ path })}
            onSelect={select}
            onClose={closeTab}
            onRename={renameTab}
            onPin={pinTab}
            onDismissEndedTerminals={dismissEndedTerminals}
            onStopRunningTerminals={stopRunningTerminals}
            autoDismissHostTerminals={Boolean(settings?.auto_dismiss_host_terminals)}
            onAutoDismissHostTerminals={setAutoDismissHostTerminals}
            splitDrag={splitDrag}
            onProjectReorder={order => persist("cage-sidebar-project-order",
              { ...savedProjectOrder, [tabLayoutKey]: order }, setSavedProjectOrder)}
            onProjectPin={path => persist("cage-sidebar-project-pins",
              { ...savedProjectPins, [tabLayoutKey]: togglePinnedProject(savedProjectPins[tabLayoutKey], path) }, setSavedProjectPins)}
            onProjectRename={path => setRename({ id: path, title: projectName(path, groups), project: true, error: "" })}
            onProjectAppearance={(path, value) =>
              updateProjectAppearance([path], value)}
            onProjectEdit={path => setProjectDialog({ path, mode: "edit" })}
            onProjectRemove={path => setProjectDialog({ path, mode: "remove" })}
            onSessionReorder={(path, order) => changeTabMetadata({ ...metadata,
              sessionOrder: { ...metadata.sessionOrder, [path]: order } })}
            onProjectSelect={setSelectedProject}
            screenTerminals={screenTerminals}
            onNewTerminal={newTerminal}
            terminalMenuAt={terminalMenuAt}
            onBrowser={openBrowser}
            onTailscale={() => {
              setManagementPage("tailscale");
              if (window.matchMedia("(max-width: 520px)").matches) setSidebarCollapsed(true);
            }}
            desktopOpen={!managementPage && desktopOpen}
            onClaudeWeb={openClaudeWeb}
            claudeWebOpening={claudeWebPress.phase === "busy"}
            defaultDesktopRunning={defaultDesktopRunning}
            defaultDesktopOpening={defaultDesktopOpening}
            onDefaultDesktopStop={stopDefaultDesktop}
            accountDesktops={status.account_desktops_supported ? accountDesktops : null}
            onDesktopRename={(desktop) => setRename(renameUnderMask({ id: desktop.id, title: desktop.label ? desktopLabel(desktop) : "", desktop: true }, privacyMask))}
            onClaudeDesktop={async () => {
              // Stopped or starting: the page opens under its veil (10a).
              if (!running || desktopVeil === "starting" || desktopVeil === "stopping") {
                setManagementPage(""); setHome(false); setDesktopOpen(true);
                return;
              }
              // Installing, updating or opening: the default page with its
              // wait.
              if (desktopPageBusy) {
                accountDesktops.clear();
                setManagementPage(""); setHome(false); setDesktopOpen(true);
                return;
              }
              const catalog = accountDesktops.catalog || await accountDesktops.refresh(true);
              const target = fallbackDesktopInstance(catalog);
              if (target) {
                // Shown, not started: a stopped one shows 未启动.
                void accountDesktops.act(target, "show");
                return;
              }
              if (catalog?.default_removed) return;
              accountDesktops.clear();
              setManagementPage("");
              setHome(false);
              setDesktopOpen(true);
              setDefaultDesktopAsked((n) => n + 1);
            }}
            onEditor={openEditor}
            onSettings={openSettings}
            onAccountStatus={notify}
            toggle={sidebarCollapsed ? {
              state: sidebarPeek.open ? "floating" : "collapsed", label: tr("展开侧栏"), "data-sidebar-peek": "",
              onClick: () => persist("cage-sidebar-collapsed", false, setSidebarCollapsed),
            } : {
              state: "docked", label: tr("收起侧栏"), title: tr("收起侧栏"),
              onClick: (event) => { sidebarPeek.hidden(event); persist("cage-sidebar-collapsed", true, setSidebarCollapsed); },
            }}
          />
        </div>
        {!sidebarCollapsed && (
          <div
            className="sidebar-resize-handle"
            role="separator"
            tabIndex={0}
            aria-orientation="vertical"
            aria-label={tr("调整侧栏宽度")}
            aria-valuemin={MIN_SIDEBAR_WIDTH}
            aria-valuemax={currentSidebarMax}
            aria-valuenow={shownSidebarWidth}
            onPointerDown={startSidebarResize}
            onPointerUpCapture={rememberDragRelease}
            onPointerMove={moveSidebarResize}
            onPointerUp={finishSidebarResize}
            onPointerCancel={finishSidebarResize}
            onDoubleClick={resetSidebarWidth}
            onKeyDown={onSidebarResizeKeyDown}
          />
        )}
        <div className="workbench-main">
          {sidebarCollapsed && (appPageOpen ? appHeaderAway : desktopOpen && !managementPage && desktopHeaderAway) && !storageRecovery && !settingsOpen && (
            <SidebarCorner mark={strongestAttention(attention)} peek={sidebarPeek.button} floating={sidebarPeek.open} onClick={() => persist("cage-sidebar-collapsed", false, setSidebarCollapsed)} />
          )}
          {!managementPage && showHome && (sidebarCollapsed || homeBusy && !homeStarting) && (
            <div className="home-floating-chrome">
              {sidebarButton()}
              {homeBusy && !homeStarting && <div className="progress-line" />}
            </div>
          )}
          {/* The workbench's own connection: a veil over every page, which
              all show what was read before it ended. */}
          <WorkbenchLost reason={connectionError} overSettings={settingsOpen} />
          {managementPage && (
            <main className="management-page" aria-labelledby={appPageOpen ? undefined : managementPage + "-title"}
              aria-label={appPageOpen ? openPage.app.title || openPage.app.id : undefined}>
              {/* A plugin desktop application's page has the header of its
                  own, as Claude Desktop has: it is there while no picture
                  shows, and becomes the handle of the screen's title bar
                  (app-page-header.jsx). */}
              {!appPageOpen && <header className="chrome management-header">
                {sidebarButton()}
                <h1 id={managementPage + "-title"} tabIndex={-1}>{managementPage === "tailscale" ? "Tailscale" : managementPage === "plugins" && pluginPage ? pluginPageTitle(hostPlugins, pluginPage) : managementPage === "plugin-view" ? openPage?.title || tr("插件页面") : tr("Claude 账号管理")}</h1>
              </header>}
              <div className="management-content">
                {/* An application's page with the environment stopped, stopping
                    or starting: the Desktop page's veil, with 启动环境. */}
                {appPageOpen && desktopVeil && (!status.vm_running || trouble || desktopVeil === "stopping") ? <AppPage key={pluginView} {...appHeader} running={false}>
                  <AppPageHeader />{environmentVeilFor("desktop")}
                </AppPage>
                : appPageOpen ? <PluginDesktopApp key={`${currentClient.connection_id || "local"}:${pluginView}`}
                  plugin={openPage.plugin} app={openPage.app} icon={openPage.icon} status={status}
                  uploads={desktopFiles.uploads} downloads={desktopFiles.downloads}
                  visible={!settingsOpen} keyboard={status.keyboard}
                  systemClipboard={browser.capabilities?.systemClipboard !== false}
                  onStatus={notify} onFallback={(text, message) => setTransfer({ text, message })}
                  onConfirm={confirm} onTool={failureTool}
                  onControl={handlePluginDesktopControl}
                  onRunning={appsRunning.set} header={appHeader}
                  closing={closingApps.includes(`${openPage.plugin}/${openPage.app.id}`)}
                  onProjectOpened={async () => { await refreshSettings(); await refreshStatus.current?.(); }}
                  offline={Boolean(connectionError)} availability={availability} />
                : managementPage === "plugin-view" && pluginView.startsWith("app:") ? null
                : managementPage === "plugin-view" ? <PluginView key={`${currentClient.connection_id || "local"}:${pluginView}`} plugin={openPage?.plugin || pluginView.split("/")[0]} view={openPage?.view || { id: pluginView.split("/")[1] || "" }}
                  transfer={openPage?.standalone} asks={openPage?.asks} onStart={() => startEnvironment(startOptions())} onTool={failureTool}
                  onConfirm={confirm} onNotify={notify} onOpenUrl={async url => Boolean(await openBrowserPage(url, false))} />
                : managementPage === "plugins" ? pluginPage && <HostPluginsPanel model={hostPlugins} page={pluginPage} onPage={openPluginPage} status={status} onConfirm={confirm} /> : managementPage === "tailscale" ? <TailscalePanel status={status}
                  onOpenBrowser={async url => Boolean(await openBrowserPage(url, false))}
                  onOpenLogin={async (value) => {
                    const tab = await openBrowserPage(value.auth_url, false);
                    if (tab?.id) setTailnetLogin({ tabId: tab.id, returnID: value.return_id });
                    return Boolean(tab?.id);
                  }}
                  onConfirm={confirm} onInstall={async () => {
                    await action("/tailscale/install", {});
                  }} /> : <ClaudeAccountsPanel proxySources={proxy?.sources || []} ferryManaged={Boolean(status.ferry_managed)} ferryVia={proxy?.account_via_auto ? tr("自动前置") : proxy?.account_via || ""} desktopNetwork={status.account_desktops_supported} store={claudeProfiles} tabs={tabs} onConfirm={confirm}
                  running={status.vm_running} environmentBusy={busy || storageRecovery}
                  login={authorizeAccount} enrollmentID={enrollmentID} cancelLogin={cancelAccountLogin}
                  returnToLogin={enrollmentWindow && (() => accountDesktops.act(enrollmentWindow, "focus"))}
                  openAccountBrowser={status.account_desktops_supported ? openAccountBrowser : undefined}
                  settingsOf={accountSettings} onSettingsShown={clearAccountSettings}
                  openAccountDesktop={status.account_desktops_supported ? openAccountDesktop : undefined}
                  reopenImportedDesktop={reopenImportedDesktop}
                  runningDesktops={new Map((accountDesktops.catalog?.instances || []).filter(item => item.running).map(item => [item.id, item]))}
                  onLoginTab={showLoginTab} onLoginFailure={showBrowserFailure} onStatus={notify} terminalVisible={windowVisible && !settingsOpen}
                  onFerrySignIn={() => openSettings("network:ferry")} />}
              </div>
            </main>
          )}
          <main className={`workspace ${split || visibleTerminalTree ? "workspace-split" : ""}`} ref={workspaceBox} hidden={Boolean(managementPage)}
            style={{ "--split-left": `${100 * (dualBrowser && nativeSplit?.fraction || 0.5)}%` }}>
            <div aria-hidden="true" className={`split-drop-zone ${dropZone ? "shown" : ""}`} />
            {lastDrop.current && <div aria-hidden="true" style={lastDrop.current.style}
              className={`split-drop split-${lastDrop.current.side} ${dropTarget ? "shown" : ""} ${dropGlides ? "glides" : ""}`}>
              {lastDrop.current.pane
                ? { left: tr("向左拆分"), right: tr("向右拆分"), top: tr("向上拆分"), bottom: tr("向下拆分") }[lastDrop.current.side]
                : lastDrop.current.side === "left" ? tr("放到左侧") : tr("放到右侧")}
            </div>}
            {!storageRecovery && desktopOpen && <DesktopPanes
              ref={accountDesktopControl}
              defaultControl={remote}
              onActivePane={setActiveDesktopPane}
              model={accountDesktops}
              proxySources={proxy?.sources || []}
              ferryOff={Boolean(network.ferry)}
              ferryVia={proxy?.account_via_auto ? tr("自动前置") : proxy?.account_via || ""}
              authorizeAccount={authorizeAccount}
              enrollmentID={enrollmentID}
              enrollmentAccountID={enrollmentAccountID}
              loginBrowsers={loginBrowsers}
              cancelLogin={cancelAccountLogin}
              onTool={failureTool}
              ready={Boolean(status.ready)}
              availability={availability}
              visible={!settingsOpen && !managementPage}
              windowVisible={windowVisible}
              keyboard={status.keyboard}
              systemClipboard={browser.capabilities?.systemClipboard !== false}
              uploads={desktopFiles.uploads}
              downloads={desktopFiles.downloads}
              status={status}
              onProjectOpened={async () => { await refreshSettings(); await refreshStatus.current?.(); }}
              onStatus={notify}
              onConfirm={confirm}
              onSubmitted={() => refreshStatus.current?.()}
              onFallback={(text, message) => setTransfer({ text, message })}
              defaultRunning={defaultDesktopRunning}
              onDefaultStop={stopDefaultDesktop}
              headerButton={sidebarButton()}
              onHeaderAway={setDesktopHeaderAway}
              renderDefault={(focused, split) => <ClaudeDesktop
                uploads={desktopFiles.uploads}
                onProjectOpened={async () => { await refreshSettings(); await refreshStatus.current?.(); }}
                status={status} visible={!settingsOpen && !managementPage} remoteRef={remote} focused={focused} split={split}
                onStatus={notify} onFallback={(text, message) => setTransfer({ text, message })}
                refreshSignal={defaultDesktopSignal}
                openSignal={defaultDesktopAsked}
                onRunningChange={handleDefaultDesktopRunning}
                closing={defaultDesktopClosing}
                onTool={failureTool}
                onConfirm={confirm}
                offline={Boolean(connectionError)}
                availability={availability}
              />}
            />}
            {/* The browser page without a tab while the environment is not up. */}
            {browserPage && !(status.vm_running && browserVisible) && (
              <section className="pane-lane browser-lane browser-held">
                <header className="chrome management-header">{sidebarButton()}<h1>{tr("浏览器")}</h1></header>
                <div className="pane-body">{environmentVeilFor("browser")}</div>
              </section>
            )}
            {!storageRecovery && desktopOpen && desktopVeil && environmentVeilFor("desktop")}
            {status.environment_update_required && !busy && !(showHome && homeNotice) && (
              <div className="environment-update-banner" role="status">
                <span>{status.environment_update_error || tr("环境组件需要更新。请先保存编辑器中的文件。")}</span>
                {/* 更新环境组件 is in 关于 (environment-versions.jsx), not in 环境与恢复 (audit A4). */}
                <button onClick={() => openSettings("about")}>{tr("查看并更新")}</button>
              </div>
            )}
            {!storageRecovery && (status.vm_running || terminal) && (
              <>
                {(browserVisible || retainBrowser) && (
                  <section hidden={!browserVisible} className={`pane-lane browser-lane ${browserTabLayout === "vertical" ? "vertical-browser" : ""} ${dualBrowser ? "" : "split-" + paneSide(webPanes[0]?.id)}`}>
                    {browserTabLayout === "vertical" && <BrowserTabRail tabs={browserTabs} metadata={metadata}
                      active={liveBrowser?.id} availability={availability} splitDrag={splitDrag}
                      sidebarButton={sidebarButton(paneSide(webPanes[0]?.id))}
                      onSelect={select} onClose={closeTab} onCloseMany={closeTabs} onRename={renameTab} onPin={pinTab} onReorder={reorder}
                      onNew={newPage} />}
                    <div className="browser-headers">{webPanes.map(tab =>
                      <div key={paneSide(tab.id) || "single"} className="browser-header-cell" data-focused={active === tab.id}
                        onPointerDownCapture={() => focusHeader(tab)} onFocusCapture={() => focusHeader(tab)}>
                        {browserHeader(tab)}
                      </div>)}</div>
                    <div className="pane-body" onPointerDownCapture={() => {
                      if (!dualBrowser && liveBrowser?.id !== active) focusHeader(liveBrowser);
                    }}>
                      {status.ready && liveBrowser?.kind === "browser-settings" && <BrowserSettingsPage
                        key={`${liveBrowser.id}:${browserSettingsRevision}`} tab={liveBrowser} tabs={tabs}
                        currentHome={settings.browser_home_url} layout={browserTabLayout}
                        onLayoutChange={value => persist("cage-browser-tab-layout", value, setBrowserTabLayout)}
                        onSectionChange={openBrowserSettings}
                        onSaved={next => setSettings(previous => ({ ...previous, ...next }))}
                        onInternal={openInternalPage} onOpenPage={openSettingsPageResult} onConfirm={confirm} />}
                      {status.ready && <RemoteView ref={remote} retainWhileHidden={retainBrowser} visible={Boolean(liveBrowserVisible && !settingsOpen && liveBrowser?.kind !== "browser-settings")}
                        copyScope={webPanes.map(tab => `${tab.id}:${tab.document || ""}`).join("|")}
                        focused={!browserVeil && !browserLost && (dualBrowser || liveBrowser?.id === active)} keyboard={status.keyboard}
                        systemClipboard={browser.capabilities?.systemClipboard !== false}
                        tabId={liveBrowser?.id} onStatus={notify}
                        onFallback={(text, message) => setTransfer({ text, message })} />}
                      {browserVeil ? environmentVeilFor("browser")
                        : browserLost ? <Veil key="browser-lost" trouble title={tr(VEIL_TITLES.lost)} detail={browserError}
                          action={<button className="primary" onClick={() => { browserRecheck.current = true; refreshStatus.current?.(); }}>
                            <RefreshCw size={16} aria-hidden="true" />{tr("重试")}
                          </button>} />
                        : status.ready && !splitReady && <div className="view-overlay">{tr("正在调整浏览器布局…")}</div>}
                    </div>
                  </section>
                )}
                <TerminalSplitView tree={visibleTerminalTree} active={active}
                  visible={!desktopOpen && !showHome && (terminal || panes.some(pane => pane.kind === "terminal"))}
                  onResize={(id, ratio) => setTerminalGroups(previous => resizeTerminalSplit(previous, id, ratio))}>
                  {positions => tabs.filter(t => t.kind === "terminal").map(tab => {
                    const bounds = positions?.get(tab.id);
                    const visible = !desktopOpen && !showHome && (positions ? Boolean(bounds) : panes.some(pane => pane.id === tab.id));
                    return <section key={tab.id} className={`pane-lane terminal-lane split-${paneSide(tab.id)}`}
                      style={bounds && { ...bounds, right: "auto", bottom: "auto" }}
                      data-terminal-pane={tab.id} data-focused={active === tab.id} hidden={!visible}
                      onPointerDownCapture={event => { if (!event.target.closest("button, input, select")) focusHeader(tab); }}
                      onFocusCapture={event => { if (event.target.closest(".terminal-host")) focusHeader(tab); }}>
                      {visible && terminalHeader(tab, positions?.keys().next().value)}
                      <div className="pane-body">
                        <TerminalView
                          session={{ ...tab, id: tab.sessionId, paused: !tab.closed && cliSessions.sessions.some(s => s.id === tab.cli_session_id && s.paused) }}
                          onContinued={cliSessions.continued}
                          stopping={environmentStopping} onEnded={() => refreshStatus.current?.()}
                          onReopen={handedOver.current.has(tab.id) ? undefined : () => reopenEnded(tab)} onTool={failureTool}
                          held={(tab.cli_session_id ? canOpenSession : canNewTerminal)(availability) ? "" : "另一个操作仍在进行"}
                          onLoginTab={showLoginTab}
                          onLoginFailure={showBrowserFailure}
                          onOpenPage={url => openBrowserPage(url, false)}
                          onControls={(control) =>
                            control
                              ? terminalControls.current.set(tab.id, control)
                              : terminalControls.current.delete(tab.id)
                          }
                          visible={visible && windowVisible && !settingsOpen && !managementPage}
                          focused={active === tab.id}
                          onStatus={notify}
                        />
                      </div>
                    </section>;
                  })}
                </TerminalSplitView>
              </>
            )}
            {showHome && (
              <div className="welcome" data-environment={homeEnvironment}>
                {greeting && <HolidayScene />}
                <div className="welcome-content" style={homeLift ? { "--home-lift": homeLift + "px" } : undefined}>
                  {!greeting && <CageLogo className="welcome-logo" label="Cage lite" mood={homeCrab} hello={homeVisit} />}
                  {storageRecovery ? <>
                    <h1>{tr("环境存储需要恢复")}</h1>
                    <p className="welcome-subtitle"><SafetyMessage message={status.storage_recovery.error} /></p>
                    <p className="field-help">{tr("在设置中恢复环境存储后，再启动浏览器和终端。诊断包可以从同一页面导出。")}</p>
                    <button className="primary" onClick={() => openSettings("project")}>{tr("恢复环境存储")}</button>
                  </> : setupProgress ? <>
                    <h1>{status.job.error ? tr("环境安装未完成") : tr("正在安装环境")}</h1>
                    <SetupProgress job={status.job}
                      onStop={stop} onRetry={() => startEnvironment(status.job.kind === "guest-install" ? { guest_system: status.job.setup_progress.system } : {})}
                      onTool={failureTool} disconnected={Boolean(connectionError)} />
                  </> : status.storage_missing && status.local_vm_storage && !isRemoteClient() ? <>
                    <h1>{tr("环境目录已不存在")}</h1>
                    <p className="welcome-subtitle">{tr("登录状态已保留，原环境数据无法恢复")}</p>
                    <EnvironmentStorage status={status} onConfirm={confirm} />
                  </> : <>
                  {greeting ? <HomeGreeting key={homeVisit} name={account?.username} mood={homeCrab} quiet={Boolean(failureCard || trouble)} arrival={homeVisit} status={homeTransit ? <>
                    {homeTransitTitle && tr(homeTransitTitle)}
                    {!homeDetails && !homeDisplay && homeTransitTitle && homeTransitDetail.message && " · "}
                    {!homeDetails && !homeDisplay && homeTransitDetail.message && <SafetyMessage {...homeTransitDetail} />}
                    {homeBusy && !homeDetails && !homeDisplay && <StepTook job={status.job} />}
                  </> : null} /> : <>
                  <h1>
                    {homeBusy
                      ? status.job.kind === "stop"
                        ? tr("正在停止环境")
                        : status.job.kind === "storage"
                          ? tr("正在调整环境存储")
                        : status.job.kind === "safety"
                          ? tr("正在检查网络")
                        : status.job.kind === "project"
                          ? tr("正在打开项目")
                          : tr("正在准备环境")
                      : running
                        ? !status.ready
                          ? tr("环境正在连接")
                          : tr("环境已就绪")
                        : setupProxy
                          ? tr("为 Claude 准备独立工作区")
                          : <ProductName />}
                  </h1>
                  {/* One line under the title holds the job or connection
                      state, or else the steps while the environment is
                      stopped, so starting does not move the card. */}
                  <div className="welcome-status">
                  {homeTransit ? (
                    <p className="welcome-subtitle">
                      <SafetyMessage {...welcomeStatus(status, environmentBusy, network, tr)} />
                      {homeBusy && !homeDetails && <StepTook job={status.job} />}
                    </p>
                  ) : !running && (
                    <ol className="onboarding-steps" aria-label={tr("开始使用 Cage lite")}>
                      {["配置代理", "启动环境", "开始工作"].map(
                        (label, index) => (
                          <li
                            key={label}
                            aria-current={
                              index === (setupProxy ? 0 : 1)
                                ? "step"
                                : undefined
                            }
                          >
                            <span>{index + 1}</span>
                            {tr(label)}
                          </li>
                        ),
                      )}
                    </ol>
                  )}
                  </div>
                  </>}
                  <div className="start-project-box">
                    <div className="start-project-row">
                      <div className="environment-summary">
                        <span className="environment-shield-badge" aria-hidden="true">
                          <EnvironmentShield
                            healthy={networkHealthy(network, status.ready)}
                            warning={network.warning}
                            paused={network.paused}
                            outage={network.outage}
                            size={20}
                          />
                        </span>
                        <span className="environment-summary-copy">
                          <strong>{tr("隔离环境")}</strong>
                          {!homeStarting && <small className="environment-status-line">
                            <i className={`status-dot ${networkDot(network)}`} />
                            {homeBusy
                              ? homeDetails && status.job.steps?.length ? <span>{localizeBackendMessage(status.job.message, tr)}<StepCount job={status.job} /></span> : runtimeLabel
                              : running
                                ? tr(network.label)
                                : setupProxy
                                  ? tr("等待配置代理")
                                  : [tr("环境已停止"), !trouble?.ended && vmEndReason(status.vm_end, tr)].filter(Boolean).join(" · ")}
                          </small>}
                        </span>
                      </div>
                      {homeDetails ? <button type="button" className="home-job-details" onClick={openJobDetails}>{tr("查看详情")}</button> : <button
                        className="primary"
                        ref={showHome ? terminalTrigger : undefined}
                        data-terminal-location="start"
                        disabled={!homeAction(availability, { workspace }).enabled}
                        onClick={(event) => {
                          if (!running) void startHere();
                          else if (!status.ready) startEnvironment({});
                          else if (!workspace)
                            setProjectDialog({ path: "" });
                          else newTerminal(workspace, event.currentTarget);
                        }}
                      >
                        {homeBusy ? (
                          <LoaderCircle size={16} className="spin" />
                        ) : !running && setupProxy ? (
                          <Globe2 size={16} />
                        ) : !running ? (
                          <Power size={16} />
                        ) : !status.ready ? (
                          <RefreshCw size={16} />
                        ) : !workspace ? (
                          <FolderOpen size={16} />
                        ) : (
                          <NewTerminalIcon location="start" size={16}><TerminalSquare size={16} /></NewTerminalIcon>
                        )}
                        {homeBusy
                          ? tr("正在处理…")
                          : !running
                            ? setupProxy
                              ? tr("配置网络与代理")
                              : guestSystem?.pending ? tr("继续安装") : tr("启动环境")
                            : !status.ready
                              ? tr("恢复浏览器")
                              : !workspace
                                ? tr("打开项目")
                                : tr("新建终端")}
                      </button>}
                    </div>
                    <HomePaused open={Boolean(!connectionError && (network.ferry || running && (network.paused || networkResume.phase !== "idle")))} ferry={ferryWays} label={running && !homeStarting && !homeBusy ? "" : network.ferry?.label} phase={networkResume.phase}
                      note={pausedSince.note} job={status.job} held={resumeHeld} onResume={resumeNetwork} />
                    {!busy && !running && !account?.guest_system && status.local_vm_storage && !isRemoteClient() && <GuestSystemPicker system={guestSystem} onChange={setGuestSystem} onSettings={() => openSettings("project")} refresh={status.job?.running ? "" : status.job?.id} />}
                    <HomeProgress key={homeVisit} job={status.job} updates={appUpdates} />
                    {terminalMenuAt("start")}
                    {homeBusy && !homeDisplay && <StepEdge job={status.job} />}
                  </div>
                  {recentShown && <RecentSessions sessions={cliSessions.sessions}
                    projectLabel={path => tr(projectName(path, groups, tr("新项目")))}
                    onOpen={openRecentSession} opening={openingSession || resuming} onArchive={archiveSession} onPin={pinSession}
                    onRename={session => setRename({ id: session.id, title: session.title, session: true })} />}
                  </>}
                  {status.project_error && (
                    <div className="start-error" role="alert">
                      <strong>{tr("部分项目文件夹尚未连接")}</strong>
                      {status.project_errors?.length ? (
                        <ul className="project-connection-errors">
                          {status.project_errors.map(({ path, message, recovery }) => (
                            <li key={path}>
                              <strong>{tr(projectName(path, groups))}</strong>
                              <span className="project-error-path">{path}</span>
                              <p>{tr(message)}</p>
                              <ProjectRecovery recovery={recovery} disabled={!status.ready || busy}
                                onRetry={() => setProjectDialog({ path })} onSettings={() => openSettings("project")} />
                            </li>
                          ))}
                        </ul>
                      ) : <p>{tr(status.project_error)}</p>}
                    </div>
                  )}
                  {status.abandoned_guests?.length > 0 && (
                    <div className="start-error" role="status">
                      <strong>{status.abandoned_guests.map(name => ({ macos: "macOS", windows: "Windows", ubuntu: "Ubuntu" })[name] || name).join(" / ")}{" " + tr("环境已不再支持")}</strong>
                      {status.abandoned_environment && !running && status.local_vm_storage && !isRemoteClient() && (
                        <button
                          className="text-button"
                          disabled={busy}
                          onClick={async () => {
                            if (await confirm({
                              title: tr("保留旧 Ubuntu 环境并新建 Debian？"),
                              body: tr("旧 Ubuntu 环境将移到数据目录的 state/guests-removed 文件夹，Debian 环境将重新创建，旧环境里的文件和登录状态无法继承。"),
                              confirm: tr("保留并新建 Debian"),
                            })) startEnvironment({ set_aside_abandoned: true });
                          }}
                        >
                          {tr("保留旧 Ubuntu 环境并新建 Debian")}
                        </button>
                      )}
                    </div>
                  )}
                  {failureCard && endedJob.failure && <FailureCard failure={endedJob.failure} onTool={failureTool} busy={Boolean(connectionError)} onClose={trouble?.id === endedJob.id ? trouble.close : undefined} />}
                  {trouble?.ended && !storageRecovery && !setupProgress && <FailureCard key={trouble.id} failure={trouble.failure} onTool={failureTool} busy={Boolean(connectionError)} onClose={trouble.close} />}
                  {homeNotice && <FailureCard failure={homeNotice} onTool={failureTool} busy={Boolean(connectionError || network.rechecking)} />}
                  {/* After what the environment waits for: the settings wait for the user. */}
                  {status.settings_notice && <FailureCard failure={status.settings_notice} />}
                  {failureCard && !endedJob.failure && (() => {
                    const heading = endedJob.message ? localizeBackendMessage(endedJob.message, tr) : tr("本次操作未完成");
                    return <div className="start-error" role="alert">
                      <strong>{heading}</strong>
                      <FoldedText className="start-error-detail" text={withoutRepeatedLead(localizeBackendMessage(endedJob.error, tr), heading)} />
                      <div className="start-error-actions">
                        <SafetyChecklistButton message={endedJob.error} />
                        {status.can_restore && <button className="text-button" onClick={() => openSettings("project:restore")}>{tr("查看恢复选项")}</button>}
                      </div>
                    </div>;
                  })()}
                </div>
              </div>
            )}
          </main>
          <StatusBarHost overlay={settingsOpen}>
          <StatusBar {...{ sidebarCollapsed, managementPage, appUpdates, setSafetyOpen, status, endedJob, network, running, privacyMask, settings, openSettings, proxy, busy, connectionError, windowVisible, toast, toastCount, mic, audio, pluginsAvailable, hostModeOn, hostModeUnasked, pluginPage, openHostMode, restartPending, askRestart, discardRestart, gpuAcceleration, turnOffGpuAcceleration, restartEnvironment, stop, availability, pausedSince, resumeHeld, resumeNetwork, ferryWays, pageSays, runtime, homeVisible, stopPress, restartPress }} />
          </StatusBarHost>
        </div>
        {floatingPages.map((page, index) => (
          <FloatingPluginView
            key={`${clientConnectionId}:${page.key}`}
            page={page}
            stackIndex={index}
            zIndex={18}
            onFocus={() => focusFloatingPluginView(page.key)}
            onClose={() => closeFloatingPluginView(page.key)}
            onConfirm={confirm}
            onNotify={notify}
            onOpenUrl={async url => Boolean(await openBrowserPage(url, false))}
          />
        ))}
      </div>
      <BrowserUploads requests={status.ready ? browser.uploads : []} onStatus={notify} />
      {settingsOpen && (
        <SettingsPanel
          current={settings}
          status={status}
          workspace={workspace}
          initialSection={settingsSection}
          sectionRequest={settingsRequest}
          onClose={() => { setSettingsOpen(false); setSettingsCarryOn(""); }}
          onSaved={refreshSettings}
          onStatus={readStatus}
          onConfirm={confirm}
          appUpdates={appUpdates}
          carryOn={settingsCarryOn}
          // As home's 启动环境: the guest system's choice is read first (audit C4).
          onCarryOn={startHere}
          onTool={failureTool}
          availability={availability}
        />
      )}
      {projectDialog && (
        <ProjectDialog
          current={settings}
          status={status}
          initialPath={projectDialog.path}
          initialMode={projectDialog.mode || "browse"}
          onClose={() => setProjectDialog(null)}
          onSettings={() => { setProjectDialog(null); openSettings("project"); }}
          onOpened={openedProject}
          onSaved={savedProject}
          onRemoved={async (removed, workspace) => {
            const members = groups.find(group => group.workspace === removed)?.folders || [removed];
            const currentPins = savedProjectPins[tabLayoutKey] || [];
            if (currentPins.some(path => members.includes(path))) {
              persist("cage-sidebar-project-pins",
                { ...savedProjectPins, [tabLayoutKey]: currentPins.filter(path => !members.includes(path)) },
                setSavedProjectPins);
            }
            const currentOrder = savedProjectOrder[tabLayoutKey] || [];
            if (currentOrder.some(path => members.includes(path))) {
              persist("cage-sidebar-project-order",
                { ...savedProjectOrder, [tabLayoutKey]: currentOrder.filter(path => !members.includes(path)) },
                setSavedProjectOrder);
            }
            updateProjectAppearance(members, { color: "", icon: "" });
            await refreshSettings();
            await refreshStatus.current?.();
            if (members.includes(selectedProject)) setSelectedProject(workspace);
          }}
        />
      )}
      {shownRename && (
        <Modal
          title={rename.project ? tr("重命名项目") : rename.desktop ? tr("重命名 Desktop") : rename.session ? tr("重命名会话") : tr("重命名标签")}
          onClose={rename.saving ? undefined : () => setRename(null)}
          footer={
            <>
              <span className="save-note">{tr("仅修改工作台中显示的名称")}</span>
              <button disabled={rename.saving} onClick={() => setRename(null)}>{tr("取消")}</button>
              <button
                className="primary"
                form="rename-tab"
                type="submit"
                disabled={!rename.title.trim() || rename.saving || !renameSavable}
              >
                {tr("保存名称")}
              </button>
            </>
          }
        >
          <form
            className="modal-body project-form"
            id="rename-tab"
            onSubmit={async (event) => {
              event.preventDefault();
              if (!rename.title.trim() || rename.saving || !renameSavable) return;
              if (rename.project) {
                const group = groups.find(item => item.workspace === rename.id) || { workspace: rename.id, folders: [rename.id] };
                setRename((current) => current && { ...current, saving: true, error: "" });
                try {
                  await api("/projects/save", {
                    workspace: group.workspace,
                    name: rename.title.trim(),
                    folders: group.folders,
                  });
                  await refreshStatus.current?.();
                  setRename(null);
                } catch (error) {
                  setRename((current) => current && { ...current, saving: false, error: error.message });
                }
                return;
              }
              if (rename.desktop) {
                setRename((current) => current && { ...current, saving: true });
                try {
                  await accountDesktops.rename({ id: rename.id }, rename.title.trim());
                  setRename(null);
                } catch (error) {
                  setRename((current) => current && { ...current, saving: false });
                  notify(error.message, "error");
                }
                return;
              }
              if (rename.session) {
                try {
                  await api("/cli/sessions/" + rename.id + "/metadata", {title:rename.title.trim()});
                  sessionsChanged(); setRename(null);
                } catch (error) { notify(error.message, "error"); }
                return;
              }
              const tab = tabs.find(tab => tab.id === rename.id);
              if (tab?.cli_session_id) {
                try {
                  await updateSharedMetadata(tab, {title:rename.title.trim()});
                  setRename(null);
                } catch (error) { notify(error.message, "error"); }
                return;
              }
              changeTabMetadata({
                ...metadata,
                [rename.id]: {
                  ...metadata[rename.id],
                  title: rename.title.trim(),
                },
              });
              setRename(null);
            }}
          >
            <label htmlFor="tab-title">{rename.project ? tr("项目名称") : rename.desktop ? tr("Desktop 名称") : tr("标签名称")}</label>
            <input
              id="tab-title"
              // Modal focuses this first field after recording the trigger
              // (pencil, menu item or F2 row) so closing can restore focus.
              disabled={rename.saving}
              // The old name is replaced by typing a new one. Once, as the
              // dialog opens: the window coming back focuses the field again.
              ref={selectOldName}
              maxLength={100}
              value={rename.title}
              onChange={(event) =>
                setRename({ ...rename, title: event.target.value, error: "" })
              }
            />
            {rename.error && (
              <div className="error-message" role="alert">
                <SafetyMessage message={rename.error} />
              </div>
            )}
          </form>
        </Modal>
      )}
      {sessionAccount && (
        <Modal
          title={tr("用其他账号继续")}
          onClose={() => setSessionAccount(null)}
          footer={<button onClick={() => setSessionAccount(null)}>{tr("关闭")}</button>}
        >
          <div className="modal-body">
            <SessionAccount
              id={sessionAccount.id}
              request={desktopSessionRequest}
              onConfirm={confirm}
              held={!canSwitchSessionAccount(availability)}
              defaultOpen
              onChanged={async (view) => {
                sessionsChanged();
                if (view?.desktop_terminal_id) {
                  try {
                    const terminals = await api("/terminals");
                    const terminal = terminals.find(item => item.id === view.desktop_terminal_id && item.cli_session_id === sessionAccount.id);
                    if (terminal) showTerminal(terminal);
                  } catch (error) { notify(error.message, "error"); }
                  setSessionAccount(null);
                }
              }}
            />
          </div>
        </Modal>
      )}
      {transfer && (
        <Modal
          title={tr("文本传递")}
          onClose={() => setTransfer(null)}
          footer={
            <>
              <span className="save-note">{tr("仅在你的操作下传递文本")}</span>
              <button onClick={() => setTransfer(null)}>{tr("关闭")}</button>
              <button
                className="primary"
                onClick={() => {
                  // The dialog stays with the text when nothing could take it
                  // (upstream #1682); the account Desktop panes say why themselves.
                  const controller = resolveTextTransferTarget({
                    pluginDesktopOpen: appPageOpen,
                    desktopOpen,
                    pluginDesktopControl: pluginDesktopControl.current,
                    accountDesktopControl: accountDesktopControl.current,
                    remoteControl: remote.current,
                  });
                  if (controller?.pasteText(transfer.text)) setTransfer(null);
                  else if ((!desktopOpen && !appPageOpen) || !controller) notify(tr("粘贴连接未就绪，请重新连接画面后重试"), "error");
                }}
              >
                {tr("粘贴到 Cage lite")}
              </button>
            </>
          }
        >
          <div className="modal-body">
            <p>{tr(transfer.message)}</p>
            <textarea
              aria-label={tr("待传递文本")}
              className="transfer-text"
              value={transfer.text}
              onChange={(e) =>
                setTransfer({ ...transfer, text: e.target.value })
              }
            />
          </div>
        </Modal>
      )}
      {promptShown && <PausedPrompt key={pausedPrompt.url} anchor={pausedPrompt.anchor} url={pausedPrompt.url}
        status={status} network={network} checking={resuming} repairing={promptRepairs > 0} note={pausedSince.note} held={resumeHeld} ferry={ferryWays}
        onResume={networkResume.run} onTool={repairForPrompt} onClose={closePausedPrompt} onOpen={() => void openPausedAddress()} />}
      {safetyOpen && (
        <SafetyPanel
          status={
            connectionError
              ? {
                  ...status,
                  network_paused: false,
                  network_hold: "",
                  safety: {
                    ...status.safety,
                    gate: null,
                    error: "控制服务连接中断，无法确认当前外网状态",
                  },
                }
              : status
          }
          onClose={() => setSafetyOpen(false)}
          onSettings={openSettings}
          onOpenPage={openBrowserPage}
          resumePhase={networkResume.phase}
          pausedNote={pausedSince.note}
          clock12Hour={settings?.clock_12_hour}
          onCheck={checkNetwork}
          checkSending={networkResume.sending}
          onPause={pauseNetwork}
          pausing={pausePress.phase === "busy"}
          failed={safetyError}
          ferry={ferryWays}
        />
      )}
      {dialogs}
      <HostApprovalOverlay
        connectionKey={`${getClientContext().mode}:${getClientContext().connection_id}:${getClientContext().connection?.state || ""}`}
        onNotice={(text) => setToast(text, "error")}
        onUnanswered={(tab) => {
          if (!(isWindowFocused() && seenTerminals.split("\n").includes(tab))) setAttention(marks => markAttention(marks, { tab_id: tab, kind: "approval_expired" }));
        }}
        onAnswered={(scope) => { if (scope === "always" && pluginsAvailable) hostPlugins.refreshAfterGrant(); }}
      />
    </div>
    </NewTerminalAt.Provider>
    </SafetyChecklistContext.Provider>
  );
}
export default function Workbench() {
  return <AccountProvider><AppearanceProvider><AccountGate><InitializationGate><App /></InitializationGate></AccountGate></AppearanceProvider></AccountProvider>;
}

// The status bar (status-bar.jsx). Fixed items at both ends; items that come
// and go (update, microphone, 待重启, host mode, GPU 加速) sit together before the
// right-hand fixed items, the longest-lived nearest them, so none pushes a
// fixed button. The sidebar's reveal stays at the start, where the sidebar
// was (upstream 8bf7dae9, #1263).
function StatusBar(p) {
  const tr = useTranslation();
  const bar = useRef(null);
  const [items, setItem] = useStatusItems();
  // The latency test asks the settings page's rule (canTestLatency): the
  // running environment runs the core (audit C5).
  // Signed out of Ferry, its exit answers nothing: no test of it.
  const live = p.running && !p.ferryWays && canTestLatency(p.availability, p.running);
  const liveKey = `${p.proxy?.selected}:${p.proxy?.revision}:${p.running}:${p.busy}:${Boolean(p.connectionError)}`;
  // Speed only reads the core's counters, so it stays on while a job runs
  // (setup, Claude Desktop downloads); latency probes and waits for the job.
  const speedLive = p.running && !p.connectionError && p.windowVisible;
  const speedKey = `${p.proxy?.selected}:${p.proxy?.revision}:${p.running}:${Boolean(p.connectionError)}`;
  const folded = useFold(bar, [items, p.privacyMask]);
  const [menuAt, setMenuAt] = useState(null);
  // The place is not private: the mask hides addresses only.
  const place = [p.status.location?.country, p.status.location?.city].filter(Boolean).join(" · ");
  const chip = barNetwork(p.status, p.network, p.runtime);
  // The home page and its card say the rechecks of an outage. Elsewhere an
  // automatic one that failed changes nothing: the network item says it all.
  const quiet = outageRecheck(p.status, p.endedJob) && (p.homeVisible || (automaticRecheck(p.endedJob) && !p.endedJob.running));
  const clock = <EnvironmentClock timezone={p.settings.timezone} clock12Hour={p.settings.clock_12_hour} />;
  // One sample of each feeds the bar items, the bar's menu and the network popup.
  const latencySample = useLatencySampler({ enabled: live, revision: p.proxy?.revision, selected: p.proxy?.selected, key: liveKey });
  const rates = useSpeedSampler(speedLive, speedKey);
  const latency = <NetworkLatency enabled={live} sample={latencySample.sample} onRemeasure={latencySample.remeasure} />;
  const speed = <NetworkSpeed enabled={speedLive} rates={rates} />;
  const audio = <AudioControls audio={p.audio} />;
  // A right click anywhere on the bar opens its menu; one inside the menu,
  // which React bubbles here through the portal, does not move it.
  const openMenu = event => {
    if (!event.currentTarget.contains(event.target)) return;
    event.preventDefault();
    setMenuAt(statusMenuX(event));
  };
  return <footer ref={bar} className="status-bar" onContextMenu={openMenu}>
    <NetworkChip label={tr(chip.label)} stopped={chip.stopped} healthy={networkHealthy(p.network, p.status.ready)} warning={p.network.warning}
      outage={p.network.outage ? { reason: outageReason(p.status, tr), line: recheckLine(p.status, p.network, { clock12Hour: p.settings.clock_12_hour, tr }) } : null}
      paused={p.network.paused} pausedAt={p.ferryWays ? p.pausedSince.note : p.pausedSince.time} resumeHeld={p.resumeHeld} onResume={p.resumeNetwork}
      place={place} exitLines={statusExitLines(p.status, p.privacyMask, tr)}
      timezone={p.settings.timezone} timezoneAuto={Boolean(p.settings.auto_timezone)}
      udpOpen={p.running && p.network.mode === "open" && !p.status.network_error && p.status.safety?.udp?.state === "open"}
      anthropic={p.running && p.network.mode === "open" && !p.status.network_error ? p.status.safety?.anthropic : undefined}
      speedEnabled={speedLive} rates={rates} latencyEnabled={live} latencySample={latencySample} onSafety={() => p.setSafetyOpen(true)}
      onNetworkSettings={() => p.openSettings("network")} onRegionSettings={() => p.openSettings("region")} ferry={p.ferryWays} />
    <PrivacyMaskButton on={p.privacyMask} onChange={setPrivacyMasked} />
    {/* A folded slot is not on screen: it does not keep the samplers going. */}
    {items.latency && <span className="status-slot" data-fold="2" data-fold-key="latency">{React.cloneElement(latency, { watch: !folded.includes("latency") })}</span>}
    {items.speed && <span className="status-slot" data-fold="1" data-fold-key="speed">{React.cloneElement(speed, { watch: !folded.includes("speed") })}</span>}
    {/* Messages grow toward the start from here. */}
    <span className="status-spacer">
      <StatusActivity job={p.endedJob} quiet={quiet} toast={p.toast} toastCount={p.toastCount}
        running={p.running} ready={p.status.ready} remote={isRemoteClient()} page={p.pageSays} />
    </span>
    <span className="status-dynamic">
      {p.sidebarCollapsed && <AppUpdateButton updates={p.appUpdates} />}
      <MicrophoneIndicator mic={p.mic} />
      {p.running && p.restartPending.length > 0 && <RestartButton restarting={p.restartPress.phase === "busy" && p.restartPress.key === "pending"} pending={p.restartPending} usable={canRestartNow(p.availability)} onRestart={() => p.askRestart(p.restartPending)} onDiscard={p.discardRestart} />}
      {p.pluginsAvailable && p.hostModeOn && (
        <HostModeButton unasked={p.hostModeUnasked} onOpen={p.openHostMode}
          current={p.managementPage === "plugins" && p.pluginPage?.kind === "plugin" && p.pluginPage.name === "commands"} />
      )}
      {p.running && p.gpuAcceleration && <GpuAccelerationButton restarting={p.restartPress.phase === "busy" && p.restartPress.key === "gpu"} info={p.gpuAcceleration} onTurnOff={p.turnOffGpuAcceleration} canRestart={canRestartNow(p.availability)} onRestart={p.restartEnvironment} />}
    </span>
    {menuAt !== null && <StatusBarMenu at={menuAt} folded={folded} items={items} setItem={setItem}
      rows={{ latency, speed: <NetworkSpeed enabled={speedLive} rates={rates} />, clock, audio }} onClose={() => setMenuAt(null)} />}
    {items.audio && <span className="status-slot" data-fold="3" data-fold-key="audio">{audio}</span>}
    {items.clock && <span className="status-slot" data-fold="0" data-fold-key="clock">{clock}</span>}
    {/* One rule with the tray's 停止环境 (action-availability.mjs canStop). */}
    <button onClick={p.stop}
      disabled={!canStop(p.availability)}
      aria-busy={p.stopPress.phase === "busy" || undefined}
      title={tr("停止当前环境")}>
      <PressIcon busy={p.stopPress.phase === "busy"} size={12}><Power size={12} /></PressIcon>
      <span>{tr("停止环境")}</span>
    </button>
  </footer>;
}
