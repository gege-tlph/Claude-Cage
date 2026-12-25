package workbench

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// Plugin desktop applications (contributes.desktopApps): a vendor's
// graphical application that a guest plugin names, installed in the
// environment from the vendor's own source and shown in a display of its own.
// Install, update, repair and remove are jobs of their own kinds (desktop-app-*),
// with the application as the job's Target; open and close run beside the
// job queue (desktop_app_ops.go).

//go:embed linux-app-desktop.sh
var linuxAppDesktop string

//go:embed linux-app-install.sh
var linuxAppInstall string

//go:embed linux-app-resolve.sh
var linuxAppResolve string

//go:embed linux-app-place.sh
var linuxAppPlace string

//go:embed linux-app-check.sh
var linuxAppCheck string

//go:embed linux-apt-latest.sh
var linuxAptLatest string

//go:embed linux-app-names.sh
var linuxAppNames string

//go:embed linux-app-remove.sh
var linuxAppRemove string

// desktopAppResolverLimit is the largest resolver program a plugin may have.
const desktopAppResolverLimit = 256 << 10

// desktopAppInstance is the environment's name for one plugin application.
// It has the form of a Desktop instance, so the display, clipboard, file
// chooser and downloads that serve Desktop instances serve it too, and it
// carries neither the plugin's name nor the product's.
func desktopAppInstance(plugin, app string) string {
	sum := sha256.Sum256([]byte("desktop-app\x00" + plugin + "\x00" + app))
	return hex.EncodeToString(sum[:12])
}

type desktopAppTarget struct {
	plugin string
	dir    string
	app    hostbridge.DesktopApp
	id     string
}

func (t desktopAppTarget) key() string { return t.plugin + "/" + t.app.ID }

// desktopAppDataPaths: the application's data and records, relative to the
// home. Every application has the session's own folders: its input method
// and caches are data, its keyring (sign-ins the application stored) a
// record. A reviewed application adds its own (desktopAppReview data,
// records).
func (t desktopAppTarget) dataPaths() (data, records []string) {
	data = []string{".local/share/desktop-apps/" + t.id + "/input", ".cache/desktop-apps/" + t.id}
	records = []string{".local/share/desktop-apps/" + t.id + "/keyring"}
	if review, ok := reviewedDesktopApps[t.plugin]; ok && review.appID == t.app.ID {
		data = append(data, review.data...)
		records = append(records, review.records...)
	}
	return data, records
}

// appDataTarget is what 数据管理 reads, exports and clears: two sets of
// paths under the home ("data", then "records") of an application that runs
// as one systemd unit, which refuses the export and the clear while active.
// A plugin's application (desktopAppTarget.dataTarget) or Claude Desktop's
// default instance (claudeDesktopDataTarget). lock, under the home, is the
// file its opener holds from the start of an opening until the unit is
// ready or has failed; empty where openings and clears are both jobs.
type appDataTarget struct {
	title, unit, key string
	data, records    []string
	lock             string
}

func (t desktopAppTarget) dataTarget() appDataTarget {
	data, records := t.dataPaths()
	return appDataTarget{title: t.app.Title, unit: "desktop-" + t.id, key: t.key(), data: data, records: records,
		lock: ".local/share/desktop-apps/" + t.id + "/launch.lock"}
}

// desktopAppLockWait is how long a clear waits for an opening the guest is
// still running (linux-app-desktop.sh holds the lock until the unit is
// ready or has failed).
const desktopAppLockWait = 60

// desktopAppDataPathValid: a path under the home, with no way out of it.
func desktopAppDataPathValid(path string) bool {
	if path == "" || strings.HasPrefix(path, "/") || strings.ContainsAny(path, "\x00\n'\"\\$`") {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// desktopAppDataScript prints the bytes held by each set of paths ("data"
// then "records"), or, with clear, first removes the chosen sets. A clear
// first takes the opener's lock, so it never runs beside an opening, and
// stops with desktop-app-opening when that is not free in time. A unit in
// any state but inactive or failed (starting before its window shows,
// running, stopping) stops it with desktop-app-running and the state.
func desktopAppDataScript(t appDataTarget, clearData, clearRecords bool) (string, error) {
	data, records := t.data, t.records
	quote := func(paths []string) (string, error) {
		quoted := make([]string, 0, len(paths))
		for _, path := range paths {
			if !desktopAppDataPathValid(path) {
				return "", fmt.Errorf("invalid data path %q", path)
			}
			quoted = append(quoted, shellescape.Quote(path))
		}
		return strings.Join(quoted, " "), nil
	}
	dataList, err := quote(data)
	if err != nil {
		return "", err
	}
	recordList, err := quote(records)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("set -euo pipefail\ncd \"$HOME\"\n")
	b.WriteString("data=(" + dataList + ")\nrecords=(" + recordList + ")\n")
	if clearData || clearRecords {
		if t.lock != "" {
			if !desktopAppDataPathValid(t.lock) {
				return "", fmt.Errorf("invalid lock path %q", t.lock)
			}
			lock := shellescape.Quote(t.lock)
			fmt.Fprintf(&b, "mkdir -p -- \"$(dirname -- %s)\"\nexec 9>%s\nif ! flock -w %d 9; then echo desktop-app-opening >&2; exit 1; fi\n", lock, lock, desktopAppLockWait)
		}
		b.WriteString("state=$(systemctl show --property=ActiveState --value " + t.unit + ".service)\n")
		b.WriteString("case $state in inactive|failed|'') ;; *) echo \"desktop-app-running state=$state\" >&2; exit 1 ;; esac\n")
		if clearData {
			b.WriteString("rm -rf -- \"${data[@]}\"\n")
		}
		if clearRecords {
			b.WriteString("rm -rf -- \"${records[@]}\"\n")
		}
	}
	// du counts what exists; a missing path is nothing.
	b.WriteString("size() { local total=0 n; for p in \"$@\"; do [[ -e $p ]] || continue; n=$(du -sbx -- \"$p\" 2>/dev/null | cut -f1) || n=0; total=$((total + ${n:-0})); done; printf '%s\\n' \"$total\"; }\n")
	b.WriteString("size \"${data[@]}\"\nsize \"${records[@]}\"\n")
	return b.String(), nil
}

type desktopAppData struct {
	DataBytes    int64 `json:"data_bytes"`
	RecordsBytes int64 `json:"records_bytes"`
}

func parseDesktopAppData(output []byte) (desktopAppData, bool) {
	lines := strings.Fields(strings.TrimSpace(string(output)))
	if len(lines) < 2 {
		return desktopAppData{}, false
	}
	data, err := strconv.ParseInt(lines[len(lines)-2], 10, 64)
	records, re := strconv.ParseInt(lines[len(lines)-1], 10, 64)
	if err != nil || re != nil || data < 0 || records < 0 {
		return desktopAppData{}, false
	}
	return desktopAppData{DataBytes: data, RecordsBytes: records}, true
}

// flagsArgument: the application's flag overrides for the session, as
// base64 JSON, or "-" for none (desktopAppReview flags).
func (t desktopAppTarget) flagsArgument() (string, error) {
	review, ok := reviewedDesktopApps[t.plugin]
	if !ok || review.appID != t.app.ID || review.flags == nil {
		return "-", nil
	}
	data, err := json.Marshal(review.flags)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

// fullscreen: the application's windows stay in its own full screen
// (desktopAppReview fullscreen).
func (t desktopAppTarget) fullscreen() bool {
	review, ok := reviewedDesktopApps[t.plugin]
	return ok && review.appID == t.app.ID && review.fullscreen
}

// desktopAppTarget finds an application of an installed, enabled plugin that
// this version can run.
func (s *Server) desktopAppTarget(plugin, app string) (desktopAppTarget, bool) {
	manifest, ok := s.hostViewManifest(plugin)
	if !ok || manifest.Kind != hostbridge.KindGuest || manifest.Contributes == nil {
		return desktopAppTarget{}, false
	}
	for _, candidate := range manifest.Contributes.DesktopApps {
		if candidate.ID == app {
			return desktopAppTarget{
				plugin: plugin,
				dir:    filepath.Join(s.hostViewProfile(), "plugins", plugin),
				app:    candidate,
				id:     desktopAppInstance(plugin, app),
			}, true
		}
	}
	return desktopAppTarget{}, false
}

// desktopAppVariables are the installer's inputs, as shell assignments of
// values the manifest check has already limited. They are plugin data: the
// guest profile never rewrites them (desktopAppInstallScript).
func desktopAppVariables(t desktopAppTarget) (string, error) {
	command, err := json.Marshal(t.app.Command)
	if err != nil {
		return "", err
	}
	source := t.app.Source
	resolver, kind, args := "", "", "[]"
	if len(source.Resolve) > 0 {
		program, err := os.ReadFile(filepath.Join(t.dir, filepath.FromSlash(source.Resolve[0])))
		if err != nil {
			return "", usererror.Because("原因是读不到插件的版本解析程序", "在插件市场重新安装这个插件", err)
		}
		if len(program) > desktopAppResolverLimit {
			return "", usererror.Because("原因是插件的版本解析程序超过 256 KB", "在插件市场更新这个插件", nil)
		}
		encoded, err := json.Marshal(source.Resolve[1:])
		if err != nil {
			return "", err
		}
		resolver, kind, args = base64.StdEncoding.EncodeToString(program), "sh", string(encoded)
		if strings.HasSuffix(strings.ToLower(source.Resolve[0]), ".py") {
			kind = "py"
		}
	}
	values := [][2]string{
		{"app_id", t.id},
		{"app_source", source.Type},
		{"app_command", string(command)},
		{"app_schemes", strings.Join(t.app.Schemes, " ")},
		{"app_packages", strings.Join(t.app.Packages, " ")},
		{"app_dependencies", cage.DesktopAppDependencies},
		{"app_repository", source.Repository},
		{"app_suite", source.Suite},
		{"app_components", strings.Join(source.Components, " ")},
		{"app_key", source.Key},
		{"app_fingerprint", source.Fingerprint},
		{"app_package", source.Package},
		{"app_hosts", strings.Join(source.Hosts, " ")},
		{"app_resolver", resolver},
		{"app_resolver_kind", kind},
		{"app_resolver_args", args},
	}
	var b strings.Builder
	for _, value := range values {
		b.WriteString(value[0] + "=" + shellescape.Quote(value[1]) + "\n")
	}
	return b.String(), nil
}

// desktopAppInstallScript renders the product's own parts for the guest
// profile and leaves the plugin's values between them as they are.
func desktopAppInstallScript(render func(string) string, prelude, variables string) string {
	return render(prelude+cage.ToolInstallPrelude()+cage.DesktopAppSupportScript()) + variables + cage.AppProgramScript() + render(linuxAppResolve+linuxAppPlace+linuxAppNames+linuxAppInstall)
}

// desktopAppCheckScript: linux-app-check.sh after the plugin's values.
func desktopAppCheckScript(render func(string) string, variables string) string {
	return variables + render(linuxAptLatest+linuxAppResolve+linuxAppCheck)
}

func desktopAppRemoveScript(t desktopAppTarget) string {
	return "set -euo pipefail\napp_id=" + t.id + "\n" + cage.APTFunctions + linuxAppNames + linuxAppRemove
}

type desktopAppState struct {
	ID        string `json:"id"`
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
	Previous  string `json:"previous_version,omitempty"`
	Running   bool   `json:"running"`
	// Ending: the application has ended and its session is closing. Whether
	// that was a failure is known once it has closed.
	Ending bool `json:"ending,omitempty"`
	Failed bool `json:"failed"`
	// Fullscreen: the session keeps the application's windows in full
	// screen, and its screen gets no F11.
	Fullscreen bool `json:"fullscreen,omitempty"`
	// FailureReason is oom-kill when the system ended the application to free
	// memory, otherwise systemd's Result (exit-code, signal, timeout, …).
	// FailureStatus: the main process's exit status or signal number.
	// MemoryMiB: the environment's memory, for an oom-kill. FailureID: the
	// run that failed, a new one for every start.
	FailureID     string `json:"failure_id,omitempty"`
	FailureReason string `json:"failure_reason,omitempty"`
	FailureStatus int    `json:"failure_status,omitempty"`
	MemoryMiB     int    `json:"memory_mib,omitempty"`
	// Op, Busy, Action, Message, Error and Failure: the application's
	// opening or closing in flight, or how the last one failed
	// (desktop_app_ops.go).
	Op      string             `json:"op,omitempty"`
	Busy    bool               `json:"busy,omitempty"`
	Action  string             `json:"action,omitempty"`
	Message string             `json:"message,omitempty"`
	Error   string             `json:"error,omitempty"`
	Failure *usererror.Failure `json:"failure,omitempty"`
}

const desktopAppSnapshot = `python3 -I - %s <<'APP_STATE'
import json, subprocess, sys
from pathlib import Path
instance = sys.argv[1]
def run(*args):
    return subprocess.run(args, capture_output=True, text=True).stdout.strip()
record = {}
try:
    record = json.loads(Path('/usr/local/lib/desktop-apps/' + instance + '/app.json').read_text())
except (OSError, ValueError):
    pass
unit = 'desktop-' + instance + '.service'
state = run('systemctl', 'is-active', unit)
result, status, memory, failed_run = '', 0, 0, ''
if state == 'failed':
    shown = dict(line.split('=', 1) for line in run('systemctl', 'show', '--property=Result,ExecMainStatus,InvocationID,ActiveEnterTimestampMonotonic', unit).splitlines() if '=' in line)
    result = shown.get('Result', '')
    # It had opened, then took too long to close: it was closed.
    if result == 'timeout' and shown.get('ActiveEnterTimestampMonotonic', '0') != '0':
        state = 'inactive'
if state == 'failed':
    failed_run = shown.get('InvocationID', '')
    status = int(shown.get('ExecMainStatus') or 0) if (shown.get('ExecMainStatus') or '0').isdigit() else 0
    try:
        memory = int(next(line.split()[1] for line in open('/proc/meminfo') if line.startswith('MemTotal:'))) // 1024
    except (OSError, StopIteration, ValueError, IndexError):
        pass
print(json.dumps({'id': instance, 'installed': bool(record.get('command')), 'version': record.get('version', ''),
    'previous_version': record.get('previous_version', ''), 'running': state == 'active', 'ending': state == 'deactivating', 'failed': state == 'failed',
    'failure_id': failed_run, 'failure_reason': result if result != 'success' else '', 'failure_status': status,
    'memory_mib': memory if result == 'oom-kill' else 0}))
APP_STATE`

// desktopAppsRunning tells which of the named applications run, for the
// sidebar's entries: apps is a comma-separated list of plugin/app keys.
// Unknown or disabled ones are left out; every one is false while the
// environment is down. One guest call reads them all. openings names, by
// application, the opening under way and the last one that failed.
func (s *Server) desktopAppsRunning(w http.ResponseWriter, r *http.Request) {
	var targets []desktopAppTarget
	for _, key := range strings.Split(r.URL.Query().Get("apps"), ",") {
		plugin, app, ok := strings.Cut(key, "/")
		if !ok || len(targets) >= 32 {
			continue
		}
		if t, ok := s.desktopAppTarget(plugin, app); ok {
			targets = append(targets, t)
		}
	}
	reply := map[string]any{}
	for _, t := range targets {
		reply[t.key()] = false
	}
	if len(targets) == 0 || !s.vmRunning() {
		jsonReply(w, reply)
		return
	}
	units := make([]string, len(targets))
	for i, t := range targets {
		units[i] = "desktop-" + t.id + ".service"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	// One line per unit, in order; is-active fails when any is inactive.
	output, err := s.guestQuick(ctx, "systemctl is-active "+strings.Join(units, " ")+" || true")
	if err != nil {
		http.Error(w, usererror.Wrap("读取桌面应用的运行状态", err, "确认环境仍在运行").Error(), http.StatusBadGateway)
		return
	}
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	for i, t := range targets {
		reply[t.key()] = i < len(lines) && strings.TrimSpace(lines[i]) == "active"
	}
	reply["openings"] = s.desktopAppOpenings(targets)
	jsonReply(w, reply)
}

// desktopAppOpening is an application's opening as its row in the sidebar
// marks it: State is "opening" or "failed".
type desktopAppOpening struct {
	Op    string `json:"op"`
	State string `json:"state"`
}

func (s *Server) desktopAppOpenings(targets []desktopAppTarget) map[string]desktopAppOpening {
	openings := map[string]desktopAppOpening{}
	for _, t := range targets {
		op := s.desktopAppOps.snapshot(t.id)
		if op.action != "start" {
			continue
		}
		state := "failed"
		if op.busy {
			state = "opening"
		}
		openings[t.key()] = desktopAppOpening{Op: op.id, State: state}
	}
	return openings
}

// desktopApp serves one plugin application: its state, the jobs on it and,
// while it runs, its display, clipboard and input method.
func (s *Server) desktopApp(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	get := map[string]bool{"status": true, "vnc": true, "vnc-credentials": true, "clipboard": true, "input": true, "data": true, "update": true}
	post := map[string]bool{"install": true, "update": true, "repair": true, "check": true, "remove": true, "clear": true, "export": true, "start": true, "stop": true, "resize": true, "cancel": true}
	if r.Method == http.MethodGet && !get[action] || r.Method == http.MethodPost && !post[action] {
		http.NotFound(w, r)
		return
	}
	target, ok := s.desktopAppTarget(r.PathValue("plugin"), r.PathValue("app"))
	if !ok {
		http.Error(w, "插件未安装、已停用或需要更新 Cage lite", http.StatusNotFound)
		return
	}
	var size displaySize
	var scale string
	// 卸载 and 清除数据 name what of the application's data goes with them.
	var clear struct {
		Data    bool `json:"data"`
		Records bool `json:"records"`
	}
	if action == "resize" {
		if size, scale, ok = readDisplaySize(w, r); !ok {
			return
		}
	} else if action == "remove" || action == "clear" || action == "export" {
		if !readJSON(w, r, &clear) {
			return
		}
		if action == "clear" && !clear.Data && !clear.Records {
			http.Error(w, "未选择要清除的数据", http.StatusBadRequest)
			return
		}
		if action == "export" && !clear.Data && !clear.Records {
			http.Error(w, "未选择要导出的数据", http.StatusBadRequest)
			return
		}
	} else if action == "cancel" {
		// 停止安装 on the application's page, by the rules of Claude Desktop's
		// (claudeDesktopCancel): its install alone, never an update or a
		// repair, which closed the application's window. The canceled context
		// stops the guest's maintenance unit (runMaintenanceScriptWith).
		var input struct {
			ID string `json:"id"`
		}
		if !readJSON(w, r, &input) {
			return
		}
		job, ok := s.jobs.cancelRunningKind("desktop-app-install", target.key(), input.ID, requestInitiator(r))
		if !ok {
			http.Error(w, "没有正在进行的应用安装", http.StatusConflict)
			return
		}
		jsonReply(w, job)
		return
	} else if r.Method == http.MethodPost {
		var input struct{}
		if !readJSON(w, r, &input) {
			return
		}
	}
	if !s.accountDesktopsSupported() {
		http.Error(w, "此环境不支持插件桌面应用", http.StatusNotImplemented)
		return
	}
	if !s.vmRunning() {
		http.Error(w, "请先启动环境", 409)
		return
	}
	run := "/run/desktop-" + target.id
	switch action {
	case "status":
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		b, err := s.guestQuick(ctx, fmt.Sprintf(desktopAppSnapshot, target.id))
		var state desktopAppState
		if err != nil || json.Unmarshal(b, &state) != nil || state.ID != target.id {
			if err != nil {
				_ = diagnostics.New(s.profile).Record("warn", "desktop-app", fmt.Sprintf("read state: %v", err))
			}
			http.Error(w, usererror.Wrap("读取 "+target.app.Title+" 状态", errors.Join(err, errors.New("invalid state")), "确认环境仍在运行后重新打开这个页面").Error(), http.StatusBadGateway)
			return
		}
		if state.Running {
			s.desktopAppOps.clearError(target.id)
		}
		state.Fullscreen = target.fullscreen()
		op := s.desktopAppOps.snapshot(target.id)
		state.Op, state.Busy, state.Action, state.Message, state.Failure = op.id, op.busy, op.action, op.message, op.failure
		if op.failure != nil {
			state.Error = op.failure.Error()
		}
		jsonReply(w, state)
		return
	case "export":
		s.registerDesktopAppExport(w, r, target.dataTarget(), clear.Data, clear.Records)
		return
	case "update":
		if r.Method == http.MethodGet {
			jsonReply(w, s.desktopAppUpdates.read(s, target.key(), func() (string, string, error) { return s.checkDesktopApp(target) }))
			return
		}
	case "check":
		reply, err := s.desktopAppUpdates.check(target.key(), func() (string, string, error) { return s.checkDesktopApp(target) })
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		jsonReply(w, reply)
		return
	case "data":
		script, err := desktopAppDataScript(target.dataTarget(), false, false)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		b, err := s.guestQuick(ctx, script)
		reply, ok := parseDesktopAppData(b)
		if err != nil || !ok {
			http.Error(w, usererror.Wrap("读取 "+target.app.Title+" 的数据占用", errors.Join(err, errors.New("invalid reply")), "确认环境仍在运行后重新打开这个页面").Error(), http.StatusBadGateway)
			return
		}
		jsonReply(w, reply)
		return
	case "vnc":
		s.streamDesktopSocket(w, r, run+"/vnc.sock")
		return
	case "vnc-credentials":
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		// A session with a settings manager renders at the density its viewer
		// names; the reply has the form of a Desktop instance's.
		b, err := s.guest(ctx, "systemctl is-active --quiet desktop-"+target.id+".service && cat "+run+`/password && { if test -S "$HOME/.local/share/desktop-apps/`+target.id+`/input/.cache/input-method/input.sock"; then printf 1; else printf 0; fi; } && if test -f `+run+`/xsettings.pid; then printf ' %s' "$(cat `+run+`/base-display-scale 2>/dev/null)"; fi`)
		reply, ok := accountDesktopCredentials(b)
		if err != nil || !ok {
			http.Error(w, target.app.Title+" 未打开", 409)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		jsonReply(w, reply)
		return
	case "clipboard":
		s.sharedDesktopClipboard(w, r, target.id)
		return
	case "input":
		// The input method's sockets live under a home of the instance's own,
		// chosen from the authorized instance, never from input text.
		s.streamDesktopCommand(w, r, `exec env HOME="$HOME/.local/share/desktop-apps/`+target.id+`/input" /usr/local/libexec/native-input --relay`)
		return
	case "resize":
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		// The application's unit has the runtime directory and display record
		// of a Desktop instance. It shares the environment's namespaces, so
		// entering those of its main process changes nothing.
		output, err := s.guestQuick(ctx, accountDesktopResizeScript(target.id, size.Width, size.Height, scale))
		if err != nil {
			http.Error(w, target.app.Title+" 画面尺寸未能调整", 502)
			return
		}
		displayResizeReply(w, size, scale, output)
		return
	case "start", "stop":
		var abort func()
		if action == "start" {
			abort = func() { s.abortDesktopAppOpening(target) }
		}
		reply, code, err := s.desktopAppOps.start(s, target, action, func(ctx context.Context) error {
			return s.runDesktopAppSession(ctx, target, action)
		}, abort)
		if err != nil {
			http.Error(w, err.Error(), code)
			return
		}
		jsonReply(w, reply)
		return
	}
	s.launchTarget(w, requestInitiator(r), "desktop-app-"+action, target.key(), func() error {
		// Held until the data is cleared as well: no opening starts beside
		// the job, and the one in flight ends first.
		release := s.desktopAppOps.maintain(target.id, action)
		defer release()
		if err := s.changeDesktopApp(target, action); err != nil {
			return err
		}
		if action == "remove" && (clear.Data || clear.Records) || action == "clear" {
			return s.clearDesktopAppData(target.dataTarget(), clear.Data, clear.Records, action == "remove")
		}
		return nil
	})
}

// closeDesktopAppFor closes the application before 卸载.
func (s *Server) closeDesktopAppFor(t desktopAppTarget) error {
	title := t.app.Title
	s.setMessage("正在关闭 " + title + "…")
	ctx, cancel := context.WithTimeout(s.operationContext(), 30*time.Second)
	defer cancel()
	err := s.runDesktopAppSession(ctx, t, "stop")
	if err == nil || errors.Is(err, context.Canceled) {
		return err
	}
	lead := "卸载 " + title
	if f, ok := usererror.AsFailure(err); ok {
		copied := *f
		copied.Lead = lead
		return &copied
	}
	return usererror.Fail(lead, "原因是 "+title+" 未能关闭", "重启环境后重试", err, usererror.ToolRestart)
}

// clearDesktopAppData removes the chosen sets of the application's data
// (desktopAppDataPaths) while it is closed; a running application fails
// the job with its cause. After 卸载 the failure names
// that the application is already removed.
func (s *Server) clearDesktopAppData(t appDataTarget, data, records, removed bool) error {
	title := t.title
	s.setMessage("正在清除 " + title + " 的数据…")
	lead := "清除 " + title + " 的数据"
	if removed {
		lead = title + " 已卸载，但清除它的数据"
	}
	script, err := desktopAppDataScript(t, data, records)
	if err != nil {
		return usererror.Unrecognized(lead, err.Error(), "重试清除数据", err, usererror.ToolDiagnostics)
	}
	ctx, cancel := context.WithTimeout(s.operationContext(), 5*time.Minute)
	defer cancel()
	output, err := s.guest(ctx, script)
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	return desktopAppClearFailure(lead, title, string(output)+" "+err.Error(), err)
}

// desktopAppClearFailure reads what the clear script printed before it
// failed (desktopAppDataScript).
func desktopAppClearFailure(lead, title, text string, err error) error {
	switch {
	case strings.Contains(text, "desktop-app-opening"):
		return usererror.Fail(lead, fmt.Sprintf("原因是 %s 仍在打开（等待 %d 秒未结束）", title, desktopAppLockWait), "关闭 "+title+" 后重试清除数据", err)
	case strings.Contains(text, "desktop-app-running state=activating"):
		return usererror.Fail(lead, "原因是 "+title+" 正在打开", "关闭 "+title+" 后重试清除数据", err)
	case strings.Contains(text, "desktop-app-running state=deactivating"):
		return usererror.Fail(lead, "原因是 "+title+" 正在关闭", "等关闭结束后重试清除数据", err)
	case strings.Contains(text, "desktop-app-running"):
		return usererror.Fail(lead, "原因是 "+title+" 正在运行", "关闭 "+title+" 后重试清除数据", err)
	case errors.Is(err, context.DeadlineExceeded):
		return usererror.Fail(lead, "原因是清除超时（5 分钟），已删除的部分不会恢复", "重试清除数据", err, usererror.ToolLog)
	}
	return usererror.Unrecognized(lead, lastErrorLine(text), "重试清除数据", err, usererror.ToolLog, usererror.ToolDiagnostics)
}

// changeDesktopApp runs one job on the application, held for it
// (desktopAppOpManager.maintain): its opening or closing in flight has ended.
func (s *Server) changeDesktopApp(t desktopAppTarget, action string) error {
	if s.desktopAppRunner != nil {
		return s.desktopAppRunner(s.operationContext(), t, action)
	}
	title := t.app.Title
	// 卸载 closes a running application first, as 更新应用 does; 清除数据
	// is refused while it runs (desktopAppDataScript).
	if action == "remove" {
		if err := s.closeDesktopAppFor(t); err != nil {
			return err
		}
	}
	switch action {
	case "clear":
		// The data alone: clearDesktopAppData, after this.
		return nil
	case "install", "update", "repair":
		// Every one ends with what the vendor offers now: the update check's
		// answer is read again.
		defer s.desktopAppUpdates.forget(t.key())
		return s.installDesktopApp(t, action)
	case "remove":
		s.setMessage("正在卸载 " + title + "…")
		if err := s.runDesktopAppScript(desktopAppRemoveScript(t), 5*time.Minute); err != nil {
			if errors.Is(err, context.Canceled) {
				return err
			}
			output := s.jobs.snapshot().Log
			if strings.Contains(output, "desktop-app-running") {
				return usererror.Fail("卸载 "+title, "原因是 "+title+" 正在运行", "关闭 "+title+" 后重试", err)
			}
			f := usererror.Unrecognized("卸载 "+title, lastErrorLine(output), "重试", err, usererror.ToolLog, usererror.ToolDiagnostics)
			if errors.Is(err, context.DeadlineExceeded) {
				f = usererror.Fail("卸载 "+title, "原因是卸载超时（5 分钟）", "重试", err, usererror.ToolLog)
			}
			return f
		}
		return nil
	}
	return fmt.Errorf("unknown desktop application job %q", action)
}

// abortDesktopAppOpening stops the unit of an opening a job on the
// application canceled. Ending the connection does not end the guest's
// opener, which goes on starting the unit; the stop makes it fail there and
// release its lock, which the job's clear takes next.
func (s *Server) abortDesktopAppOpening(t desktopAppTarget) {
	ctx, cancel := context.WithTimeout(s.lifetimeContext(), 10*time.Second)
	defer cancel()
	if s.desktopAppOpRunner != nil {
		_ = s.desktopAppOpRunner(ctx, t, "abort")
		return
	}
	if _, err := s.guest(ctx, "sudo systemctl stop desktop-"+t.id+".service"); err != nil {
		diagnostics.Log("warn", "desktop-app", t.id+" stop after a canceled opening: "+err.Error())
	}
}

// runDesktopAppSession opens or closes the application
// (desktopAppOpManager.start).
func (s *Server) runDesktopAppSession(ctx context.Context, t desktopAppTarget, action string) error {
	if s.desktopAppOpRunner != nil {
		return s.desktopAppOpRunner(ctx, t, action)
	}
	if action == "start" {
		return s.startDesktopApp(ctx, t)
	}
	return s.runDesktopApp(ctx, t, "stop", nil)
}

// installDesktopApp installs the vendor's latest release, or updates to it
// (更新应用 closes the application first). Every download goes through the
// maintenance proxy over the environment's egress; a reviewed plugin opens
// its own download hosts for this operation alone (desktop_app_sources.go).
func (s *Server) installDesktopApp(t desktopAppTarget, action string) error {
	update := action != "install"
	title := t.app.Title
	s.mu.Lock()
	allowed := s.toolsNetworkAllowedLocked()
	tls12Compat := s.preferences.InstallTLS12Compat
	s.mu.Unlock()
	if !allowed {
		return errors.New("工作台正在退出，请稍后重试安装")
	}
	ctx := s.operationContext()
	stopMonitor := s.keepNetworkAliveDuringInstall(ctx)
	defer stopMonitor()
	if action == "repair" {
		s.setMessage("正在修复 " + title + "…")
	} else if update {
		s.setMessage("正在更新 " + title + "…")
	} else {
		s.setMessage("正在下载并安装 " + title + "…")
	}
	s.jobs.execution().setSetupProgress(newDesktopAppInstallProgress())
	plan, err := prepareDesktopAppInstall(t, reviewedDesktopApps[t.plugin])
	if err != nil {
		return desktopAppInstallFailure(title, action, err, "")
	}
	if plan.unreviewedPlugin != "" {
		diagnostics.Log("warn", "desktop-app", "plugin "+plan.unreviewedPlugin+" does not match its review; no extra download hosts")
	}
	cfg, err := cage.Load(s.configPath)
	if err != nil {
		return err
	}
	prelude := cage.InstallTLS12Prelude(tls12Compat)
	if update {
		prelude = "set -e\nsudo systemctl stop desktop-" + t.id + ".service 2>/dev/null || :\n" + prelude
	}
	variables := plan.variables
	if action == "repair" {
		variables += "app_reinstall=1\n"
	}
	script := desktopAppInstallScript(cfg.GuestProfile.Linux, prelude, variables)
	opts := maintenanceOptions{
		installHTTPSHosts: plan.httpsHosts,
		allowedAPTAppID:   plan.allowedAPTAppID,
		unreviewedPlugin:  plan.unreviewedPlugin,
		desktopApp:        true,
	}
	if err := runMaintenanceScriptWith(ctx, s.configPath, cfg, script, opts, s.jobs.execution(), s.jobs.execution()); err != nil {
		return desktopAppInstallFailure(title, action, err, s.jobs.snapshot().Log)
	}
	return nil
}

// runDesktopAppScript runs a privileged step on an application in a guest
// unit of its own, which owns apt and all descendants across SSH loss. Its
// output goes to the job's log.
func (s *Server) runDesktopAppScript(script string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(s.operationContext(), timeout)
	defer cancel()
	command, err := s.linuxTemplate(fmt.Sprintf("sudo systemd-run --quiet --pipe --wait --collect --unit=desktop-app-operation --property=User=cage --property=RuntimeMaxSec=%d --property=KillMode=control-group --setenv=HOME=/home/cage --working-directory=/home/cage /bin/bash -se", int(timeout.Seconds())))
	if err != nil {
		return err
	}
	if script, err = s.linuxTemplate(script); err != nil {
		return err
	}
	cmd := s.sshCommand(ctx, "-T", s.sshTarget(), "--", command)
	cmd.Stdin = strings.NewReader(script)
	cmd.Stdout, cmd.Stderr = s.jobs.execution(), s.jobs.execution()
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			cleanup, finish := context.WithTimeout(context.Background(), 5*time.Second)
			defer finish()
			_, _ = s.guest(cleanup, "sudo systemctl stop desktop-app-operation.service")
			return ctx.Err()
		}
		return err
	}
	return nil
}

// startDesktopApp installs the helpers the session shares with Claude
// Desktop (they may be older than the application), then opens it with the
// account's key for its keyring.
func (s *Server) startDesktopApp(ctx context.Context, t desktopAppTarget) error {
	if err := s.runDesktopAppSupport(ctx, t); err != nil {
		return err
	}
	key, err := s.account.desktopKey()
	if err != nil {
		return usererror.Fail("打开 "+t.app.Title, "原因是 Cage lite 尚未解锁", "解锁 Cage lite 后重试", err)
	}
	defer clear(key)
	return s.runDesktopApp(ctx, t, "start", key)
}

func (s *Server) runDesktopAppSupport(ctx context.Context, t desktopAppTarget) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	unit := "desktop-app-support-" + t.id
	command := fmt.Sprintf("sudo systemd-run --quiet --pipe --wait --collect --unit=%s --property=User=cage --property=RuntimeMaxSec=60 --property=KillMode=control-group --setenv=HOME=/home/cage --working-directory=/home/cage /bin/bash -se", unit)
	var err error
	if command, err = s.linuxTemplate(command); err != nil {
		return err
	}
	script, err := s.linuxTemplate(cage.DesktopAppSupportScript())
	if err != nil {
		return err
	}
	cmd := s.sshCommand(ctx, "-T", s.sshTarget(), "--", command)
	cmd.Stdin = strings.NewReader(script)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			cleanup, finish := context.WithTimeout(context.Background(), 5*time.Second)
			defer finish()
			_, _ = s.guest(cleanup, "sudo systemctl stop "+unit+".service")
			if errors.Is(ctx.Err(), context.Canceled) {
				return ctx.Err()
			}
			return usererror.Fail("打开 "+t.app.Title, "原因是准备桌面会话超时（60 秒）", "重新打开", ctx.Err(), usererror.ToolOpenApp, usererror.ToolDiagnostics)
		}
		diagnostics.Log("warn", "desktop-app", "support failed: "+lastErrorLine(output.String()))
		f := usererror.Unrecognized("打开 "+t.app.Title, lastErrorLine(output.String()), "重新打开", err, usererror.ToolOpenApp, usererror.ToolDiagnostics)
		f.StuckAt("准备桌面会话")
		return f
	}
	return nil
}

func (s *Server) runDesktopApp(ctx context.Context, t desktopAppTarget, action string, key []byte) error {
	// Above all the guest may wait for: the unit's start and stop, as for
	// Claude Desktop (linux-app-desktop.sh TimeoutStartSec).
	ctx, cancel := context.WithTimeout(ctx, cage.ClaudeDesktopOpenTimeout)
	defer cancel()
	mode := "window"
	if t.fullscreen() {
		mode = "fullscreen"
	}
	flags, err := t.flagsArgument()
	if err != nil {
		return err
	}
	command := fmt.Sprintf("exec /bin/bash -c %s -- %s %s %s %s", shellescape.Quote(cage.AppProgramScript()+linuxAppDesktop), t.id, action, mode, flags)
	cmd := s.sshCommand(ctx, "-T", s.sshTarget(), "--", command)
	cmd.Stdin = bytes.NewReader(key)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return ctx.Err()
		}
		diagnostics.Log("warn", "desktop-app", action+" failed: "+lastErrorLine(output.String()))
		return desktopAppSessionFailure(t.app.Title, action, errors.Join(ctx.Err(), err), output.String())
	}
	return nil
}

// desktopAppSessionFailure reads what linux-app-desktop.sh printed before it
// failed to open or close the application.
func desktopAppSessionFailure(title, action string, cause error, output string) *usererror.Failure {
	if action == "stop" {
		if strings.Contains(output, "desktop-stop-stuck") {
			return usererror.Fail("关闭 "+title, "原因是应用的会话仍在运行", "重启环境后重试", cause, usererror.ToolRestart)
		}
		return usererror.Unrecognized("关闭 "+title, lastErrorLine(output), "重启环境", cause, usererror.ToolRestart, usererror.ToolDiagnostics)
	}
	lead := "打开 " + title
	switch {
	case strings.Contains(output, "desktop-app-not-installed"):
		return usererror.Notice("打开 "+title+" 前需要先安装", "", "安装 "+title, cause, usererror.ToolInstallApp)
	case strings.Contains(output, "desktop-app-program-missing"):
		return usererror.Fail(lead, "原因是 "+title+" 的程序文件缺失", "更新 "+title, cause, usererror.ToolUpdateApp)
	case strings.Contains(output, "desktop-app-record-invalid"):
		return usererror.Fail(lead, "原因是 "+title+" 的安装记录无效", "更新 "+title, cause, usererror.ToolUpdateApp)
	case errors.Is(cause, context.DeadlineExceeded):
		return usererror.Fail(lead, "原因是打开超时（"+fmt.Sprint(int(cage.ClaudeDesktopOpenTimeout.Seconds()))+" 秒）", "重新打开", cause, usererror.ToolOpenApp, usererror.ToolDiagnostics)
	}
	return usererror.Unrecognized(lead, lastErrorLine(output), "重新打开", cause, usererror.ToolOpenApp, usererror.ToolUpdateApp, usererror.ToolDiagnostics)
}

// desktopAppInstallFailure: installing or updating the application failed,
// for the reasons an install of environment software fails, or on a host
// the maintenance proxy did not open (maintenanceProxyFailure).
func desktopAppInstallFailure(title, action string, cause error, output string) error {
	if errors.Is(cause, context.Canceled) {
		return cause
	}
	lead, stage, tool := "安装 "+title, "下载并安装 "+title, usererror.ToolInstallApp
	switch action {
	case "update":
		lead, stage, tool = "更新 "+title, "下载并更新 "+title, usererror.ToolUpdateApp
	case "repair":
		lead, stage, tool = "修复 "+title, "重新安装 "+title, usererror.ToolRepairApp
	}
	stage = spaced(stage)
	var f *usererror.Failure
	if known, ok := usererror.AsFailure(cause); ok && known.Lead == "" {
		copied := *known
		copied.Tools = append([]string(nil), known.Tools...)
		f = &copied
	}
	if f == nil {
		f = desktopAppScriptFailure(stage, cause, output)
	}
	if f == nil {
		f = desktopAPTFailure(stage, cause, output)
	}
	if f == nil {
		f = downloadFailure(stage, cause, output)
	}
	if f == nil && containsAny(strings.ToLower(output), "no space left on device") {
		f = usererror.Because("原因是"+stage+"时环境磁盘空间不足", "在环境与恢复 › 资源中调大硬盘上限后重试", cause, usererror.ToolSettingsProject)
	}
	if f == nil {
		f = usererror.Unrecognized("", lastErrorLine(output), "重试", cause, tool, usererror.ToolLog, usererror.ToolDiagnostics)
		f.StuckAt(stage)
	}
	f.Lead = usererror.LeadOf(lead)
	for i, name := range f.Tools {
		if name == usererror.ToolStart {
			f.Tools[i] = tool
		}
	}
	f.Next = strings.ReplaceAll(f.Next, "继续安装", "重试")
	return f.AlsoCause(cause)
}

// desktopAppProgramMissing is the reason for a release without a program
// to run, from the marker of linux-app-place.sh and linux-app-install.sh:
// how many programs could stand in for the plugin's (in its folder, or in
// its package) when none of them is the one to use, and whether a release
// stays in use. Each reason is one whole text, as the interface translates.
func desktopAppProgramMissing(output string) string {
	programs, kept := -1, false
	for _, line := range strings.Split(output, "\n") {
		_, fields, ok := strings.Cut(line, "desktop-app-program-missing")
		if !ok {
			continue
		}
		for _, field := range strings.Fields(fields) {
			if value, ok := strings.CutPrefix(field, "programs="); ok {
				if n, err := strconv.Atoi(value); err == nil && n >= 0 {
					programs = n
				}
			}
			if field == "kept=1" {
				kept = true
			}
		}
	}
	switch {
	case programs == 0 && kept:
		return "原因是新版本里没有插件声明的启动程序，也没有可以替代的程序（已保留原版本）"
	case programs == 0:
		return "原因是新版本里没有插件声明的启动程序，也没有可以替代的程序"
	case programs > 1 && kept:
		return fmt.Sprintf("原因是新版本里没有插件声明的启动程序，可以替代的程序有 %d 个，无法确定用哪个（已保留原版本）", programs)
	case programs > 1:
		return fmt.Sprintf("原因是新版本里没有插件声明的启动程序，可以替代的程序有 %d 个，无法确定用哪个", programs)
	case kept:
		return "原因是新版本里没有插件声明的启动程序（已保留原版本）"
	}
	return "原因是新版本里没有插件声明的启动程序"
}

// desktopAppScriptFailure reads the markers linux-app-install.sh prints for
// the stops it makes itself.
func desktopAppScriptFailure(stage string, cause error, output string) *usererror.Failure {
	markers := []struct{ marker, reason, next string }{
		{"desktop-app-opening", fmt.Sprintf("原因是应用仍在打开（等待 %d 秒未结束）", desktopAppLockWait), "关闭应用后重试"},
		{"desktop-app-running state=activating", "原因是应用正在打开", "关闭应用后重试"},
		{"desktop-app-running state=deactivating", "原因是应用正在关闭", "等关闭结束后重试"},
		{"desktop-app-running", "原因是应用正在运行", "关闭应用后重试"},
		{"desktop-app-busy", "原因是这个应用的另一次安装还没有结束", "等它结束后重试"},
		{"desktop-app-arch", "原因是应用不支持这台电脑的处理器", "无"},
		{"desktop-app-key-mismatch", "原因是厂商签名密钥与插件声明的指纹不一致", "在插件市场更新这个插件后重试"},
		{"desktop-app-checksum", "原因是" + stage + "时下载的文件校验不符（已丢弃）", "重试"},
		{"desktop-app-release-json", "原因是插件的版本解析程序没有给出最新版本", "在插件市场更新这个插件后重试"},
		{"desktop-app-release-invalid", "原因是插件的版本解析程序给出的版本或地址无效", "在插件市场更新这个插件后重试"},
		{"desktop-app-release-host", "原因是插件给出的下载地址不在它声明的下载站点内", "在插件市场更新这个插件后重试"},
		{"desktop-app-package-invalid", "原因是下载的安装包无效", "重试"},
		{"desktop-app-program-missing", desktopAppProgramMissing(output), "在插件市场更新这个插件后重试"},
	}
	for _, m := range markers {
		if strings.Contains(output, m.marker) {
			if m.next == "无" {
				return usererror.Because(m.reason, "", cause, usererror.ToolLog)
			}
			return usererror.Because(m.reason, m.next, cause, usererror.ToolStart, usererror.ToolLog)
		}
	}
	return nil
}
