package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// Before the first launch and on older images the service can be absent
// (#1476, #1577). Only an explicit not-found is safe to skip. A failed
// query or stop must block the install or archive and preserve its status.
const stopDefaultDesktop = `desktop_load=$(systemctl show --property=LoadState --value desktop-session.service) || exit $?
if [ "$desktop_load" != not-found ]; then
  sudo systemctl stop desktop-session.service
fi`

type claudeDesktopTestHooks struct {
	inspect      func(context.Context) (map[string]desktopObservation, error)
	stopDefault  func(context.Context) error
	startDefault func() error
	maintenance  func(context.Context, string) error
}

type claudeDesktopState struct {
	Installed         bool    `json:"installed"`
	Version           string  `json:"version"`
	Running           bool    `json:"running"`
	Ending            bool    `json:"ending,omitempty"` // as for an application of a plugin (desktopAppState)
	AnyRunning        bool    `json:"any_running,omitempty"`
	Failed            bool    `json:"failed"`
	Managed           bool    `json:"managed"`
	NativeUserSession bool    `json:"native_user_session,omitempty"`
	DisplayScale      float64 `json:"display_scale,omitempty"`
	// How the last run failed, as for an application of a plugin
	// (desktopAppState).
	FailureID     string `json:"failure_id,omitempty"`
	FailureReason string `json:"failure_reason,omitempty"`
	FailureStatus int    `json:"failure_status,omitempty"`
	MemoryMiB     int    `json:"memory_mib,omitempty"`
}

const claudeDesktopSnapshot = `python3 - <<'CAGE_DESKTOP_STATE'
import json, re, subprocess
from pathlib import Path
def run(*args):
    return subprocess.run(args, capture_output=True, text=True).stdout.strip()
package=run('dpkg-query','-W','-f=${Status}\n${Version}','claude-desktop').splitlines()
installed=bool(package and package[0]=='install ok installed')
state=run('systemctl','is-active','desktop-session.service')
shown,memory={},0
if state=='failed':
    shown=dict(line.split('=',1) for line in run('systemctl','show','--property=Result,ExecMainStatus,InvocationID,ActiveEnterTimestampMonotonic','desktop-session.service').splitlines() if '=' in line)
    # It had opened, then took too long to close: it was closed.
    if shown.get('Result')=='timeout' and shown.get('ActiveEnterTimestampMonotonic','0')!='0':
        state,shown='inactive',{}
if state=='failed':
    try:
        memory=int(next(line.split()[1] for line in open('/proc/meminfo') if line.startswith('MemTotal:')))//1024
    except (OSError,StopIteration,ValueError,IndexError):
        pass
result,status=shown.get('Result',''),shown.get('ExecMainStatus') or '0'
any_running=state=='active'
if not any_running and Path('/run').is_dir():
    for folder in Path('/run').glob('desktop-*'):
        # A plugin desktop application (its record under desktop-apps) runs no Claude Desktop.
        if re.fullmatch(r'desktop-[0-9a-f]{24}', folder.name) and not (folder/'browser-only').is_file() and not Path('/usr/local/lib/desktop-apps', folder.name[8:], 'app.json').is_file() and run('systemctl','is-active',folder.name+'.service')=='active':
            any_running=True
            break
print(json.dumps({'installed':installed,'version':package[1] if installed else '', 'running':state=='active','ending':state=='deactivating','any_running':any_running,'failed':state=='failed','managed':Path('/run/desktop-session/keyring-ready').exists(),'failure_id':shown.get('InvocationID',''),'failure_reason':result if result!='success' else '','failure_status':int(status) if status.isdigit() else 0,'memory_mib':memory if result=='oom-kill' else 0}))
CAGE_DESKTOP_STATE`

func (s *Server) claudeDesktopStatus(w http.ResponseWriter, r *http.Request) {
	if !s.vmRunning() {
		http.Error(w, "请先启动环境", 409)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	b, err := s.desktopStatus.read(ctx, s.lifetimeContext(), func(ctx context.Context) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		return s.guestQuick(ctx, claudeDesktopSnapshot)
	})
	var state claudeDesktopState
	if err != nil {
		_ = diagnostics.New(s.profile).Record("warn", "claude-desktop", fmt.Sprintf("read state: %v", err))
		http.Error(w, usererror.Wrap("读取 Claude Desktop 状态", err, "请确认环境仍在运行；重新连接后再打开应用。持续失败时导出诊断包。").Error(), 502)
		return
	}
	if json.Unmarshal(b, &state) != nil {
		http.Error(w, "读取 Claude Desktop 状态失败：环境返回的应用状态格式无效。请更新环境组件；仍失败时导出诊断包。", 502)
		return
	}
	jsonReply(w, state)
}

// claudeDesktopWindow: whether the running Desktop has no window to show
// (desktopWindowHidden).
func (s *Server) claudeDesktopWindow(w http.ResponseWriter, r *http.Request) {
	if !s.vmRunning() {
		http.Error(w, "请先启动环境", 409)
		return
	}
	jsonReply(w, map[string]bool{"hidden": s.desktopWindowHidden(r.Context(), "default")})
}

// claudeDesktopAction runs one of the Claude Desktop page's actions: 打开 and
// 关闭, and 管理's 修复 (an update's steps that reinstall the installed
// release, repairClaudeDesktop), 检查更新, 更新, 数据管理 (导出 and 清除 of
// the default instance's data, claudeDesktopDataTarget) and 卸载.
func (s *Server) claudeDesktopAction(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	switch action {
	case "install", "update", "start", "stop", "repair", "remove", "clear", "export", "check":
	default:
		http.NotFound(w, r)
		return
	}
	// 卸载, 清除 and 导出 name the sets of data they take.
	var input struct {
		Data    bool `json:"data"`
		Records bool `json:"records"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	if (action == "clear" || action == "export") && !input.Data && !input.Records {
		http.Error(w, map[string]string{"clear": "未选择要清除的数据", "export": "未选择要导出的数据"}[action], http.StatusBadRequest)
		return
	}
	if !s.vmRunning() {
		http.Error(w, "请先启动环境", 409)
		return
	}
	switch action {
	case "export":
		s.registerDesktopAppExport(w, r, claudeDesktopDataTarget(), input.Data, input.Records)
		return
	case "check":
		reply, err := s.desktopAppUpdates.check(claudeDesktopUpdateKey, s.checkClaudeDesktop)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		jsonReply(w, reply)
		return
	}
	launch := s.launchRequest
	if action == "start" {
		launch = s.launchAccountDesktop
	}
	launch(w, r, "claude-desktop-"+action, func() error {
		s.desktopStatus.invalidate()
		defer s.desktopStatus.invalidate()
		switch action {
		case "install", "update", "repair", "remove":
			defer s.desktopAppUpdates.forget(claudeDesktopUpdateKey)
		}
		switch action {
		case "install":
			return s.installClaudeDesktop()
		case "repair":
			return s.repairClaudeDesktop()
		case "remove":
			return s.removeClaudeDesktop(input.Data, input.Records)
		case "clear":
			return s.clearDesktopAppData(claudeDesktopDataTarget(), input.Data, input.Records, false)
		case "update":
			return s.updateClaudeDesktop()
		case "start":
			return s.startClaudeDesktop()
		default:
			s.setMessage("正在关闭 Claude Desktop…")
			return s.runDesktopScript(stopDefaultDesktop, 30*time.Second)
		}
	})
}

// installClaudeDesktop downloads and installs Claude Desktop. It can be
// stopped alone (claudeDesktopCancel): the canceled context stops the guest's
// maintenance unit (runMaintenanceScript), whose script takes an unfinished
// first installation off again (claude-desktop-install.sh). apt-bootstrap.sh
// of the next run finishes only packages that were unpacked and not yet
// configured; one cut off in its unpack is removed or completed after it
// (cage_remove_cut_installations). Its job holds the operation lock shared
// (sharedJobKind), so short operations run beside it; they cannot reach its
// execution, and it uses its own: its context, message, progress and log
// (e), never s.operationContext, s.setMessage or s.jobs.execution(). Nothing
// it calls reaches those either (lock-design.md §0).
func (s *Server) installClaudeDesktop() error {
	e := s.jobs.ownExecution()
	s.mu.Lock()
	allowed := s.toolsNetworkAllowedLocked()
	tls12Compat := s.preferences.InstallTLS12Compat
	s.mu.Unlock()
	if !allowed {
		return errors.New("工作台正在退出，请稍后重试安装")
	}
	ctx := e.ctx
	stopMonitor := s.keepNetworkAliveDuringInstall(ctx)
	defer stopMonitor()
	e.message("正在下载并安装 Claude Desktop…")
	e.setSetupProgress(newDesktopInstallProgress())
	script := cage.InstallTLS12Prelude(tls12Compat) + cage.ClaudeDesktopInstallScript()
	var err error
	if s.claudeDesktopHooks != nil && s.claudeDesktopHooks.maintenance != nil {
		err = s.claudeDesktopHooks.maintenance(ctx, script)
	} else {
		err = runMaintenanceScript(ctx, s.configPath, script, e, e)
	}
	if err != nil {
		return desktopInstallFailure(false, err, s.jobs.snapshot().Log)
	}
	return nil
}

// claudeDesktopCancel is 停止安装 on the Claude Desktop page. It cancels the
// running job only when that is the Desktop's install (id, when given, names
// the very job the page showed); never an update, which would leave the
// windows it closed shut (restoreUpdatedDesktops), and no other job. The
// environment and its terminals keep running. The job ends canceled, with no
// failure. 409 when no such install runs.
func (s *Server) claudeDesktopCancel(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID string `json:"id"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	job, ok := s.jobs.cancelRunningKind("claude-desktop-install", "", input.ID, requestInitiator(r))
	if !ok {
		http.Error(w, "没有正在进行的 Claude Desktop 安装", http.StatusConflict)
		return
	}
	jsonReply(w, job)
}

// keepNetworkAliveDuringInstall renews the egress lease while a long
// software download runs inside the operation lock, so other open apps keep
// their network connections (upstream 4ba46cf9's helper; that commit itself
// was not taken).
func (s *Server) keepNetworkAliveDuringInstall(parent context.Context) func() {
	monitorContext, stopMonitor := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-monitorContext.Done():
				return
			case <-ticker.C:
				s.monitorSafety()
			}
		}
	}()
	return func() {
		stopMonitor()
		s.mu.Lock()
		if s.monitorCancel != nil {
			s.monitorCancel()
		}
		s.mu.Unlock()
		<-done
	}
}

func (s *Server) updateClaudeDesktop() error { return s.replaceClaudeDesktop("update") }

// repairClaudeDesktop is 修复: the installed release is installed again
// (CAGE_DESKTOP_REINSTALL), with an update's steps around it, so no window
// runs on the files being replaced: every open instance, the accounts' as
// well as the default, is closed first and opened again after.
func (s *Server) repairClaudeDesktop() error { return s.replaceClaudeDesktop("repair") }

// replaceClaudeDesktop replaces the installed package (action update or
// repair) while the instances it closed wait to be opened again.
func (s *Server) replaceClaudeDesktop(action string) error {
	ctx := s.operationContext()
	s.mu.Lock()
	allowed := s.toolsNetworkAllowedLocked()
	tls12Compat := s.preferences.InstallTLS12Compat
	s.mu.Unlock()
	if !allowed {
		return errors.New("工作台正在退出，请稍后重试安装")
	}
	stopMonitor := s.keepNetworkAliveDuringInstall(ctx)
	defer stopMonitor()

	observed := map[string]desktopObservation{}
	if s.accountDesktopsSupported() {
		inspectCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		var err error
		if s.claudeDesktopHooks != nil && s.claudeDesktopHooks.inspect != nil {
			observed, err = s.claudeDesktopHooks.inspect(inspectCtx)
		} else {
			observed, err = s.inspectDesktops(inspectCtx)
		}
		cancel()
		if err != nil {
			return executionFailure("读取 Claude Desktop 状态", err, s.jobs.snapshot().Log)
		}
	} else {
		checkCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		out, err := s.guestQuick(checkCtx, "if systemctl is-active --quiet desktop-session.service; then echo running; else echo stopped; fi")
		cancel()
		if err != nil {
			return err
		}
		observed["default"] = desktopObservation{Running: strings.TrimSpace(string(out)) == "running"}
	}

	// The guest can remain stopped after a package error or controller restart.
	// Record the active instances and their native login before stopping any.
	recoveryPath := filepath.Join(s.instanceDir(), "claude-desktop-update.json")
	pending := map[string]*claudeGuestSnapshot{}
	if data, err := os.ReadFile(recoveryPath); err == nil {
		// Upstream stopped every later update on an unreadable record. Here
		// the record starts over: the windows open now are recorded below,
		// and one a failed earlier update left closed is opened by hand.
		if err := json.Unmarshal(data, &pending); err != nil || pending == nil {
			_ = diagnostics.New(s.profile).Record("warn", "claude-desktop", fmt.Sprintf("update record unreadable, started over: %v", err))
			pending = map[string]*claudeGuestSnapshot{}
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	var active []string
	for id, window := range observed {
		if !window.Running || window.BrowserOnly {
			continue
		}
		active = append(active, id)
		var captured *claudeGuestSnapshot
		if login := window.Identity; login != nil {
			captured = &claudeGuestSnapshot{LoggedIn: login.LoggedIn, Email: login.Email, Organization: login.Organization}
		}
		pending[id] = captured
	}
	// Only a currently observed guest directory can adopt a legacy binding.
	// A previous update's record must not recreate a subsequently deleted one.
	if len(active) > 0 && s.accountDesktopsSupported() {
		s.claudeAccounts.mu.Lock()
		list, err := s.loadClaudeAccounts()
		if err == nil && list.migrateDesktopInstances(observed) {
			err = s.saveClaudeAccounts(list)
		}
		s.claudeAccounts.mu.Unlock()
		if err != nil {
			return err
		}
	}
	if len(pending) > 0 {
		if err := writePrivate(recoveryPath, pending); err != nil {
			return err
		}
	}
	defer func() { s.desktopStatus.invalidate(); s.desktopCatalogRevision.Add(1) }()
	slices.Sort(active)
	// Close the default last, and restore it first.
	if i := slices.Index(active, "default"); i >= 0 {
		active = append(slices.Delete(active, i, i+1), "default")
	}
	var stopped []string
	if len(active) > 0 {
		s.setMessage("正在关闭 Claude Desktop…")
	}
	for _, id := range active {
		var err error
		if id == "default" {
			if s.claudeDesktopHooks != nil && s.claudeDesktopHooks.stopDefault != nil {
				err = s.claudeDesktopHooks.stopDefault(ctx)
			} else {
				err = s.runDesktopScript(stopDefaultDesktop, 30*time.Second)
			}
		} else {
			err = s.stopDesktopInstance(ctx, id)
		}
		if err != nil {
			// Maintenance has not started. Reopen only the windows we closed.
			return errors.Join(err, s.restoreUpdatedDesktops(ctx, recoveryPath, pending, stopped, observed))
		}
		stopped = append(stopped, id)
		window := observed[id]
		window.Running = false
		observed[id] = window
	}
	prefix := ""
	if action == "repair" {
		s.setMessage("正在修复 Claude Desktop…")
		prefix = "CAGE_DESKTOP_REINSTALL=1\n"
	} else {
		s.setMessage("正在下载并更新 Claude Desktop…")
	}
	s.jobs.execution().setSetupProgress(newDesktopInstallProgress())
	script := prefix + "set -e\n" + stopDefaultDesktop + "\n" + cage.InstallTLS12Prelude(tls12Compat) + cage.ClaudeDesktopInstallScript()
	var err error
	if s.claudeDesktopHooks != nil && s.claudeDesktopHooks.maintenance != nil {
		err = s.claudeDesktopHooks.maintenance(ctx, script)
	} else {
		err = runMaintenanceScript(ctx, s.configPath, script, s.jobs.execution(), s.jobs.execution())
	}
	if err != nil {
		return desktopChangeFailure(action, err, s.jobs.snapshot().Log)
	}
	ids := slices.Sorted(maps.Keys(pending))
	if err := s.restoreUpdatedDesktops(ctx, recoveryPath, pending, ids, observed); err != nil {
		return desktopReopenFailure(err)
	}
	return nil
}

// Apply the native identities after closing their old execution scopes, then
// start the current owners. Several old IDs can refer to the same destination.
func (s *Server) restoreUpdatedDesktops(ctx context.Context, path string, pending map[string]*claudeGuestSnapshot, ids []string, observed map[string]desktopObservation) error {
	if len(ids) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.claudeAccounts.mu.Lock()
	list, err := s.loadClaudeAccounts()
	if err == nil {
		changed := false
		for _, id := range ids {
			if identity := pending[id]; identity != nil && list.DesktopRedirects[id] == "" {
				bound, _, _ := list.bindDesktop(id, *identity)
				changed = changed || bound
			}
		}
		if changed {
			err = s.saveClaudeAccounts(list)
		}
	}
	s.claudeAccounts.mu.Unlock()
	if err != nil {
		return err
	}
	s.setMessage("正在打开 Claude Desktop…")
	if i := slices.Index(ids, "default"); i > 0 {
		ids = append([]string{"default"}, slices.Delete(ids, i, i+1)...)
	}
	var failures []error
	for _, id := range ids {
		dest := id
		if redirect := list.DesktopRedirects[id]; redirect != "" {
			dest = redirect
		}
		if list.hasDesktop(dest) && !observed[dest].Running {
			if dest == "default" {
				if s.claudeDesktopHooks != nil && s.claudeDesktopHooks.startDefault != nil {
					err = s.claudeDesktopHooks.startDefault()
				} else {
					err = s.startClaudeDesktop()
				}
			} else {
				var owner claudeAccount
				if a := list.desktopOwner(dest); a != nil {
					owner = *a
				}
				err = s.changeAccountDesktop(ctx, dest, owner, "start")
			}
			if err != nil {
				failures = append(failures, err)
				continue
			}
			observed[dest] = desktopObservation{Running: true}
		}
		delete(pending, id)
	}
	if len(pending) > 0 {
		err = writePrivate(path, pending)
	} else {
		err = os.Remove(path)
	}
	return errors.Join(append(failures, err)...)
}

// startClaudeDesktop opens the default Desktop. One that runs already only
// shows its window again.
func (s *Server) startClaudeDesktop() error {
	defer func() { s.desktopViews.reset(); s.desktopViews.background(s.changeDesktopVisibility) }()
	s.desktopStatus.invalidate()
	defer s.desktopStatus.invalidate()
	s.setMessage("正在打开 Claude Desktop…")
	if done, err := s.raiseAccountWindow(s.operationContext(), "default", "start"); done {
		return err
	}
	key, err := s.account.desktopKey()
	if err != nil {
		return err
	}
	defer clear(key)
	scope, err := s.defaultDesktopScope(s.operationContext())
	if err != nil {
		return err
	}
	script := `test "$(dpkg-query -W -f='${Status}' claude-desktop 2>/dev/null)" = 'install ok installed' || { echo '请先安装 Claude Desktop。'; exit 1; }
` + scope + cage.ClaudeDesktopProvisionScript()
	if s.hostToolsServing() {
		script += "\nmkdir -p \"$HOME/.config/Claude\"\n"
	}
	if err = s.runDesktopScript(script, 20*time.Second); err != nil {
		return err
	}
	s.syncHostToolsConfigNow(s.operationContext())
	ctx, cancel := context.WithTimeout(s.operationContext(), cage.ClaudeDesktopOpenTimeout)
	defer cancel()
	cmd := s.sshCommand(ctx, "-T", s.sshTarget(), "--", "/usr/local/libexec/claude-desktop-start")
	cmd.Stdin = bytes.NewReader(key)
	cmd.Stdout, cmd.Stderr = s.jobs.execution(), s.jobs.execution()
	if err = cmd.Run(); err != nil {
		return desktopStartFailure(errors.Join(ctx.Err(), err), s.jobs.snapshot().Log)
	}
	s.watchDesktopLogins()
	return nil
}

func (s *Server) runDesktopScript(script string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(s.operationContext(), timeout)
	defer cancel()
	// A guest cgroup owns apt and all descendants, including across SSH loss.
	// The application's persistent service is separate from this operation.
	command := fmt.Sprintf("sudo systemd-run --quiet --pipe --wait --collect --unit=desktop-operation --property=User=cage --property=RuntimeMaxSec=%d --property=KillMode=control-group --setenv=HOME=/home/cage --working-directory=/home/cage /bin/bash -se", int(timeout.Seconds()))
	var renderErr error
	command, renderErr = s.linuxTemplate(command)
	if renderErr != nil {
		return renderErr
	}
	script, renderErr = s.linuxTemplate(script)
	if renderErr != nil {
		return renderErr
	}
	cmd := s.sshCommand(ctx, "-T", s.sshTarget(), "--", command)
	cmd.Stdin = strings.NewReader(script)
	cmd.Stdout, cmd.Stderr = s.jobs.execution(), s.jobs.execution()
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			cleanup, finish := context.WithTimeout(context.Background(), 5*time.Second)
			defer finish()
			_, _ = s.guest(cleanup, "sudo systemctl stop desktop-operation.service")
			return ctx.Err()
		}
		if f := desktopStartFailure(err, s.jobs.snapshot().Log); !f.Unknown {
			return f
		}
		return executionFailure("准备或关闭 Claude Desktop", err, s.jobs.snapshot().Log)
	}
	return nil
}

func (s *Server) claudeDesktopCredentials(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	b, err := s.guestQuick(ctx, `set -eu
systemctl is-active --quiet desktop-session.service
password=$(cat "$HOME/.config/workbench/desktop-password" 2>/dev/null || cat "$HOME/.config/claude-cage/desktop-password")
printf '%s\n' "$password"
if test -f /run/desktop-session/base-display-scale; then cat /run/desktop-session/base-display-scale
elif test -f /run/desktop-session/display-scale; then cat /run/desktop-session/display-scale
else echo; fi
if test -f /run/desktop-session/xsettings.pid; then echo dynamic; fi`)
	password, scale, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	if err != nil || len(password) != 8 {
		http.Error(w, "Claude Desktop 尚未启动", 409)
		return
	}
	// With a settings manager the viewer chooses the density of its own screen.
	scale, dynamic, _ := strings.Cut(scale, "\n")
	density := 2.0
	if scale == "1.5" {
		density = 1.5
	}
	jsonReply(w, map[string]any{"password": password, "display_scale": density, "dynamic_scale": dynamic == "dynamic"})
}

// The zero value is a viewer that leaves the display's density alone.
func validDisplayDensity(scale float64) bool {
	return scale == 0 || scale >= 0.75 && scale <= 4
}

// A viewer's request for its pane: pixels, and the density to render them at.
type displaySize struct {
	Width  int     `json:"width"`
	Height int     `json:"height"`
	Scale  float64 `json:"scale"`
}

// readDisplaySize validates the request and formats its density for the guest
// script: empty for a viewer that leaves the display's density alone.
func readDisplaySize(w http.ResponseWriter, r *http.Request) (displaySize, string, bool) {
	var input displaySize
	if !readJSON(w, r, &input) {
		return input, "", false
	}
	if input.Width < 320 || input.Height < 240 || input.Width > 8192 || input.Height > 8192 || !validDisplayDensity(input.Scale) {
		http.Error(w, "画面尺寸无效", 400)
		return input, "", false
	}
	scale := ""
	if input.Scale != 0 {
		scale = strconv.FormatFloat(input.Scale, 'f', -1, 64)
	}
	return input, scale, true
}

// The reply names the density only when the display applied the requested
// one; a fixed-density display leaves the viewer to size for its own.
func displayResizeReply(w http.ResponseWriter, input displaySize, scale string, output []byte) {
	reply := map[string]any{"ok": true}
	if applied, _, _ := strings.Cut(string(output), "\n"); scale != "" && strings.TrimSpace(applied) == "scale "+scale {
		reply["scale"] = input.Scale
	}
	jsonReply(w, reply)
}

func (s *Server) claudeDesktopResize(w http.ResponseWriter, r *http.Request) {
	input, scale, ok := readDisplaySize(w, r)
	if !ok {
		return
	}
	script := desktopResizeScript(input.Width, input.Height, scale)
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	output, err := s.guestQuick(ctx, script)
	if err != nil {
		http.Error(w, "Claude Desktop 画面尺寸未能调整", 502)
		return
	}
	displayResizeReply(w, input, scale, output)
}

// Fixed commands and validated numbers only; no host shell executes input.
// scale is empty for a viewer that leaves the display's density alone.
func desktopResizeScript(wid, hei int, scale string) string {
	const run = "/run/desktop-session"
	return displayResizeScript(run, "export DISPLAY=:78 XAUTHORITY="+run+"/Xauthority\n",
		fmt.Sprintf(`printf '%%s %%s %%s\n' %d %d "$scale" > `+run+`/desktop-size
# A phone holds the display. Its release applies this size and density.
if test -f /run/phone-desktop/layout.json; then exit 0; fi
`, wid, hei), "", wid, hei, scale)
}

// displayResizeScript applies a viewer's size and density to the display
// whose runtime directory is run. prelude locates the display; hold runs once
// the request is decided and may defer it; enter, when set, is the command
// prefix that runs the mode commands (read from stdin) where the display is
// reachable.
func displayResizeScript(run, prelude, hold, enter string, wid, hei int, scale string) string {
	// The output is VNC-0 on Xtigervnc and XWAYLAND0 on a GPU output, where
	// gpu-display switches and keeps the picture: after xrandr's switch to
	// another size the output shows an empty screen until each window has
	// drawn again.
	modes := fmt.Sprintf(`name=mode-%dx%d
output=$(xrandr --query | awk '$2 == "connected" {print $1; exit}')
output=${output:-VNC-0}
if ! xrandr --query | grep -q " $name "; then
  xrandr --newmode "$name" %.3f %d %d %d %d %d %d %d %d +HSync -VSync
  xrandr --addmode "$output" "$name"
fi
case $output in
  XWAYLAND*) /usr/local/libexec/gpu-display mode "$output" "$name" ;;
  *) xrandr --output "$output" --mode "$name" ;;
esac
for old in $(xrandr --query | awk '/^ +(mode|cage)-/ {print $1}'); do
  if [ "$old" != "$name" ]; then xrandr --delmode "$output" "$old"; xrandr --rmmode "$old"; fi
done
`, wid, hei, float64((wid+32)*(hei+8)*60)/1000000, wid, wid+8, wid+16, wid+32, hei, hei+1, hei+2, hei+8)
	if enter != "" {
		modes = enter + " <<'CAGE_DISPLAY_MODES'\n" + modes + "CAGE_DISPLAY_MODES\n"
	}
	return "set -eu\n" + prelude + "exec 9>" + run + "/resize.lock\nflock 9\nrequested=" + scale + `
manager=
if test -r ` + run + `/xsettings.pid; then
  manager=$(cat ` + run + `/xsettings.pid)
  if test "$(cat "/proc/$manager/comm" 2>/dev/null)" != xsettingsd; then manager=; fi
fi
# A fixed-density session ignores the request, and its viewer sizes for that
# density. A viewer that names none sized its display for the configured one.
scale=
if test -n "$manager"; then
  scale=${requested:-$(cat ` + run + `/base-display-scale 2>/dev/null || echo 2)}
  if test -n "$requested"; then echo "scale $scale"; fi
fi
` + hold + `if test -n "$manager" && test "$(cat ` + run + `/display-scale 2>/dev/null)" != "$scale"; then
  dpi=$(awk -v scale="$scale" 'BEGIN {printf "%.0f", scale * 96 * 1024}')
  # A session started by an earlier version has no list of its other settings.
  { printf 'Xft/DPI %s\nGdk/WindowScalingFactor 1\nGdk/UnscaledDPI %s\nXft/Antialias 1\nXft/Hinting 1\nXft/HintStyle "hintslight"\nXft/RGBA "none"\n' "$dpi" "$dpi"
    cat ` + run + `/xsettings.fixed 2>/dev/null || printf 'Gtk/DecorationLayout ":"\n'; } > ` + run + `/xsettings.conf.new
  mv ` + run + `/xsettings.conf.new ` + run + `/xsettings.conf
  kill -HUP "$manager"
  printf '%s\n' "$scale" > ` + run + `/display-scale
fi
` + modes
}

func (s *Server) claudeDesktopVNC(w http.ResponseWriter, r *http.Request) {
	if !s.vmRunning() {
		http.Error(w, "环境尚未启动", 409)
		return
	}
	release, err := s.acquireDesktopView()
	if err != nil {
		http.Error(w, "无法恢复 Claude Desktop 画面，请重新连接", http.StatusBadGateway)
		return
	}
	defer release()
	s.streamDesktopSocket(w, r, "/run/desktop-session/vnc.sock")
}

func (s *Server) streamDesktopSocket(w http.ResponseWriter, r *http.Request, socket string) {
	s.streamDesktopCommand(w, r, "exec socat STDIO UNIX-CONNECT:"+socket)
}

func (s *Server) streamDesktopCommand(w http.ResponseWriter, r *http.Request, command string) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	// No extra localhost port or public VNC listener on the host. SSH is bound
	// to this profile's single guest and carries the authenticated RFB session.
	cmd := s.sshCommand(ctx, "-T", s.sshTarget(), "--", command)
	reader, err := cmd.StdoutPipe()
	if err != nil {
		http.Error(w, "无法连接应用画面", 502)
		return
	}
	writer, err := cmd.StdinPipe()
	if err != nil {
		_ = reader.Close()
		http.Error(w, "无法连接应用画面", 502)
		return
	}
	if err = cmd.Start(); err != nil {
		_ = reader.Close()
		_ = writer.Close()
		http.Error(w, "无法连接应用画面", 502)
		return
	}
	defer func() { cancel(); writer.Close(); reader.Close(); _ = cmd.Wait() }()
	s.streamVNC(w, r, reader, writer, func() { cancel(); _ = writer.Close(); _ = reader.Close() })
}

// claudeDesktopInput owns one private stdin/stdout relay for the default
// desktop, as account Desktop instances already do. The command and HOME
// belong to the selected environment; neither is supplied by the WebSocket.
func (s *Server) claudeDesktopInput(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != s.origin {
		http.Error(w, "请求来源无效", http.StatusForbidden)
		return
	}
	if !s.vmRunning() {
		http.Error(w, "环境尚未启动", http.StatusConflict)
		return
	}
	s.streamDesktopCommand(w, r, "exec /usr/local/libexec/native-input --relay")
}
