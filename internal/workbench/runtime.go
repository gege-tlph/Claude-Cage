package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/containerenv"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"github.com/Lee-xeo/Claude-Cage/internal/guestos"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/hostimage"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/offlinepack"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
	"github.com/Lee-xeo/Claude-Cage/internal/vmname"
)

var loadConfig = cage.Load

// previousDNSFile keeps the DNS options of previous-profile.json, whose
// configuration JSON does not carry them.
const previousDNSFile = "previous-dns.json"

var defaultConfig = cage.DefaultConfig

type guestCredentials struct {
	Token        string  `json:"token"`
	VNCPassword  string  `json:"-"`
	DisplayScale float64 `json:"display_scale"`
	DynamicScale bool    `json:"dynamic_scale"`
}

func (s *Server) workspaceLocked() string {
	if s.clientWorkspace != "" {
		return s.clientWorkspace
	}
	return s.preferences.Workspace
}
func (s *Server) workspace() string      { s.mu.Lock(); defer s.mu.Unlock(); return s.workspaceLocked() }
func (s *Server) environmentDir() string { return environmentWorkspace(s.profile) }
func (s *Server) sshTarget() string {
	if containerenv.Configured(s.profile) {
		return "cage-container"
	}
	return "lima-" + cage.InstanceName(s.profile, s.environmentDir())
}

func (s *Server) environmentPrepared() bool {
	if containerenv.Configured(s.profile) {
		environment, err := containerenv.Load(s.profile)
		if err != nil {
			return false
		}
		ctx, cancel := context.WithTimeout(s.lifetimeContext(), 3*time.Second)
		defer cancel()
		state, err := environment.State(ctx)
		return err == nil && state.Exists
	}
	return s.limaPrepared()
}

// limaPrepared: setup finished (its marker) and a VM can start from what is
// on disk, as `cage up` requires: the work instance, which runs on its own
// disks, or the template a new one is cloned from. A marker left behind by
// deleted storage must send the next start back through setup (#846).
func (s *Server) limaPrepared() bool {
	state := filepath.Join(s.profile, "state")
	if _, err := os.Stat(filepath.Join(state, ".agent-vm-base-version")); err != nil {
		return false
	}
	for _, name := range []string{cage.InstanceName(s.profile, s.environmentDir()), vmname.Template} {
		if _, err := os.Stat(filepath.Join(state, "lima", name, "lima.yaml")); err == nil {
			return true
		}
	}
	return false
}

// limaInstanceReady reports whether a Lima instance directory holds its
// config and a disk (upstream #1090, used before rebuilding from the base).
func limaInstanceReady(dir string) bool {
	yamlInfo, err := os.Stat(filepath.Join(dir, "lima.yaml"))
	if err != nil || !yamlInfo.Mode().IsRegular() {
		return false
	}
	for _, disk := range []string{"disk", "diffdisk", "basedisk"} {
		if info, err := os.Stat(filepath.Join(dir, disk)); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// The Server's own ways into the environment are those of its guestLink;
// code that takes a Guest does not need them.
func (s *Server) sshCommand(ctx context.Context, args ...string) *exec.Cmd {
	return s.link().ssh(ctx, false, args...)
}
func (s *Server) sshCommandWithForwarding(ctx context.Context, args ...string) *exec.Cmd {
	return s.link().ssh(ctx, true, args...)
}
func (s *Server) guest(ctx context.Context, script string) ([]byte, error) {
	return s.link().Run(ctx, script)
}

func (s *Server) guestControl(ctx context.Context, script, diagnosticSource string) ([]byte, error) {
	data, _, err := s.link().output(ctx, script, diagnosticSource, diagnosticSource != "")
	return data, err
}

func (s *Server) guestControlWithStderr(ctx context.Context, script string) ([]byte, string, error) {
	return s.link().output(ctx, script, "", true)
}
func (s *Server) attach() error {
	if s.attachGuest != nil {
		return s.attachGuest()
	}
	if err := s.requireStorageReady(); err != nil {
		return err
	}
	if err := s.requireCurrentLinuxTransferMount(); err != nil {
		return err
	}
	ctx, cancel := s.attachContext()
	defer cancel()
	if containerenv.Configured(s.profile) {
		environment, err := containerenv.Load(s.profile)
		if err != nil {
			return err
		}
		state, err := environment.State(ctx)
		if err != nil {
			return err
		}
		if !state.Running {
			return errors.New("环境尚未启动")
		}
		if !state.Ready {
			s.mu.Lock()
			s.ready = false
			s.mu.Unlock()
			if !state.MountsReady {
				failure := &projectShareError{Recovery: "environment-restart", Message: "容器文件共享需要重新连接，请保存工作后完整停止并重新启动环境；文件和登录状态会保留。"}
				_ = s.closeProxyGate(failure.Message)
				return failure
			}
			if !state.ResourcesVerified {
				return errors.New("容器资源限制尚未通过核验，请检查服务器资源配置")
			}
			return errors.New("容器网络与文件连接尚未就绪，请重试启动")
		}
	} else if !s.vmRunning() {
		return errors.New("环境尚未启动")
	}
	snapshot := guestConnectionSnapshot
	b, err := s.guest(ctx, snapshot)
	if err != nil && ctx.Err() == nil && guestProbeTransportLost(classifyGuestProbeError(ctx, err)) {
		// A new connection can read the snapshot after the first SSH
		// process exited before returning it.
		select {
		case <-ctx.Done():
			err = ctx.Err()
		case <-time.After(guestProbeRetryDelay):
			b, err = s.guest(ctx, snapshot)
		}
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return ctx.Err()
		}
		s.mu.Lock()
		s.ready = false
		s.mu.Unlock()
		probe := classifyGuestProbeError(ctx, err)
		reason := usererror.Reason(err)
		switch probe.kind {
		case "timeout":
			reason = "读取环境连接信息超时"
		case "transport":
			reason = "与环境的 SSH 连接中断（退出码 255）"
		default:
			if reason == "" {
				reason = "未能取得环境的连接信息"
			}
		}
		_ = diagnostics.New(s.profile).Record("warn", "environment-control", fmt.Sprintf("stage=attach failure=%s exit=%d", probe.kind, probe.exit))
		return usererror.Fail("连接环境控制通道", "原因是"+reason, "重新连接，仍失败时保存工作后重启环境", err, usererror.ToolRestart)
	}
	credentials, manifest, err := parseGuestConnection(b)
	s.mu.Lock()
	s.guestManifest = manifest
	message := ""
	if err != nil {
		s.ready = false
		message = err.Error()
	}
	s.setGuestUpdateLocked(guestComponentsUnavailable(err), message)
	s.mu.Unlock()
	if err != nil {
		if errors.Is(err, errGuestRecoveryRequired) {
			_ = s.closeProxyGate("环境组件清单缺失或上次更新中断")
		} else if errors.Is(err, errGuestUpdateRequired) {
			_ = s.closeProxyGate("环境组件需要更新")
		}
		return err
	}
	s.closeIdleBrowserConnections()
	if _, err = s.guestAPI(ctx, credentials.Token, "GET", "/health", nil); err != nil {
		return browserControlError{err}
	}
	s.mu.Lock()
	home := browserHomeURL(s.preferences)
	s.mu.Unlock()
	if err = s.setBrowserHome(ctx, credentials.Token, home); err != nil {
		return err
	}
	if containerenv.Configured(s.profile) {
		if err := s.recoverClientMounts(ctx); err != nil {
			return err
		}
	}
	s.mu.Lock()
	s.credentials = credentials
	s.ready = true
	s.mu.Unlock()
	if v := resolvedGuestTheme(s.profile); v != "" {
		s.applyGuestThemeAsync(v)
	}
	s.restoreProjectShares()
	s.ensureHostTools()
	s.desktopViews.background(s.changeDesktopVisibility)
	s.browserViews.background(s.changeBrowserVisibility)
	s.planTemplateCompression(templateSpaceDelay)
	return nil
}

const monitorHealthFailureThreshold = 2

func (s *Server) checkEnvironmentHealth(token string) error {
	ctx, cancel := s.controlContext()
	_, err := s.guestAPI(ctx, token, "GET", "/health", nil)
	cancel()
	if err == nil {
		return nil
	}
	// A pooled SSH -W tunnel can go stale silently after host sleep/wake or
	// QEMU/AV stalls on Windows. Flush idle connections and retry once on a
	// fresh tunnel before counting the tick as failed.
	s.closeIdleBrowserConnections()
	retryCtx, retryCancel := s.controlContext()
	defer retryCancel()
	_, err = s.guestAPI(retryCtx, token, "GET", "/health", nil)
	return err
}

func (s *Server) monitorHealthTick(token string, healthFailures *int) {
	// A VM whose process is gone (stopped, ended or rebooted inside) is not
	// checked: each try of the check waits for SSH, about 4 s.
	if !containerenv.Configured(s.profile) && !s.vmRunning() {
		s.mu.Lock()
		s.ready = false
		s.mu.Unlock()
		*healthFailures = 0
		return
	}
	if err := s.checkEnvironmentHealth(token); err != nil {
		*healthFailures++
		if *healthFailures >= monitorHealthFailureThreshold || !s.vmRunning() {
			s.mu.Lock()
			s.ready = false
			s.mu.Unlock()
			*healthFailures = 0
		}
		return
	}
	*healthFailures = 0
	s.ensureHostTools()
}

func (s *Server) monitor(ctx context.Context) {
	var accountsChecked, historySynced time.Time
	healthFailures := 0
	// Shares the network monitor's scheduler: the interval starts after each
	// round completes, so a slow attach (which holds s.op) is always followed
	// by a window in which other operations can acquire the lifecycle lock.
	runMonitorRounds(ctx, func(skipped *int) {
		// One read misjudged as a sign-out or another account used to stay
		// until the account panel was opened; recheck in the background.
		if time.Since(accountsChecked) >= claudeBackgroundRecheck {
			accountsChecked = time.Now()
			s.recheckClaudeAccounts()
		}
		s.mu.Lock()
		running := s.ready && !s.closing
		s.mu.Unlock()
		if !running {
			historySynced = time.Time{} // a restarted environment mounts again
		} else if time.Since(historySynced) >= claudeHistorySync {
			historySynced = time.Now()
			s.startHistorySync()
		}
		s.runEnvironmentMonitorTick(skipped, &healthFailures)
	})
}

func (s *Server) runEnvironmentMonitorTick(skipped, healthFailures *int) {
	timing := s.startMonitorTiming()
	healthy := false
	if s.op.TryLock() {
		*skipped = 0
		if !s.busy() {
			s.mu.Lock()
			ready := s.ready
			token := s.credentials.Token
			s.mu.Unlock()
			if !ready {
				*healthFailures = 0
				_ = s.attach()
			} else {
				s.monitorHealthTick(token, healthFailures)
				healthy = *healthFailures == 0
			}
			timing.stage("environment_health")
		} else {
			timing.result = "job_running"
		}
		s.op.Unlock()
	} else {
		*skipped += 1
		timing.result = "operation_lock_busy"
	}
	timing.stages = append(timing.stages, fmt.Sprintf("consecutive_lock_skips=%d", *skipped))
	s.recordMonitorTiming("environment", timing)
	if healthy {
		s.trimIdleBrowser(s.lifetimeContext())
	}
	s.restartAfterGuestReboot()
}

// runCageLimit bounds the commands that download nothing. Tests shorten it.
var runCageLimit = 30 * time.Minute

func (s *Server) runCage(args ...string) error {
	return s.runCageContext(s.operationContext(), args...)
}

// runCageContext is runCage under ctx in place of the operation's context:
// a rollback stops the environment even after its job was canceled.
func (s *Server) runCageContext(ctx context.Context, args ...string) error {
	boot := len(args) > 0 && args[0] == "vm-start"
	if boot {
		if err := s.requireCurrentLinuxTransferMount(); err != nil {
			return err
		}
	}
	// Setup and startup can both install dependencies, and a tools update
	// downloads them anew. Downloads own their inactivity timeouts; the
	// operation context still permits an explicit stop.
	tools := len(args) == 1 && args[0] == "update-tools"
	if !boot && !tools && (len(args) != 1 || args[0] != "setup") {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, runCageLimit)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, s.exe, args...)
	host.HideCommandWindow(cmd)
	cmd.Dir = s.environmentDir()
	if cmd.Dir == "" {
		cmd.Dir = s.profile
	} else if len(args) > 0 && args[0] == "stop" {
		if info, err := os.Stat(cmd.Dir); err != nil || !info.IsDir() {
			cmd.Dir = s.profile
		}
	}
	cmd.Env = append(vm.ChildEnv(), cage.ConfigEnv+"="+s.configPath)
	execution := s.jobs.execution()
	if len(args) == 1 && args[0] == "setup" {
		cmd.Env = append(cmd.Env, "CAGE_SETUP_PROGRESS=1")
	}
	s.mu.Lock()
	mirror := s.preferences.DebianMirror
	tls12Compat := s.preferences.InstallTLS12Compat
	gpuDisplay := s.preferences.GPUDisplay
	displayScale := s.preferences.displayScale()
	s.mu.Unlock()
	// The setting alone decides, not a variable this process inherited.
	kept := cmd.Env[:0]
	for _, entry := range cmd.Env {
		if key, _, _ := strings.Cut(entry, "="); !strings.EqualFold(key, vm.GPUDisplayEnv) {
			kept = append(kept, entry)
		}
	}
	cmd.Env = kept
	if gpuDisplay {
		cmd.Env = append(cmd.Env, vm.GPUDisplayEnv+"=1")
	}
	if mirror != "" {
		cmd.Env = append(cmd.Env, cage.DebianMirrorEnv+"="+mirror)
	}
	if tls12Compat {
		cmd.Env = append(cmd.Env, cage.InstallTLS12Env+"=1")
	}
	if boot {
		cmd.Env = append(cmd.Env, cage.DisplayScaleEnv+"="+displayScale)
		if v := resolvedGuestTheme(s.profile); v != "" {
			cmd.Env = append(cmd.Env, cage.GuestThemeEnv+"="+v)
		}
	}
	cmd.Env = append(cmd.Env, cage.JobEnv+"="+execution.id)
	cmd.Stdout, cmd.Stderr = execution, execution
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			if tools {
				// The command was killed and stopped nothing in the guest.
				stopMaintenanceUnit(s.profile)
			}
			return context.Canceled
		}
		action := map[string]string{"update-tools": "更新环境工具", "setup": "准备 Linux 环境", "vm-start": "启动环境", "container-runtime": "启动环境", "down": "停止环境", "stop": "停止环境"}[args[0]]
		if action == "" {
			action = "执行环境操作"
		}
		// An install keeps the operation's name; its step goes into the
		// reason (setup_failure.go).
		if p := s.jobs.snapshot().SetupProgress; args[0] == "setup" || p != nil && p.Label != "" {
			stage := ""
			if p != nil {
				stage = installStage(p.Label)
			}
			diagnostics.Log("error", "environment-operation", fmt.Sprintf("operation=%s stage=%s error=%v context=%v", args[0], stage, err, ctx.Err()))
			return installFailure(stage, errors.Join(ctx.Err(), err), s.jobs.snapshot().Log, s.failureFacts())
		}
		// Starting and stopping say where they got stuck (environment_failure.go).
		if failure := environmentFailure(failureOperation(args...), action, errors.Join(ctx.Err(), err), s.jobs.snapshot().Log, s.failureFacts()); failure != nil {
			diagnostics.Log("error", "environment-operation", fmt.Sprintf("operation=%s error=%v context=%v", args[0], err, ctx.Err()))
			return failure
		}
		// CLI failures can include the original QEMU stderr before a generic
		// "Failed to start base VM" footer. Surface that reason in job.error.
		output := s.jobs.snapshot().Log
		for _, line := range strings.Split(output, "\n") {
			if _, reason, ok := strings.Cut(line, "Error: QEMU 启动失败："); ok {
				return fmt.Errorf("%s失败：虚拟机未能启动。QEMU 启动失败：%s。请查看操作日志；仍无法启动时，在设置中导出诊断包。", action, reason)
			}
		}
		diagnostics.Log("error", "environment-operation", fmt.Sprintf("operation=%s error=%v context=%v", args[0], err, ctx.Err()))
		return executionFailure(action, errors.Join(ctx.Err(), err), output)
	}
	if args[0] == "stop" || args[0] == "down" {
		s.noteForcedShutdown(s.jobs.snapshot().Log)
	}
	return nil
}
func setupProxyPreflightFailure(cause error) error {
	// The exit probe names its cause (internal/cage/probe_failure.go); the
	// first start only adds the operation.
	if f, ok := usererror.AsFailure(cause); ok && f.Lead == "" {
		copied := *f
		copied.Lead = "启动环境失败"
		return &copied
	}
	reason := "启动前的代理出口检查未通过"
	if errors.Is(cause, cage.ErrProxyConnectFailed) {
		// The SOCKS core can acknowledge CONNECT before dialing the upstream.
		// A failed exit probe alone cannot identify which hop failed.
		reason = "代理出口预检未通过，首跳状态未确定，请检查宿主机经物理网卡到首跳节点端口的连接"
	}
	detail := usererror.Display("验证代理出口", cause, "请重新检测；仍失败时导出诊断包。")
	return usererror.New("启动环境", reason, detail.Error(), cause)
}

// setupDNSFailure: the first creation stopped before its downloads because
// encrypted DNS does not work through the selected node.
func setupDNSFailure(cfg cage.Config, cause error) error {
	var hosts []string
	for _, endpoint := range cfg.DNSEndpoints() {
		hosts = append(hosts, cage.DNSHost(endpoint))
	}
	named := strings.Join(hosts, "、")
	var outage *cage.DNSUnavailableError
	if errors.As(cause, &outage) && len(outage.Endpoints) > 0 {
		named = cage.DNSOutage(outage.Endpoints)
	}
	return usererror.Fail("启动环境", "原因是经所选节点用不了加密 DNS（"+named+"）",
		"节点测速或出口检查正常时，改用 Quad9 等其他加密 DNS 后重试", cause, usererror.ToolSettingsDNS)
}

// offlinePackagePresent: the full package's installation data for this
// version is beside the program, so the installation downloads from it.
func offlinePackagePresent() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	_, m, err := offlinepack.Find(exe, version.Version, runtime.GOARCH)
	return err == nil && m != nil
}

func (s *Server) startEnvironment(syncTimezone bool) error {
	return s.startEnvironmentDisk(syncTimezone, false)
}

// prepareEnvironmentProxy brings the applied built-in proxy back behind the
// closed gate, for a start and for a component update (synchronizeEnvironment):
// both can follow a controller handoff, which the environment survives but
// which stops the old controller's proxy core. The gate stays closed: the
// caller checks the network once the environment's services answer. It
// returns the configuration in force afterwards.
func (s *Server) prepareEnvironmentProxy(reconnectContainer bool) (cage.Config, error) {
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		return cfg, err
	}
	if err = cfg.RequireManagedProxy(s.profile); err != nil {
		_ = s.closeProxyGate(err.Error())
		return cfg, err
	}
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		return cfg, err
	}
	if p.Selected == "" || p.Endpoint() != cfg.ProxyURL || p.Revision != cfg.ProxyRevision {
		return cfg, errProxyNotApplied
	}
	name, err := physicalProxyInterface(s.operationContext())
	if err != nil {
		_ = s.closeProxyGate(err.Error())
		return cfg, err
	}
	// The container runs, but its network worker exited before the file
	// share came up: no gate answers. Proxy recovery and the checks both
	// need one. Start only the worker again, with a new closed gate, then
	// go on through the normal start: attach, then the check.
	if reconnectContainer {
		if err := cfg.CheckRunning(filepath.Join(s.profile, "state")); err != nil {
			return cfg, err
		}
		s.setMessage("正在恢复容器连接…")
		if err := s.runCage("container-runtime", "start"); err != nil {
			return cfg, err
		}
	}
	configPath := filepath.Join(managedproxy.Dir(s.profile), "config.yaml")
	// DNS settings saved since the core started reach it here: the save
	// already restarts the environment, so reloading the core now adds no
	// further outage and its resolvers match guest DNS and the check.
	if s.bindingMatches(s.operationContext(), configPath, name, nil) && !proxyDNSOutdated(p, cfg) && proxyCoreRunning(s.operationContext(), s.profile, p) {
		return cfg, nil
	}
	// Every core start changes the report generation, including recovery.
	// The environment may still need its services installed or its
	// components repaired (an interrupted update, a second try), so the gate
	// stays closed here: every way a start succeeds (attach,
	// synchronizeEnvironment, a full boot), and a component update, check
	// the network once the environment's services answer.
	if err := s.applyProxy(p, cfg, proxyApplyOptions{checkAfterAttach: true}); err != nil {
		return cfg, err
	}
	return loadConfig(s.configPath)
}

func (s *Server) startEnvironmentDisk(syncTimezone, rebuild bool) error {
	s.desktopViews.reset()
	s.browserViews.reset()
	s.link().session.close()
	s.desktopStatus.invalidate()
	defer s.desktopStatus.invalidate()
	if err := s.requireStorageReady(); err != nil {
		return err
	}
	if loc, err := cage.GetStorageLocation(s.profile); errors.Is(err, cage.ErrStorageMissing) {
		// Remember the failure for /api/status. The poll itself does not read the disk.
		s.noteDeletedStorage(loc, err)
		return usererror.Fail("启动环境", "原因是环境存储目录已不存在", "选择一个本地文件夹作为新的环境存储", err, usererror.ToolSettingsProject)
	} else if err == nil {
		s.noteDeletedStorage(loc, nil)
	}
	if err := s.requireCurrentLinuxTransferMount(); err != nil {
		return err
	}
	pending, err := guestos.LoadInstallation(s.profile)
	if err != nil || (pending != nil && !hostimage.IsLinux(pending.System)) {
		return errors.New("请从首次安装入口继续原生系统安装")
	}
	linuxSystem, err := s.installedLinuxSystem()
	if err != nil {
		return err
	}
	if pending != nil {
		prepared, err := hostimage.Load(filepath.Join(s.profile, "state", "guest-media"))
		if err != nil || pending.Media == "" || prepared != pending.Source {
			return errors.New("请从首次安装入口完成本机系统材料准备")
		}
	}
	if _, err := validateWorkspace(s.environmentDir(), s.profile); err != nil {
		return err
	}
	reconnectContainer := false
	if containerenv.Configured(s.profile) {
		environment, err := containerenv.Load(s.profile)
		if err != nil {
			return err
		}
		state, err := environment.State(s.operationContext())
		if err != nil {
			return err
		}
		if state.Running && !state.MountsReady {
			s.mu.Lock()
			s.ready = false
			s.mu.Unlock()
			failure := &projectShareError{Recovery: "environment-restart", Message: "容器文件共享需要重新连接，请保存工作后完整停止并重新启动环境；文件和登录状态会保留。"}
			_ = s.closeProxyGate(failure.Message)
			return failure
		}
		reconnectContainer = !rebuild && environment.NeedsNetworkRecovery(s.operationContext(), state)
	} else if err := mountableEnvironmentDir(s.environmentDir()); err != nil {
		// A container's share is sshfs over a quoted path, a VM's is Lima's.
		return err
	} else if err := s.requireLimaPathFits(); err != nil {
		return err
	}
	cfg, err := s.prepareEnvironmentProxy(reconnectContainer)
	if err != nil {
		return err
	}

	if !rebuild {
		attachErr := s.attach()
		if guestComponentsUnavailable(attachErr) {
			return s.synchronizeEnvironment()
		}
		if attachErr == nil {
			// A keyless reset or a deletion while the environment was stopped
			// clears its sign-ins now, before the gate can open.
			if err := s.runPendingGuestWipe(s.attach); err != nil {
				return err
			}
			client, gateErr := s.gateClient()
			if gateErr == nil {
				state, e := client.Status(context.Background())
				if e == nil {
					if !s.ferryHeld() && state.Mode == cage.GateOpen && state.Report != nil && state.Report.Authorizes(state.RunID, cfg.Fingerprint(), time.Now()) == nil {
						s.publishGate(state)
						return nil
					}
					return s.checkNetworkIfWanted()
				}
			}
			s.setMessage("正在重启环境以加载 VM 外网络门槛…")
			if err := s.stopEnvironment(); err != nil {
				return err
			}
		}
	}
	if held := s.ferryHeldFailure(""); held != nil {
		// Signed out of Ferry its exit answers nobody: nothing to locate, and
		// the network stays closed. An installation needs it.
		if !s.environmentPrepared() || errors.Is(held, managedproxy.ErrNoNodeSelected) {
			return held
		}
		return s.bootEnvironment(rebuild)
	}
	s.mu.Lock()
	preferences := s.preferences
	auto := preferences.AutoTimezone || preferences.AutoLanguage
	s.mu.Unlock()
	s.setMessage("正在验证代理出口…")
	ctx := s.operationContext()
	observed, err := s.locationProbeGate(ctx)
	if err != nil {
		return err
	}
	located := cfg
	replaced := !s.vmRunning() && s.exitAwaitsBinding(cfg)
	if replaced {
		located.ExitPolicy.IP = "" // The time zone goes by the new exit.
	}
	loc, probeErr := probeEnvironmentLocation(ctx, cfg, s.locationOptions(preferences, located, syncTimezone && !s.vmRunning()))
	if s.operationContext().Err() != nil {
		return s.operationContext().Err()
	}
	if replaced && probeErr == nil {
		// Not bound here, the network check after the start says why.
		if bound, _, err := s.rebindReplacedExit(ctx, cfg, loc); err == nil {
			cfg = bound
		}
	}
	if err := s.finishLocationProbe(ctx, observed, cfg, loc, probeErr); err != nil {
		return err
	}
	if probeErr != nil && !s.environmentPrepared() {
		return setupProxyPreflightFailure(probeErr)
	}
	if cfg.ExitPolicy.NeedsBinding() && loc.IP != "" && !s.vmRunning() {
		bound := cfg.ExitPolicy.BindMissing(loc.exitLocation())
		if bound != cfg.ExitPolicy {
			cfg.ExitPolicy = bound
			if err = s.saveExitPolicyConfig(cfg); err != nil {
				return err
			}
		}
	}
	if auto && syncTimezone && !s.vmRunning() && probeErr == nil {
		within, _ := s.checkExitLocation(cfg.ExitPolicy, loc.IP, loc)
		updated := cfg
		if within == cage.CheckPassed {
			updated = autoRegionSettings(cfg, preferences, loc)
		}
		if updated != cfg {
			// Changing a live hostagent's profile is forbidden. Stop before replacing it.
			s.setMessage("正在应用出口所在地的时区与语言建议…")
			if err = s.stopEnvironment(); err != nil {
				return err
			}
			cfg = updated
			if err = writePrivate(s.configPath, cfg); err != nil {
				return err
			}
		}
	} else if probeErr != nil {
		s.setMessage("代理出口无法通过检查，正在启动离线环境…")
	}
	if !containerenv.Configured(s.profile) && !s.limaPrepared() {
		// The exit check can pass on the node's own name resolution while
		// encrypted DNS through it does not work, and the installation would
		// fail far into its downloads. A base already started (a resumed
		// installation) or the full package's installation data needs no
		// lookup first, as agent-vm.setup.sh skips its guest DNS check then.
		if !limaInstanceReady(filepath.Join(s.profile, "state", "lima", "base-building")) && !offlinePackagePresent() {
			s.setMessage("正在测试加密 DNS…")
			if err := cage.CheckSetupDNSTransport(ctx, cfg); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return setupDNSFailure(cfg, err)
			}
		}
		s.setMessage("首次准备 Linux 环境与开发工具，可能需要数分钟…")
		job := s.jobs.execution()
		job.setSetupProgress(&SetupProgress{Phase: "image", System: linuxSystem, Label: "正在准备 " + guestProgressName(linuxSystem) + " 镜像"})
		if err = s.runCage("setup"); err != nil {
			return err
		}
		job.setSetupProgress(&SetupProgress{Phase: "services", Label: "正在启动本机环境"})
		defer job.setSetupProgress(nil)
	}
	return s.bootEnvironment(rebuild)
}

// bootEnvironment boots the guest, unless it runs already, and connects its
// browser. Each part names itself: a start that hangs shows which one it is.
func (s *Server) bootEnvironment(rebuild bool) (err error) {
	switch {
	case !rebuild && s.vmRunning():
		// Only its browser has to come back.
		s.connectingBrowser()
	case containerenv.Configured(s.profile):
		s.setMessage("正在启动容器…")
	default:
		s.setMessage("正在启动虚拟机…")
	}
	s.markApplied()
	s.displayRate.Store(0)
	s.gpuDisplayOff.Store(false)
	// Since #1090 the public "up" only opens the desktop; vm-start boots the guest.
	boot := []string{"vm-start"}
	if rebuild {
		boot = append(boot, "--reset")
	}
	if err = s.runCage(boot...); err != nil {
		return err
	}
	// The direct display's parts went in at this boot, under a kernel without
	// the device's driver (an environment made by an earlier version): one
	// more boot shows them, as the generic kernel's (gpuRestartMarker).
	if s.jobs.execution().takeGPURestart() {
		const restarting = "正在重启环境以启用显示组件…"
		s.setMessage(restarting)
		if err = s.stopEnvironment(); err != nil {
			return s.displayRestartStopFailure(err)
		}
		// The stop said what it was doing; the boot is the restart's.
		s.setMessage(restarting)
		// A failed boot names its own step and cause (runCageContext); the
		// environment is stopped, and the next start boots it again.
		if err = s.runCage("vm-start"); err != nil {
			return err
		}
	}
	s.connectingBrowser()
	// The guest's outputs' service did not start at this boot (its parts
	// could not be installed, or it failed): every display is VNC's.
	s.gpuDisplayOff.Store(s.jobs.execution().gpuDisplayState() == "off")
	waited := time.Now()
	for i := 0; i < 8; i++ {
		if s.operationContext().Err() != nil {
			return s.operationContext().Err()
		}
		if err = s.attach(); err == nil {
			if err = s.runPendingGuestWipe(s.attach); err != nil {
				return err
			}
			return s.checkNetworkIfWanted()
		}
		time.Sleep(time.Second)
	}
	return browserNotReady(time.Since(waited))
}

// connectingBrowser names the last part of a start before the network check.
func (s *Server) connectingBrowser() { s.setMessage("正在连接浏览器…") }

func (s *Server) stopEnvironment() error {
	return s.stopEnvironmentContext(s.operationContext())
}

// displayRestartStopFailure is the stop's own failure, from the restart that
// shows the display parts. While the virtual machine still runs, a start
// boots nothing (vm.Lima.Start returns at once), so the parts stay off until
// a stop goes through: the lead says the environment still runs. Anything
// else is returned as it is.
func (s *Server) displayRestartStopFailure(err error) error {
	f, ok := usererror.AsFailure(err)
	if !ok || err.Error() != f.Error() || !s.vmRunning() && !s.vmOrphaned() {
		return err
	}
	copied := *f
	copied.Tools = append([]string(nil), f.Tools...)
	copied.Lead = displayRestartStopLead
	return &copied
}

const displayRestartStopLead = "停止环境以启用显示组件失败，环境仍在运行"

// stopEnvironmentContext is stopEnvironment with the stop commands run under
// ctx in place of the operation's context.
func (s *Server) stopEnvironmentContext(ctx context.Context) (returned error) {
	s.desktopStatus.invalidate()
	defer s.desktopStatus.invalidate()
	explicitStop := s.jobs.snapshot().Kind == "stop"
	defer func() {
		if explicitStop && returned == nil {
			returned = managedproxy.Stop(s.profile)
		}
	}()
	s.setMessage("正在停止环境…")
	if (explicitStop || s.jobs.snapshot().Kind == "storage") && !containerenv.Configured(s.profile) {
		if err := s.stopBaseBuild(ctx); err != nil {
			return err
		}
	}
	if client, err := s.gateClient(); err == nil {
		if state, e := client.Close(context.Background(), "环境正在停止"); e == nil {
			s.publishGate(state)
		}
	}
	s.mu.Lock()
	s.ready = false
	s.recovery = networkRecovery{}
	s.credentials = guestCredentials{}
	s.guestManifest = nil
	s.setGuestUpdateLocked(false, "")
	s.safety.Error = ""
	for use := range s.hostCLIUses {
		if use.cancel != nil {
			use.cancel()
		}
	}
	s.mu.Unlock()
	s.stopAgentAwake(true)
	s.terminals.closeAll()
	s.accountMoves.stop()
	s.mobileCLI.stopAll()
	s.desktopAppOps.cancelAll()
	s.closeProjectShares()
	s.closeHostTools()
	s.notifications.stopWatcher()
	if _, err := os.Stat(filepath.Join(s.instanceDir(), "lima.yaml")); !containerenv.Configured(s.profile) && os.IsNotExist(err) {
		return nil
	}
	// Internal restarts keep the already validated core alive. Explicit stop
	// releases it above only after the environment has stopped successfully.
	if err := s.runCageContext(ctx, "stop", "--keep-proxy"); err != nil {
		return err
	}
	return nil
}

// baseBuildInstance is the Lima instance a first setup builds in. Only its
// directory under this profile's state is read.
const baseBuildInstance = vmname.Template + "-building"

// stopBaseBuild stops a running base-building instance by name, also one no
// Workbench job started (#1702); its disk stays for the next setup. It checks
// again after the stop, so the proxy stops only once the instance has.
func (s *Server) stopBaseBuild(ctx context.Context) error {
	state := filepath.Join(s.profile, "state")
	running, _, err := cage.InstanceOwnerRunning(state, baseBuildInstance)
	if err != nil {
		return baseBuildUnknown(err)
	}
	if !running {
		return nil
	}
	// A failed stop names its own cause (runCageContext).
	if err := s.runCageContext(ctx, "stop", "--keep-proxy", baseBuildInstance); err != nil {
		return err
	}
	if running, _, err = cage.InstanceOwnerRunning(state, baseBuildInstance); err != nil {
		return baseBuildUnknown(err)
	} else if running {
		return usererror.Because("原因是虚拟机 "+baseBuildInstance+" 仍在运行，没能停止", "重试停止，不要手动删除环境目录", nil, usererror.ToolStop, usererror.ToolDiagnostics)
	}
	return nil
}

// baseBuildUnknown: the base-building records could not be read or name no
// process; the environment was not stopped.
func baseBuildUnknown(cause error) error {
	return usererror.Because("原因是无法确认虚拟机 "+baseBuildInstance+" 是否仍在运行，环境未停止", "重试停止，不要手动删除环境目录", cause, usererror.ToolStop, usererror.ToolDiagnostics)
}

// untrackedBaseBuild names a running base-building instance no Workbench job
// owns, such as one a setup outside the workbench left. Unknown or job-owned
// states report nothing.
func untrackedBaseBuild(profile string) map[string]string {
	if containerenv.Configured(profile) {
		return nil
	}
	running, jobID, err := cage.InstanceOwnerRunning(filepath.Join(profile, "state"), baseBuildInstance)
	if err != nil || !running || jobID != "" {
		return nil
	}
	return map[string]string{
		"instance": baseBuildInstance,
		"message":  "虚拟机 " + baseBuildInstance + " 仍在运行",
	}
}

// proxyDNSOutdated reports whether the core was configured with other DNS
// endpoints than the saved settings (the environment's DoH list and the node
// resolvers).
func proxyDNSOutdated(p managedproxy.Store, cfg cage.Config) bool {
	return !slices.Equal(p.CoreDNS(), cfg.DNSEndpoints()) || !slices.Equal(p.NodeResolvers(), cfg.BootstrapEndpoints())
}

var (
	startPreflightProxy = managedproxy.StartPreflight
	proxyCoreRunning    = managedproxy.Running
)

func needsBootstrapPreflight(old, candidate cage.Config, p managedproxy.Store) bool {
	return !slices.Equal(old.BootstrapEndpoints(), candidate.BootstrapEndpoints()) ||
		(p.Selected != "" && !slices.Equal(p.NodeResolvers(), candidate.BootstrapEndpoints()))
}

// outboundInterfaceChanged: a settings draft binds the core to another card
// than the saved setting.
func (s *Server) outboundInterfaceChanged(prefs Preferences) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return prefs.OutboundInterface != s.preferences.OutboundInterface
}

// needsCandidatePreflight: a settings draft is tested on a core of its own,
// not on the running one, when its node bootstrap DNS differs or it binds
// another card. The running core still uses the saved resolvers and card.
func (s *Server) needsCandidatePreflight(old, candidate cage.Config, p managedproxy.Store, prefs Preferences) bool {
	return s.outboundInterfaceChanged(prefs) || needsBootstrapPreflight(old, candidate, p)
}

// startCandidateProxy starts the core a settings draft is tested on: the
// applied node and routes, with the draft's DNS, bound to the draft's card.
// The running core and the gate stay as they are.
func (s *Server) startCandidateProxy(ctx context.Context, p managedproxy.Store, candidate cage.Config, prefs Preferences) (*managedproxy.PreflightProxy, error) {
	p.GuestDNS = candidate.DNSEndpoints()
	p.BootstrapDNS = candidate.BootstrapEndpoints()
	return startPreflightProxy(ctx, s.profile, p, prefs.OutboundInterface)
}

// probeCandidateLocation probes exit IP and location for candidate settings.
// When the effective node bootstrap DNS differs from the saved config or the
// active core's resolvers, or the draft binds another card, it validates
// through an isolated temporary core so replacing a failing bootstrap
// resolver or card can recover without touching the active proxy or guest
// gate (#748).
func (s *Server) probeCandidateLocation(ctx context.Context, old, candidate cage.Config, prefs Preferences) (Location, *cage.GateStatus, error) {
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		return Location{}, nil, err
	}
	probeCfg := candidate
	var observed *cage.GateStatus
	if s.needsCandidatePreflight(old, candidate, p, prefs) {
		preflight, err := s.startCandidateProxy(ctx, p, candidate, prefs)
		if err != nil {
			return Location{}, nil, err
		}
		defer preflight.Close()
		probeCfg.ProxyURL = preflight.Endpoint
	} else if old.Fingerprint() == candidate.Fingerprint() {
		observed, err = s.locationProbeGate(ctx)
		if err != nil {
			return Location{}, nil, err
		}
	}
	loc, err := probeEnvironmentLocation(ctx, probeCfg, s.locationOptions(prefs, candidate, true))
	return loc, observed, err
}

type jobRecoveryError struct {
	Recovery string
	Err      error
}

func (e *jobRecoveryError) Error() string { return e.Err.Error() }
func (e *jobRecoveryError) Unwrap() error { return e.Err }

func (s *Server) apply(v savedProfile, validate bool) error {
	return s.applyWithOptions(v, validate, false)
}

func (s *Server) applyWithOptions(v savedProfile, validate, saveStaticDraft bool) error {
	return s.applyFrom(v, nil, validate, saveStaticDraft)
}

// applyFrom is applyWithOptions for preferences built from base, the ones in
// force when the save was asked for; nil stands for the ones in force when
// it begins. Fields equal to base's are left to their latest value.
func (s *Server) applyFrom(v savedProfile, base *Preferences, validate, saveStaticDraft bool) error {
	// Before the environment stops for settings that cannot be saved.
	if err := s.preferencesHeld(); err != nil {
		return err
	}
	old, err := loadConfig(s.configPath)
	if err != nil {
		return err
	}
	// Network endpoints are generated by the node manager, including restore.
	v.Config.ProxyURL, v.Config.ProxyRevision = old.ProxyURL, old.ProxyRevision
	// The guest identity lives outside settings and is loaded anew on each read.
	v.Config.GuestProfile = old.GuestProfile
	s.mu.Lock()
	oldPrefs := s.preferences
	wasReady := vmAlive(s.profile, s.environmentDir())
	s.mu.Unlock()
	if base == nil {
		base = &oldPrefs
	}
	changed := environmentSettingsChanged(old, oldPrefs, v)
	var pendingStaticDraftErr error
	if changed && validate && old.RequireManagedProxy(s.profile) == nil {
		s.setMessage("正在验证新出口，现有环境保持运行…")
		ctx := s.operationContext()
		loc, observed, e := s.probeCandidateLocation(ctx, old, v.Config, v.Preferences)
		if observed != nil {
			if err := s.finishLocationProbe(ctx, observed, v.Config, loc, e); err != nil {
				return err
			}
		}
		if e != nil {
			if loc.IP == "" {
				manualStatic := v.Config.ExitPolicy.Mode == "static" && v.Config.ExitPolicy.IP != ""
				staticChanged := v.Config.ExitPolicy.Mode == "static" && v.Config.ExitPolicy != old.ExitPolicy
				staticAllowed := false
				if manualStatic {
					countryState, countryMsg := exitpolicy.CheckExitCountry(v.Config.ExitPolicy.IP, nil)
					if countryState == cage.CheckFailed {
						return errors.New("静态 IP 基准未保存：" + countryMsg)
					}
					staticAllowed = true
				}
				if saveStaticDraft && staticAllowed {
					// Offline static draft never treats manual input as live
					// observation evidence and never authorizes outbound traffic.
					v.Config.Timezone, v.Config.Locale, v.Config.BrowserLanguage = old.Timezone, old.Locale, old.BrowserLanguage
					pendingStaticDraftErr = e
				} else {
					if staticChanged {
						errMsg := fmt.Errorf("静态 IP 基准未保存，原规则保持不变：%w", e)
						if staticAllowed {
							return &jobRecoveryError{Recovery: "static-ip-draft-available", Err: errMsg}
						}
						return errMsg
					}
					return e
				}
			} else if v.Preferences.AutoTimezone || v.Preferences.AutoLanguage {
				return e
			}
		} else {
			v.Config = autoRegionSettings(v.Config, v.Preferences, loc)
		}
		if pendingStaticDraftErr == nil {
			v.Config.ExitPolicy = v.Config.ExitPolicy.BindMissing(loc.exitLocation())
			if result, message := s.checkExitLocation(v.Config.ExitPolicy, loc.IP, loc); result != cage.CheckPassed {
				if result == cage.CheckUnknown && e != nil && !v.Preferences.AutoTimezone && !v.Preferences.AutoLanguage {
					return errors.New("时区和语言已选择手动设置，但所有出口仍须确认国家或地区。请重试位置检测或切换节点；静态 IP 和不限地区不能跳过大陆出口检查，原配置保持不变")
				}
				return errors.New(message)
			}
		}
	}
	// A pause stays: the environment restarts below, and its network remains
	// closed until the user resumes it.
	if changed {
		if s.operationContext().Err() != nil {
			return s.operationContext().Err()
		}
		if err = writePrivate(filepath.Join(s.profile, "previous-profile.json"), savedProfile{old, oldPrefs}); err != nil {
			return err
		}
		if err = cage.SaveDNSOptionsFile(filepath.Join(s.profile, previousDNSFile), old.DNS); err != nil {
			return err
		}
		if err = s.stopEnvironment(); err != nil {
			return err
		}
		if pendingStaticDraftErr != nil {
			_ = s.closeProxyGate("已保存待验证的静态 IP 基准")
		}
	}
	// A project is a live directory grant in the same VM, never a lifecycle change.
	if v.Preferences.Workspace != "" && s.vmRunning() {
		s.setMessage("正在连接项目文件夹…")
		if _, err = s.connectProject(v.Preferences.Workspace, true); err != nil {
			return err
		}
	}
	cardClosed := false
	if oldPrefs.OutboundInterface != v.Preferences.OutboundInterface && s.proxyCoreWanted() {
		// The running core is still bound to the previous card. Close before
		// the new card is saved: when binding it fails below, the network
		// stays closed instead of staying open on the previous card.
		if err := s.closeProxyGate("出口网卡已更改"); err != nil {
			return err
		}
		cardClosed = s.vmRunning()
	}
	// notSaved: the settings could not be written after the network closed
	// for the new card. The network stays closed, now for that reason; the
	// core still runs on the previous card, and the full check opens it
	// again there.
	notSaved := func(err error) error {
		if !cardClosed {
			return err
		}
		_ = s.closeProxyGate("出口网卡没有保存")
		return usererror.Fail("应用设置", "原因是设置文件无法写入，出口网卡仍是原来的", "重新检测", err, usererror.ToolRecheck)
	}
	if v.Config.RequireManagedProxy(s.profile) == nil {
		err = s.saveExitPolicyConfig(v.Config)
	} else {
		err = writePrivate(s.configPath, v.Config)
	}
	if err == nil {
		// Older versions reject unknown configuration fields, so the extra
		// resolvers live in their own file beside the configuration.
		if err = cage.SaveDNSOptions(s.configPath, v.Config.DNS); err != nil {
			_ = writePrivate(s.configPath, old)
		}
	}
	if err != nil {
		return notSaved(err)
	}
	// Only the fields this save changes are written: a switch saved on its
	// own while the job ran (GPU 加速 in the status bar, the browser's home
	// page) keeps its value.
	if _, err = s.updatePreferences(func(p *Preferences) (bool, error) {
		*p = mergePreferences(*p, *base, v.Preferences)
		p.settleDisplay()
		return true, nil
	}); err != nil {
		_ = writePrivate(s.configPath, old)
		_ = cage.SaveDNSOptions(s.configPath, old.DNS)
		return notSaved(err)
	}
	s.mu.Lock()
	token, ready := s.credentials.Token, s.ready
	// Saved again after the defaults came back: nothing more to ask for.
	s.preferencesBad = ""
	s.mu.Unlock()
	s.jobs.execution().settingsSaved()
	relaySwitched := s.bindRelaySwitched(oldPrefs, v.Preferences)
	outboundSwitched := s.outboundInterfaceSwitched(oldPrefs, v.Preferences)
	s.udpSwitched(oldPrefs, v.Preferences)
	if !changed && ready && browserHomeURL(oldPrefs) != browserHomeURL(v.Preferences) {
		ctx, cancel := s.controlContext()
		defer cancel()
		if err = s.setBrowserHome(ctx, token, browserHomeURL(v.Preferences)); err != nil {
			return fmt.Errorf("设置已保存，但浏览器暂时未能应用默认网站，请恢复连接后重试：%w", err)
		}
	}
	if changed && wasReady {
		s.setMessage("正在重新连接环境…")
		if err = s.startEnvironment(false); err != nil {
			var network networkCheckError
			if errors.As(err, &network) {
				return fmt.Errorf("设置已保存，环境已启动。外网仍关闭，修复以下问题后可重新检测：%w", err)
			}
			return fmt.Errorf("设置已保存，环境尚未恢复就绪。请核对环境状态后重试启动：%w", err)
		}
	} else if changed && pendingStaticDraftErr == nil && v.Config.RequireManagedProxy(s.profile) == nil {
		if p, loadErr := managedproxy.Load(s.profile); loadErr == nil && p.Selected != "" && p.Endpoint() == v.Config.ProxyURL && p.Revision == v.Config.ProxyRevision && proxyDNSOutdated(p, v.Config) && proxyCoreRunning(s.operationContext(), s.profile, p) {
			s.setMessage("正在应用内置代理节点…")
			if err = s.applyProxy(p, v.Config, proxyApplyOptions{}); err != nil {
				return fmt.Errorf("设置已保存，但重启内置代理核心失败：%w", err)
			}
		}
	}
	if (outboundSwitched || relaySwitched) && !(changed && wasReady) {
		// A restart above already applied the node. Both changed at once:
		// one apply covers both.
		s.setMessage("正在应用内置代理节点…")
		if err = reapplyAfterSettings(s); err != nil {
			return err
		}
	}
	if pendingStaticDraftErr != nil {
		return staticDraftPendingError{fmt.Errorf("已保存待验证的静态 IP 基准（%s）。待代理恢复后请重新检测联网，实时出口、国家与隔离检查全部通过前不会放行外网：%w", v.Config.ExitPolicy.IP, pendingStaticDraftErr)}
	}
	return nil
}

func (s *Server) networkMonitorBlockedReason() string {
	if s.storageRecoveryStatus().Required {
		return "storage_recovery_pending"
	}
	return ""
}

// Only this phase needs the lifecycle lock. Full safety observation runs in its
// own loop, including while project operations hold the lifecycle lock.
func (s *Server) monitorNetworkTick(observed proxyInterfaceObservation, timing *monitorTiming) {
	if reason := s.networkMonitorBlockedReason(); reason != "" {
		timing.result = reason
		return
	}
	s.applyProxyInterfaceObservation(observed)
	timing.stage("physical_interface_apply")
	s.checkProxyHealth()
	timing.stage("proxy_health")
	s.recoverNetwork()
	timing.stage("recovery")
	s.refreshProxySubscriptions()
	timing.stage("subscriptions")
}

func (s *Server) monitorNetwork(ctx context.Context) {
	runMonitorRounds(ctx, func(skipped *int) { s.runNetworkMonitorTick(ctx, skipped) })
}

const monitorRoundInterval = 5 * time.Second

// runMonitorRounds runs the first round immediately, then waits a full
// monitorRoundInterval after each round completes before starting the next.
// Used by both the environment and network monitors.
func runMonitorRounds(ctx context.Context, tick func(*int)) {
	skipped := 0
	for ctx.Err() == nil {
		tick(&skipped)
		// Start the interval after the round finishes so a slow probe or
		// attach never causes another round to start immediately.
		timer := time.NewTimer(monitorRoundInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (s *Server) runNetworkMonitorTick(ctx context.Context, skipped *int) {
	timing := s.startMonitorTiming()
	defer s.recordMonitorTiming("network", timing)
	if reason := s.networkMonitorBlockedReason(); reason != "" {
		*skipped = 0
		timing.result = reason
		return
	}
	observed := s.observeProxyInterface(ctx)
	timing.stage("physical_interface")
	if ctx.Err() != nil {
		timing.result = "cancelled"
		return
	}
	ran := false
	s.withNetworkMonitorLock(timing, skipped, func() {
		ran = true
		if ctx.Err() != nil {
			timing.result = "cancelled"
			return
		}
		s.monitorNetworkTick(observed, timing)
	})
	// The Claude Desktop install holds the lock shared for its whole run, so
	// the tick above never ran then, and with it the Ferry exit watcher, the
	// heartbeat (Ferry showed the computer offline) and the revoke cleanup
	// (Ferry audit 12-12 L7). They take no lock: they read files, talk to
	// Ferry and submit jobs, which wait for the install as any job does.
	if !ran && ctx.Err() == nil && s.installRunsAlone() {
		s.ferryWatchExit()
		timing.stage("ferry_watch")
	}
	// Takes no operation lock either, so an install does not hold it back.
	s.moveAccountLinks()
}

// installRunsAlone: the job that runs is the Claude Desktop install, the one
// that holds the operation lock shared (sharedJobKind).
func (s *Server) installRunsAlone() bool {
	job := s.jobs.snapshot()
	return job.Running && sharedJobKind(job.Kind)
}

func (s *Server) withNetworkMonitorLock(timing *monitorTiming, skipped *int, tick func()) {
	s.mu.Lock()
	// Publish ownership with acquisition so project requests can distinguish
	// the monitor from a lifecycle operation and wait only for the former.
	yielded := s.projectOperationWaiters > 0
	acquired := !yielded && s.op.TryLock()
	if acquired {
		s.networkMonitorDone = make(chan struct{})
	}
	s.mu.Unlock()
	switch {
	case acquired:
		*skipped = 0
		defer func() {
			s.mu.Lock()
			s.op.Unlock()
			close(s.networkMonitorDone)
			s.networkMonitorDone = nil
			s.mu.Unlock()
		}()
		tick()
	case yielded:
		*skipped = 0
		timing.result = "project_operations_waiting"
	default:
		*skipped += 1
		timing.result = "operation_lock_busy"
		timing.stages = append(timing.stages, fmt.Sprintf("consecutive_lock_skips=%d", *skipped))
	}
}

func vmAlive(profile, workspace string) bool {
	if containerenv.Configured(profile) {
		environment, err := containerenv.Load(profile)
		if err != nil {
			return false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		state, err := environment.State(ctx)
		return err == nil && state.Running
	}
	if workspace == "" {
		return false
	}
	b, e := os.ReadFile(filepath.Join(profile, "state", "lima", cage.InstanceName(profile, workspace), "cage-running.json"))
	if e != nil {
		return false
	}
	var record struct {
		PID     int    `json:"pid"`
		Started string `json:"started"`
	}
	if json.Unmarshal(b, &record) != nil || record.PID < 1 {
		return false
	}
	return processExists(record.PID) && cage.ProcessStartMatches(record.PID, record.Started)
}
func (s *Server) vmRunning() bool {
	return vmAlive(s.profile, s.environmentDir())
}

// inspectInstance is vm.InstanceAt. Tests replace it.
var inspectInstance = vm.InstanceAt

// vmOrphaned reports a work VM whose QEMU outlived its host agent (Lima
// shows it Broken): Cage has no running record for it, yet only a stop ends
// it (#508). Without a QEMU PID file there is nothing to inspect, so a
// stopped environment's status poll costs one stat.
func (s *Server) vmOrphaned() bool {
	if containerenv.Configured(s.profile) || s.environmentDir() == "" {
		return false
	}
	if _, err := os.Stat(filepath.Join(s.instanceDir(), "qemu.pid")); err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	home, logical := s.commandLimaHome()
	inst, err := inspectInstance(ctx, home, logical, cage.InstanceName(s.profile, s.environmentDir()))
	return err == nil && inst.Orphaned
}

// EnvironmentRunning reports whether the environment of the profile holding
// configPath is up, from its running record, without asking the controller.
func EnvironmentRunning(configPath string) bool {
	profile := filepath.Dir(configPath)
	return vmAlive(profile, environmentWorkspace(profile))
}

// failureOperation is the name our failure rules (environment_failure.go)
// know an environment subprocess by: the boot is "up", which #1090 renamed
// to the subprocess vm-start. Starting a container's network worker again
// is part of a start too.
func failureOperation(args ...string) string {
	if len(args) == 0 {
		return ""
	}
	switch {
	case args[0] == "vm-start", args[0] == "container-runtime" && len(args) > 1 && args[1] == "start":
		return "up"
	}
	return args[0]
}
