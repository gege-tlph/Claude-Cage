package workbench

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/containerenv"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

//go:embed linux-account-desktop.sh
var linuxAccountDesktopBody string

var linuxAccountDesktop = "stop_default_desktop() {\n" + stopDefaultDesktop + "\n}\n" + linuxAccountDesktopBody

type desktopEntry struct {
	Generation     int    `json:"generation,omitempty"`
	AccountID      string `json:"account_id,omitempty"`
	ID             string `json:"id"`
	Number         uint32 `json:"number"`
	Label          string `json:"label"`
	Running        bool   `json:"running"`
	Dedicated      bool   `json:"dedicated"`
	BrowserProfile bool   `json:"browser_profile,omitempty"`
	// BrowserStandalone: the account's browser display, without a numbered
	// Desktop of the account on it. It is no Desktop instance.
	BrowserStandalone bool `json:"browser_standalone,omitempty"`
	// TerminalBrowser: 普通终端's browser (terminal_browser.go). No Desktop
	// opens on its display.
	TerminalBrowser bool   `json:"terminal_browser,omitempty"`
	AccountBound    bool   `json:"account_bound,omitempty"`
	ProxyNodeID     string `json:"proxy_node_id,omitempty"`
	// ProxyViaID: the 前置 of ProxyNodeID; the pane shows the route.
	ProxyViaID  string `json:"proxy_via_id,omitempty"`
	BrowserOnly bool   `json:"browser_only,omitempty"`
	// BrowserRunning: a window of the account's own browser is open, apart
	// from its Desktop; the card shows 浏览器运行中 only then.
	BrowserRunning bool `json:"browser_running,omitempty"`
	// Crash: the window ended by itself and was not opened since.
	Crash *desktopCrash `json:"crash,omitempty"`
	// ImportedSessions: the local Code sessions imported after this window
	// listed its sessions (更换绑定账号); it shows them once reopened.
	ImportedSessions int `json:"imported_sessions,omitempty"`
}

func (s *Server) accountDesktopsSupported() bool {
	return !containerenv.Configured(s.profile)
}

func (s *Server) accountDesktop(w http.ResponseWriter, r *http.Request) {
	id, action := r.PathValue("id"), r.PathValue("action")
	browser := action == "browser" || action == "browser-ip" || action == "browser-claude" || action == "browser-resume"
	if !validClaudeID(id) || !(r.Method == "GET" && (action == "vnc" || action == "vnc-credentials" || action == "clipboard" || action == "input" || action == "window") || r.Method == "POST" && (action == "start" || action == "stop" || action == "resize" || browser)) {
		http.NotFound(w, r)
		return
	}
	var size displaySize
	var scale string
	if action == "resize" {
		var ok bool
		if size, scale, ok = readDisplaySize(w, r); !ok {
			return
		}
	} else if r.Method == "POST" {
		var input struct{}
		if !readJSON(w, r, &input) {
			return
		}
	}
	if !s.accountDesktopsSupported() {
		http.Error(w, "此环境尚未支持独立 Desktop", http.StatusNotImplemented)
		return
	}
	if !s.vmRunning() {
		if browser {
			httpFailure(w, s.nameBrowserFailure(errAccountBrowserStopped, id), http.StatusConflict)
			return
		}
		if action == "start" {
			httpFailure(w, s.nameDesktopFailure(errAccountDesktopStopped, id), http.StatusConflict)
			return
		}
		http.Error(w, "请先启动环境", 409)
		return
	}
	s.claudeAccounts.mu.Lock()
	list, err := s.loadClaudeAccounts()
	s.claudeAccounts.mu.Unlock()
	if err != nil {
		requestError(w, err)
		return
	}
	if list.displayOwner(id) == nil && list.PendingDesktop != id && list.TerminalBrowser != id && (list.find(id) == nil || list.DesktopRedirects[id] != "") {
		http.NotFound(w, r)
		return
	}
	run := "/run/desktop-" + id
	switch action {
	case "input":
		// The private HOME is chosen from the authorized instance, never from
		// input text. Its IBus socket is outside the service's private /tmp.
		s.streamDesktopCommand(w, r, `exec env HOME="$HOME/.local/share/desktop-profiles/`+id+`/home" /usr/local/libexec/native-input --relay`)
		return
	case "clipboard":
		s.sharedDesktopClipboard(w, r, id)
		return
	case "vnc":
		// The account's own browser is minimized while nobody views it.
		if list.browserAccount(id) != nil {
			release, err := s.acquireAccountBrowser(id)
			if err != nil {
				http.Error(w, "无法恢复账号浏览器画面，请重新连接", http.StatusBadGateway)
				return
			}
			defer release()
		}
		s.streamDesktopSocket(w, r, run+"/vnc.sock")
		return
	case "vnc-credentials":
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		// A session with a settings manager renders at the density its viewer
		// names. One started by an earlier version keeps 96 DPI: its viewer
		// sizes the display in CSS pixels.
		b, err := s.guestQuick(ctx, "systemctl is-active --quiet desktop-"+id+".service && cat "+run+`/password && { if test -S "$HOME/.local/share/desktop-profiles/`+id+`/home/.cache/input-method/input.sock"; then printf 1; else printf 0; fi; } && if test -f `+run+`/xsettings.pid; then printf ' %s' "$(cat `+run+`/base-display-scale 2>/dev/null)"; fi`)
		reply, ok := accountDesktopCredentials(b)
		if err != nil || !ok {
			http.Error(w, "此 Desktop 尚未启动", 409)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		jsonReply(w, reply)
		return
	case "window":
		jsonReply(w, map[string]bool{"hidden": s.desktopWindowHidden(r.Context(), id)})
		return
	case "resize":
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		output, err := s.guestQuick(ctx, accountDesktopResizeScript(id, size.Width, size.Height, scale))
		if err != nil {
			http.Error(w, "Desktop 画面尺寸未能调整", 502)
			return
		}
		displayResizeReply(w, size, scale, output)
		return
	}
	launch := s.launchRequest
	switch {
	case browser:
		launch = s.launchAccountBrowser
	case action == "start":
		launch = s.launchAccountDesktop
	}
	launch(w, r, "desktop-instance-"+action, func() error {
		if action == "start" || action == "browser" {
			if done, err := s.raiseAccountWindow(s.operationContext(), id, action); done {
				return err
			}
		}
		// Reload inside the job's operation lock. A draft can be removed or
		// its dedicated-network selection can change between admission and execution.
		s.claudeAccounts.mu.Lock()
		current, err := s.loadClaudeAccounts()
		if err != nil {
			s.claudeAccounts.mu.Unlock()
			return err
		}
		selected := current.displayOwner(id)
		if id == current.TerminalBrowser {
			if action == "start" {
				s.claudeAccounts.mu.Unlock()
				return errAccountDesktopElsewhere
			}
			selected = current.browserAccount(id)
		}
		// Older callers can launch an existing account by its registry ID,
		// while that ID names no display of the account's browser.
		if action == "start" && selected == nil && current.PendingDesktop != id && current.DesktopRedirects[id] == "" {
			if a := current.find(id); a != nil && a.DesktopInstanceID == "" && !a.BrowserProfile {
				selected = a
			}
		}
		// Desktop opens on the display it is started on, which then is the
		// account's numbered Desktop. Its account's browser runs there too
		// (upstream b1b9c671), on a manual network too; not for the only
		// account while it can keep the default directory (soleCodeAccount),
		// which gets it from its first sign-in.
		if action == "start" && selected != nil {
			if selected.DesktopInstanceID != "" && selected.DesktopInstanceID != id {
				s.claudeAccounts.mu.Unlock()
				return errAccountDesktopElsewhere
			}
			addBrowser := !selected.BrowserProfile && selected.accountBrowserEligible() && !current.soleCodeAccount(selected.ID)
			if selected.DesktopInstanceID == "" || addBrowser {
				selected.DesktopInstanceID = id
				if addBrowser {
					selected.BrowserInstanceID, selected.BrowserProfile = id, true
				}
				err = s.saveClaudeAccounts(current)
			}
		}
		var owner claudeAccount
		if selected != nil {
			owner = *selected
		}
		s.claudeAccounts.mu.Unlock()
		if err != nil {
			return err
		}
		if selected == nil && current.PendingDesktop != id {
			return errors.New("Desktop 归属已变化，请刷新列表")
		}
		ctx := s.operationContext()
		if action == "browser-resume" {
			return s.nameBrowserFailure(s.resumeAccountBrowserLogin(ctx, owner), id)
		}
		if browser {
			page := ""
			if action == "browser-ip" {
				page = accountBrowserIPPage
			} else if action == "browser-claude" {
				page = accountBrowserClaudePage
			}
			return s.accountBrowserFailure(s.openAccountBrowserPage(ctx, owner, page), owner, id)
		}
		err = s.changeAccountDesktop(ctx, id, owner, action)
		if action == "start" {
			return s.accountDesktopFailure(err, owner, id)
		}
		return err
	})
}

// raiseAccountWindow brings what is asked for to the front of a display that
// already runs it: Desktop (start) or the account's browser (browser). Both
// fill the same display, so either one covers the other. A Desktop that hid
// its window shows it again; id "default" is the default Desktop, alone on
// its display. done is false where the window has to be opened, or the
// environment did not answer: the caller goes on to open it.
func (s *Server) raiseAccountWindow(parent context.Context, id, action string) (done bool, err error) {
	run := s.accountWindowRun
	if run == nil {
		if s.desktopAction != nil {
			return false, nil
		}
		run = s.guestQuick
	}
	window, source, name := "desktop", "account-desktop", s.nameDesktopFailure
	switch {
	case action == "browser":
		window, source, name = "browser", "account-browser", s.nameBrowserFailure
	case id == "default":
		// Its page is the only one of its kind: a failure needs no name.
		source, name = "claude-desktop", func(err error, _ string) error { return err }
	}
	// Above the waits in linux-desktop-visibility.py, 16 s together.
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	output, err := run(ctx, accountWindowScript(id, window))
	if err != nil {
		if parent.Err() != nil {
			return true, parent.Err()
		}
		diagnostics.Log("warn", source, "bring to front: "+err.Error())
		return false, nil
	}
	said := strings.Fields(string(output))
	if len(said) == 0 {
		return false, nil
	}
	switch said[len(said)-1] {
	case "front":
		return true, nil
	case "absent":
		if window == "browser" {
			return false, nil
		}
		return true, name(errAccountDesktopNoWindow, id)
	case "behind":
		if window == "browser" {
			return true, name(errAccountBrowserBehind, id)
		}
		return true, name(errAccountDesktopBehind, id)
	}
	reason := lastErrorLine(strings.TrimSuffix(strings.TrimSpace(string(output)), "failed"))
	diagnostics.Log("warn", source, "bring to front failed: "+reason)
	step := openAccountDesktop
	if window == "browser" {
		step = openAccountBrowser
	}
	return true, name(usererror.Unrecognized(step, reason, "重新打开；仍失败时导出诊断包", nil, usererror.ToolDiagnostics, usererror.ToolLog), id)
}

// desktopWindowHidden tells whether the Desktop of a display ("default" for
// the default one) runs without a window, as once its window was closed there
// (Ctrl+W): it runs on, and its picture is empty. Starting it brings the
// window back. It only looks, beside any job; an environment that does not
// answer says nothing.
func (s *Server) desktopWindowHidden(parent context.Context, id string) bool {
	run := s.accountWindowRun
	if run == nil {
		run = s.guestQuick
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	output, err := run(ctx, accountWindowScript(id, "hidden"))
	return err == nil && strings.TrimSpace(string(output)) == "hidden"
}

// accountWindowScript runs linux-desktop-visibility.py inside a display that
// runs Desktop, as accountBrowserVisibilityScript does for one that runs the
// browser only. It prints nothing where there is no window to bring forward:
// the display does not run, runs the browser only, or has no window of the
// browser open (desktop-auth-browser.py marks one). Its last word is what
// became of the window. id is a validated ID, or "default".
func accountWindowScript(id, window string) string {
	if id == "default" {
		return "systemctl is-active --quiet desktop-session.service && test -f /run/desktop-session/keyring-ready || exit 0\n" +
			"/usr/bin/python3 -I - " + window + " 2>&1 <<'PY' || echo failed\n" + linuxDesktopVisibility + "\nPY\n"
	}
	run := "/run/desktop-" + id
	script := "systemctl is-active --quiet desktop-" + id + ".service && test ! -f " + run + "/browser-only || exit 0\n"
	if window == "browser" {
		script += "test -f " + run + "/browser-window || exit 0\n"
	}
	return script + `pid=$(systemctl show --property=MainPID --value desktop-` + id + `.service)
test "${pid:-0}" -gt 1 || exit 0
sudo -n nsenter --target "$pid" --mount --net --setuid "$(id -u)" --setgid "$(id -g)" -- /usr/bin/python3 -I - ` + window + " " + run +
		` "$HOME/.local/share/desktop-profiles/` + id + `" 2>&1 <<'PY' || echo failed` + "\n" + linuxDesktopVisibility + "\nPY\n"
}

// launchAccountBrowser is launchRequest for an account browser's page: a busy
// workbench is a failure in three parts too, as any other that keeps the page
// closed. The same page of the same browser already opening is no other
// operation, as when every window of the workbench hears that the browser is
// wanted (event account-browser): the request gets the job that opens it.
func (s *Server) launchAccountBrowser(w http.ResponseWriter, r *http.Request, kind string, run func() error) {
	s.launchAccountWindow(w, r, kind, run, func(display string) error { return s.nameBrowserFailure(errAccountBrowserBusy, display) })
}

// launchAccountDesktop is launchAccountBrowser for the start of a Desktop, a
// numbered one or the default one, whose request names no display.
func (s *Server) launchAccountDesktop(w http.ResponseWriter, r *http.Request, kind string, run func() error) {
	s.launchAccountWindow(w, r, kind, run, func(display string) error { return s.nameDesktopFailure(errAccountDesktopBusy, display) })
}

func (s *Server) launchAccountWindow(w http.ResponseWriter, r *http.Request, kind string, run func() error, busy func(display string) error) {
	target := r.PathValue("id")
	job, err := s.submitJobWithTarget(requestInitiator(r), kind, target, run)
	if errors.Is(err, errJobBusy) {
		if running := s.jobs.snapshot(); running.Running && running.Kind == kind && running.Target == target {
			jsonReply(w, running)
			return
		}
		httpFailure(w, busy(target), http.StatusConflict)
		return
	}
	s.launchReply(w, job, err)
}

// accountDesktopCredentials reads the password, whether native input is
// available and, for a session that follows its viewer, a space and the
// configured density.
func accountDesktopCredentials(b []byte) (map[string]any, bool) {
	if len(b) < 9 || (b[8] != '0' && b[8] != '1') || len(b) > 9 && b[9] != ' ' {
		return nil, false
	}
	dynamic, density := len(b) > 9, 1.0
	if dynamic {
		density = 2
		if strings.TrimSpace(string(b[10:])) == "1.5" {
			density = 1.5
		}
	}
	return map[string]any{"password": string(b[:8]), "native_input": b[8] == '1', "display_scale": density, "dynamic_scale": dynamic}, true
}

// The instance's X display is in its private /tmp and, with a dedicated
// network, in its own network namespace: the mode commands run in both, as
// the workspace user. id is a validated instance ID.
func accountDesktopResizeScript(id string, wid, hei int, scale string) string {
	run := "/run/desktop-" + id
	prelude := `pid=$(systemctl show --property=MainPID --value desktop-` + id + `.service)
test "${pid:-0}" -gt 1
display=$(cat ` + run + `/display)
case $display in ''|*[!0-9]*) exit 1 ;; esac
`
	enter := `sudo -n nsenter --target "$pid" --mount --net --setuid "$(id -u)" --setgid "$(id -g)" -- /usr/bin/env DISPLAY=":$display" XAUTHORITY=` + run + `/Xauthority /bin/bash -se`
	return displayResizeScript(run, prelude, "", enter, wid, hei, scale)
}

// desktopProfile is the profile mode linux-account-desktop.sh gets for the
// display instance. Every numbered Desktop starts with its account's browser
// served in the display; a deleted one keeps the browser's data (upstream
// b1b9c671). persistent deletes Desktop's own data only, legacy the whole
// profile folder. A display named as the account's browser is persistent
// also while that browser is off (BrowserProfile false: the default login
// without an exit keeps the display's ID, and its Chromium data and keyring
// there, for when it gets an exit again).
func desktopProfile(instance string, account claudeAccount, action string) string {
	if account.BrowserProfile || validClaudeID(instance) && (action == "start" || account.BrowserInstanceID == instance) {
		return "persistent"
	}
	return "legacy"
}

func (s *Server) changeAccountDesktop(parent context.Context, instance string, account claudeAccount, action string) error {
	if s.desktopAction != nil {
		return s.desktopAction(parent, instance, account, action)
	}
	var err error
	scope := "stop"
	if action == "delete" || action == "restore-default" {
		scope = action
	}
	starting := action == "start" || action == "browser"
	var key []byte
	if starting {
		scope = "shared"
		if account.DesktopDedicatedNetwork {
			scope = "dedicated"
		}
		if account.ProxyNodeID != "" {
			if err = s.ensureAccountNetwork(parent, account.ID, account.ProxyNodeID, account.ProxyViaID); err != nil {
				return err
			}
			// The browser checks its route, exit and 前置 as a pair,
			// before it opens (upstream 3fef1ebc).
			if account.BrowserProfile {
				if err = s.checkAccountBrowserRoute(parent, account.route()); err != nil {
					return err
				}
			}
			scope = "node-" + account.ID
		}
		key, err = s.account.desktopKey()
		if err != nil {
			return err
		}
		defer clear(key)
		support := cage.DesktopFileSupportScript() + cage.AccountBrowserSupportScript()
		if err = s.runDesktopScript("set -euo pipefail\n"+support, 20*time.Second); err != nil {
			if action == "browser" && !errors.Is(err, context.Canceled) {
				diagnostics.Log("warn", "account-browser", "support files failed: "+usererror.Causes(err))
				return errAccountBrowserStart
			}
			return err
		}
	}
	code := account.guestID()
	if code == "" {
		code = "default"
	}
	if starting && action != "browser" && validClaudeID(instance) && s.hostToolsServing() {
		prep := fmt.Sprintf("umask 077\nmkdir -p \"$HOME/.local/share/desktop-profiles/%s/data\"", instance)
		if code == "default" {
			prep += fmt.Sprintf(" \"$HOME/.local/share/desktop-profiles/%s/code\"", instance)
		}
		if prepErr := s.runDesktopScript("set -euo pipefail\n"+prep+"\n", 15*time.Second); prepErr == nil {
			s.syncHostToolsConfigNow(parent)
		}
	}
	// Above all the guest may wait for: the unit's start and stop, as for
	// the default Desktop (linux-account-desktop.sh).
	ctx, cancel := context.WithTimeout(parent, cage.ClaudeDesktopOpenTimeout)
	defer cancel()
	envPrefix := ""
	if starting && account.ProxyNodeID != "" {
		tz, lang := s.accountRegionOverrides(account.route())
		if tz != "" {
			envPrefix += "CAGE_ACCOUNT_TZ=" + shellescape.Quote(tz) + " "
		}
		if lang != "" {
			envPrefix += "CAGE_ACCOUNT_LANGUAGE=" + shellescape.Quote(lang) + " "
		}
	}
	profile := desktopProfile(instance, account, action)
	command := fmt.Sprintf("exec env %s/bin/bash -c %s -- %s %s %s %s %s", envPrefix, shellescape.Quote(linuxAccountDesktop), instance, code, scope, profile, action)
	cmd := s.sshCommand(ctx, "-T", s.sshTarget(), "--", command)
	cmd.Stdin = bytes.NewReader(key)
	output, err := cmd.CombinedOutput()
	if err != nil {
		if action != "browser" {
			diagnostics.Log("warn", "account-desktop", action+" failed: "+lastErrorLine(string(output)))
		}
		// systemd refused to stop a session that is still running (#1509).
		if bytes.Contains(output, []byte("desktop-stop-stuck")) {
			if action == "delete" {
				return usererror.Fail("删除 Desktop 实例", "原因是 Desktop 会话仍在运行", "重启环境后重试", err, usererror.ToolRestart)
			}
			return usererror.Fail("停止 Claude Desktop", "原因是 Desktop 会话仍在运行", "重启环境后重试", err, usererror.ToolRestart)
		}
		if action == "delete" {
			return errors.New("无法清理环境内的 Desktop 实例数据，暂未删除记录，请重试")
		}
		if action == "restore-default" {
			return errors.New("恢复默认 Desktop 失败，原因是没能归档环境里的旧应用资料。解决建议：重启环境后重试。")
		}
		// A Desktop started before its account had a browser serves none.
		if bytes.Contains(output, []byte("desktop-without-browser")) {
			return errAccountBrowserDesktop
		}
		if action == "browser" {
			diagnostics.Log("warn", "account-browser", "start failed: "+lastErrorLine(string(output)))
		}
		if bytes.Contains(output, []byte("专属网络尚未就绪")) {
			// The script says so for the 手动网络 (dedicated) and for the
			// account's route network alike (review S1).
			switch {
			case scope == "dedicated" && action == "browser":
				return errAccountBrowserManualNetwork
			case scope == "dedicated":
				return errManualNetworkMissing
			case action == "browser":
				return errAccountBrowserRoute
			}
			return errAccountDesktopRoute
		}
		if action == "browser" {
			return errAccountBrowserStart
		}
		if action == "start" {
			return accountDesktopStartFailure(err, string(output))
		}
		return errors.New("Desktop 操作失败，请确认已安装 Claude Desktop 并检查环境服务")
	}
	if action == "start" {
		s.watchDesktopLogins()
	}
	if action == "delete" {
		s.accountBrowserViews.Delete(instance)
	}
	return nil
}
