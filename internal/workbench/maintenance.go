package workbench

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"al.essio.dev/pkg/shellescape"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/containerenv"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// Only distribution/tool origins are reachable through this temporary channel.
// Guest business traffic continues through EgressGate without any grant here.
var maintenanceOrigins = map[string]bool{
	"deb.debian.org": true, "security.debian.org": true,
	"github.com": true, "objects.githubusercontent.com": true, "release-assets.githubusercontent.com": true,
	"registry.npmjs.org": true, "downloads.claude.ai": true, "deb.nodesource.com": true,
}

type maintenanceProxy struct {
	token string
	// installHTTPSHosts are opened, on 443 only, for this one operation: the
	// download hosts of a reviewed plugin desktop application.
	installHTTPSHosts []string
	ctx               context.Context
	dial              func(context.Context, string, string) (net.Conn, error)
	transport         *http.Transport
	// received hears of everything a download source sent.
	received func()
	// onReject hears of each refused destination once.
	onReject    func(destination string)
	mu          sync.Mutex
	connections map[net.Conn]bool
	blocked     []string
	closed      bool
}

// maintenanceOptions widen one maintenance operation: the hosts a reviewed
// desktop application downloads from, the application whose own APT source
// stays in use, and the plugin whose files did not match its review.
type maintenanceOptions struct {
	installHTTPSHosts []string
	allowedAPTAppID   string
	unreviewedPlugin  string
	// desktopApp: a plugin desktop application's install or update; a host
	// the proxy refused becomes its failure's reason.
	desktopApp bool
	// check: an update check, in a guest unit and on a port of its own and
	// without the APT preparation, beside any other operation.
	check bool
	// watched: the operation has no limit on its length, so it ends once it
	// has shown no progress for maintenanceStallTicks (maintenance_stall.go).
	watched bool
	// prepare takes the place of cage.DebianPrepareScript, the APT and
	// Debian source preparation run before the script.
	prepare string
}

// syncWriter lets the proxy's notes and the guest's output share stderr.
type syncWriter struct {
	mu  sync.Mutex
	dst io.Writer
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dst.Write(p)
}

func maintenanceDestination(address string, connect bool) bool {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	if connect && port != "443" {
		return false
	}
	if !connect && port != "80" {
		return false
	}
	host = strings.ToLower(host)
	switch host {
	case "mirrors.nju.edu.cn", "mirrors.ustc.edu.cn", "cdn.npmmirror.com", "api.snapcraft.io", "storage.snapcraftcontent.com", "canonical-lgw01.cdn.snapcraftcontent.com", "canonical-lcy01.cdn.snapcraftcontent.com", "canonical-lcy02.cdn.snapcraftcontent.com", "canonical-bos01.cdn.snapcraftcontent.com", "cloudfront.cdn.snapcraftcontent.com", "codeload.github.com":
		return connect
	}
	return maintenanceOrigins[host]
}

// allows is maintenanceDestination plus this operation's own HTTPS hosts.
func (p *maintenanceProxy) allows(address string, connect bool) bool {
	if maintenanceDestination(address, connect) {
		return true
	}
	host, port, err := net.SplitHostPort(address)
	return err == nil && connect && port == "443" && slices.Contains(p.installHTTPSHosts, strings.ToLower(host))
}

func (p *maintenanceProxy) recordBlocked(destination string) {
	destination = strings.TrimSpace(destination)
	if destination == "" {
		return
	}
	p.mu.Lock()
	first := !slices.Contains(p.blocked, destination)
	if first {
		p.blocked = append(p.blocked, destination)
	}
	onReject := p.onReject
	p.mu.Unlock()
	if first && onReject != nil {
		onReject(destination)
	}
}

func (p *maintenanceProxy) blockedDestinations() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.blocked)
}

func (p *maintenanceProxy) track(conn net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		conn.Close()
		return false
	}
	p.connections[conn] = true
	return true
}
func (p *maintenanceProxy) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for conn := range p.connections {
		conn.Close()
	}
	p.transport.CloseIdleConnections()
}
func (p *maintenanceProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	expected := "Basic " + base64.StdEncoding.EncodeToString([]byte("install:"+p.token))
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Proxy-Authorization")), []byte(expected)) != 1 {
		w.Header().Set("Proxy-Authenticate", `Basic realm="Cage maintenance"`)
		http.Error(w, "Maintenance authentication required", 407)
		return
	}
	if r.Method == http.MethodConnect {
		if !p.allows(r.Host, true) {
			p.recordBlocked(r.Host)
			http.Error(w, "Not a Cage software source", 403)
			return
		}
		remote, err := p.dial(p.ctx, "tcp", r.Host)
		if err != nil {
			http.Error(w, "Software source proxy unavailable", 502)
			return
		}
		if !p.track(remote) {
			return
		}
		defer func() { remote.Close(); p.mu.Lock(); delete(p.connections, remote); p.mu.Unlock() }()
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "Tunnel unavailable", 500)
			return
		}
		local, buffer, err := hijacker.Hijack()
		if err != nil {
			return
		}
		if !p.track(local) {
			return
		}
		defer func() { local.Close(); p.mu.Lock(); delete(p.connections, local); p.mu.Unlock() }()
		if _, err = buffer.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		if err = buffer.Flush(); err != nil {
			return
		}
		done := make(chan struct{})
		go func() { _, _ = io.Copy(remote, buffer); remote.Close(); close(done) }()
		_, _ = io.Copy(local, progressReader{remote, p.received})
		local.Close()
		remote.Close()
		<-done
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Read-only software source", 405)
		return
	}
	address := r.URL.Host
	if r.URL.Port() == "" {
		address = net.JoinHostPort(r.URL.Hostname(), "80")
	}
	if r.URL.Scheme != "http" || r.URL.User != nil || !p.allows(address, false) {
		p.recordBlocked(address)
		http.Error(w, "Not a Cage software source", 403)
		return
	}
	request := r.Clone(p.ctx)
	request.RequestURI = ""
	request.Header = r.Header.Clone()
	request.Header.Del("Proxy-Authorization")
	request.Header.Del("Proxy-Connection")
	response, err := p.transport.RoundTrip(request)
	if err != nil {
		http.Error(w, "Software source proxy unavailable", 502)
		return
	}
	defer response.Body.Close()
	for name, values := range response.Header {
		if strings.EqualFold(name, "Connection") {
			continue
		}
		for _, value := range values {
			w.Header().Add(name, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, progressReader{response.Body, p.received})
}

const maintenancePort = 18961

// desktopAppCheckPort is the guest port of an update check
// (desktop_app_update.go), which may run beside another operation. Not
// hostToolsPort: the host's tools hold that one for as long as the
// environment runs, and SSH then ends before the check starts.
const desktopAppCheckPort = 18963

// The script and one-use local credential travel on SSH stdin, never argv.
// APT_CONFIG is passed explicitly through sudo by the owned install scripts.
func maintenanceScript(script, token string, container bool) string {
	return maintenanceScriptWithAPTScope(script, token, container, "")
}

func maintenanceScriptWithAPTScope(script, token string, container bool, allowedAPTAppID string) string {
	return maintenanceScriptOn(script, token, container, allowedAPTAppID, maintenancePort)
}

// maintenanceScriptWithAPTScope is maintenanceScript whose APT reads only the
// sources this operation may reach. The APT sources plugin desktop
// applications added (desktop-app-<id>.list, and the files their packages
// registered, recorded as vendor_files) lead to hosts the maintenance proxy
// refuses, so apt-get update would stop on them. They are left out of every
// operation but the install or update of that application (allowedAPTAppID).
// An operation for no application reads debian.sources alone when the image
// has it: sources the user added are not this operation's. Their downloaded
// indexes are kept. cage_refresh_apt_sources is a shell-local function; the
// Claude Desktop installer calls it again with the source it adds.
func maintenanceScriptOn(script, token string, container bool, allowedAPTAppID string, port int) string {
	if !validClaudeID(allowedAPTAppID) {
		allowedAPTAppID = ""
	}
	if container {
		// Debian container images clean the default archive cache on apt update
		// and after dpkg. Keep managed downloads outside those cleanup hooks.
		script = `sudo install -d -m 0755 /var/cache/apt/install-archives
printf '%s\n' 'Dir::Cache::archives "/var/cache/apt/install-archives";' >> "$CAGE_APT_CONFIG"
` + script
	}
	// APT's Timeout bounds each connection or stalled read, not a whole
	// transfer. Each retry resumes from the partial file with a Range request,
	// so a large package survives a few stalls without restarting.
	return fmt.Sprintf(`set -euo pipefail
umask 077
cage_maintenance_dir=$(mktemp -d)
trap 'rm -rf "$cage_maintenance_dir"' EXIT
# A stop signals every process of the unit, and what is left of them once more
# when this one, the unit's first, ends: it waits for the script below, which
# may still be cleaning up.
trap 'exit 143' TERM
# Plain shell variables: the installers started below, the official ones
# among them, inherit only the standard proxy variables.
CAGE_INSTALL_PROXY='http://install:%s@127.0.0.1:%d'
CAGE_APT_CONFIG="$cage_maintenance_dir/apt.conf"
printf 'Acquire::http::Proxy "%%s";\nAcquire::https::Proxy "%%s";\nAcquire::Retries "3";\nAcquire::http::Timeout "30";\nAcquire::https::Timeout "30";\n' "$CAGE_INSTALL_PROXY" "$CAGE_INSTALL_PROXY" > "$CAGE_APT_CONFIG"
cage_apt_allowed_app_id=%s
cage_refresh_apt_sources() {
  local src_dir="${cage_apt_sources_dir:-/etc/apt/sources.list.d}"
  local apps_dir="${cage_desktop_apps_dir:-/usr/local/lib/desktop-apps}"
  local allowed="${cage_apt_allowed_app_id:-}"
  local filtered="$cage_maintenance_dir/sources.list.d"
  [ -d "$src_dir" ] || return 0
  local exclude="" base_only=false
  if [ -z "$allowed" ] && [ -s "$src_dir/debian.sources" ]; then
    base_only=true
  fi
  local entry base id vendor_excluded
  for entry in "$src_dir"/desktop-app-*.list; do
    [ -e "$entry" ] || [ -L "$entry" ] || continue
    base=$(basename "$entry")
    id=${base#desktop-app-}
    id=${id%%%%.list}
    if [ -n "$allowed" ] && [ "$id" = "$allowed" ]; then
      continue
    fi
    exclude="$exclude$base"$'\n'
  done
  if ! "$base_only" && [ -d "$apps_dir" ] && command -v python3 >/dev/null 2>&1; then
    vendor_excluded=$(python3 -I - "$apps_dir" "$src_dir" "$allowed" <<'APT_SOURCE_FILTER' 2>/dev/null || :
import json, sys
from pathlib import Path
apps_dir, src_dir, allowed = Path(sys.argv[1]), sys.argv[2].rstrip("/"), sys.argv[3]
prefix = src_dir + "/"
for record in sorted(apps_dir.glob("*/app.json")):
    if allowed and record.parent.name == allowed:
        continue
    try:
        data = json.loads(record.read_text())
    except (OSError, ValueError):
        continue
    for path in data.get("vendor_files", []):
        if isinstance(path, str) and path.startswith(prefix):
            name = path[len(prefix):]
            if name and "/" not in name:
                print(name)
APT_SOURCE_FILTER
)
    if [ -n "$vendor_excluded" ]; then
      exclude="$exclude$vendor_excluded"$'\n'
    fi
  fi
  rm -rf "$filtered"
  (
    umask 077
    sed '/^Dir::Etc::sourceparts /d; /^Dir::Etc::sourcelist /d; /^APT::Get::List-Cleanup /d' "$CAGE_APT_CONFIG" > "$CAGE_APT_CONFIG.new"
    mv -f "$CAGE_APT_CONFIG.new" "$CAGE_APT_CONFIG"
  )
  "$base_only" || [ -n "$exclude" ] || return 0
  mkdir -m 0755 "$filtered"
  for entry in "$src_dir"/*; do
    [ -f "$entry" ] || continue
    base=${entry##*/}
    if "$base_only" && [ "$base" != debian.sources ] && [ "$base" != "${1:-}" ]; then
      continue
    fi
    if grep -qxF -- "$base" <<<"$exclude"; then
      continue
    fi
    ln -s "$entry" "$filtered/$base"
  done
  printf 'Dir::Etc::sourceparts "%%s";\nAPT::Get::List-Cleanup "false";\n' "$filtered" >> "$CAGE_APT_CONFIG"
  if "$base_only"; then printf 'Dir::Etc::sourcelist "-";\n' >> "$CAGE_APT_CONFIG"; fi
}
cage_refresh_apt_sources
unset ALL_PROXY all_proxy NO_PROXY no_proxy FTP_PROXY ftp_proxy
export http_proxy="$CAGE_INSTALL_PROXY" https_proxy="$CAGE_INSTALL_PROXY" HTTP_PROXY="$CAGE_INSTALL_PROXY" HTTPS_PROXY="$CAGE_INSTALL_PROXY"
(
umask 022
%s
)
`, token, port, shellescape.Quote(allowedAPTAppID), script)
}

// guestDisplayScale is the density of a start: "1.5" stands for 优先流畅. The
// workbench names the one it runs with. A start from the command line reads
// the saved one: on for a new install (no saved preferences yet), as in
// serve, and off with GPU 加速 (settleDisplay). As there, a workbench.json
// that cannot be read stops nothing: the start takes the defaults.
func guestDisplayScale(profile string) string {
	if scale := os.Getenv(cage.DisplayScaleEnv); scale == "1.5" || scale == "2" {
		return scale
	}
	prefs := Preferences{BalancedDisplay: true, GPUDisplay: defaultGPUDisplay()}
	data, err := readPreferencesFile(filepath.Join(profile, "workbench.json"))
	if err == nil {
		prefs, err = decodePreferences(data, prefs)
	}
	if err != nil && !os.IsNotExist(err) {
		diagnostics.Log("warn", "settings", "workbench.json could not be read for the start; it uses the default display density: "+err.Error())
	}
	prefs.settleDisplay()
	return prefs.displayScale()
}

// displayScale is the density of settled preferences.
func (p Preferences) displayScale() string {
	if p.BalancedDisplay {
		return "1.5"
	}
	return "2"
}

// Read the workbench preference at service startup so CLI and desktop launches
// use the same setting without modifying the network configuration.
func StartGuestServices(ctx context.Context, configPath string, stdout, stderr io.Writer) error {
	scale := guestDisplayScale(filepath.Dir(configPath))
	themePrefix := ""
	if v := resolvedGuestTheme(filepath.Dir(configPath)); v != "" {
		themePrefix = cage.GuestThemeVar + "=" + v + "\n"
	}
	cfg, err := cage.Load(configPath)
	if err != nil {
		return err
	}
	// A virtual machine has account browsers (accountDesktopsSupported): the
	// browser controller sends every Claude sign-in page to one.
	if !containerenv.Configured(filepath.Dir(configPath)) {
		themePrefix += "CAGE_ACCOUNT_BROWSERS=1\n"
	}
	copyDisplayPackages(ctx, &Server{profile: filepath.Dir(configPath)}, stdout)
	// A start probes the Debian sources only before a package install.
	return runMaintenanceScriptWith(ctx, configPath, cfg, "CAGE_DISPLAY_SCALE="+scale+"\n"+themePrefix+cfg.StartScript(), maintenanceOptions{prepare: cage.DebianSourcesOnDemand}, stdout, stderr)
}

// stopMaintenanceUnit stops the guest's maintenance unit once its operation
// is canceled (停止环境, 停止安装) or stalled: the SSH session ends with the
// context, the unit's apt and dpkg would run on, and the next operation could
// not take the unit's name. It returns once the unit is gone. The scripts
// that install an application take a first installation off again before they
// end; what does not end within 10 s is killed, and the next installation or
// 更新环境工具 does it (cage_remove_cut_installations). Tests replace it.
var stopMaintenanceUnit = func(profile string) {
	cleanup, finish := context.WithTimeout(context.Background(), 20*time.Second)
	defer finish()
	s := &Server{profile: profile}
	_, _ = s.guest(cleanup, stopMaintenanceUnitScript)
}

const stopMaintenanceUnitScript = `unit=maintenance-operation.service
sudo timeout 10 systemctl stop "$unit" && exit 0
sudo systemctl kill --signal=KILL "$unit"
sudo systemctl stop "$unit"`

// awaitStoppedUnit precedes an operation's systemd-run: a unit of that name
// still stopping, as after a cancellation the guest answered late, would
// refuse the new one. One that runs is another operation's and stays. The
// operation's own script is on standard input, for systemd-run alone.
func awaitStoppedUnit(unit string) string {
	return `if [ "$(systemctl is-active ` + unit + `.service)" = deactivating ]; then sudo timeout 30 systemctl stop ` + unit + `.service </dev/null; fi; `
}

// maintenanceSSH prepares the operation's connection to the guest. Tests
// replace it.
var maintenanceSSH = func(s *Server, ctx context.Context, args ...string) *exec.Cmd {
	return s.sshCommandWithForwarding(ctx, args...)
}

// maintenanceDial reaches the download sources through the selected proxy.
// Tests replace it.
var maintenanceDial = func(egress *cage.Egress) func(context.Context, string, string) (net.Conn, error) {
	return egress.DialContext
}

// UpdateTools runs 更新环境工具 in the guest, for every kind of environment.
// It takes as long as the route needs, and ends when nothing moves any more:
// the guest's unit has no limit of its own.
func UpdateTools(ctx context.Context, configPath string, stdout, stderr io.Writer) error {
	cfg, err := cage.Load(configPath)
	if err != nil {
		return err
	}
	script := cage.ToolsUpdateScriptFor(os.Getenv(cage.InstallTLS12Env) == "1")
	return runMaintenanceScriptWith(ctx, configPath, cfg, cfg.GuestProfile.Linux(script), maintenanceOptions{watched: true}, stdout, stderr)
}

// runMaintenanceScript does not watch the script's progress, so it stays
// inside the workbench, whose operations the user sees and can stop.
func runMaintenanceScript(ctx context.Context, configPath, script string, stdout, stderr io.Writer) error {
	cfg, err := cage.Load(configPath)
	if err != nil {
		return err
	}
	return runMaintenanceScriptWith(ctx, configPath, cfg, cfg.GuestProfile.Linux(script), maintenanceOptions{}, stdout, stderr)
}

// runMaintenanceScriptWith is runMaintenanceScript for one operation that
// opts widens. script is already rendered for the guest profile.
func runMaintenanceScriptWith(ctx context.Context, configPath string, cfg cage.Config, script string, opts maintenanceOptions, stdout, stderr io.Writer) error {
	profile := filepath.Dir(configPath)
	if err := cfg.RequireManagedProxy(profile); err != nil {
		return err
	}
	egress, err := cage.NewEgress(cfg)
	if err != nil {
		return err
	}
	// Each download detects inactivity; cancellation still closes forwarding
	// and stops the guest operation without imposing a total install duration.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	if stderr != nil {
		stderr = &syncWriter{dst: stderr}
	}
	dial := maintenanceDial(egress)
	proxy := &maintenanceProxy{token: randomToken(), installHTTPSHosts: opts.installHTTPSHosts, ctx: ctx, dial: dial, connections: make(map[net.Conn]bool)}
	proxy.onReject = func(destination string) {
		diagnostics.Log("warn", "maintenance", "blocked software source="+destination)
		if stderr != nil {
			_, _ = fmt.Fprintf(stderr, "安装代理拒绝了未放行的下载源：%s\n", destination)
		}
	}
	proxy.transport = &http.Transport{Proxy: nil, DialContext: dial, DisableKeepAlives: true}
	var progress maintenanceProgress
	proxy.received = progress.moved
	server := &http.Server{Handler: proxy, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	defer proxy.close()
	stop := context.AfterFunc(ctx, func() { _ = server.Close(); proxy.close() })
	defer stop()
	s := &Server{profile: profile}
	prepare := cage.DebianPrepareScript
	if opts.prepare != "" {
		prepare = opts.prepare
	}
	port, unit, limit := maintenancePort, "maintenance-operation", "infinity"
	if opts.check {
		port, unit, prepare, limit = desktopAppCheckPort, "desktop-app-check", "", "300"
	}
	if prepare != "" {
		prepare += "\n"
	}
	forward := fmt.Sprintf("127.0.0.1:%d:%s", port, listener.Addr().String())
	command := "sudo systemd-run --quiet --pipe --wait --collect --unit=" + unit + " --property=User=cage --property=RuntimeMaxSec=" + limit + " --property=KillMode=control-group --setenv=HOME=/home/cage "
	command = awaitStoppedUnit(unit) + cfg.GuestProfile.Linux(command) + "--working-directory=" + shellescape.Quote(guestPath(s.environmentDir())) + " /bin/bash -se"
	cmd := maintenanceSSH(s, ctx, "-o", "ExitOnForwardFailure=yes", "-R", forward, "-T", s.sshTarget(), "--", inGuestBash(command))
	cmd.Stdin = strings.NewReader(maintenanceScriptOn(prepare+script, proxy.token, containerenv.Configured(profile), opts.allowedAPTAppID, port))
	var output failureOutput
	cmd.Stdout = progressWriter{output.writer(stdout), progress.moved}
	cmd.Stderr = progressWriter{output.writer(stderr), progress.moved}
	if opts.watched {
		ticker := time.NewTicker(maintenanceStallTick)
		defer ticker.Stop()
		go progress.watch(ctx, ticker.C, cancel)
	}
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			if opts.check {
				cleanup, finish := context.WithTimeout(context.Background(), 5*time.Second)
				_, _ = s.guest(cleanup, "sudo systemctl stop "+unit+".service")
				finish()
			} else {
				stopMaintenanceUnit(profile)
			}
			if progress.stalled.Load() {
				diagnostics.Log("error", "maintenance", "software installation stopped: no output and no download data")
				return usererror.New("更新环境工具", maintenanceStalledReason, maintenanceStalledNext, err)
			}
			return ctx.Err()
		}
		diagnostics.Log("error", "maintenance", fmt.Sprintf("software installation error=%v", err))
		if opts.desktopApp {
			if failure := maintenanceProxyFailure(err, proxy.blockedDestinations(), opts.unreviewedPlugin, output.String()); failure != nil {
				return failure
			}
			// The application's own failure reads the job's log
			// (desktopAppInstallFailure).
			return err
		}
		if failure := packageInstallFailure("安装或更新环境软件", err, output.String()); failure != nil {
			if refused := maintenanceSourceRefused(err, proxy.blockedDestinations(), output.String()); refused != nil {
				return refused
			}
			return failure
		}
		return executionFailure("安装或更新环境软件", err, output.String())
	}
	return nil
}

// maintenanceSourceRefused: the APT command that stopped the operation was
// answered 403 while the maintenance proxy refused hosts in it, so the
// refusal is the reason, not the download. A refusal before an APT command
// that failed otherwise is left to that command's reason.
func maintenanceSourceRefused(cause error, blocked []string, log string) *usererror.Failure {
	if len(blocked) == 0 {
		return nil
	}
	// The output of the last APT command: after the marker of the one before.
	lines := strings.Split(log, "\n")
	end, start := -1, 0
	for i := len(lines) - 1; i >= 0; i-- {
		if !strings.HasPrefix(strings.TrimSpace(lines[i]), aptFailureMarker) {
			continue
		}
		if end < 0 {
			end = i
			continue
		}
		start = i + 1
		break
	}
	if end < 0 || !strings.Contains(strings.Join(lines[start:end], "\n"), "403") {
		return nil
	}
	return usererror.Fail("安装或更新环境软件", "原因是安装代理没有放行 "+strings.Join(blocked, "、"),
		"检查软件源或插件的下载地址是否变更后重试", cause, usererror.ToolLog)
}

// maintenanceProxyFailure: a plugin desktop application's install stopped
// on a host the maintenance proxy did not open (HTTP 403 in its output).
// The lead is the caller's (desktopAppInstallFailure).
func maintenanceProxyFailure(cause error, blocked []string, unreviewedPlugin, log string) *usererror.Failure {
	if len(blocked) == 0 {
		return nil
	}
	lower := strings.ToLower(log)
	if !strings.Contains(lower, "403") && !strings.Contains(lower, "forbidden") {
		return nil
	}
	hosts := strings.Join(blocked, "、")
	if unreviewedPlugin != "" {
		return usererror.Because("原因是插件 "+unreviewedPlugin+" 的文件与已审核的版本不一致，安装代理没有放行 "+hosts, "在插件市场更新这个插件后重试", cause, usererror.ToolLog)
	}
	return usererror.Because("原因是安装代理没有放行 "+hosts, "更新 Cage lite 后重试", cause, usererror.ToolLog)
}
