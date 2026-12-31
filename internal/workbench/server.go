package workbench

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/containerenv"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"github.com/Lee-xeo/Claude-Cage/internal/guestos"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/hostimage"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"github.com/Lee-xeo/Claude-Cage/internal/vmname"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

//go:embed web/*
var assets embed.FS

const cookieName = "cage_session"

type controlFile struct {
	Port       int                `json:"port"`
	Token      string             `json:"token"`
	PID        int                `json:"pid"`
	Controller ControllerIdentity `json:"controller"`
}
type Server struct {
	ferryWatch             ferryWatchState
	ferryBeat              ferryBeatState
	ferryStateMu           sync.Mutex
	ferryEvents            ferryEventsState
	ferryHop               ferryHopCache
	ferryCleanup           ferryCleanupState
	ferryRevokedAt         atomic.Int64
	ferryMoved             atomic.Pointer[ferryExitMoved] // ferry_use.go
	ferryTelemetry         ferryTelemetryState            // ferry_telemetry.go
	companySyncing         atomic.Bool                    // ferry_plugins.go
	ferryTelemetryAt       atomic.Int64                   // when it was turned on after the sign-in
	shellLoginWatch        shellLoginWatchState
	guestReboot            guestRebootState // guest_reboot.go
	desktopCatalogRevision atomic.Uint64
	versionsRevision       atomic.Uint64
	displayRate            atomic.Int64 // gpu_display.go
	gpuDisplayOff          atomic.Bool  // gpu_display.go
	versionsMu             sync.Mutex
	versions               *versionsReading
	desktopLoginWatch      desktopWatchState
	desktopAction          func(context.Context, string, claudeAccount, string) error
	accountWindowRun       func(context.Context, string) ([]byte, error)         // runs accountWindowScript, in tests
	desktopAppRunner       func(context.Context, desktopAppTarget, string) error // a plugin desktop application's job, in tests
	desktopAppOpRunner     func(context.Context, desktopAppTarget, string) error // its opening or closing, in tests
	desktopAppOps          desktopAppOpManager
	desktopAppExports      desktopAppExports
	desktopAppUpdates      desktopAppUpdates
	accountBrowserSend     func(context.Context, claudeAccount, string, bool) error
	accountBrowserResume   func(context.Context, claudeAccount) error // reopens a pending sign-in page, in tests
	desktopUnitState       func(string) (string, error)
	claudeDesktopHooks     *claudeDesktopTestHooks
	desktopViews           displayViewDemand
	desktopDisplayUpdate   func(bool) error
	browserTabReload       func(context.Context) error
	browserReloads         int // error-page tab reloads still running after a grant (browser_reload.go)
	browserViews           displayViewDemand
	accountBrowserViews    sync.Map // desktop instance ID -> *accountBrowserView
	accountBrowserUpdate   func(string, bool) error
	desktopStatus          desktopStatusCache
	agentNativeQueue       agentNativeQueue
	clipboardSelections    clipboardSelections
	clipboardCancel        context.CancelFunc
	clipboardDone          chan struct{}
	clipboardDesktop       string
	clipboardGuestSession  string
	agentAwake             agentAwakeController
	phones                 mobilePairing
	instanceID             string
	clientOnly             bool
	desktopEntry           bool
	appUpdateConfigPath    string
	windowOwners           map[int]bool
	remote                 *remoteGateway
	account                *localAccount
	// systemProofs are the system sign-ins the native launcher vouched for
	// (account_proof.go).
	systemProofs systemProofs
	// accountWipeGuest replaces the environment's part of a keyless reset
	// or a deletion in tests.
	accountWipeGuest func(context.Context) error
	// attachGuest replaces attach in tests.
	attachGuest func() error
	// accountWiping: a reset or a deletion is clearing sign-ins now and
	// closes the network itself if some are left (monitorSafety).
	accountWiping                                    atomic.Bool
	identity                                         ControllerIdentity
	guestManifest                                    *cage.GuestManifest
	guestUpdateRequired                              bool
	guestUpdateError                                 string
	storageRecoveryError                             string
	deletedStorageMissing                            bool
	deletedStorageDirectory                          string
	deletedStorageError                              string
	closing                                          bool
	shutdown                                         func()
	claudeAccounts                                   claudeAccountManager
	tokenUsage                                       tokenUsageService
	accountNetworks                                  accountNetworks
	accountMoves                                     accountMoves
	favoriteStore                                    favoriteStore
	diagnosticMu                                     sync.Mutex
	diagnosticReports                                eventBudget
	guestThemeMu                                     sync.Mutex
	tickets                                          sessionTickets
	browserControl                                   *browserClient
	browserTabOpens                                  int       // tab opens in progress; s.mu
	browserTabOpenSince                              time.Time // when the first of them began; s.mu
	browserTabOpenUntil                              time.Time // grace after the last one ended; s.mu
	guestLink                                        guestLink
	op                                               sync.RWMutex // shared only by the Claude Desktop install and the short operations beside it (op_shared.go)
	opShared                                         sync.Mutex   // one shared short operation at a time (op_shared.go)
	profile, configPath, exe, origin, token, session string
	mu                                               sync.Mutex
	preferences                                      Preferences
	preferencesSave                                  sync.Mutex       // one change of workbench.json at a time (updatePreferences)
	preferencesUnread                                error            // why workbench.json was not read at the start; s.mu (preferences_load.go)
	preferencesBad                                   string           // where the start set a damaged workbench.json aside
	applied                                          *appliedSettings // restart-time settings in use (restart_pending.go)
	jobs                                             jobManager
	desktopOnboardingUntil                           time.Time
	desktopOnboardingReleased                        bool
	ready                                            bool
	location                                         *Location
	exitProbeError                                   string
	locationError                                    string
	networkIntentError                               string
	networkPausedAt                                  time.Time // of the user's own pause; zero without one
	credentials                                      guestCredentials
	desktopFileOwners                                map[string]string
	terminals                                        terminalManager
	notifications                                    notificationHub
	mobileCLI                                        mobileCLIStore
	conversationMu                                   sync.Mutex
	conversationDiscovered                           conversationDiscovery       // guarded by conversationMu
	conversationUnchecked                            string                      // accounts that could not be checked; guarded by conversationMu
	conversationViews                                map[string]conversationView // guarded by conversationMu
	conversationGeneration                           atomic.Uint64
	historySyncing                                   atomic.Bool              // one background shared-history sync at a time
	accountRoutesPending                             atomic.Bool              // an account route goes in once the running job ends (applyAccountRoutesNow)
	accountRoutesWaiting                             atomic.Bool              // and one once that cuts no connection (accountRouteApplied)
	proxyStore                                       managedproxy.StoreReader // read-only monitor parses
	monitorTimingMu                                  sync.Mutex
	monitorTimingLogs                                map[string]monitorTimingLog
	mobileConnectMu                                  sync.Mutex
	audioClients                                     int
	audioInputClients                                int
	projectShares                                    map[string]*projectShare
	hostCLIUses                                      map[*hostCLIUse]bool
	hostCLIBrowser                                   hostCLIFocus
	hostTools                                        *hostTools
	hostToolsRemoved                                 bool
	// hostToolsConfigMu orders writes of the clients' entry (applyHostToolsConfig).
	hostToolsConfigMu sync.Mutex
	hostMarket        hostMarketCache
	hostMarketStats   hostMarketStatsCache
	hostGrants        *hostGrants
	hostGrantsOnce    sync.Once
	uiApprovals       uiApprovalBroker
	remoteApprovals   remoteApprovalHub
	clientBridge      serverClientPluginBridge
	// transfer is the migration plugin, which runs apart from hostTools.
	transfer transferPlugin
	// pluginSettingsMu serializes reading and writing plugin-settings.json.
	pluginSettingsMu sync.Mutex
	defaultPlugins   defaultPlugins
	// draftStoreOverride stands in for the guest extension-submissions folder in tests.
	draftStoreOverride string
	// safetyProbeControl stands in for the guest safety probe's SSH command in tests.
	safetyProbeControl func(context.Context, string) ([]byte, error)
	// probeUDPRoute stands in for cage.ProbeUDPRoute in tests.
	probeUDPRoute func(context.Context, cage.Config, string) (cage.UDPProbeResult, error)
	udpRoute      udpRouteState
	// probeAnthropic is cage.ProbeAnthropic on the server a window runs;
	// without it the line is not probed.
	probeAnthropic func(context.Context, cage.Config) (cage.AnthropicFailure, error)
	anthropicLine  anthropicLineState
	// tailnetTool stands in for the running Tailscale plugin in tests.
	tailnetTool             func(context.Context, string, json.RawMessage) (*mcp.CallToolResult, error)
	hostViewMu              sync.Mutex
	hostViewKeyData         []byte
	projectErrors           []projectShareError
	clientMounts            map[string]*guestClientMount
	clientWorkspace         string
	safety                  safetyState
	recovery                networkRecovery
	staticReturn            staticExitReturn
	locations               map[string]Location
	exitPlacements          exitpolicy.Placements
	monitorCancel           context.CancelFunc
	networkMonitorDone      chan struct{}
	projectOperationWaiters int
	monitorSafetyOp         sync.Mutex
	safetyOp                sync.Mutex
	networkPaused           bool
	// How this computer uses Ferry (ferry_use.go), under mu: a copy of what
	// ferry.json and the node store say; the route a try of Ferry's exits began
	// from (routeKey); and the node Ferry is reached through instead of the
	// route's 前置.
	ferryUse          ferryUse
	ferryUseMu        sync.Mutex   // One reading of the two files at a time; before mu.
	ferrySeen         atomic.Value // What ferryRememberExit kept last.
	ferryLeft         string
	ferryVia          string
	proxyNetworkLost  bool
	proxyNetworkRetry time.Time
	// proxyNetworkFailures counts automatic rebinds that failed in a row.
	proxyNetworkFailures int
	// proxyNetworkFailedOn is the physical interface those rebinds were for.
	proxyNetworkFailedOn   string
	pendingProxyRefresh    *pendingProxyRefresh             // Accessed by serialized proxy operations.
	deferredProxyRefreshes map[string]*deferredProxyRefresh // By source ID, under the operation lock, as above.
	proxyInterfaceLost     bool
	proxyInterfaceError    string
	proxyBindingCheck      proxyBindingCheck
	coreRestart            proxyCoreRestart
	bindRelay              bindRelayCheck
	checkCancel            context.CancelFunc
	lifeContext            context.Context
	lifeCancel             context.CancelFunc
	monitors               sync.WaitGroup
	activities             sync.WaitGroup
	closeOnce              sync.Once
	closeErr               error
	deviceReset            deviceResetHooks
	templateSpace          templateSpace
	abandonedVMState       func(context.Context, string) (bool, error)
	controlPublished       bool

	// guestUpdateGeneration changes whenever an attach, update or stop
	// decides guestUpdateRequired, so a slower version query cannot
	// overwrite a newer decision.
	guestUpdateGeneration uint64

	// projectPluginRestarts runs one project switch's plugin restarts at a time.
	projectPluginRestarts sync.Mutex
}

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
func equalSecret(a, b string) bool {
	return len(a) > 0 && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
func Serve(configPath string) error { return serve(configPath, false, "") }

func ServeClient(configPath string) error { return serve(configPath, true, "") }

// ServeDesktop is the desktop window's connection gateway. Its control lock and
// logs live separately from the workload it may later attach to.
func ServeDesktop(fullConfigPath string) error {
	return serve(desktopConfigPath(fullConfigPath), false, fullConfigPath)
}

func serve(configPath string, clientOnly bool, fullConfigPath string) (returned error) {
	store := diagnostics.New(filepath.Dir(configPath))
	diagnostics.SetDefault(store)
	if err := store.Clean(); err != nil {
		return err
	}

	diagnostics.Log("info", "controller", "service starting")
	defer func() { diagnostics.Log("info", "controller", "service stopped") }()
	profile := filepath.Dir(configPath)
	if err := host.EnsurePrivateDir(profile); err != nil {
		return err
	}
	lock, err := openControllerLock(profile, os.O_CREATE|os.O_RDWR)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = waitForControllerProbe(func() error { return lockController(lock) }, controllerLockContended); err != nil {
		if controllerLockContended(err) {
			return errors.New("此配置已有工作台服务正在运行")
		}
		return fmt.Errorf("无法锁定工作台控制文件: %w", err)
	}
	if err := host.ProtectFile(lock.Name()); err != nil {
		return err
	}
	// A record left by an unclean exit (Task Manager, a crash, a forced
	// restart) names a controller that is gone: holding the lock proves it.
	// Drop it before binding, so a launcher polling during startup does not
	// send its old token to this controller and give up on the 401 (#1183).
	if err := removeStaleControlRecord(profile); err != nil {
		return err
	}
	if err := store.ImportLegacy(filepath.Dir(configPath)); err != nil {
		diagnostics.Log("warn", "diagnostics", "legacy log import failed: "+err.Error())
	}
	exe, err := host.Executable()
	if err != nil {
		return err
	}
	listener, port, err := listenController(profile)
	if err != nil {
		diagnostics.Log("error", "controller", err.Error())
		return err
	}
	defer listener.Close()
	s := &Server{profile: profile, configPath: configPath, exe: exe, clientOnly: clientOnly, origin: fmt.Sprintf("http://localhost:%d", port), token: randomToken(), session: randomToken(), preferences: Preferences{Keyboard: defaultKeyboard(), AutoTimezone: true, AutoLanguage: true, BalancedDisplay: true, ProjectFileCache: true, GPUDisplay: defaultGPUDisplay(), GPUDisplayRestored: true}}
	s.probeAnthropic = cage.ProbeAnthropic
	s.jobs.decorate = s.ferryFailureTools
	s.jobs.ended = s.ferryNoteJob
	if !clientOnly && fullConfigPath == "" {
		suspected := s.bindRelaySuspected
		cage.InterfaceDialSuspected.Store(&suspected)
	}
	s.desktopEntry = fullConfigPath != ""
	s.appUpdateConfigPath = configPath
	if fullConfigPath != "" {
		s.appUpdateConfigPath = fullConfigPath
	}
	workload := !s.desktopEntry && !clientOnly
	if s.desktopEntry {
		if err = importDesktopConnections(filepath.Dir(fullConfigPath), profile); err != nil {
			return err
		}
		s.remote = newDesktopGateway(profile, NewDesktopLocalController(fullConfigPath, exe))
	} else {
		s.remote = newRemoteGateway(profile)
		s.remote.clientOnly = clientOnly
	}
	// A remote host's questions are asked in this computer's window first.
	s.remote.approvalAsks = remoteApprovalAsks{ui: s.uiApprovals.ask, wait: s.uiApprovals.wait, notice: s.uiApprovals.notice}
	defer s.uiApprovals.close()
	defer s.remote.close()
	if workload {
		if err = cage.RecoverStorage(context.Background(), profile, nil); err != nil {
			s.failStorageRecovery(err)
		}
		s.instanceID, err = ensureRemoteInstance(profile)
		if err != nil {
			return err
		}
		s.account, err = loadLocalAccount(profile)
		if err != nil {
			return err
		}
		// A keyless reset or a deletion cut short finishes clearing the
		// sign-ins this computer keeps before anything reads them.
		s.resumeAccountWipe()
		defer s.account.lock()
		defer func() { returned = errors.Join(returned, s.closeService()) }()
		s.loadPreferences()
		s.preferences.settleDisplay()
		managedproxy.SetOutboundInterface(s.preferences.OutboundInterface)
		if !s.storageRecoveryStatus().Required {
			if err = s.prepareEnvironment(); err != nil {
				return err
			}
			// One read for the home screen. Later polls reuse this snapshot.
			s.cacheDeletedStorage()
			// No job runs yet: an old environment left in a staging archive
			// is listed again before anything can move it.
			s.recoverDeviceResetArchives()
		}
		s.resumeAccountDataRemoval()
		// Invalid intent keeps the gate paused and its error visible in status.
		s.restoreNetworkIntent()
		s.readFerryUse()
		if s.preferences.Keyboard == "" {
			s.preferences.Keyboard = defaultKeyboard()
		}
		if _, e := os.Stat(configPath); os.IsNotExist(e) {
			if err = writePrivate(configPath, defaultConfig()); err != nil {
				return err
			}
		}
		s.bundledPlugins().ensure()
		if e := s.retireLocalProxyCore(); e != nil {
			// Revoke the gate even if the old process cannot be stopped.
			// Keep the workbench available for importing its replacement.
			s.safety.monitorError = "旧代理核心尚未停止，请迁移到远程节点后重新应用"
			diagnostics.Log("error", "proxy", "停止旧代理核心失败："+e.Error())
		}
		go func() {
			if e := managedproxy.SweepPreflight(profile); e != nil {
				diagnostics.Log("warn", "proxy", "清理遗留候选代理失败："+e.Error())
			}
		}()
		// A previously running VM cannot keep an unmanaged endpoint online.
		if cfg, e := loadConfig(configPath); e != nil || cfg.RequireManagedProxy(profile) != nil {
			_ = s.closeProxyGate("尚未配置有效节点")
		}
		if s.networkPaused {
			_ = s.closeProxyGate("网络保持暂停，请手动恢复后再联网")
		}
		s.ferryMoved.Store(loadFerryState(profile).ExitMoved)
		if use := s.syncFerryUse(); use.held {
			_ = s.closeProxyGate(ferryHeldReason(use)) // An environment found running.
		}
		if err := s.loadAgentAwake(); err != nil {
			diagnostics.Log("warn", "agent-awake", err.Error())
		}
		defer s.stopAgentAwake(false)
		s.startMonitors()
		if err = s.restorePhone(); err != nil {
			s.phones.status = "无法恢复手机配对，请移除旧记录后重试"
		}
		defer s.stopPhone()
	}
	s.identity, err = currentController()
	if err != nil {
		return err
	}
	if err = writePrivate(filepath.Join(profile, "control.json"), controlFile{Port: port, Token: s.token, PID: os.Getpid(), Controller: s.identity}); err != nil {
		return err
	}
	s.controlPublished = true
	if !workload {
		defer os.Remove(filepath.Join(profile, "control.json"))
	}
	serverErrors := store.Stream("http", "error")
	defer serverErrors.Close()
	server := &http.Server{ErrorLog: log.New(serverErrors, "", 0), Handler: s.handler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
	defer server.Close()
	shutdownDone := make(chan struct{})
	var shutdownOnce sync.Once
	s.shutdown = func() {
		shutdownOnce.Do(func() {
			defer close(shutdownDone)
			s.beginClose()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = server.Shutdown(ctx)
			_ = server.Close()
		})
	}
	signals, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	serveDone := make(chan struct{})
	defer close(serveDone)
	if s.desktopEntry {
		go s.watchDesktopOwners(serveDone)
	}
	go s.preReadHostMarket(serveDone)
	go func() {
		select {
		case <-signals.Done():
			s.shutdown()
		case <-serveDone:
		}
	}()
	err = server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		<-shutdownDone
		return nil
	}
	return err
}
func (s *Server) handler() http.Handler {
	mux := newDiscoverableMux()
	mux.HandleFunc("GET /api/agent/routes", func(w http.ResponseWriter, r *http.Request) {
		jsonReply(w, mux.routes())
	})
	s.agentRoutes(mux)
	s.agentNativeRoutes(mux)
	s.mobileCLIRoutes(mux)
	s.mobileSurfaceRoutes(mux)
	mux.HandleFunc("GET /api/agent-awake", s.agentAwakeSettings)
	mux.HandleFunc("POST /api/agent-awake", s.agentAwakeSettings)
	mux.HandleFunc("GET /api/mobile-pair", s.phoneStatus)
	mux.HandleFunc("POST /api/mobile-pair", s.pairPhone)
	mux.HandleFunc("DELETE /api/mobile-pair", s.removePhone)
	mux.HandleFunc("POST /api/mobile/device", s.reportPhoneDevice)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { jsonReply(w, map[string]bool{"ready": true}) })
	mux.HandleFunc("POST /api/launch", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Token         string `json:"token"`
			RemoteDesktop bool   `json:"remote_desktop,omitempty"`
			TrustedView   bool   `json:"trusted_view,omitempty"`
		}
		if !readJSON(w, r, &input) {
			return
		}
		if !equalSecret(input.Token, s.token) {
			http.Error(w, "Launcher refused", http.StatusUnauthorized)
			return
		}
		// Only the desktop entry hands its window the trusted-view proof. A
		// workload controller keeps that proof in launcher cookie jars.
		if input.TrustedView && (!s.desktopEntry || input.RemoteDesktop) {
			http.Error(w, "Launcher refused", http.StatusBadRequest)
			return
		}
		scope := ticketPlain
		switch {
		case input.RemoteDesktop:
			scope = ticketRemoteDesktop
		case input.TrustedView:
			scope = ticketTrustedView
		}
		ticket := s.issueScopedTicket(scope)
		jsonReply(w, launchResponse{ConfigPath: s.configPath, ClientOnly: s.clientOnly, DesktopGateway: s.desktopEntry, SessionID: desktopSessionID(), URL: s.origin + "/?launch=" + randomToken()[:8] + "#" + ticket, Controller: s.identity})
	})
	if s.desktopEntry || s.clientOnly {
		mux.HandleFunc("POST /api/handoff", s.handoffEntry)
	} else {
		mux.HandleFunc("POST /api/handoff", s.handoff)
		mux.HandleFunc("POST /api/desktop-local/trusted-login", s.localTrustedLogin)
		mux.HandleFunc("POST /api/desktop-local/system-proof", s.localSystemProof)
		mux.HandleFunc("POST /api/desktop-local/{action}", s.desktopLocalControl)
	}
	if s.desktopEntry {
		mux.HandleFunc("POST /api/desktop-owner", s.registerDesktopOwner)
	}
	mux.HandleFunc("POST /api/session", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			Token string `json:"token"`
		}
		if !readJSON(w, r, &v) {
			return
		}
		scope, ok := s.consumeScopedTicket(v.Token)
		if !ok {
			http.Error(w, "访问凭证无效，请从 Cage lite 应用重新打开。", http.StatusUnauthorized)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: s.cookieName(), Value: s.session, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 86400 * 30})
		switch scope {
		case ticketRemoteDesktop:
			http.SetCookie(w, &http.Cookie{Name: s.cookieName() + "-remote-desktop", Value: remoteDesktopProof(s.token), Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 86400 * 30})
		case ticketTrustedView:
			http.SetCookie(w, &http.Cookie{Name: s.cookieName() + "-desktop", Value: trustedViewProof(s.token), Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 86400 * 30})
		}
		jsonReply(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("GET /api/host-cli", s.hostCLI)
	mux.HandleFunc("GET /api/environment/initialization", s.initialization)
	mux.HandleFunc("POST /api/environment/initialization", s.initialization)
	mux.HandleFunc("GET /api/remote/manifest", s.remoteManifest)
	mux.HandleFunc("GET /api/projects/directories", s.projectDirectories)
	mux.HandleFunc("POST /api/input", s.remoteInput)
	mux.HandleFunc("GET /api/diagnostics", s.diagnosticStatus)
	mux.HandleFunc("GET /api/jobs/log", s.jobLog)
	mux.HandleFunc("POST /api/diagnostics/events", s.diagnosticEvent)
	mux.HandleFunc("GET /api/diagnostics/export", s.diagnosticExport)
	mux.HandleFunc("GET /api/claude-accounts", s.listClaudeAccounts)
	mux.HandleFunc("POST /api/claude-accounts", s.mutateClaudeAccounts)
	mux.HandleFunc("POST /api/claude-account-browsers", s.newAccountBrowser)
	mux.HandleFunc("GET /api/token-usage", s.usage().get)
	mux.HandleFunc("POST /api/token-usage", s.usage().mutate)
	mux.HandleFunc("GET /api/vault", s.vaultList)
	mux.HandleFunc("POST /api/vault", s.vaultMutation)
	mux.HandleFunc("POST /api/vault/browser", s.vaultBrowser)
	mux.HandleFunc("GET /api/account", s.accountStatus)
	mux.HandleFunc("POST /api/account/{action}", s.accountAction)
	mux.HandleFunc("GET /api/settings", s.getSettings)
	mux.HandleFunc("GET /api/network/interfaces", s.networkInterfaces)
	mux.HandleFunc("GET /api/host-tools", s.getHostTools)
	mux.HandleFunc("POST /api/host-tools", s.setHostTools)
	mux.HandleFunc("POST /api/host-tools/call", s.callHostTool)
	mux.HandleFunc("GET /api/host-tools/transfer-status", s.transferStatus)
	mux.HandleFunc("POST /api/host-tools/transfer-network", s.transferNetwork)
	mux.HandleFunc("GET /api/host-tools/market", s.getHostMarket)
	mux.HandleFunc("GET /api/host-tools/market/stats", s.getHostMarketStats)
	mux.HandleFunc("GET /api/host-tools/drafts", s.getHostPluginDrafts)
	mux.HandleFunc("GET /api/host-tools/drafts/file", s.getHostPluginDraftFile)
	mux.HandleFunc("POST /api/host-tools/drafts/install", s.installHostPluginDraft)
	mux.HandleFunc("POST /api/host-tools/drafts/discard", s.discardHostPluginDraft)
	mux.HandleFunc("GET /api/host-tools/sync", s.getHostPluginSync)
	mux.HandleFunc("POST /api/host-tools/sync", s.syncHostPlugin)
	mux.HandleFunc("POST /api/host-tools/approvals/channel", s.remoteApprovalChannel)
	mux.HandleFunc("GET /api/host-tools/approvals/events", s.hostApprovalEvents)
	mux.HandleFunc("POST /api/host-tools/approvals/{id}", s.hostApprovalRespond)
	mux.HandleFunc("POST /api/host-tools/client-bridge", s.remoteClientPluginBridge)
	mux.HandleFunc("GET "+hostPluginIconPath, s.hostPluginIcon)
	mux.HandleFunc("GET /api/client/approvals/events", s.hostApprovalEvents)
	mux.HandleFunc("POST /api/client/approvals/{id}", s.hostApprovalRespond)
	mux.HandleFunc("GET /api/client/about", s.appAbout)
	mux.HandleFunc("POST /api/client/about", s.appAbout)
	mux.HandleFunc("GET /api/client/language", s.interfaceLanguage)
	mux.HandleFunc("POST /api/client/language", s.interfaceLanguage)
	mux.HandleFunc("GET /api/client/notifications", s.notificationPreferences)
	mux.HandleFunc("POST /api/client/notifications", s.notificationPreferences)
	mux.HandleFunc("GET /api/notifications/events", s.notificationEvents)
	mux.HandleFunc("POST /api/projects/open", s.openProject)
	mux.HandleFunc("POST /api/projects/save", s.saveProject)
	mux.HandleFunc("POST /api/projects/remove", s.removeProject)
	mux.HandleFunc("POST /api/projects/refresh", s.refreshProjectFiles)
	mux.HandleFunc("POST /api/projects/client-share", s.guestClientShare)
	mux.HandleFunc("GET /api/projects/client-share", s.guestClientShare)
	mux.HandleFunc("GET /api/environment/versions", s.environmentVersions)
	mux.HandleFunc("POST /api/environment/device-check", s.deviceCheck)
	mux.HandleFunc("GET /api/environment/guest-profile", s.guestProfileOptions)
	mux.HandleFunc("POST /api/environment/guest-profile/preview", s.guestProfileOptions)
	s.registerCacheMaintenance(mux)
	s.registerDeviceReset(mux)
	mux.HandleFunc("GET /api/environment/guest-systems", s.guestInstallation)
	mux.HandleFunc("DELETE /api/environment/guest-systems", s.guestInstallation)
	mux.HandleFunc("GET /api/environment/storage", s.environmentStorage)
	mux.HandleFunc("POST /api/environment/storage", s.environmentStorage)
	mux.HandleFunc("POST /api/environment/storage/recover", s.recoverEnvironmentStorage)
	mux.HandleFunc("POST /api/environment/storage/reset", s.resetEnvironmentStorage)
	mux.HandleFunc("POST /api/display-density", s.displayDensity)
	mux.HandleFunc("GET /api/environment/resources", s.resourceStatus)
	mux.HandleFunc("POST /api/environment/resources", s.applyResources)
	mux.HandleFunc("POST /api/environment/update", s.updateEnvironment)
	mux.HandleFunc("POST /api/environment/tools", s.updateEnvironmentTools)
	mux.HandleFunc("GET /api/host/debian-mirrors", s.hostDebianMirrors)
	mux.HandleFunc("POST /api/host/debian-mirrors", s.chooseDebianMirror)
	mux.HandleFunc("GET /api/appearance", s.getAppearance)
	mux.HandleFunc("GET /api/favorites", s.serveFavorites)
	mux.HandleFunc("POST /api/favorites", s.serveFavorites)
	mux.HandleFunc("POST /api/appearance", s.saveAppearance)
	mux.HandleFunc("POST /api/appearance/guest-theme", s.syncGuestAppearance)
	mux.HandleFunc("POST /api/settings/probe", s.probe)
	mux.HandleFunc("POST /api/settings/dns-check", s.dnsCheck)
	mux.HandleFunc("GET /api/proxy", s.proxyStatus)
	mux.HandleFunc("GET /api/proxy/local-configs", s.proxyLocalConfigs)
	mux.HandleFunc("POST /api/proxy/delay", s.proxyDelay)
	mux.HandleFunc("POST /api/proxy/local-relay", s.proxyLocalRelay)
	mux.HandleFunc("GET /api/proxy/connections", s.proxyConnections)
	mux.HandleFunc("GET /api/proxy/logs", s.proxyLogs)
	mux.HandleFunc("POST /api/proxy/{action}", s.proxyMutation)
	mux.HandleFunc("GET /api/ferry", s.ferryStatus)
	mux.HandleFunc("GET /api/ferry/telemetry", s.ferryTelemetryView)
	mux.HandleFunc("GET /api/ferry/company", s.ferryCompanyView)
	mux.HandleFunc("POST /api/ferry/company/revoke", s.ferryCompanyRevoke)
	mux.HandleFunc("POST /api/ferry/company/help", s.ferryHelpSend)
	mux.HandleFunc("POST /api/ferry/login", s.ferryLogin)
	mux.HandleFunc("POST /api/ferry/logout", s.ferryLogout)
	mux.HandleFunc("POST /api/ferry/leave", s.ferryLeave)
	mux.HandleFunc("POST /api/ferry/exit", s.ferryExitAccept)
	mux.HandleFunc("POST /api/ferry/devices/revoke", s.ferryRevokeDevice)
	mux.HandleFunc("POST /api/settings", s.saveSettings)
	mux.HandleFunc("POST /api/restore", s.restore)
	mux.HandleFunc("POST /api/start", s.start)
	mux.HandleFunc("POST /api/stop", s.stop)
	mux.HandleFunc("POST /api/environment/restart", s.restartEnvironment)
	mux.HandleFunc("POST /api/environment/restart/discard", s.discardRestartPending)
	mux.HandleFunc("POST /api/safety/check", s.safetyCheck)
	mux.HandleFunc("POST /api/safety/close", s.pauseNetwork)
	mux.HandleFunc("GET /api/safety/report", s.safetyExport)
	mux.HandleFunc("GET /api/tailscale", s.tailnet)
	mux.HandleFunc("POST /api/tailscale/{action}", s.tailnet)
	mux.HandleFunc("GET /api/browser/tabs", s.browser)
	mux.HandleFunc("GET /api/browser/events", s.browserEvents)
	mux.HandleFunc("POST /api/browser/clipboard", s.browserClipboard)
	mux.HandleFunc("GET /api/browser/preferences", s.browserPreferences)
	mux.HandleFunc("POST /api/browser/preferences", s.browserPreferences)
	mux.HandleFunc("POST /api/browser/extensions/upload", s.browserExtensionUpload)
	mux.HandleFunc("GET /api/client/browser-extensions", s.localBrowserExtensions)
	mux.HandleFunc("POST /api/client/browser-extensions", s.localBrowserExtensions)
	mux.HandleFunc("POST /api/browser/account-link", s.browserAccountLink)
	mux.HandleFunc("POST /api/browser/{action}", s.browser)
	mux.HandleFunc("POST /api/input/image", s.imageInput)
	mux.HandleFunc("POST /api/input/text", s.textInput)
	mux.HandleFunc("POST /api/input/paste/start", s.pasteInputStart)
	mux.HandleFunc("POST /api/input/paste/cancel", s.pasteInputCancel)
	mux.HandleFunc("POST /api/input/files/{action}", s.fileInputAction)
	mux.HandleFunc("POST /api/input/files/{target}/{id}", s.fileInputUpload)
	mux.HandleFunc("GET /api/input/files/desktop/requests", s.desktopFileRequests)
	mux.HandleFunc("POST /api/input/files/desktop/open", s.desktopFileOpenAction)
	mux.HandleFunc("POST /api/browser/files/uploads/{id}", s.browserUpload)
	mux.HandleFunc("GET /api/browser/files/downloads/{id}", s.browserDownload)
	mux.HandleFunc("GET /api/browser/files/downloads/{id}/{action}", s.browserDownload)
	mux.HandleFunc("GET /api/browser/files/saved", s.savedBrowserDownloads)
	mux.HandleFunc("GET /api/browser/files/removed", s.removedBrowserDownloads)
	mux.HandleFunc("POST /api/browser/files/remove", s.removeBrowserDownloads)
	mux.HandleFunc("GET /api/vnc-credentials", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.ready {
			http.Error(w, "环境尚未就绪", 409)
			return
		}
		// The guest scrolls its page by the viewer's distance, outside the
		// display stream.
		jsonReply(w, map[string]any{"password": s.credentials.VNCPassword, "display_scale": s.credentials.DisplayScale, "dynamic_scale": s.credentials.DynamicScale, "pixel_wheel": true})
	})
	mux.HandleFunc("GET /api/vnc", s.vnc)
	mux.HandleFunc("GET /api/desktop-instances", s.desktopCatalog)
	mux.HandleFunc("POST /api/desktop-instances", s.newAccountDesktop)
	mux.HandleFunc("POST /api/desktop-instances/reopen-imported", s.reopenImportedDesktop)
	mux.HandleFunc("POST /api/desktop-instances/restore-default", s.restoreDefaultDesktop)
	mux.HandleFunc("DELETE /api/desktop-instances/{id}", s.deleteAccountDesktop)
	mux.HandleFunc("POST /api/desktop-instances/{id}/metadata", s.updateAccountDesktopMetadata)
	mux.HandleFunc("GET /api/desktop-instances/{id}/{action}", s.accountDesktop)
	mux.HandleFunc("POST /api/desktop-instances/{id}/{action}", s.accountDesktop)
	mux.HandleFunc("GET /api/desktop-apps/running", s.desktopAppsRunning)
	mux.HandleFunc("GET /api/desktop-apps/{plugin}/{app}/{action}", s.desktopApp)
	mux.HandleFunc("POST /api/desktop-apps/{plugin}/{app}/{action}", s.desktopApp)
	mux.HandleFunc("GET /api/claude-desktop", s.claudeDesktopStatus)
	mux.HandleFunc("GET /api/claude-desktop/vnc-credentials", s.claudeDesktopCredentials)
	mux.HandleFunc("GET /api/claude-desktop/vnc", s.claudeDesktopVNC)
	mux.HandleFunc("GET /api/claude-desktop/input", s.claudeDesktopInput)
	mux.HandleFunc("POST /api/claude-desktop/resize", s.claudeDesktopResize)
	mux.HandleFunc("POST /api/display/refresh", s.displayRefresh)
	mux.HandleFunc("POST /api/display/gpu", s.gpuDisplaySwitch)
	mux.HandleFunc("POST /api/claude-desktop/cancel", s.claudeDesktopCancel)
	mux.HandleFunc("GET /api/claude-desktop/window", s.claudeDesktopWindow)
	mux.HandleFunc("GET /api/claude-desktop/data", s.claudeDesktopData)
	mux.HandleFunc("GET /api/claude-desktop/update", s.claudeDesktopUpdate)
	mux.HandleFunc("POST /api/claude-desktop/{action}", s.claudeDesktopAction)
	mux.HandleFunc("GET /api/terminals", s.listTerminals)
	mux.HandleFunc("GET /api/audio", s.audio)
	mux.HandleFunc("GET /api/audio/input", s.audioInput)
	mux.HandleFunc("GET /api/clipboard", s.sharedClipboard)
	mux.HandleFunc("POST /api/clipboard/files", s.clipboardArchive)
	mux.HandleFunc("GET /api/clipboard/files/{id}", s.clipboardArchive)
	mux.HandleFunc("DELETE /api/clipboard/files/{id}", s.clipboardArchive)
	mux.HandleFunc("POST /api/terminals", s.newTerminal)
	mux.HandleFunc("POST /api/terminals/dismiss-ended", s.dismissEndedTerminals)
	mux.HandleFunc("POST /api/terminals/stop-running", s.stopRunningTerminals)
	mux.HandleFunc("POST /api/terminals/auto-dismiss", s.terminalAutoDismiss)
	mux.HandleFunc("DELETE /api/terminals/{id}", s.closeTerminal)
	mux.HandleFunc("POST /api/terminals/{id}/login-link", s.terminalLoginLink)
	mux.HandleFunc("POST /api/terminals/{id}/metadata", s.terminalSessionMetadata)
	mux.HandleFunc("GET /api/terminals/{id}/stream", s.terminalStream)
	web, _ := fs.Sub(assets, "web")
	mux.Handle("GET /", http.FileServer(http.FS(web)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin, err := url.Parse(s.origin)
		if err != nil || r.Host != origin.Host {
			http.Error(w, "Host refused", 403)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self' ws://"+origin.Host+"; img-src 'self' data: blob:; media-src 'self' blob:; font-src 'self'; object-src 'none'; frame-src "+s.origin+hostViewPrefix+"; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		if (r.Method != "GET" && r.Method != "HEAD") || strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			if r.Header.Get("Origin") != s.origin {
				http.Error(w, "Origin refused", 403)
				return
			}
		}
		// A plugin's page belongs to the currently selected workload (local or
		// sandbox-proxied from the active remote host), and sets its own headers.
		if strings.HasPrefix(r.URL.Path, hostViewPrefix) {
			if s.routeRemotePluginView(w, r) {
				return
			}
			s.servePluginView(w, r)
			return
		}
		// Launcher-token routes are handled only by this listener, never by a
		// selected workload. They perform their own authentication.
		if strings.HasPrefix(r.URL.Path, "/api/desktop-local/") || r.URL.Path == "/api/desktop-owner" {
			if (strings.HasPrefix(r.URL.Path, "/api/desktop-local/") && (s.desktopEntry || s.clientOnly)) || (r.URL.Path == "/api/desktop-owner" && !s.desktopEntry) {
				http.NotFound(w, r)
				return
			}
			mux.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/api/remote/manifest" && (s.desktopEntry || s.clientOnly) {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/api/session" && r.URL.Path != "/api/launch" && r.URL.Path != "/api/handoff" {
			c, e := r.Cookie(s.cookieName())
			if e != nil || !equalSecret(c.Value, s.session) {
				http.Error(w, "请从 Cage lite 应用重新打开工作台", 401)
				return
			}
			// The desktop entry serves this computer's own window only, never
			// a web browser: the window proof, which only the
			// native launcher's ticket and processes holding this entry's
			// private record carry (controllerClient.openSession), is needed
			// for every request past the bootstrap above.
			if s.desktopEntry && !s.hasTrustedView(r) {
				http.Error(w, errProofLocalOnly.Error(), http.StatusForbidden)
				return
			}
		}
		// Shell preferences and metadata belong to this computer, even while an
		// SSH workload is selected. They use local session authentication.
		// Approval questions are this computer's too: asked in its own window.
		if r.URL.Path == "/api/client/about" || r.URL.Path == "/api/client/language" || r.URL.Path == "/api/client/notifications" ||
			strings.HasPrefix(r.URL.Path, "/api/client/approvals/") {
			mux.ServeHTTP(w, r)
			return
		}
		if !s.desktopEntry && !s.clientOnly && strings.HasPrefix(r.URL.Path, "/api/") {
			if _, err := guestos.LoadInstallation(s.profile); err != nil {
				http.Error(w, "安装记录无法读取，请保留现有数据", http.StatusConflict)
				return
			}
		}
		if strings.HasPrefix(r.URL.Path, "/api/agent/native") || r.URL.Path == "/api/agent/routes" {
			mux.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/api/host-tools/call" {
			defer s.agentNativeQueue.pageCall()()
		} else if !staysOpen(r) {
			defer s.agentNativeQueue.slowCall()()
		}
		if r.URL.Path == "/api/host-cli" {
			if s.desktopEntry || s.clientOnly || !equalSecret(r.Header.Get(hostCLIHeader), hostCLIProof(s.token)) {
				http.Error(w, "Local CLI authentication required", http.StatusForbidden)
				return
			}
		} else if strings.HasPrefix(r.URL.Path, "/api/mobile/") {
			// Device trust is scoped to this host. Never forward a paired phone
			// into a different host selected by the desktop SSH client.
			if s.desktopEntry && !s.clientOnly && s.remote != nil && s.remote.desktop != nil && r.Header.Get(connectionHeader) != "" {
				// The desktop's own viewer pins the selected local workload's
				// connection generation. routeRemote checks the acquired target.
				if s.routeRemote(w, r) {
					return
				}
			}
			if s.clientOnly || s.desktopEntry {
				http.Error(w, "请连接运行环境的主机", http.StatusConflict)
				return
			}
		} else if s.routeRemote(w, r) {
			return
		}
		ctx, finish, err := s.beginActivity(r.Context())
		if err != nil {
			http.Error(w, "后台正在更新，请重新打开 Cage lite。", http.StatusServiceUnavailable)
			return
		}
		defer finish()
		r = r.WithContext(ctx)
		accountRoute := r.URL.Path == "/api/account" || strings.HasPrefix(r.URL.Path, "/api/account/")
		bootstrapRoute := r.URL.Path == "/api/session" || r.URL.Path == "/api/launch" || r.URL.Path == "/api/handoff" || r.URL.Path == "/api/remote/manifest"
		trustedDesktop := s.hasTrustedView(r)
		phoneRoom := s.pairedPhoneRoom(r)
		if strings.HasPrefix(r.URL.Path, "/api/") && !accountRoute && !bootstrapRoute && !strings.HasPrefix(r.URL.Path, "/api/diagnostics") && !(r.Method == "GET" && r.URL.Path == "/api/appearance") {
			epoch, access := s.account.accessStateFor(trustedDesktop, phoneRoom != nil)
			switch {
			case access == accountAccessGranted:
				ctx, cancel := context.WithCancel(r.Context())
				ctx = context.WithValue(ctx, accountEpochKey{}, epoch)
				stop := context.AfterFunc(epoch, cancel)
				defer func() { stop(); cancel() }()
				if phoneRoom != nil {
					stopPhone := context.AfterFunc(phoneRoom, cancel)
					defer stopPhone()
				}
				r = r.WithContext(ctx)
			case trustedDesktop && firstRunRoute(r) && !s.account.exists():
				// The Ferry first run, before the account (firstRunRoute).
			case access == accountAccessDesktopOnly:
				w.Header().Set("X-Cage-Recovery", "desktop-account-mobile-access")
				http.Error(w, s.account.desktopOnlyMobileMessage(), http.StatusLocked)
				return
			default:
				// A locked account still answers the agent's job and service
				// reads (#1168).
				if access == accountAccessLocked && phoneRoom == nil && s.account.exists() && s.lockedAgentRead(w, r) {
					return
				}
				s.account.markMissingAccount(w)
				http.Error(w, "Cage lite 已锁定，请先登录", http.StatusLocked)
				return
			}
		}
		defer interruptHTTPOnCancel(w, r)()
		response := &diagnosticResponse{ResponseWriter: w}
		w = response
		defer func() {
			if response.status >= 400 && r.URL.Path != "/api/diagnostics/events" {
				_ = diagnostics.New(s.profile).Record("warn", "http", fmt.Sprintf("%s %s returned %d", r.Method, r.Pattern, response.status))
			}
		}()
		defer func() {
			if failure := recover(); failure != nil {
				diagnostics.Log("error", "http", fmt.Sprintf("handler panic: %v\n%s", failure, debug.Stack()))
				panic(failure)
			}
		}()
		if !storageRecoveryRoute(r) {
			if err := s.requireStorageReady(); err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
		}
		if r.Method != "GET" && r.Method != "HEAD" {
			// Writes may change session records; do not reuse a discovery
			// made before or during them.
			s.invalidateConversationDiscovery()
			defer s.invalidateConversationDiscovery()
		}
		transfer, answered := s.transferRequest(w, r)
		if transfer == nil {
			return
		}
		mux.ServeHTTP(transfer, r)
		answered()
	})
}
func readJSON(w http.ResponseWriter, r *http.Request, v any, limits ...int64) bool {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "需要 JSON 请求", 415)
		return false
	}
	limit := int64(64 << 10)
	if len(limits) > 0 {
		limit = limits[0]
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		http.Error(w, jsonRequestError(err), 400)
		return false
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		http.Error(w, "请求格式无效：请求体只能包含一个 JSON 值", 400)
		return false
	}
	return true
}

// jsonRequestError names the offending field, never its value, so API and
// Agent callers can correct a request.
func jsonRequestError(err error) string {
	const invalid = "请求格式无效"
	var tooLarge *http.MaxBytesError
	var typeErr *json.UnmarshalTypeError
	var syntaxErr *json.SyntaxError
	switch {
	case errors.As(err, &tooLarge):
		return fmt.Sprintf("%s：请求体超过 %d 字节", invalid, tooLarge.Limit)
	case errors.As(err, &typeErr) && typeErr.Field != "":
		return fmt.Sprintf("%s：字段 %s 应为%s", invalid, quoteJSONField(typeErr.Field), jsonKind(typeErr.Type))
	case errors.As(err, &typeErr):
		return invalid + "：请求体应为 JSON " + jsonKind(typeErr.Type)
	case errors.As(err, &syntaxErr), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return invalid + "：不是完整的 JSON"
	}
	// encoding/json reports unknown fields only as text.
	if quoted, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		if field, e := strconv.Unquote(quoted); e == nil {
			return fmt.Sprintf("%s：不支持字段 %s", invalid, quoteJSONField(field))
		}
	}
	return invalid
}

func quoteJSONField(field string) string {
	if r := []rune(field); len(r) > 64 {
		field = string(r[:64]) + "…"
	}
	return strconv.Quote(field)
}

func jsonKind(t reflect.Type) string {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil {
		return "其他类型"
	}
	switch t.Kind() {
	case reflect.String:
		return "字符串"
	case reflect.Bool:
		return "布尔值"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
		return "数字"
	case reflect.Slice, reflect.Array:
		return "数组"
	case reflect.Map, reflect.Struct:
		return "对象"
	}
	return "其他类型"
}

// Encode before writing, so a value JSON cannot represent becomes an error
// response instead of an empty 200 that clients read as non-JSON output.
func jsonReply(w http.ResponseWriter, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		diagnostics.Log("error", "api", "encode reply: "+err.Error())
		http.Error(w, "响应编码失败", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(append(data, '\n'))
}
func requestError(w http.ResponseWriter, err error) {
	diagnostics.Log("error", "api", fmt.Sprintf("%v; cause=%s", err, usererror.Causes(err)))
	failureHeader(w, err)
	http.Error(w, err.Error(), http.StatusBadRequest)
}
func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	if requestInitiator(r) == jobInitiatorSetup {
		s.touchDesktopOnboarding()
	}
	if r.URL.Query().Get("view") == "runtime" {
		running := s.vmRunning()
		s.mu.Lock()
		open := s.networkOpenLocked(time.Now())
		state := hostCLIStatus{Ready: s.ready, Running: running, NetworkOpen: &open, NetworkPaused: s.networkPaused, NetworkHold: s.networkHoldLocked(), Job: s.jobs.snapshot()}
		s.mu.Unlock()
		counts := s.terminals.counts()
		state.Terminals = &counts
		state.Job.Log = ""
		jsonReply(w, state)
		return
	}
	projects, groups, err := s.projectList()
	if err != nil {
		requestError(w, errors.New("无法读取项目列表，请检查项目配置"))
		return
	}
	directory := s.environmentDir()
	running := vmAlive(s.profile, directory)
	orphaned := !running && s.vmOrphaned()
	end := s.vmEnd(running || orphaned)
	saved := s.savedRestartSettings()
	gpuUse, gpuInUse := s.runningGPUDisplay(running)
	untrackedBuild := untrackedBaseBuild(s.profile)
	_, e := os.Stat(filepath.Join(s.profile, "previous-profile.json"))
	desktopsSupported := s.accountDesktopsSupported()
	localStorage := s.localVMStorage()
	identity := cage.EnvironmentIdentityDir(s.profile)
	// Only in-memory state is copied under the server lock. The disk reads,
	// and the reply a slow window may take long to read, hold up no other
	// request.
	s.mu.Lock()
	projectError, projectErrors := "", s.projectErrorsLocked()
	if len(projectErrors) > 0 {
		projectError = "部分项目文件夹尚未连接，环境和浏览器可继续使用。"
	}
	if m := s.clientMounts[s.clientWorkspace]; s.clientWorkspace != "" && (m == nil || !m.live()) {
		projectError = "当前本机项目已断开，请重新共享或选择其他项目。"
	}
	view := map[string]any{
		"account_desktops_supported": desktopsSupported,
		"desktop_catalog_revision":   s.desktopCatalogRevision.Load(),
		"versions_revision":          s.versionsRevision.Load(),
		"projects":                   projects, "project_groups": groups, "ready": s.ready, "vm_running": running, "vm_orphaned": orphaned,
		"vm_end": end, "workspace": s.workspaceLocked(), "environment_directory": directory,
		"environment_identity_directory": identity,
		"local_vm_storage":               localStorage, "project_error": projectError, "project_errors": projectErrors,
		"storage_recovery": s.storageRecoveryStatusLocked(),
		"storage_missing":  s.deletedStorageMissing, "storage_directory": s.deletedStorageDirectory, "storage_error": s.deletedStorageError,
		"keyboard": s.preferences.Keyboard, "auto_timezone": s.preferences.AutoTimezone, "job": s.jobs.snapshot(),
		"location": s.location, "network_error": s.currentNetworkErrorLocked(), "can_restore": e == nil,
		"network_paused": s.networkPaused, "network_open": s.networkOpenLocked(time.Now()),
		"safety": s.safetyViewLocked(), "environment_update_required": s.guestUpdateRequired, "environment_update_error": s.guestUpdateError,
		"restart_pending":  s.restartPendingLocked(running, saved),
		"gpu_acceleration": s.gpuAccelerationLocked(gpuUse, gpuInUse),
		// When Ferry signed this computer out while Cage ran (ferry_revoke.go):
		// the page says so once.
		"ferry_revoked": s.ferryRevokedAt.Load(),
		// The same for the report to Ferry, turned on while signed in
		// (ferry_telemetry.go).
		"ferry_telemetry": s.ferryTelemetryAt.Load(),
	}
	// The veil over the browser waits for the reload after a grant.
	view["browser_reloading"] = s.browserReloads > 0
	if outage := s.interruptionStatusLocked(time.Now()); outage != nil {
		view["network_interruption"] = outage
	}
	if s.networkPaused && !s.networkPausedAt.IsZero() {
		view["network_paused_at"] = s.networkPausedAt
	}
	// Ferry decides the exit; signed out of it, the network is held closed.
	view["ferry_managed"], view["ferry_exit_moved"] = s.ferryUse.on, s.ferryMoved.Load() != nil && !s.ferryUse.held
	if hold := s.networkHoldLocked(); hold != "" {
		view["network_hold"], view["ferry_signed_out_at"] = hold, s.ferryUse.at
	}
	if untrackedBuild != nil {
		view["untracked_base_build"] = untrackedBuild
	}
	if time.Now().Before(s.hostCLIBrowser.until) {
		view["host_cli_browser"] = s.hostCLIBrowser
	}
	s.mu.Unlock()
	if notice := s.preferencesNotice(); notice != nil {
		view["settings_notice"] = notice
	}
	if s.fromTransfer(r) {
		// The plugin asks before it takes a package with a whole browser
		// profile: login_transfer.py can put one into this environment.
		view["portable_browser_state"] = 1
	}
	view["abandoned_guests"] = s.abandonedGuestList()
	view["abandoned_environment"] = s.abandonedEnvironmentSystem()
	if system, err := s.installedLinuxSystem(); err != nil {
		view["guest_system_error"] = err.Error()
	} else if system != guestos.Debian13 {
		view["guest_system"] = system
	}
	jsonReply(w, view)
}
func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	c, err := loadConfig(s.configPath)
	if err != nil {
		requestError(w, err)
		return
	}
	s.mu.Lock()
	p := s.preferences
	s.mu.Unlock()
	view := settingsView(c, p)
	view.BindRelayActive = !p.BindRelayOff && s.bindRelayActive()
	view.GPUDisplayHost = gpuDisplayHost()
	view.LanguageExit = s.languageExits(c)
	jsonReply(w, view)
}
func (s *Server) proposed(w http.ResponseWriter, r *http.Request) (savedProfile, bool) {
	v, _, _, ok := s.proposedWithOptions(w, r)
	return v, ok
}

// proposedWithOptions reads a settings request over the preferences in
// force when it came in, and returns those as well: the fields the request
// leaves alone are theirs, so a save writes back only what differs from
// them.
func (s *Server) proposedWithOptions(w http.ResponseWriter, r *http.Request) (savedProfile, Preferences, bool, bool) {
	var input struct {
		Settings
		// An older window still sends the removed login setting; each
		// sign-in now keeps its cookies with its account (upstream b1b9c671).
		LegacyLoginPreference *bool `json:"reuse_claude_login,omitempty"`
		SaveStaticDraft       bool  `json:"save_static_draft"`
	}
	// Older clients omit preferences introduced after their release.
	s.mu.Lock()
	base := s.preferences
	input.MobileRelay = s.preferences.MobileRelay
	input.BalancedDisplay = s.preferences.BalancedDisplay
	input.ProjectFileCache = s.preferences.ProjectFileCache
	input.GPUDisplay = s.preferences.GPUDisplay
	input.TransferAllowUnclean = s.preferences.TransferAllowUnclean
	hostTools, hostPluginsOff, hostModeOn := s.preferences.HostTools, s.preferences.HostPluginsOff, s.preferences.HostModeOn
	autoDismissHostTerminals := s.preferences.AutoDismissHostTerminals
	densityChecked := s.preferences.DisplayDensityChecked
	gpuDisplayRestored := s.preferences.GPUDisplayRestored
	input.Clock12Hour = s.preferences.Clock12Hour
	input.BrowserHomeURL = browserHomeURL(s.preferences)
	input.InstallTLS12Compat = s.preferences.InstallTLS12Compat
	input.SubscriptionsViaNode = s.preferences.SubscriptionsViaNode
	input.TLSClientHelloSplit = s.preferences.TLSClientHelloSplit
	input.DirectLAN = s.preferences.DirectLAN
	input.LocationIPInfoFallback = s.preferences.LocationIPInfoFallback
	input.BindRelayOff = s.preferences.BindRelayOff
	input.UDPOff = s.preferences.UDPOff
	input.OutboundInterface = s.preferences.OutboundInterface
	s.mu.Unlock()
	// Clients predating the DNS options keep the saved ones.
	if current, err := loadConfig(s.configPath); err == nil {
		input.DNSFallbackURLs = current.DNS.FallbackURLs()
		input.DNSPublicFallback = current.DNS.PublicFallback
		input.DNSBootstrapURLs = current.DNS.BootstrapURLs()
	}
	if !readJSON(w, r, &input) {
		return savedProfile{}, base, false, false
	}
	// The tools that act on this computer have their own route, open only to
	// this computer's window; saving settings never changes them.
	input.HostTools, input.HostPluginsOff, input.HostModeOn = hostTools, hostPluginsOff, hostModeOn
	// 本机 Claude 退出后关闭标签 has its own switch and route as well.
	input.AutoDismissHostTerminals = autoDismissHostTerminals
	input.DisplayDensityChecked = densityChecked
	input.GPUDisplayRestored = gpuDisplayRestored
	input.settleDisplay()
	old, err := loadConfig(s.configPath)
	if err != nil {
		requestError(w, err)
		return savedProfile{}, base, false, false
	}
	c, p, err := proposedSettings(input.Settings, old, s.profile)
	if err != nil {
		requestError(w, err)
		return savedProfile{}, base, false, false
	}
	return savedProfile{c, p}, base, input.SaveStaticDraft, true
}
func (s *Server) probe(w http.ResponseWriter, r *http.Request) {
	v, ok := s.proposed(w, r)
	if !ok {
		return
	}
	p, err := managedproxy.Applied(s.profile, v.Config.ProxyURL, v.Config.ProxyRevision)
	if err != nil {
		requestError(w, err)
		return
	}
	old, err := loadConfig(s.configPath)
	if err != nil {
		requestError(w, err)
		return
	}
	// A candidate bootstrap DNS or card is tested on an isolated preflight
	// core, so the active core is only rebound when the probe will actually
	// use it.
	if !s.needsCandidatePreflight(old, v.Config, p, v.Preferences) {
		// A stopped environment has no running core to verify the exit with.
		if !s.vmRunning() {
			checkCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			ready := proxyInterfaceCoreRunning(checkCtx, s.profile, p)
			cancel()
			if !ready {
				requestError(w, usererror.New("验证代理出口", proxyNotReadyReason, "请先启动环境", nil))
				return
			}
		}
		if err := s.ensureProxyInterfaceBeforeUse(r.Context()); err != nil {
			requestError(w, err)
			return
		}
	}
	loc, observed, err := s.probeCandidateLocation(r.Context(), old, v.Config, v.Preferences)
	if observed != nil {
		if finishErr := s.finishLocationProbe(r.Context(), observed, v.Config, loc, err); finishErr != nil {
			requestError(w, finishErr)
			return
		}
	}
	if err != nil {
		if observed != nil && observed.Mode == cage.GateOpen && loc.IP == "" && cage.ExitProbeTransient(err) {
			s.mu.Lock()
			g := s.safety.Gate
			active := s.networkOpenLocked(time.Now()) && g.RunID == observed.RunID && g.Epoch == observed.Epoch
			s.mu.Unlock()
			if active {
				// The grant stays and this request is not retried: a warning
				// with the next step, not a closure.
				reason := "原因是本次采样超时，未取得出口地址"
				if errors.Is(err, cage.ErrExitProbeBlocked) {
					reason = "原因是经所选代理可以访问连通性检查地址，但出口地址查询未得到应答"
				}
				err = usererror.Fail("验证代理出口", reason, "稍后再验证一次", err).WithLevel(usererror.LevelWarn)
			}
		}
		// Keep the observed address out of errors, logs and diagnostics. Only
		// the agent probe receives structured evidence on a failed lookup.
		var lookup *exitpolicy.LocationLookupError
		if requestInitiator(r) == jobInitiatorAgent && loc.IP != "" && errors.As(err, &lookup) {
			w.Header().Set(measuredIPHeader, loc.IP)
			w.Header().Set(locationErrorHeader, lookup.Code)
		}
		requestError(w, s.ferryFailed(err))
		return
	}
	jsonReply(w, loc)
}

var checkDNSEndpoints = cage.CheckDNS

// dnsCheck queries a settings draft's encrypted DNS endpoints for the Debian
// source through the selected proxy. A first installation whose APT cannot
// resolve can test and change them before continuing (#815). A draft that
// binds another card is checked through a core of its own on that card.
func (s *Server) dnsCheck(w http.ResponseWriter, r *http.Request) {
	v, ok := s.proposed(w, r)
	if !ok {
		return
	}
	if err := v.Config.RequireManagedProxy(s.profile); err != nil {
		requestError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	if s.outboundInterfaceChanged(v.Preferences) {
		p, err := managedproxy.Applied(s.profile, v.Config.ProxyURL, v.Config.ProxyRevision)
		if err != nil {
			requestError(w, err)
			return
		}
		preflight, err := s.startCandidateProxy(ctx, p, v.Config, v.Preferences)
		if err != nil {
			requestError(w, err)
			return
		}
		defer preflight.Close()
		v.Config.ProxyURL = preflight.Endpoint
	}
	started := time.Now()
	checks, err := checkDNSEndpoints(ctx, v.Config, cage.DNSCheckHost)
	if err != nil {
		requestError(w, err)
		return
	}
	reply := map[string]any{"host": cage.DNSCheckHost, "endpoints": checks}
	if f := cage.DNSNodeFailure(started, checks); f != nil {
		reply["node_failure"] = f
	}
	jsonReply(w, reply)
}
func (s *Server) saveSettings(w http.ResponseWriter, r *http.Request) {
	// previous is what the request was read over: a switch saved on its own
	// while the request came in (本机 Claude 退出后关闭标签) is not in it,
	// so the save leaves that switch alone.
	v, previous, saveStaticDraft, ok := s.proposedWithOptions(w, r)
	if !ok {
		return
	}
	kind := "settings"
	old, err := loadConfig(s.configPath)
	if err == nil && !environmentSettingsChanged(old, previous, v) && previous.Workspace != v.Preferences.Workspace {
		kind = "project"
	}
	s.launchRequest(w, r, kind, func() error {
		s.mu.Lock()
		v.Preferences.BrowserHomeURL = s.preferences.BrowserHomeURL
		s.mu.Unlock()
		return s.applyFrom(v, &previous, true, saveStaticDraft)
	})
}
func (s *Server) restore(w http.ResponseWriter, r *http.Request) {
	var v savedProfile
	b, e := os.ReadFile(filepath.Join(s.profile, "previous-profile.json"))
	if e != nil || json.Unmarshal(b, &v) != nil {
		requestError(w, errors.New("没有可恢复的配置"))
		return
	}
	if v.Config.DNS, e = cage.LoadDNSOptionsFile(filepath.Join(s.profile, previousDNSFile)); e != nil {
		requestError(w, errors.New("没有可恢复的配置"))
		return
	}
	// The saved configuration does not carry this switch; the preferences
	// saved with it do. Without it a restored switch is written back while
	// the environment keeps running with the other setting.
	v.Config.TLSClientHelloSplit = v.Preferences.TLSClientHelloSplit
	v.Config.DirectLAN, _ = cage.ParseDirectLAN(v.Preferences.DirectLAN)
	s.launchRequest(w, r, "restore", func() error {
		if err := s.apply(v, false); err != nil {
			return err
		}
		return s.startEnvironment(false)
	})
}
func (s *Server) start(w http.ResponseWriter, r *http.Request) {
	if requestInitiator(r) == jobInitiatorAgent && s.desktopOnboardingActive() {
		w.Header().Set("X-Cage-Recovery", agentInitializationRecovery)
		http.Error(w, "桌面端正在进行首次引导，请先在 Cage lite 窗口完成引导；如需由 Agent 继续，请先调用 initialization.set 并传入 {\"action\":\"release\"}", http.StatusConflict)
		return
	}
	var request struct {
		guestInstallRequest
		// SetAsideAbandoned moves an environment of a no longer supported
		// system aside, unchanged, before a Debian environment is created.
		SetAsideAbandoned bool   `json:"set_aside_abandoned"`
		ResetDiskToken    string `json:"reset_disk_token"`
	}
	if r.ContentLength != 0 && !readJSON(w, r, &request) {
		return
	}
	input := request.guestInstallRequest
	rebuild := request.ResetDiskToken != ""
	if rebuild {
		if !s.hasTrustedView(r) || requestConnection(r) != "local" || !equalSecret(request.ResetDiskToken, hostCLIProof(s.token)) {
			http.Error(w, "请在本机终端用 cage 命令确认重建虚拟磁盘", http.StatusForbidden)
			return
		}
		if containerenv.Configured(s.profile) || request.SetAsideAbandoned || input.System != "" || input.GuestProfile != nil {
			http.Error(w, "只支持重建现有本机虚拟机", http.StatusConflict)
			return
		}
	}
	if input.GuestProfile != nil {
		if err := input.GuestProfile.Validate(); err != nil {
			requestError(w, err)
			return
		}
	}
	if abandonedGuestSystem(input.System) {
		http.Error(w, abandonedGuestMessage(input.System), http.StatusConflict)
		return
	}
	if request.SetAsideAbandoned {
		s.startAfterSettingAside(w, r, input)
		return
	}
	pending, err := guestos.LoadInstallation(s.profile)
	if err != nil {
		http.Error(w, "环境安装记录无法读取，请保留现有数据", http.StatusConflict)
		return
	}
	if pending != nil && !hostimage.IsLinux(pending.System) {
		http.Error(w, abandonedGuestMessage(pending.System), http.StatusConflict)
		return
	}
	if pending != nil && input.System != "" && pending.System != input.System {
		http.Error(w, "此环境已绑定所选 Linux 系统，请继续原安装", http.StatusConflict)
		return
	}
	if pending != nil {
		if rebuild {
			http.Error(w, "请先完成现有安装，再重建本机虚拟机", http.StatusConflict)
			return
		}
		input.System = pending.System
		s.beginGuestInstall(w, r, input)
		return
	}
	boundSystem, err := s.installedLinuxSystem()
	if abandoned := new(hostimage.AbandonedSystemError); errors.As(err, &abandoned) {
		http.Error(w, abandonedGuestMessage(abandoned.System), http.StatusConflict)
		return
	}
	if err != nil {
		requestError(w, err)
		return
	}
	if input.System != "" && input.System != boundSystem {
		http.Error(w, "当前环境无法启动所选系统，请保留原环境并重新检查安装选择", http.StatusConflict)
		return
	}
	kind := "start"
	if rebuild {
		kind = "rebuild"
	}
	s.launchRequest(w, r, kind, func() error {
		if err := s.prepareGuestProfile(input.GuestProfile); err != nil {
			return err
		}
		if err := s.prepareEnvironment(); err != nil {
			return err
		}
		if rebuild {
			stateDir := filepath.Join(s.profile, "state")
			marker, err := os.Stat(filepath.Join(stateDir, ".agent-vm-base-version"))
			if err != nil || !marker.Mode().IsRegular() || !limaInstanceReady(filepath.Join(stateDir, "lima", vmname.Template)) {
				return errors.New("基础虚拟机尚未准备好，请先运行 cage setup")
			}
			if err := s.stopEnvironment(); err != nil {
				return err
			}
			if err := s.awaitTemplate(s.operationContext()); err != nil {
				return err
			}
			return s.startEnvironmentDisk(true, true)
		}
		if s.vmRunning() {
			// The network recheck button starts an environment that runs but
			// is not ready, as with a browser controller stuck starting.
			if err := s.recoverBrowserControl(); err != nil {
				return err
			}
		}
		return s.hookStartEnv(true)
	})
}

// startAfterSettingAside is only offered in the Cage window, where the user
// confirmed that the old environment is moved aside.
func (s *Server) startAfterSettingAside(w http.ResponseWriter, r *http.Request, input guestInstallRequest) {
	if !s.hasTrustedView(r) || requestInitiator(r) == jobInitiatorAgent || !s.localVMStorage() {
		http.Error(w, "请在本机 Cage lite 窗口确认保留旧 Ubuntu 环境并新建 Debian", http.StatusForbidden)
		return
	}
	if input.System != "" && input.System != guestos.Debian13 {
		http.Error(w, "新环境只提供 Debian 13", http.StatusConflict)
		return
	}
	if s.abandonedEnvironmentSystem() == "" {
		http.Error(w, "没有需要保留的旧 Ubuntu 环境", http.StatusConflict)
		return
	}
	s.launchRequest(w, r, "start", func() error {
		if _, err := s.setAsideAbandonedEnvironment(); err != nil {
			return err
		}
		if err := s.prepareGuestProfile(input.GuestProfile); err != nil {
			return err
		}
		if err := s.prepareEnvironment(); err != nil {
			return err
		}
		return s.hookStartEnv(true)
	})
}

func (s *Server) stop(w http.ResponseWriter, r *http.Request) {
	if err := s.requireStorageReady(); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	initiator := requestInitiator(r)
	for _, name := range []string{cage.InstanceName(s.profile, s.environmentDir()), baseBuildInstance} {
		if owner := cage.InstanceJobID(filepath.Join(s.profile, "state"), name); owner != "" {
			_ = cage.RequestJobStop(s.profile, owner)
		}
	}
	jobID := s.jobs.cancelRunningBy(initiator)
	if jobID != "" {
		_ = cage.RequestJobStop(s.profile, jobID)
	}
	_ = s.pauseNetworkNow("正在停止环境")
	s.launchFrom(w, initiator, "stop", s.stopEnvironment)
}

func (s *Server) cookieName() string { u, _ := url.Parse(s.origin); return cookieName + "_" + u.Port() }

// ticketScope records which extra proof /api/session grants with a ticket.
type ticketScope int

const (
	ticketPlain ticketScope = iota
	// ticketRemoteDesktop marks a desktop client that arrived over SSH.
	ticketRemoteDesktop
	// ticketTrustedView marks this computer's native desktop window.
	ticketTrustedView
)

func (s *Server) issueTicket() string { return s.tickets.issue(ticketPlain) }

func (s *Server) issueScopedTicket(scope ticketScope) string { return s.tickets.issue(scope) }

func (s *Server) consumeTicket(token string) bool {
	_, ok := s.tickets.redeem(token)
	return ok
}

func (s *Server) consumeScopedTicket(token string) (ticketScope, bool) {
	return s.tickets.redeem(token)
}
