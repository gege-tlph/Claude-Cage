package managedproxy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

// Preserve causes for errors.Is/As without exposing private socket paths,
// request URLs, credentials or response contents in displayed/logged errors.
type coreError struct {
	stage  string
	err    error
	status int // HTTP status from the core API, 0 when no response arrived
}

func (e *coreError) Error() string {
	message := "代理核心操作失败（" + e.stage + "）"
	var nested *coreError
	var errno syscall.Errno
	var network net.Error
	switch {
	case e.err == nil:
		return message
	case errors.As(e.err, &nested):
		return message + ": " + nested.Error()
	case errors.Is(e.err, context.Canceled):
		return message + ": context canceled"
	case errors.Is(e.err, context.DeadlineExceeded):
		return message + ": context deadline exceeded"
	case errors.As(e.err, &errno):
		return fmt.Sprintf("%s: errno %d", message, errno)
	case errors.As(e.err, &network) && network.Timeout():
		return message + ": timeout"
	default:
		return fmt.Sprintf("%s: %T", message, e.err)
	}
}

func (e *coreError) Unwrap() error { return e.err }

// CorePath deliberately never searches PATH or another application's bundle.
func CorePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return corePathBeside(exe)
}

// corePathBeside looks next to the real executable: a command started through
// a symbolic link, such as the one install-cli creates, reports the link's
// path (#1364). A link that cannot be resolved is an error: the link's own
// directory may hold another mihomo, and that one is never used.
func corePathBeside(exe string) (string, error) {
	if runtime.GOOS != "windows" {
		resolved, err := filepath.EvalSymlinks(exe)
		if err != nil {
			return "", &coreError{stage: "executable.resolve", err: err}
		}
		exe = resolved
	}
	name := "mihomo"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, p := range []string{filepath.Join(filepath.Dir(exe), name), filepath.Join(filepath.Dir(exe), "..", "proxy-core", name)} {
		if st, e := os.Stat(p); e == nil && st.Mode().IsRegular() && (runtime.GOOS == "windows" || st.Mode()&0111 != 0) {
			return filepath.Clean(p), nil
		}
	}
	return "", missingCoreError(name, runtime.GOOS)
}

// missingCoreError names where CorePath looks, without the host path.
func missingCoreError(name, goos string) error {
	build := "源码构建请运行 make cage-core"
	if goos == "windows" {
		build = "源码构建请运行 scripts/build-windows.ps1"
	}
	return fmt.Errorf("Cage lite 随附代理核心缺失：%s 应与 cage 可执行文件位于同一目录，或位于其上级目录的 proxy-core 中；请重新安装完整应用，%s", name, build)
}
func Validate(ctx context.Context, profile string, s Store) error {
	core, err := CorePath()
	if err != nil {
		return err
	}
	b, err := s.Runtime(profile)
	if err != nil {
		return err
	}
	dir := Dir(profile)
	if err = host.EnsurePrivateDir(dir); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "validate-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = host.ProtectFile(f.Name()); err != nil {
		f.Close()
		return err
	}
	if _, err = f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return validateCoreConfig(ctx, profile, core, dir, f.Name())
}

// validationFailure keeps the core's exit status under the text shown.
type validationFailure struct {
	message string
	cause   error
}

func (e *validationFailure) Error() string { return e.message }
func (e *validationFailure) Unwrap() error { return e.cause }

// ValidationUnfinishedError is the core's check of a configuration that did
// not finish: it ran out of time (TimedOut, coreValidationTimeout), or
// exited with Code without a verdict on the configuration. The check alone
// cannot tell what its caller has saved.
type ValidationUnfinishedError struct {
	TimedOut bool
	Code     int
	Cause    error
}

func (e *ValidationUnfinishedError) Error() string {
	if e.TimedOut {
		return "代理核心 15 秒内没有完成配置校验，请重试；仍失败时在“设置 › 关于 › 诊断包”中导出诊断包"
	}
	return fmt.Sprintf("代理核心没有完成配置校验（退出码 %d），请重试；仍失败时在“设置 › 关于 › 诊断包”中导出诊断包", e.Code)
}

func (e *ValidationUnfinishedError) Unwrap() error { return e.Cause }

// coreValidationTimeout bounds the core's check of a configuration. Tests
// shorten it.
var coreValidationTimeout = 15 * time.Second

// validateCoreConfig runs the core's own check of config. A validator may
// fail before writing any output: its exit status is kept even then, without
// copying command arguments or configuration into the event. Only a check
// that finished and named a node asks for the node to be edited; an exit,
// a signal or a file error says nothing about the candidate (#1408).
func validateCoreConfig(parent context.Context, profile, core, dir, config string) error {
	ctx, cancel := context.WithTimeout(parent, coreValidationTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, core, "-t", "-d", dir, "-f", config)
	host.HideCommandWindow(cmd)
	cmd.Env = coreEnvironment(dir)
	log := diagnostics.New(profile)
	// Mihomo also prints "test failed" on file I/O errors. Require a proxy
	// parser diagnostic for this candidate before suggesting a node edit.
	var proxyError, rejected bool
	output := diagnostics.NewStreamWithConsumer(log, "proxy-validation", "error", nil, func(line string) bool {
		if strings.Contains(line, ` level=error msg="proxy `) {
			proxyError = true
		}
		if line == "configuration file "+config+" test failed" {
			rejected = true
		}
		return false
	})
	cmd.Stdout, cmd.Stderr = output, output
	err := cmd.Run()
	_ = output.Close()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		_ = log.Record("error", "proxy-validation", ctx.Err().Error())
		if parent.Err() != nil {
			return parent.Err()
		}
		return &ValidationUnfinishedError{TimedOut: true, Cause: ctx.Err()}
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		_ = log.Record("error", "proxy-validation", fmt.Sprintf("exit_code=%d %s", exit.ExitCode(), exit.ProcessState))
		if exit.Exited() && rejected && proxyError {
			return &validationFailure{"随附的 Mihomo 核心未通过配置校验，请核对节点协议和参数；可在“设置 › 关于 › 诊断包”中导出诊断包查看校验记录；原配置已保留", exit}
		}
		return &ValidationUnfinishedError{Code: exit.ExitCode(), Cause: exit}
	}
	cause := &coreError{stage: "启动配置校验", err: err}
	_ = log.Record("error", "proxy-validation", cause.Error())
	return &validationFailure{"无法启动自带代理核心", cause}
}
func API(ctx context.Context, profile, method, path string, body any, reply any) error {
	return apiOnSocket(ctx, Socket(profile), method, path, body, reply)
}

func apiOnSocket(ctx context.Context, socketPath, method, path string, body any, reply any) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return requestOnSocket(ctx, socketPath, method, path, body, reply)
}

// ProbeDelay measures one node against one target using the interactive speed-test budget.
func ProbeDelay(ctx context.Context, profile, route, target string) (int, error) {
	return probeDelay(ctx, profile, route, target, 5*time.Second)
}

// WarmSelectedRoute gives the applied chain time for its first connection
// after a network change. A controller probe supplies no guest exit evidence.
func WarmSelectedRoute(ctx context.Context, profile, target string) error {
	_, err := probeDelay(ctx, profile, Group, target, 20*time.Second)
	return err
}

func probeDelay(ctx context.Context, profile, route, target string, budget time.Duration) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, budget+5*time.Second)
	defer cancel()
	path := fmt.Sprintf("/proxies/%s/delay?timeout=%d&url=%s", url.PathEscape(route), budget.Milliseconds(), url.QueryEscape(target))
	var result struct {
		Delay int `json:"delay"`
	}
	err := requestOnSocket(ctx, Socket(profile), http.MethodGet, path, nil, &result)
	return result.Delay, err
}

func requestOnSocket(ctx context.Context, socketPath, method, path string, body any, reply any) error {
	tr := &http.Transport{Proxy: nil, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", socketPath)
	}}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirect refused") }}
	var data []byte
	var err error
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return &coreError{stage: "api.encode", err: err}
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://cage-proxy"+path, bytes.NewReader(data))
	if err != nil {
		return &coreError{stage: "api.request", err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return &coreError{stage: "api.transport", err: err}
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return &coreError{stage: fmt.Sprintf("api.http-%d", res.StatusCode), status: res.StatusCode}
	}
	if reply != nil {
		if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(reply); err != nil {
			return &coreError{stage: "api.decode", err: err}
		}
	}
	return nil
}

// DelayError explains a failed /proxies/{id}/delay call. Checked against the
// bundled mihomo v1.19.33 hub/route: 404 when the node is not loaded
// (findProxyByName), 504 when the test timed out, 503 when the node failed to
// connect or respond, 400 for an invalid query. 408 is not sent by that version
// and is treated as a timeout only for forward compatibility. Only fixed text and the API stage are
// reported; node addresses and core output stay out of the message.
//
// CoreUnreachable tells the ones that say nothing about the node.
// DelayFailure carries a fixed code next to the message: unloaded, timeout
// or upstream. Other failures have no code and make no claim about whether
// the node is loaded.
type DelayFailure struct {
	Code string
	error
}

func (e *DelayFailure) Unwrap() error { return e.error }

func DelayError(err error) error {
	var core *coreError
	if !errors.As(err, &core) {
		return fmt.Errorf("测速失败：%w", err)
	}
	switch {
	case core.status == http.StatusNotFound:
		return &DelayFailure{"unloaded", errors.New("节点未载入核心；请先应用节点以载入当前列表")}
	case core.status == http.StatusGatewayTimeout || core.status == http.StatusRequestTimeout:
		return &DelayFailure{"timeout", errors.New("测速超时：5 秒内没有响应")}
	case core.status == http.StatusServiceUnavailable:
		return &DelayFailure{"upstream", errors.New("测速失败：连接节点或前置失败")}
	case core.status != 0:
		return fmt.Errorf("测速失败：代理核心返回 HTTP %d", core.status)
	case strings.HasPrefix(core.stage, "api.transport"):
		return coreUnreachable{fmt.Errorf("代理核心未运行或无法连接；请先应用节点。%w", err)}
	default:
		return fmt.Errorf("测速失败：%w", err)
	}
}

type coreUnreachable struct{ error }

func (e coreUnreachable) Unwrap() error { return e.error }

// CoreUnreachable says err, from DelayError, means that the core did not
// answer at all, whatever the node.
func CoreUnreachable(err error) bool {
	var unreachable coreUnreachable
	return errors.As(err, &unreachable)
}

// DelayTimedOut reports whether a raw /proxies/{id}/delay error is the core's
// timeout reply, which another target may still answer.
func DelayTimedOut(err error) bool {
	var core *coreError
	return errors.As(err, &core) && (core.status == http.StatusGatewayTimeout || core.status == http.StatusRequestTimeout)
}

func Running(ctx context.Context, profile string, s Store) bool {
	return RunningStage(ctx, profile, s) == ""
}

// RunningStage reports a fixed diagnostic stage code when the managed proxy
// core is not ready for the selected route. It never includes node addresses,
// credentials, headers, or host paths.
func RunningStage(ctx context.Context, profile string, s Store) string {
	return runningStageError(checkRunning(ctx, profile, s))
}

func runningStageError(err error) string {
	if err == nil {
		return ""
	}
	var core *coreError
	if errors.As(err, &core) && core.stage != "" {
		if errors.Is(err, context.DeadlineExceeded) {
			return core.stage + ".timeout"
		}
		return core.stage
	}
	if errors.Is(err, ErrLocalProxyNode) {
		return "route.local_node"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return "route"
}

func checkRunning(ctx context.Context, profile string, s Store) error {
	if _, err := s.Route(); err != nil {
		return err
	}
	configPath := filepath.Join(Dir(profile), "config.yaml")
	bound, err := BoundInterface(configPath)
	if err != nil || bound == "" {
		return &coreError{stage: "readiness.bound-interface", err: err}
	}
	// In relay mode the core itself binds nothing, and the relay must be up
	// with the port and credentials of the config (review A1, A2).
	if record, err := configBindRelay(configPath); err != nil {
		return &coreError{stage: "readiness.bind-relay", err: err}
	} else if record != nil {
		if err := checkBindRelay(ctx, profile, record.Port); err != nil {
			return err
		}
		bound = ""
	}
	return checkRunningSocket(ctx, Socket(profile), bound, s)
}

// checkRunningSocket checks the core at socketPath; bound is the
// interface-name it must run with ("" in relay mode).
func checkRunningSocket(ctx context.Context, socketPath, bound string, s Store) error {
	var cfg struct {
		Port         int    `json:"mixed-port"`
		Interface    string `json:"interface-name"`
		UnifiedDelay bool   `json:"unified-delay"`
	}
	var group struct {
		Now string `json:"now"`
	}
	if err := apiOnSocket(ctx, socketPath, "GET", "/configs", nil, &cfg); err != nil {
		return &coreError{stage: "readiness.configs", err: err}
	}
	if cfg.Port != s.Port {
		return &coreError{stage: "readiness.port"}
	}
	if cfg.Interface != bound {
		return &coreError{stage: "readiness.interface"}
	}
	if !cfg.UnifiedDelay {
		return &coreError{stage: "readiness.unified-delay"}
	}
	if err := apiOnSocket(ctx, socketPath, "GET", "/proxies/"+Group, nil, &group); err != nil {
		return &coreError{stage: "readiness.group", err: err}
	}
	if group.Now != s.Selected {
		return &coreError{stage: "readiness.selection"}
	}
	if s.HasRelayGroups() {
		hops, err := s.ResolveRoute()
		if err != nil {
			return err
		}
		for _, hop := range hops {
			if hop.Relay == nil {
				continue
			}
			var relayGroup struct {
				Type string   `json:"type"`
				All  []string `json:"all"`
			}
			if err := apiOnSocket(ctx, socketPath, "GET", "/proxies/"+hop.GroupName, nil, &relayGroup); err != nil {
				return &coreError{stage: "readiness.relay-group", err: err}
			}
			if !relayGroupMatches(relayGroup.Type, relayGroup.All, hop) {
				return &coreError{stage: "readiness.relay-group"}
			}
		}
	}
	return nil
}
func label(profile string) string {
	h := sha256.Sum256([]byte(profile))
	return fmt.Sprintf("local.claude-cage.managed-proxy.%x", h[:8])
}

// coreReadyTimeout matches Linux and Windows; a freshly signed core can take
// several seconds on its first launch.
const coreReadyTimeout = 15 * time.Second

// launchdStartArgs registers the per-profile job and then starts that job.
func launchdStartArgs(uid int, label, plist string) (bootstrap, kickstart []string) {
	domain := "gui/" + strconv.Itoa(uid)
	return []string{"bootstrap", domain, plist}, []string{"kickstart", domain + "/" + label}
}

// launchdBundleID is the identifier of the App that holds executable, or ""
// for a cage outside an App. It is read from the App: the Intel test App has
// an identifier of its own.
func launchdBundleID(executable string) string {
	resources := filepath.Dir(executable)
	contents := filepath.Dir(resources)
	if filepath.Base(resources) != "Resources" || filepath.Base(contents) != "Contents" ||
		!strings.EqualFold(filepath.Ext(filepath.Dir(contents)), ".app") {
		return ""
	}
	path := filepath.Join(contents, "Info.plist")
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	out, err := exec.Command("/usr/bin/plutil", "-extract", "CFBundleIdentifier", "raw", "-expect", "string", path).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// launchdServicePlist is the core's job. launchd starts it, not the App, so
// the job names its App itself: System Settings then lists it under the App,
// and access to the local network is asked for and kept in the App's name
// (TN3179). For the list macOS wants cage and the App signed by one team, so
// a build without a Developer ID is not grouped.
func launchdServicePlist(profile, executable, configPath string) string {
	escape := func(s string) string { var b bytes.Buffer; _ = xml.EscapeText(&b, []byte(s)); return b.String() }
	association := ""
	if id := launchdBundleID(executable); id != "" {
		association = `<key>AssociatedBundleIdentifiers</key><array><string>` + escape(id) + `</string></array>`
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd"><plist version="1.0"><dict><key>Label</key><string>%s</string><key>ProgramArguments</key><array><string>%s</string><string>log-relay</string><string>proxy</string></array><key>EnvironmentVariables</key><dict><key>HOME</key><string>%s</string><key>PATH</key><string>/usr/bin:/bin</string><key>CLAUDE_CAGE_CONFIG</key><string>%s</string></dict>%s<key>RunAtLoad</key><true/></dict></plist>`, escape(label(profile)), escape(executable), escape(Dir(profile)), escape(configPath), association)
}

func servicePath(profile string) string { return filepath.Join(Dir(profile), "managed-service.plist") }
func Stop(profile string) error {
	if runtime.GOOS == "windows" {
		return stopWindowsCore(profile)
	}
	if runtime.GOOS == "linux" {
		return stopLinuxCore(profile)
	}
	if _, err := os.Stat(servicePath(profile)); os.IsNotExist(err) {
		return nil
	}
	if runtime.GOOS != "darwin" {
		return errors.New("内置代理当前支持 macOS")
	}
	domain := "gui/" + strconv.Itoa(os.Getuid())
	if exec.Command("launchctl", "print", domain+"/"+label(profile)).Run() != nil {
		return nil
	}
	if exec.Command("launchctl", "bootout", domain, servicePath(profile)).Run() != nil {
		return errors.New("未能停止 Cage lite 专属代理进程")
	}
	return nil
}

// waitPortFree tries to listen on the core's port until it can or wait
// has passed; a port still taken then belongs to another program.
func waitPortFree(ctx context.Context, port int, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			return l.Close()
		}
		if !time.Now().Before(deadline) {
			return errors.New("代理端口已被占用，请更换独立端口")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func Start(ctx context.Context, profile string, s Store) error {
	if _, err := s.Route(); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return startWindowsCore(ctx, profile, s)
	}
	if runtime.GOOS == "linux" {
		return startLinuxCore(ctx, profile, s)
	}
	if runtime.GOOS != "darwin" {
		return errors.New("内置代理当前支持 macOS")
	}
	name, err := PhysicalInterface(ctx)
	if err != nil {
		return err
	}
	path := filepath.Join(Dir(profile), "config.yaml")
	if BindingMatchesFor(ctx, path, name, s.NodeScope()) && Running(ctx, profile, s) {
		return nil
	}
	if err := Validate(ctx, profile, s); err != nil {
		return err
	}
	if err := Stop(profile); err != nil {
		return err
	}
	// Never attach to or kill an unknown listener, even if it uses our port.
	// launchctl bootout returns before the old core has exited, so its port
	// is given a few seconds to free up (#1612).
	if err := waitPortFree(ctx, s.Port, 5*time.Second); err != nil {
		return err
	}
	_, err = CorePath()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(Socket(profile)), 0700); err != nil {
		return err
	}
	if err = os.Chmod(filepath.Dir(Socket(profile)), 0700); err != nil {
		return err
	}
	b, err := s.Runtime(profile)
	if err != nil {
		return err
	}
	b, err = BindInterfaceFor(ctx, b, name, s.NodeScope())
	if err != nil {
		return err
	}
	b = s.addUDPEntry(profile, b)
	if err = Write(path, b); err != nil {
		return err
	}
	// A record that cannot be written is removed: no node is then pending.
	_ = s.RecordStart(profile)
	_ = os.Remove(Socket(profile))
	executable, err := host.Executable()
	if err != nil {
		return err
	}
	configPath := os.Getenv("CLAUDE_CAGE_CONFIG")
	if configPath == "" {
		configPath = filepath.Join(profile, "config.json")
	}
	// Written for every start, so a job from an earlier version is replaced.
	plist := launchdServicePlist(profile, executable, configPath)
	if err = Write(servicePath(profile), []byte(plist)); err != nil {
		return err
	}
	bootstrap, kickstart := launchdStartArgs(os.Getuid(), label(profile), servicePath(profile))
	if exec.CommandContext(ctx, "launchctl", bootstrap...).Run() != nil {
		return errors.New("无法启动自带代理核心")
	}
	// RunAtLoad is only a request: a GUI domain in on-demand-only mode keeps
	// the job pending. Start it explicitly; without -k a running job is kept.
	// The readiness wait below still decides whether the core is usable.
	if err := exec.CommandContext(ctx, "launchctl", kickstart...).Run(); err != nil {
		diagnostics.Log("warn", "proxy", "launchd kickstart failed; waiting for RunAtLoad")
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(coreReadyTimeout)
	defer deadline.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = Stop(profile)
			return ctx.Err()
		case <-deadline.C:
			_ = Stop(profile)
			return ErrCoreNotReady
		case <-ticker.C:
			if Running(ctx, profile, s) {
				if err = os.Chmod(Socket(profile), 0600); err != nil {
					_ = Stop(profile)
					return err
				}
				return nil
			}
		}
	}
}
