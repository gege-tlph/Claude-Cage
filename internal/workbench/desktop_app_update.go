package workbench

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// A plugin desktop application's update check: which release the vendor
// offers now against the one installed (linux-app-check.sh). The page reads
// the last answer (GET update), which starts a check of its own when that
// answer is older than desktopAppUpdateFresh; 检查更新 checks at once (POST
// check). An install, update or repair forgets the answer.
const (
	desktopAppUpdateFresh = 6 * time.Hour
	// desktopAppUpdateRetry: a failed check is tried again by a read after
	// this long; 检查更新 tries at once.
	desktopAppUpdateRetry = 30 * time.Minute
	desktopAppCheckLimit  = 3 * time.Minute
)

type desktopAppUpdate struct {
	// Version is the installed release, Latest the vendor's, both in the
	// vendor's naming; Update when they differ.
	Version  string `json:"version,omitempty"`
	Latest   string `json:"latest,omitempty"`
	Update   bool   `json:"update"`
	Checked  string `json:"checked,omitempty"`
	Checking bool   `json:"checking,omitempty"`
	// Error is the last check's failure, kept until the next check.
	Error string `json:"error,omitempty"`
}

type desktopAppUpdateEntry struct {
	reply   desktopAppUpdate
	checked time.Time
	failed  bool
}

type desktopAppUpdates struct {
	mu      sync.Mutex
	items   map[string]desktopAppUpdateEntry
	running map[string]chan struct{}
	// run replaces the guest check in tests.
	run func(s *Server, t desktopAppTarget) (installed, latest string, err error)
}

// read is the last answer; a missing or old one starts a check beside it
// while the environment is up and no job runs.
func (u *desktopAppUpdates) read(s *Server, t desktopAppTarget) desktopAppUpdate {
	u.mu.Lock()
	entry, known := u.items[t.key()]
	_, checking := u.running[t.key()]
	u.mu.Unlock()
	reply := entry.reply
	stale := !known || time.Since(entry.checked) > desktopAppUpdateFresh || entry.failed && time.Since(entry.checked) > desktopAppUpdateRetry
	if !checking && stale && !s.jobs.snapshot().Running {
		go func() {
			if _, err := u.check(s, t); err != nil {
				diagnostics.Log("warn", "desktop-app", "update check "+t.key()+": "+err.Error())
			}
		}()
		checking = true
	}
	reply.Checking = checking
	return reply
}

// check asks the vendor now; a check of the same application under way is
// waited for and its answer given.
func (u *desktopAppUpdates) check(s *Server, t desktopAppTarget) (desktopAppUpdate, error) {
	key := t.key()
	u.mu.Lock()
	if u.items == nil {
		u.items, u.running = map[string]desktopAppUpdateEntry{}, map[string]chan struct{}{}
	}
	if done, ok := u.running[key]; ok {
		u.mu.Unlock()
		<-done
		u.mu.Lock()
		entry := u.items[key]
		u.mu.Unlock()
		if entry.failed {
			return entry.reply, errors.New(entry.reply.Error)
		}
		return entry.reply, nil
	}
	done := make(chan struct{})
	u.running[key] = done
	u.mu.Unlock()
	run := u.run
	if run == nil {
		run = (*Server).checkDesktopApp
	}
	installed, latest, err := run(s, t)
	now := time.Now()
	entry := desktopAppUpdateEntry{checked: now, failed: err != nil,
		reply: desktopAppUpdate{Version: installed, Latest: latest, Update: latest != "" && !sameRelease(installed, latest), Checked: now.UTC().Format(time.RFC3339)}}
	if err != nil {
		entry.reply = desktopAppUpdate{Checked: entry.reply.Checked, Error: err.Error()}
	}
	u.mu.Lock()
	u.items[key] = entry
	delete(u.running, key)
	close(done)
	u.mu.Unlock()
	return entry.reply, err
}

// forget drops the answer after the application changed.
func (u *desktopAppUpdates) forget(t desktopAppTarget) {
	u.mu.Lock()
	delete(u.items, t.key())
	u.mu.Unlock()
}

// sameRelease: the installed release is the latest. A record from before
// the vendor's naming was kept holds the package's version, which may add a
// Debian revision or epoch to it.
func sameRelease(installed, latest string) bool {
	if installed == latest {
		return true
	}
	if _, after, ok := strings.Cut(installed, ":"); ok && !strings.Contains(latest, ":") {
		installed = after
	}
	for _, sep := range []string{"-", "+", "~"} {
		if strings.HasPrefix(installed, latest+sep) {
			return true
		}
	}
	return installed == latest
}

// checkDesktopApp runs linux-app-check.sh through a maintenance operation of
// its own, with the hosts the install may reach.
func (s *Server) checkDesktopApp(t desktopAppTarget) (installed, latest string, err error) {
	title := t.app.Title
	lead := "检查 " + title + " 的更新"
	plan, err := prepareDesktopAppInstall(t, reviewedDesktopApps[t.plugin])
	if err != nil {
		return "", "", usererror.Wrap(lead, err, "在插件市场重新安装这个插件")
	}
	cfg, err := cage.Load(s.configPath)
	if err != nil {
		return "", "", err
	}
	ctx, cancel := context.WithTimeout(s.operationContext(), desktopAppCheckLimit)
	defer cancel()
	var output bytes.Buffer
	opts := maintenanceOptions{
		installHTTPSHosts: plan.httpsHosts,
		allowedAPTAppID:   plan.allowedAPTAppID,
		unreviewedPlugin:  plan.unreviewedPlugin,
		desktopApp:        true,
		check:             true,
	}
	runErr := runMaintenanceScriptWith(ctx, s.configPath, cfg, desktopAppCheckScript(cfg.GuestProfile.Linux, plan.variables), opts, &output, &output)
	text := output.String()
	scanner := bufio.NewScanner(strings.NewReader(text))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if value, ok := strings.CutPrefix(line, "CAGE_INSTALLED "); ok {
			installed = value
		} else if value, ok := strings.CutPrefix(line, "CAGE_LATEST "); ok {
			latest = value
		}
	}
	if runErr == nil && latest != "" {
		return installed, latest, nil
	}
	return "", "", desktopAppCheckFailure(title, runErr, text, errors.Is(ctx.Err(), context.DeadlineExceeded))
}

// desktopAppCheckFailure names why the check gave no answer.
func desktopAppCheckFailure(title string, cause error, output string, timedOut bool) error {
	lead := "检查 " + title + " 的更新"
	if cause == nil {
		cause = errors.New("no latest release in the check's output")
	}
	if errors.Is(cause, context.Canceled) {
		return usererror.Fail(lead, "原因是检查被中止", "重试检查更新", cause)
	}
	if timedOut {
		return usererror.Fail(lead, "原因是检查超时（3 分钟）", "重试检查更新", cause, usererror.ToolLog)
	}
	if known, ok := usererror.AsFailure(cause); ok {
		copied := *known
		copied.Lead = lead
		return &copied
	}
	for _, m := range []struct{ marker, reason, next string }{
		{"desktop-app-not-installed", "原因是 " + title + " 未安装", "安装 " + title},
		{"desktop-app-source-missing", "原因是环境里没有 " + title + " 的官方安装源", "在管理中修复 " + title},
		{"desktop-app-check-apt", "原因是读取 " + title + " 的官方安装源失败（" + lastErrorLine(output) + "）", "重试检查更新"},
		{"desktop-app-check-missing", "原因是官方安装源里没有 " + title, "在插件市场更新这个插件后重试"},
	} {
		if strings.Contains(output, m.marker) {
			return usererror.Fail(lead, m.reason, m.next, cause, usererror.ToolLog)
		}
	}
	if f := desktopAppScriptFailure("查询最新版本", cause, output); f != nil {
		copied := *f
		copied.Lead = lead
		return &copied
	}
	return usererror.Unrecognized(lead, lastErrorLine(output), "重试检查更新", cause, usererror.ToolLog, usererror.ToolDiagnostics)
}
