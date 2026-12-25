package workbench

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

func TestDesktopAppInstanceIsNeutralAndStable(t *testing.T) {
	id := desktopAppInstance("codex", "codex")
	if !validClaudeID(id) || id != desktopAppInstance("codex", "codex") {
		t.Fatalf("instance %q", id)
	}
	if id == desktopAppInstance("codex", "other") || id == desktopAppInstance("codex-x", "codex") {
		t.Fatal("different applications share an instance")
	}
	// Neither the plugin's name nor the product's reaches the environment's
	// unit, runtime or record names.
	if strings.Contains(id, "codex") {
		t.Fatalf("instance %q names the plugin", id)
	}
	for name, script := range map[string]string{"session": cage.AppProgramScript() + linuxAppDesktop, "install": cage.AppProgramScript() + linuxAppResolve + linuxAppPlace + linuxAppNames + linuxAppInstall, "remove": linuxAppNames + linuxAppRemove, "check": linuxAppResolve + linuxAppCheck} {
		if regexp.MustCompile(`desktop-app-\$app_id|desktop-\$id|desktop-\$app_id`).FindString(script) == "" && name != "session" && name != "check" {
			t.Fatalf("%s does not use the instance name", name)
		}
		bash, err := exec.LookPath("bash")
		if err != nil {
			continue
		}
		cmd := exec.Command(bash, "-n")
		cmd.Stdin = strings.NewReader(script)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", name, err, out)
		}
	}
}

// What a guest profile renders in the installer is the product's own: the
// plugin's values reach the guest as the manifest gave them.
func TestDesktopAppInstallScriptKeepsPluginValues(t *testing.T) {
	p, err := guestprofile.New(guestprofile.Options{})
	if err != nil {
		t.Fatal(err)
	}
	target := desktopAppTarget{plugin: "p", id: desktopAppInstance("p", "a"), app: hostbridge.DesktopApp{
		ID: "a", Title: "A", Command: []string{"/usr/bin/app", "--user=cage"},
		Source: hostbridge.AppSource{Type: hostbridge.SourceApt, Repository: "https://apt.example.com/cage", Suite: "stable", Components: []string{"main"},
			Key: "https://apt.example.com/key.gpg", Fingerprint: "3BFA0E4AE8B8CC16A2D9BA684A3B4A566C4660E4", Package: "app"},
	}}
	variables, err := desktopAppVariables(target)
	if err != nil {
		t.Fatal(err)
	}
	script := desktopAppInstallScript(p.Linux, "", variables)
	if !strings.Contains(script, variables) {
		t.Fatal("the plugin's values were rewritten")
	}
	if strings.Contains(script, "-u cage-browser") || !strings.Contains(script, "-u "+p.BrowserUsername) {
		t.Fatal("the installer's own browser account was not rendered for the profile")
	}
}

func TestDesktopAppVariablesQuoteManifestValues(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "resolve.py"), []byte("print('{}')\n"), 0644); err != nil {
		t.Fatal(err)
	}
	target := desktopAppTarget{plugin: "p", dir: dir, id: desktopAppInstance("p", "a"), app: hostbridge.DesktopApp{
		ID: "a", Title: "A", Command: []string{"Tar App/run", "--flag=it's"}, Schemes: []string{"a-app"},
		Source: hostbridge.AppSource{Type: hostbridge.SourceArchive, Resolve: []string{"resolve.py", "--channel", "stable"}, Hosts: []string{"dl.example.com"}},
	}}
	variables, err := desktopAppVariables(target)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bash, "-c", variables+`printf '%s\n' "$app_id" "$app_command" "$app_resolver_kind" "$app_resolver_args" "$app_hosts" "$(printf '%s' "$app_resolver" | base64 -d)"`)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	want := target.id + "\n" + `["Tar App/run","--flag=it's"]` + "\npy\n" + `["--channel","stable"]` + "\ndl.example.com\nprint('{}')\n"
	if strings.ReplaceAll(string(out), "\r\n", "\n") != want {
		t.Fatalf("variables:\n%s\nwant:\n%s", out, want)
	}
	target.app.Source.Resolve = []string{"missing.py"}
	if _, err := desktopAppVariables(target); err == nil {
		t.Fatal("a missing resolver was accepted")
	}
}

// installerStubs are commands the installer meets before any privileged step
// a test must not take. sudo runs only reads and apt's own wrapper.
func installerStubs(t *testing.T) string {
	dir := t.TempDir()
	commands := map[string]string{
		"sudo":      "#!/bin/sh\ncase \"$1\" in env|test|find|grep) exec \"$@\";; esac\necho blocked-privileged-operation >&2; exit 97\n",
		"apt-get":   "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$HOME/apt-requests\"\n",
		"systemctl": "#!/bin/sh\nif [ \"$1\" = show ]; then echo inactive; exit 0; fi\nexit 3\n",
		"dpkg":      "#!/bin/sh\necho arm64\n",
		"gpg":       "#!/bin/sh\ncase \"$*\" in *--list-keys*) echo 'fpr:::::::::UNTRUSTEDKEY:';; esac\nexit 0\n",
	}
	for name, body := range commands {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func runInstaller(t *testing.T, target desktopAppTarget) (string, error) {
	// The installer runs inside the Linux environment and needs its tools
	// (flock, timeout, python3 on the standard path).
	if runtime.GOOS != "linux" {
		t.Skip("the installer runs inside the Linux environment")
	}
	stubs := installerStubs(t)
	variables, err := desktopAppVariables(target)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-s")
	// The parts desktopAppInstallScript sends, without the privileged
	// support setup: the resolver (linux-app-resolve.sh) precedes the install.
	cmd.Stdin = strings.NewReader(cage.ToolInstallPrelude() + "\ncage_curl_download() { : > \"$1\"; }\n" + variables + cage.AppProgramScript() + linuxAppResolve + linuxAppPlace + linuxAppNames + linuxAppInstall)
	cmd.Env = append(os.Environ(), "HOME="+stubs, "PATH="+stubs+":"+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestDesktopAppInstallerRefusesUndeclaredDownloads(t *testing.T) {
	dir := t.TempDir()
	resolver := `import json; print(json.dumps({"version": "2.0.0", "url": "https://elsewhere.example.net/app.tar.gz"}))`
	if err := os.WriteFile(filepath.Join(dir, "resolve.py"), []byte(resolver), 0644); err != nil {
		t.Fatal(err)
	}
	target := desktopAppTarget{plugin: "p", dir: dir, id: desktopAppInstance("p", "a"), app: hostbridge.DesktopApp{
		ID: "a", Title: "A", Command: []string{"app"},
		Source: hostbridge.AppSource{Type: hostbridge.SourceArchive, Resolve: []string{"resolve.py"}, Hosts: []string{"dl.example.com"}},
	}}
	out, err := runInstaller(t, target)
	if err == nil || !strings.Contains(out, "desktop-app-release-host") || strings.Contains(out, "blocked-privileged-operation") {
		t.Fatalf("undeclared host: %v\n%s", err, out)
	}
	for name, release := range map[string]string{
		"plain http":  `{"version": "2.0.0", "url": "http://dl.example.com/app.tar.gz"}`,
		"bad version": `{"version": "../2", "url": "https://dl.example.com/app.tar.gz"}`,
		"bad digest":  `{"version": "2.0.0", "url": "https://dl.example.com/app.tar.gz", "sha256": "abc"}`,
		"not json":    `version 2`,
	} {
		if err := os.WriteFile(filepath.Join(dir, "resolve.py"), []byte("print("+strconvQuote(release)+")"), 0644); err != nil {
			t.Fatal(err)
		}
		out, err := runInstaller(t, target)
		if err == nil || strings.Contains(out, "blocked-privileged-operation") || !strings.Contains(out, "desktop-app-release-") {
			t.Fatalf("%s accepted: %v\n%s", name, err, out)
		}
	}
}

func TestDesktopAppInstallerRefusesAnUnexpectedKey(t *testing.T) {
	target := desktopAppTarget{plugin: "p", id: desktopAppInstance("p", "a"), app: hostbridge.DesktopApp{
		ID: "a", Title: "A", Command: []string{"/usr/bin/app"},
		Source: hostbridge.AppSource{Type: hostbridge.SourceApt, Repository: "https://apt.example.com/deb", Suite: "stable", Components: []string{"main"},
			Key: "https://apt.example.com/key.gpg", Fingerprint: "3BFA0E4AE8B8CC16A2D9BA684A3B4A566C4660E4", Package: "app"},
	}}
	out, err := runInstaller(t, target)
	if err == nil || !strings.Contains(out, "desktop-app-key-mismatch") || strings.Contains(out, "blocked-privileged-operation") {
		t.Fatalf("unexpected key: %v\n%s", err, out)
	}
}

func strconvQuote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `\'`) + "'"
}

func installTestDesktopAppPlugin(t *testing.T, s *Server, plugin, appID, title string) {
	t.Helper()
	dir := filepath.Join(s.hostPluginDir(), plugin)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"` + plugin + `","version":"1.0.0","description":"Test app.","engines":{"cage":">=0.2.1"},"kind":"guest","permissions":[],
		"contributes":{"desktopApps":[{"id":"` + appID + `","title":"` + title + `",
		"source":{"type":"apt","repository":"https://downloads.example.com/apt","suite":"stable","components":["main"],
		"key":"https://downloads.example.com/key.asc","fingerprint":"31DDDE24DDFAB679F42D7BD2BAA929FF1A7ECACE","package":"` + appID + `"},
		"command":["/usr/bin/` + appID + `"]}]}}`
	if err := os.WriteFile(filepath.Join(dir, hostbridge.ManifestFile), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A plugin application's display follows its viewer like a Desktop
// instance's, behind the same origin, size and environment checks.
func TestDesktopAppResizeHTTP(t *testing.T) {
	s := testServer(t)
	installTestDesktopAppPlugin(t, s, "workshop", "repo-app", "Repo App")
	path := "/api/desktop-apps/workshop/repo-app/resize"
	if w := request(s, "POST", path, "https://claude.ai", `{"width":1000,"height":800}`, true); w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin resize: %d", w.Code)
	}
	if w := request(s, "GET", path, s.origin, "", true); w.Code != http.StatusNotFound {
		t.Fatalf("resize by GET: %d", w.Code)
	}
	for _, body := range []string{
		`{"width":100,"height":800}`,
		`{"width":1000,"height":9000}`,
		`{"width":1000,"height":800,"scale":5}`,
		`{"width":1000,"height":800,"scale":"2;reboot"}`,
		`{"width":1000,"height":800,"display":":0"}`,
	} {
		if w := request(s, "POST", path, s.origin, body, true); w.Code != http.StatusBadRequest {
			t.Fatalf("invalid resize %s: %d", body, w.Code)
		}
	}
	// The route exists: a valid size reaches the environment check.
	if w := request(s, "POST", path, s.origin, `{"width":1000,"height":800}`, true); w.Code != http.StatusConflict {
		t.Fatalf("resize with a stopped environment: %d %s", w.Code, w.Body.String())
	}
	for _, other := range []string{"/api/desktop-apps/workshop/other-app/resize", "/api/desktop-apps/other/repo-app/resize", "/api/desktop-apps/workshop/repo-app/upgrade"} {
		if w := request(s, "POST", other, s.origin, `{"width":1000,"height":800}`, true); w.Code != http.StatusNotFound {
			t.Fatalf("resize of %s: %d", other, w.Code)
		}
	}
	s.mu.Lock()
	s.preferences.HostPluginsOff = "workshop"
	s.mu.Unlock()
	if w := request(s, "POST", path, s.origin, `{"width":1000,"height":800}`, true); w.Code != http.StatusNotFound {
		t.Fatalf("resize of a disabled plugin's application: %d", w.Code)
	}
}

// The sidebar's read of which applications run names only installed, enabled
// ones, and with the environment down every one is off.
func TestDesktopAppsRunningHTTP(t *testing.T) {
	s := testServer(t)
	installTestDesktopAppPlugin(t, s, "workshop", "repo-app", "Repo App")
	w := request(s, "GET", "/api/desktop-apps/running?apps=workshop/repo-app,workshop/other-app,other/repo-app,bad", s.origin, "", true)
	if w.Code != http.StatusOK {
		t.Fatalf("running: %d %s", w.Code, w.Body.String())
	}
	var reply map[string]bool
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || len(reply) != 1 || reply["workshop/repo-app"] {
		t.Fatalf("running with the environment down: %s", w.Body.String())
	}
}

// A job on an application names it, holds the operation lock as any job
// does, and its failure leads with the action on the application.
func TestDesktopAppJobCarriesTarget(t *testing.T) {
	s := testServer(t)
	installTestDesktopAppPlugin(t, s, "codex-app", "codex", "Codex")
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	ran := make(chan string, 1)
	s.desktopAppRunner = func(_ context.Context, target desktopAppTarget, action string) error {
		ran <- target.key() + " " + action + " " + target.id
		return usererror.Because("原因是下载的安装包无效", "重试", errors.New("fixture"), usererror.ToolInstallApp)
	}
	w := request(s, "POST", "/api/desktop-apps/codex-app/codex/install", s.origin, "{}", true)
	if w.Code != http.StatusOK {
		t.Fatalf("install: %d %s", w.Code, w.Body.String())
	}
	var job Job
	if err := json.Unmarshal(w.Body.Bytes(), &job); err != nil {
		t.Fatal(err)
	}
	if job.Kind != "desktop-app-install" || job.Target != "codex-app/codex" {
		t.Fatalf("job %+v", job)
	}
	select {
	case got := <-ran:
		if got != "codex-app/codex install "+desktopAppInstance("codex-app", "codex") {
			t.Fatalf("ran %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the job did not run")
	}
	deadline := time.Now().Add(5 * time.Second)
	for s.jobs.snapshot().Running && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	ended := s.jobs.snapshot()
	if ended.Target != "codex-app/codex" || ended.Failure == nil || ended.Failure.Lead != "安装应用失败" && !strings.HasPrefix(ended.Error, "安装应用失败") {
		t.Fatalf("ended %+v", ended)
	}
}

// 停止安装 on an application's page cancels that application's install and
// nothing else: not another job, another application's install, nor an update
// or a repair, whose closed windows would stay closed.
func TestDesktopAppCancelStopsOnlyItsInstall(t *testing.T) {
	s := testServer(t)
	t.Cleanup(s.jobs.close)
	installTestDesktopAppPlugin(t, s, "codex-app", "codex", "Codex")
	installTestDesktopAppPlugin(t, s, "other-app", "other", "Other")
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	running, release := make(chan context.Context, 1), make(chan struct{})
	s.desktopAppRunner = func(ctx context.Context, _ desktopAppTarget, _ string) error {
		running <- ctx
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-release:
			return nil
		}
	}
	cancelOn := func(app, id string) int {
		return request(s, "POST", "/api/desktop-apps/"+app+"/cancel", s.origin, `{"id":"`+id+`"}`, true).Code
	}
	begin := func(action string) (Job, context.Context) {
		t.Helper()
		w := request(s, "POST", "/api/desktop-apps/codex-app/codex/"+action, s.origin, "{}", true)
		var job Job
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &job) != nil {
			t.Fatalf("%s: %d %s", action, w.Code, w.Body)
		}
		select {
		case ctx := <-running:
			return job, ctx
		case <-time.After(5 * time.Second):
			t.Fatalf("%s did not run", action)
			return job, nil
		}
	}
	if code := cancelOn("codex-app/codex", ""); code != 409 {
		t.Fatalf("cancel with nothing running: %d", code)
	}
	for _, action := range []string{"update", "repair"} {
		job, ctx := begin(action)
		if code := cancelOn("codex-app/codex", job.ID); code != 409 || ctx.Err() != nil {
			t.Fatalf("cancel during %s: %d, %v", action, code, ctx.Err())
		}
		release <- struct{}{}
		awaitJobIdle(t, &s.jobs)
	}
	job, ctx := begin("install")
	for _, wrong := range [][2]string{{"codex-app/codex", "another-job"}, {"other-app/other", job.ID}} {
		if code := cancelOn(wrong[0], wrong[1]); code != 409 || ctx.Err() != nil {
			t.Fatalf("cancel by %v: %d, %v", wrong, code, ctx.Err())
		}
	}
	if w := request(s, "POST", "/api/claude-desktop/cancel", s.origin, `{"id":"`+job.ID+`"}`, true); w.Code != 409 || ctx.Err() != nil {
		t.Fatalf("Claude Desktop's cancel on it: %d, %v", w.Code, ctx.Err())
	}
	if code := cancelOn("codex-app/codex", job.ID); code != 200 {
		t.Fatalf("cancel its install: %d", code)
	}
	ended := awaitJobIdle(t, &s.jobs)
	if !errors.Is(ctx.Err(), context.Canceled) || ended.ID != job.ID || !ended.Canceled || ended.Error != "" || ended.Failure != nil {
		t.Fatalf("canceled install: %v, %+v", ctx.Err(), ended)
	}
}

func TestDesktopAppSessionUsesHiDPIAndForkTimeouts(t *testing.T) {
	for _, want := range []string{
		`display_scale=2`,
		`printf '%s\n' "$display_scale" > "$XDG_RUNTIME_DIR/base-display-scale"`,
		`/usr/local/libexec/display-governor`,
		`printf '%s\n' "$!" > "$XDG_RUNTIME_DIR/xsettings.pid"`,
		`theme-variant`,
		`_NET_WM_STATE_MAXIMIZED_HORZ`,
		// The default Desktop's start limit (cage.ClaudeDesktopStartTimeout).
		`TimeoutStartSec=180`,
		`echo desktop-stop-stuck`,
		`desktop-app-not-installed`,
		// Only the session itself reports the unit ready, once the window is
		// up: the session bus would otherwise report it as it starts, before
		// the display and its density manager exist.
		`ready=$NOTIFY_SOCKET; unset NOTIFY_SOCKET; exec /usr/bin/dbus-run-session`,
		`notify=$ready_socket`,
	} {
		if !strings.Contains(linuxAppDesktop, want) {
			t.Fatalf("linux-app-desktop.sh lacks %q", want)
		}
	}
	if cage.ClaudeDesktopStartTimeout != 180*time.Second {
		t.Fatal("the application session's TimeoutStartSec no longer matches Claude Desktop's")
	}
}

// Codex alone keeps its windows in its own full screen: its session gets the
// mode, presses F11 only while the active main window is not in full screen,
// and passes the mode on to the session.
func TestDesktopAppFullscreenIsReviewedOnly(t *testing.T) {
	for _, kept := range []desktopAppTarget{
		{plugin: "codex-app", app: hostbridge.DesktopApp{ID: "codex"}},
		{plugin: "antigravity-app", app: hostbridge.DesktopApp{ID: "antigravity"}},
	} {
		if !kept.fullscreen() {
			t.Fatalf("%s is not kept in full screen", kept.key())
		}
	}
	for _, other := range []desktopAppTarget{
		{plugin: "codex-app", app: hostbridge.DesktopApp{ID: "other"}},
		{plugin: "p", app: hostbridge.DesktopApp{ID: "codex"}},
	} {
		if other.fullscreen() {
			t.Fatalf("%s is kept in full screen", other.key())
		}
	}
	for _, want := range []string{
		`[[ $mode == window || $mode == fullscreen ]]`,
		`if [[ $mode == fullscreen ]]; then`,
		`if a_full in state:`,
		`if root.query_pointer().mask & held:`,
		`"$base" "$record" "$mode" "$flags"`,
	} {
		if !strings.Contains(linuxAppDesktop, want) {
			t.Fatalf("linux-app-desktop.sh lacks %q", want)
		}
	}
}

func TestDesktopAppFailuresFollowTheFormat(t *testing.T) {
	cause := errors.New("exit status 1")
	err := desktopAppInstallFailure("Codex", "install", cause, "desktop-app-key-mismatch\n")
	f, ok := usererror.AsFailure(err)
	if !ok || f.Lead != "安装 Codex 失败" || f.Reason != "原因是厂商签名密钥与插件声明的指纹不一致" || f.Next != "在插件市场更新这个插件后重试" ||
		!slices.Contains(f.Tools, usererror.ToolInstallApp) || slices.Contains(f.Tools, usererror.ToolStart) {
		t.Fatalf("key mismatch: %+v", f)
	}
	err = desktopAppInstallFailure("Codex", "update", cause, "APT_FAILED exit=100 command=apt-get install -y chatgpt\nE: Could not resolve 'persistent.oaistatic.com'\n")
	if f, ok := usererror.AsFailure(err); !ok || f.Lead != "更新 Codex 失败" || slices.Contains(f.Tools, usererror.ToolStart) {
		t.Fatalf("apt: %+v", f)
	}
	err = desktopAppInstallFailure("Codex", "install", cause, "something odd\n")
	if f, ok := usererror.AsFailure(err); !ok || f.Lead != "安装 Codex 失败" || !f.Unknown || !strings.Contains(f.Reason, "下载并安装 Codex") {
		t.Fatalf("unrecognized: %+v", f)
	}
	if err := desktopAppInstallFailure("Codex", "install", context.Canceled, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
	if f := desktopAppSessionFailure("Codex", "start", cause, "desktop-app-not-installed\n"); f.Level != usererror.LevelInfo || !slices.Equal(f.Tools, []string{usererror.ToolInstallApp}) {
		t.Fatalf("not installed: %+v", f)
	}
	if f := desktopAppSessionFailure("Codex", "stop", cause, "desktop-stop-stuck\n"); f.Lead != "关闭 Codex 失败" || !slices.Contains(f.Tools, usererror.ToolRestart) {
		t.Fatalf("stop stuck: %+v", f)
	}
}

func TestDesktopInstallHostsRequireReviewedPluginContents(t *testing.T) {
	dir := t.TempDir()
	manifestJSON := `{"name":"antigravity-app","version":"0.1.1","description":"fixture","engines":{"cage":">=0.2.1"},"kind":"guest","permissions":[],"contributes":{"desktopApps":[{"id":"antigravity","title":"App","source":{"type":"archive","resolve":["resolve.py"],"hosts":["dl.example.org"]},"command":["app"]}]}}`
	program := "print('reviewed resolver')\n"
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifestJSON), 0600); err != nil {
		t.Fatal(err)
	}
	resolver := filepath.Join(dir, "resolve.py")
	if err := os.WriteFile(resolver, []byte(program), 0600); err != nil {
		t.Fatal(err)
	}
	manifest, err := hostbridge.LoadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	target := desktopAppTarget{plugin: manifest.Name, dir: dir, app: manifest.Contributes.DesktopApps[0], id: desktopAppInstance(manifest.Name, "antigravity")}
	review := reviewedDesktopApps[target.plugin]
	if plan, err := prepareDesktopAppInstall(target, review); err != nil || len(plan.httpsHosts) != 0 || plan.unreviewedPlugin != target.plugin {
		t.Fatalf("unreviewed plugin with the reviewed name received %+v (%v)", plan, err)
	}
	digest, err := hostbridge.PluginDigest(dir, target.plugin)
	if err != nil {
		t.Fatal(err)
	}
	review.digests = []string{digest}
	// An earlier lookup may have seen a different manifest. The installer
	// uses the same snapshot as the grant, arguments and resolver included.
	target.app.Command = []string{"stale-command"}
	target.app.Source.Resolve = []string{"stale.py"}
	plan, err := prepareDesktopAppInstall(target, review)
	if err != nil || !slices.Equal(plan.httpsHosts, review.httpsHosts) || plan.unreviewedPlugin != "" || plan.allowedAPTAppID != "" ||
		strings.Contains(plan.variables, "stale-command") || !strings.Contains(plan.variables, base64.StdEncoding.EncodeToString([]byte(program))) {
		t.Fatalf("reviewed snapshot did not supply the variables and hosts: %+v (%v)", plan, err)
	}
	target.app = manifest.Contributes.DesktopApps[0]
	if err := os.WriteFile(resolver, []byte("print('edited')\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if plan, err := prepareDesktopAppInstall(target, review); err != nil || len(plan.httpsHosts) != 0 || plan.unreviewedPlugin != target.plugin {
		t.Fatalf("edited resolver received %+v (%v)", plan, err)
	}
}

func TestDesktopInstallPlanAllowsOwnAPTSource(t *testing.T) {
	dir := t.TempDir()
	manifestJSON := `{"name":"codex-app","version":"0.1.1","description":"fixture","engines":{"cage":">=0.2.1"},"kind":"guest","permissions":[],"contributes":{"desktopApps":[{"id":"codex","title":"Codex","source":{"type":"apt","repository":"https://persistent.oaistatic.com/codex-app-prod/linux/deb","suite":"stable","components":["main"],"key":"https://persistent.oaistatic.com/codex-app-prod/linux/repository-signing-key.gpg","fingerprint":"3BFA0E4AE8B8CC16A2D9BA684A3B4A566C4660E4","package":"chatgpt"},"command":["/usr/bin/chatgpt"]}]}}`
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifestJSON), 0600); err != nil {
		t.Fatal(err)
	}
	manifest, err := hostbridge.LoadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	target := desktopAppTarget{plugin: manifest.Name, dir: dir, app: manifest.Contributes.DesktopApps[0], id: desktopAppInstance(manifest.Name, "codex")}
	digest, err := hostbridge.PluginDigest(dir, target.plugin)
	if err != nil {
		t.Fatal(err)
	}
	review := reviewedDesktopApps[target.plugin]
	review.digests = []string{digest}
	plan, err := prepareDesktopAppInstall(target, review)
	if err != nil || plan.allowedAPTAppID != target.id || !slices.Equal(plan.httpsHosts, review.httpsHosts) || plan.unreviewedPlugin != "" {
		t.Fatalf("unexpected APT install plan: %+v (%v)", plan, err)
	}
}

func TestDesktopMaintenanceProxyReportsBlockedDestinations(t *testing.T) {
	var rejected []string
	p := maintenanceProxy{
		token: "fixture",
		ctx:   context.Background(),
		onReject: func(destination string) {
			rejected = append(rejected, destination)
		},
	}
	for _, target := range []string{"persistent.oaistatic.com:443", "persistent.oaistatic.com:443", "storage.googleapis.com:443"} {
		req := httptest.NewRequest(http.MethodConnect, target, nil)
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("install:fixture")))
		w := httptest.NewRecorder()
		p.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s: expected 403, got %d", target, w.Code)
		}
	}
	want := []string{"persistent.oaistatic.com:443", "storage.googleapis.com:443"}
	if !slices.Equal(rejected, want) || !slices.Equal(p.blockedDestinations(), want) {
		t.Fatalf("rejected=%v blocked=%v want=%v", rejected, p.blockedDestinations(), want)
	}
	cause := errors.New("exit status 22")
	f := maintenanceProxyFailure(cause, p.blockedDestinations(), "codex-app", "curl: (22) The requested URL returned error: 403")
	if f == nil || !strings.Contains(f.Reason, "与已审核的版本不一致") || !strings.Contains(f.Reason, "persistent.oaistatic.com:443") {
		t.Fatalf("unexpected unreviewed failure: %+v", f)
	}
	f = maintenanceProxyFailure(cause, p.blockedDestinations(), "", "Tunnel connection failed: 403 Forbidden")
	if f == nil || !strings.Contains(f.Reason, "安装代理没有放行") || f.Next != "更新 Cage lite 后重试" {
		t.Fatalf("unexpected policy failure: %+v", f)
	}
	if f := maintenanceProxyFailure(cause, p.blockedDestinations(), "codex-app", "No space left on device"); f != nil {
		t.Fatalf("an unrelated failure was read as a refused download: %+v", f)
	}
}

func TestDesktopMaintenanceProxyChecksOriginPerRequest(t *testing.T) {
	const codex = "persistent.oaistatic.com"
	const metadata = "antigravity-hub-auto-updater-974169037036.us-central1.run.app"
	const archive = "storage.googleapis.com"
	for _, tc := range []struct {
		plugin, method, address string
		allow                   bool
	}{
		{"codex-app", "CONNECT", codex + ":443", true},
		{"antigravity-app", "CONNECT", metadata + ":443", true},
		{"antigravity-app", "CONNECT", archive + ":443", true},
		{"adspower-app", "CONNECT", "api.adspower.com:443", true},
		{"adspower-app", "CONNECT", "version-v2.adspower.net:443", true},
		{"adspower-app", "CONNECT", "app-global.adspower.net:443", false},
		{"adspower-app", "CONNECT", "api.adspower.com:80", false},
		{"", "CONNECT", "version-v2.adspower.net:443", false},
		{"", "CONNECT", codex + ":443", false},
		{"", "CONNECT", metadata + ":443", false},
		{"codex-app", "CONNECT", archive + ":443", false},
		{"antigravity-app", "CONNECT", codex + ":443", false},
		{"codex-app", "GET", "http://" + codex, false},
		{"antigravity-app", "CONNECT", metadata + ":80", false},
		{"antigravity-app", "CONNECT", archive + ".example.org:443", false},
	} {
		t.Run(tc.plugin+" "+tc.address, func(t *testing.T) {
			dialed := false
			p := maintenanceProxy{token: "fixture", ctx: context.Background(), installHTTPSHosts: reviewedDesktopApps[tc.plugin].httpsHosts, dial: func(_ context.Context, _, address string) (net.Conn, error) {
				dialed = true
				if address != tc.address {
					t.Errorf("unexpected address %s", address)
				}
				return nil, errors.New("offline fixture")
			}}
			req := httptest.NewRequest(tc.method, tc.address, nil)
			req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("install:fixture")))
			w := httptest.NewRecorder()
			p.ServeHTTP(w, req)
			if dialed != tc.allow || (!dialed && w.Code != http.StatusForbidden) {
				t.Fatalf("dialed %v, response %d", dialed, w.Code)
			}
		})
	}
}

// The maintenance script reads only the package sources it may reach: other
// applications' sources stay out of an install that is not theirs.
func TestMaintenanceScriptScopesAPTSources(t *testing.T) {
	plain := maintenanceScript("true", "token", false)
	if !strings.Contains(plain, "cage_refresh_apt_sources") || !strings.Contains(plain, "cage_apt_allowed_app_id=''") {
		t.Fatal("the source filter is missing")
	}
	id := desktopAppInstance("codex-app", "codex")
	scoped := maintenanceScriptWithAPTScope("true", "token", false, id)
	if !strings.Contains(scoped, "cage_apt_allowed_app_id="+id) {
		t.Fatal("the application's own source is not allowed")
	}
	if got := maintenanceScriptWithAPTScope("true", "token", false, "../x"); strings.Contains(got, "../x") {
		t.Fatal("an invalid application id reached the script")
	}
}

// The real market plugins' manifests parse (contributes.desktopApps).
func TestMarketDesktopAppManifestsParse(t *testing.T) {
	for _, manifest := range []string{
		`{"name":"codex-app","displayName":"Codex","version":"0.1.1","description":"x","engines":{"cage":">=0.2.1"},"kind":"guest","permissions":[],"contributes":{"desktopApps":[{"id":"codex","title":"Codex","source":{"type":"apt","repository":"https://persistent.oaistatic.com/codex-app-prod/linux/deb","suite":"stable","components":["main"],"key":"https://persistent.oaistatic.com/codex-app-prod/linux/repository-signing-key.gpg","fingerprint":"3BFA0E4AE8B8CC16A2D9BA684A3B4A566C4660E4","package":"chatgpt"},"command":["/usr/bin/chatgpt"],"schemes":["codex"],"packages":["git"]}]}}`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, hostbridge.ManifestFile), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := hostbridge.LoadManifest(dir); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDesktopAppSessionAllowedDuringJob(t *testing.T) {
	cases := []struct {
		name   string
		job    Job
		target string
		want   bool
	}{
		{"idle", Job{}, "antigravity-app/antigravity", true},
		{"ended job", Job{Kind: "stop"}, "antigravity-app/antigravity", true},
		{"other app install", Job{Running: true, Kind: "desktop-app-install", Target: "codex-app/codex"}, "antigravity-app/antigravity", true},
		{"other app update", Job{Running: true, Kind: "desktop-app-update", Target: "codex-app/codex"}, "antigravity-app/antigravity", true},
		{"other app remove", Job{Running: true, Kind: "desktop-app-remove", Target: "codex-app/codex"}, "antigravity-app/antigravity", true},
		{"same app install", Job{Running: true, Kind: "desktop-app-install", Target: "antigravity-app/antigravity"}, "antigravity-app/antigravity", false},
		{"untargeted app install", Job{Running: true, Kind: "desktop-app-install"}, "antigravity-app/antigravity", false},
		{"claude desktop install", Job{Running: true, Kind: "claude-desktop-install"}, "antigravity-app/antigravity", true},
		{"desktop instance start", Job{Running: true, Kind: "desktop-instance-start"}, "antigravity-app/antigravity", true},
		{"proxy", Job{Running: true, Kind: "proxy"}, "antigravity-app/antigravity", true},
		{"environment stop", Job{Running: true, Kind: "stop"}, "antigravity-app/antigravity", false},
		{"restart", Job{Running: true, Kind: "restart"}, "antigravity-app/antigravity", false},
		{"settings", Job{Running: true, Kind: "settings"}, "antigravity-app/antigravity", false},
		{"unknown job", Job{Running: true, Kind: "future-vm-job"}, "antigravity-app/antigravity", false},
	}
	for _, tc := range cases {
		if got := desktopAppSessionAllowedDuringJob(tc.job, tc.target); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func waitDesktopAppOp(t *testing.T, s *Server, id string, done func(desktopAppOpStatus) bool) desktopAppOpStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		op := s.desktopAppOps.snapshot(id)
		if done(op) {
			return op
		}
		if time.Now().After(deadline) {
			t.Fatalf("operation state %+v", op)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Opening and closing an application run beside another application's job,
// one at a time per application, and their failure stays with the
// application for its page.
func TestDesktopAppOpenAndCloseRunBesideJobs(t *testing.T) {
	s := testServer(t)
	installTestDesktopAppPlugin(t, s, "codex-app", "codex", "Codex")
	installTestDesktopAppPlugin(t, s, "antigravity-app", "antigravity", "Antigravity")
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	s.setJobForTest(Job{ID: "codex-install-1", Kind: "desktop-app-install", Target: "codex-app/codex", Running: true, Message: "正在下载并安装 Codex…"})
	started := make(chan string, 2)
	release := make(chan struct{})
	s.desktopAppOpRunner = func(ctx context.Context, target desktopAppTarget, action string) error {
		started <- target.key() + " " + action
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	const path = "/api/desktop-apps/antigravity-app/antigravity/"
	w := request(s, "POST", path+"start", s.origin, "{}", true)
	if w.Code != http.StatusOK {
		t.Fatalf("start beside another application's install: %d %s", w.Code, w.Body.String())
	}
	var first desktopAppOpReply
	if err := json.Unmarshal(w.Body.Bytes(), &first); err != nil || !first.Local || !first.Running || first.Kind != "desktop-app-start" || first.Target != "antigravity-app/antigravity" {
		t.Fatalf("start reply %+v (%v)", first, err)
	}
	select {
	case got := <-started:
		if got != "antigravity-app/antigravity start" {
			t.Fatalf("ran %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the opening did not run")
	}
	if job := s.jobs.snapshot(); job.ID != "codex-install-1" || !job.Running {
		t.Fatalf("the opening touched the job queue: %+v", job)
	}
	again := request(s, "POST", path+"start", s.origin, "{}", true)
	var second desktopAppOpReply
	if again.Code != http.StatusOK || json.Unmarshal(again.Body.Bytes(), &second) != nil || second.ID != first.ID {
		t.Fatalf("a second 打开 did not join the first: %d %s", again.Code, again.Body.String())
	}
	if w := request(s, "POST", path+"stop", s.origin, "{}", true); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Antigravity 正在打开") {
		t.Fatalf("stop while opening: %d %s", w.Code, w.Body.String())
	}
	if w := request(s, "POST", "/api/desktop-apps/codex-app/codex/start", s.origin, "{}", true); w.Code != http.StatusConflict {
		t.Fatalf("start of the application being installed: %d %s", w.Code, w.Body.String())
	}
	if w := request(s, "POST", path+"install", s.origin, "{}", true); w.Code != http.StatusConflict {
		t.Fatalf("a second install beside the first: %d %s", w.Code, w.Body.String())
	}
	id := desktopAppInstance("antigravity-app", "antigravity")
	if op := s.desktopAppOps.snapshot(id); !op.busy || op.action != "start" || op.message != "正在打开 Antigravity…" || op.failure != nil {
		t.Fatalf("busy state %+v", op)
	}
	// The sidebar's read names the opening, then what became of it.
	target, _ := s.desktopAppTarget("antigravity-app", "antigravity")
	opening := func() desktopAppOpening {
		return s.desktopAppOpenings([]desktopAppTarget{target})["antigravity-app/antigravity"]
	}
	if got := opening(); got.State != "opening" || got.Op != first.ID {
		t.Fatalf("opening %+v", got)
	}
	close(release)
	waitDesktopAppOp(t, s, id, func(op desktopAppOpStatus) bool { return !op.busy })
	if got := opening(); got.State != "" {
		t.Fatalf("opened %+v", got)
	}

	s.desktopAppOpRunner = func(context.Context, desktopAppTarget, string) error {
		return errors.New("ssh: exit status 255")
	}
	if w := request(s, "POST", path+"stop", s.origin, "{}", true); w.Code != http.StatusOK {
		t.Fatalf("stop beside another application's install: %d %s", w.Code, w.Body.String())
	}
	op := waitDesktopAppOp(t, s, id, func(op desktopAppOpStatus) bool { return !op.busy && op.failure != nil })
	if op.failure.Lead != "关闭 Antigravity 失败" || op.failure.Next != "重启环境" || !slices.Contains(op.failure.Tools, usererror.ToolRestart) || slices.Contains(op.failure.Tools, usererror.ToolLog) {
		t.Fatalf("stop failure %+v", op.failure)
	}
	if got := opening(); got.State != "" {
		t.Fatalf("a failed closing is no opening: %+v", got)
	}
	if w := request(s, "POST", path+"start", s.origin, "{}", true); w.Code != http.StatusOK {
		t.Fatalf("start: %d %s", w.Code, w.Body.String())
	}
	failed := waitDesktopAppOp(t, s, id, func(op desktopAppOpStatus) bool { return !op.busy && op.failure != nil })
	if got := opening(); got.State != "failed" || got.Op != failed.id {
		t.Fatalf("a failed opening: %+v", got)
	}

	s.setJobForTest(Job{ID: "stop-1", Kind: "stop", Running: true})
	if w := request(s, "POST", path+"start", s.origin, "{}", true); w.Code != http.StatusConflict {
		t.Fatalf("start while the environment stops: %d %s", w.Code, w.Body.String())
	}

	// The environment stopping ends an opening without a failure.
	s.setJobForTest(Job{})
	canceled := make(chan struct{})
	s.desktopAppOpRunner = func(ctx context.Context, _ desktopAppTarget, _ string) error {
		<-ctx.Done()
		close(canceled)
		return ctx.Err()
	}
	if w := request(s, "POST", path+"start", s.origin, "{}", true); w.Code != http.StatusOK {
		t.Fatalf("start: %d %s", w.Code, w.Body.String())
	}
	waitDesktopAppOp(t, s, id, func(op desktopAppOpStatus) bool { return op.busy })
	s.desktopAppOps.cancelAll()
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("cancelAll did not end the opening")
	}
	if op := waitDesktopAppOp(t, s, id, func(op desktopAppOpStatus) bool { return !op.busy }); op.failure != nil {
		t.Fatalf("a canceled opening left a failure: %+v", op.failure)
	}
}

// A job on the application ends its opening first.
func TestDesktopAppJobEndsTheOpeningFirst(t *testing.T) {
	s := testServer(t)
	installTestDesktopAppPlugin(t, s, "codex-app", "codex", "Codex")
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	opened := make(chan struct{})
	s.desktopAppOpRunner = func(ctx context.Context, _ desktopAppTarget, action string) error {
		if action == "abort" {
			// The canceled opening's unit stopped (abortDesktopAppOpening).
			return nil
		}
		close(opened)
		<-ctx.Done()
		return ctx.Err()
	}
	if w := request(s, "POST", "/api/desktop-apps/codex-app/codex/start", s.origin, "{}", true); w.Code != http.StatusOK {
		t.Fatalf("start: %d %s", w.Code, w.Body.String())
	}
	<-opened
	id := desktopAppInstance("codex-app", "codex")
	ran := make(chan bool, 1)
	s.desktopAppRunner = func(context.Context, desktopAppTarget, string) error {
		ran <- s.desktopAppOps.snapshot(id).busy
		return nil
	}
	if w := request(s, "POST", "/api/desktop-apps/codex-app/codex/update", s.origin, "{}", true); w.Code != http.StatusOK {
		t.Fatalf("update during the opening: %d %s", w.Code, w.Body.String())
	}
	select {
	case busy := <-ran:
		if busy {
			t.Fatal("the update ran while the opening was in flight")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the update did not run")
	}
}

// A plugin desktop application's install or update downloads for minutes:
// the environment's network stays open meanwhile, as for Claude Desktop.
func TestDesktopAppInstallKeepsTheNetworkLease(t *testing.T) {
	for _, kind := range []string{"desktop-app-install", "desktop-app-update", "claude-desktop-install", "claude-desktop-update", "environment-tools"} {
		if !installRenewsLease(kind) {
			t.Errorf("%s does not renew the lease", kind)
		}
	}
	for _, kind := range []string{"desktop-app-remove", "start", "stop", "settings", "environment-update", ""} {
		if installRenewsLease(kind) {
			t.Errorf("%s renews the lease", kind)
		}
	}
	s := &Server{}
	s.jobs.state = Job{Running: true, Kind: "desktop-app-install", Target: "codex-app/codex"}
	if s.networkMonitorBlockedLocked() {
		t.Fatal("the monitor is blocked during a desktop application's install")
	}
	s.jobs.state = Job{Running: true, Kind: "desktop-app-remove", Target: "codex-app/codex"}
	if !s.networkMonitorBlockedLocked() {
		t.Fatal("the monitor runs during a desktop application's removal")
	}
}

// Only a reviewed application gets flag overrides, Antigravity's turning its
// page's window buttons off; the session takes them as validated base64 JSON
// and writes them before the application starts.
func TestDesktopAppFlagsArgument(t *testing.T) {
	antigravity := desktopAppTarget{plugin: "antigravity-app", app: hostbridge.DesktopApp{ID: "antigravity"}}
	arg, err := antigravity.flagsArgument()
	if err != nil {
		t.Fatal(err)
	}
	data, err := base64.StdEncoding.DecodeString(arg)
	if err != nil {
		t.Fatalf("not base64: %q", arg)
	}
	var flags desktopAppFlags
	if err := json.Unmarshal(data, &flags); err != nil || flags.File != ".config/Antigravity/app_storage.json" ||
		flags.Key != "jetski.developer.customFlagOverrides" || flags.Flags["enable-custom-window-controls"] {
		t.Fatalf("flags %s", data)
	}
	if v, ok := flags.Flags["enable-custom-window-controls"]; !ok || v {
		t.Fatalf("window buttons flag not off: %s", data)
	}
	// The editor offer of 2.42.0 never opens: the application reads the
	// string "true" under this key as already shown.
	if !slices.Contains(flags.Marks, "ide-install-wizard-shown") {
		t.Fatalf("editor offer not marked shown: %s", data)
	}
	for _, other := range []desktopAppTarget{
		{plugin: "codex-app", app: hostbridge.DesktopApp{ID: "codex"}},
		{plugin: "antigravity-app", app: hostbridge.DesktopApp{ID: "other"}},
		{plugin: "p", app: hostbridge.DesktopApp{ID: "antigravity"}},
	} {
		if arg, _ := other.flagsArgument(); arg != "-" {
			t.Fatalf("%s has flags %q", other.key(), arg)
		}
	}
	for _, want := range []string{
		`flags=${4:--}`,
		`[[ $flags == - || $flags =~ ^[A-Za-z0-9+/]+={0,2}$ ]]`,
		`if relative.is_absolute() or ".." in relative.parts or not relative.parts:`,
		`os.replace(temporary, path)`,
	} {
		if !strings.Contains(linuxAppDesktop, want) {
			t.Fatalf("linux-app-desktop.sh lacks %q", want)
		}
	}
	if strings.Index(linuxAppDesktop, "<<'PYFLAGS'") > strings.Index(linuxAppDesktop, `"${command[@]}" >/dev/null 2>&1 &`) {
		t.Fatal("flags are written after the application starts")
	}
}

// An application's data is its sets of paths under the home: the session's
// own folders for every application, a reviewed one's own besides; none
// leaves the home.
func TestDesktopAppDataPaths(t *testing.T) {
	codex := desktopAppTarget{plugin: "codex-app", app: hostbridge.DesktopApp{ID: "codex"}, id: "0123456789abcdef01234567"}
	data, records := codex.dataPaths()
	for _, want := range []string{".config/Codex", ".cache/codex-runtimes", ".cache/desktop-apps/0123456789abcdef01234567"} {
		if !slices.Contains(data, want) {
			t.Fatalf("Codex data lacks %s: %v", want, data)
		}
	}
	if !slices.Contains(records, ".codex") || !slices.Contains(records, ".local/share/desktop-apps/0123456789abcdef01234567/keyring") || slices.Contains(data, ".codex") {
		t.Fatalf("Codex records %v, data %v", records, data)
	}
	other := desktopAppTarget{plugin: "p", app: hostbridge.DesktopApp{ID: "codex"}, id: "0123456789abcdef01234567"}
	if data, records := other.dataPaths(); len(data) != 2 || len(records) != 1 {
		t.Fatalf("an unreviewed application names more than its session's folders: %v %v", data, records)
	}
	for _, review := range reviewedDesktopApps {
		for _, path := range append(append([]string{}, review.data...), review.records...) {
			if !desktopAppDataPathValid(path) {
				t.Fatalf("reviewed path %q is not under the home", path)
			}
		}
	}
	for _, bad := range []string{"", "/etc", "../x", "a/../b", "a//b", ".", "a/.", "x'y", "x\ny", "$HOME", "a`b`"} {
		if desktopAppDataPathValid(bad) {
			t.Fatalf("%q accepted", bad)
		}
	}
	reading, err := desktopAppDataScript(codex.dataTarget(), false, false)
	if err != nil || strings.Contains(reading, "rm -rf") {
		t.Fatalf("reading removes: %v\n%s", err, reading)
	}
	clearing, err := desktopAppDataScript(codex.dataTarget(), true, false)
	if err != nil || !strings.Contains(clearing, `rm -rf -- "${data[@]}"`) || strings.Contains(clearing, `"${records[@]}"`+"\n") && strings.Contains(clearing, `rm -rf -- "${records[@]}"`) {
		t.Fatalf("clearing the data alone:\n%s", clearing)
	}
	if !strings.Contains(clearing, "desktop-app-running") {
		t.Fatal("clearing does not refuse a running application")
	}
	if got, ok := parseDesktopAppData([]byte("12\n34\n")); !ok || got.DataBytes != 12 || got.RecordsBytes != 34 {
		t.Fatalf("parse: %+v %v", got, ok)
	}
	if _, ok := parseDesktopAppData([]byte("x\n")); ok {
		t.Fatal("parsed a broken reply")
	}
}

// 清除数据 names what it clears; 卸载 takes the same choice, and nothing
// else.
func TestDesktopAppClearHTTP(t *testing.T) {
	s := testServer(t)
	installTestDesktopAppPlugin(t, s, "workshop", "repo-app", "Repo App")
	base := "/api/desktop-apps/workshop/repo-app/"
	if w := request(s, "POST", base+"clear", s.origin, `{}`, true); w.Code != http.StatusBadRequest {
		t.Fatalf("clear without a choice: %d", w.Code)
	}
	if w := request(s, "POST", base+"clear", s.origin, `{"data":true,"path":"/etc"}`, true); w.Code != http.StatusBadRequest {
		t.Fatalf("clear with a path: %d", w.Code)
	}
	for _, action := range []string{"clear", "remove"} {
		if w := request(s, "POST", base+action, s.origin, `{"data":true}`, true); w.Code != http.StatusConflict {
			t.Fatalf("%s with the environment down: %d %s", action, w.Code, w.Body.String())
		}
	}
	if w := request(s, "GET", base+"data", s.origin, "", true); w.Code != http.StatusConflict {
		t.Fatalf("data with the environment down: %d", w.Code)
	}
}

// 导出 packs the chosen sets, paths kept relative to the home, and is
// registered as a download that is streamed once.
func TestDesktopAppExport(t *testing.T) {
	codex := desktopAppTarget{plugin: "codex-app", app: hostbridge.DesktopApp{ID: "codex", Title: "Codex"}, id: "0123456789abcdef01234567"}
	script, err := desktopAppExportScript(codex.dataTarget(), false, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{" .codex;", "desktop-app-running", "desktop-app-empty", "tar --create --gzip --file=-"} {
		if !strings.Contains(script, want) {
			t.Fatalf("records export lacks %s:\n%s", want, script)
		}
	}
	if strings.Contains(script, ".config/Codex") || strings.Contains(script, "rm ") {
		t.Fatalf("records export takes data or removes:\n%s", script)
	}
	day := time.Date(2026, 12, 15, 9, 0, 0, 0, time.Local)
	for _, c := range []struct {
		title         string
		data, records bool
		want          string
	}{
		{"Codex", true, false, "Codex-数据-20261215.tar.gz"},
		{"Codex", true, true, "Codex-数据与会话记录-20261215.tar.gz"},
		{"A/B:C", false, true, "A_B_C-会话记录-20261215.tar.gz"},
	} {
		if got := desktopAppExportName(c.title, c.data, c.records, day); got != c.want {
			t.Fatalf("name %q, want %q", got, c.want)
		}
	}
	var exports desktopAppExports
	id := exports.add(desktopAppExport{target: codex.dataTarget(), data: true, name: "x.tar.gz"})
	if !browserFileID.MatchString(id) {
		t.Fatalf("export id %q is not a download id", id)
	}
	if _, ok := exports.get(id, false); !ok {
		t.Fatal("export not found")
	}
	if _, ok := exports.get(id, true); !ok {
		t.Fatal("export not taken")
	}
	if _, ok := exports.get(id, false); ok {
		t.Fatal("export streamed twice")
	}
	s := testServer(t)
	installTestDesktopAppPlugin(t, s, "workshop", "repo-app", "Repo App")
	if w := request(s, "POST", "/api/desktop-apps/workshop/repo-app/export", s.origin, `{}`, true); w.Code != http.StatusBadRequest {
		t.Fatalf("export without a choice: %d", w.Code)
	}
	if w := request(s, "POST", "/api/desktop-apps/workshop/repo-app/export", s.origin, `{"data":true}`, true); w.Code != http.StatusConflict {
		t.Fatalf("export with the environment down: %d", w.Code)
	}
}

// The session's flag writer keeps what the application stored, sets
// Antigravity's overrides beside its own and marks the editor offer shown.
func TestDesktopAppFlagsWriterMarksTheEditorOfferShown(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}
	start := strings.Index(linuxAppDesktop, "<<'PYFLAGS'")
	end := strings.Index(linuxAppDesktop, "\nPYFLAGS\n")
	if start < 0 || end < start {
		t.Fatal("flag writer not found")
	}
	writer := filepath.Join(t.TempDir(), "flags.py")
	if err := os.WriteFile(writer, []byte(linuxAppDesktop[strings.Index(linuxAppDesktop[start:], "\n")+start+1:end+1]), 0o600); err != nil {
		t.Fatal(err)
	}
	arg, err := desktopAppTarget{plugin: "antigravity-app", app: hostbridge.DesktopApp{ID: "antigravity"}}.flagsArgument()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	storage := filepath.Join(home, ".config", "Antigravity", "app_storage.json")
	if err := os.MkdirAll(filepath.Dir(storage), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(storage, []byte(`{"projectsGroupBy":"status","jetski.developer.customFlagOverrides":"{\"other\":true}"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(python, "-I", writer, arg)
	cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	data, err := os.ReadFile(storage)
	if err != nil {
		t.Fatal(err)
	}
	var stored map[string]string
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatalf("%v %s", err, data)
	}
	if stored["ide-install-wizard-shown"] != "true" || stored["jetski.developer.customFlagOverrides.migrated"] != "true" || stored["projectsGroupBy"] != "status" ||
		stored["jetski.developer.customFlagOverrides"] != `{"other":true,"enable-custom-window-controls":false}` {
		t.Fatalf("stored %s", data)
	}
}
