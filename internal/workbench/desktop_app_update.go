package workbench

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// A desktop application's update check: which release the vendor offers now
// against the one installed (a plugin's: linux-app-check.sh; Claude
// Desktop's: claude-desktop-check.sh), kept by key. The page reads
// the last answer (GET update), which starts a check of its own when that
// answer is older than desktopAppUpdateFresh; 检查更新 checks at once (POST
// check). An install, update or repair forgets the answer, and a check that
// was under way meanwhile asks again. One check runs at a time, of any
// application: each is the guest's desktop-app-check unit on its one port
// (maintenance.go), so the next waits for it.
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
	running map[string]*desktopAppCheckRun
	// changed counts, by key, the times forget ran: an answer asked before
	// the application changed is not kept.
	changed map[string]uint64
	// slot holds the guest's one check.
	slot sync.Mutex
}

// updateCheck asks the vendor: the installed release and its latest.
type updateCheck func() (installed, latest string, err error)

// desktopAppCheckRun is one check under way. Its answer is set before done
// closes, for those who waited on it: kept or not, it is theirs.
type desktopAppCheckRun struct {
	done  chan struct{}
	reply desktopAppUpdate
	err   error
}

// read is the last answer; a missing or old one starts a check beside it
// while the environment is up and no job runs.
func (u *desktopAppUpdates) read(s *Server, key string, run updateCheck) desktopAppUpdate {
	u.mu.Lock()
	entry, known := u.items[key]
	_, checking := u.running[key]
	u.mu.Unlock()
	reply := entry.reply
	stale := !known || time.Since(entry.checked) > desktopAppUpdateFresh || entry.failed && time.Since(entry.checked) > desktopAppUpdateRetry
	if !checking && stale && !s.jobs.snapshot().Running {
		go func() {
			if _, err := u.check(key, run); err != nil {
				diagnostics.Log("warn", "desktop-app", "update check "+key+": "+err.Error())
			}
		}()
		checking = true
	}
	reply.Checking = checking
	return reply
}

// check asks the vendor now; a check of the same application under way is
// waited for and its answer given.
func (u *desktopAppUpdates) check(key string, run updateCheck) (desktopAppUpdate, error) {
	u.mu.Lock()
	if u.items == nil {
		u.items, u.running, u.changed = map[string]desktopAppUpdateEntry{}, map[string]*desktopAppCheckRun{}, map[string]uint64{}
	}
	if under, ok := u.running[key]; ok {
		u.mu.Unlock()
		<-under.done
		return under.reply, under.err
	}
	this := &desktopAppCheckRun{done: make(chan struct{})}
	u.running[key] = this
	u.mu.Unlock()
	for attempt := 0; ; attempt++ {
		u.mu.Lock()
		asked := u.changed[key]
		u.mu.Unlock()
		u.slot.Lock()
		installed, latest, err := run()
		u.slot.Unlock()
		now := time.Now()
		entry := desktopAppUpdateEntry{checked: now, failed: err != nil,
			reply: desktopAppUpdate{Version: installed, Latest: latest, Update: latest != "" && !sameRelease(installed, latest), Checked: now.UTC().Format(time.RFC3339)}}
		if err != nil {
			entry.reply = desktopAppUpdate{Checked: entry.reply.Checked, Error: err.Error()}
		}
		// Whether the application changed while the vendor was asked is
		// read in the same hold of the lock that keeps the answer, so a
		// forget can only come before (the answer is not kept) or after
		// (it drops the answer).
		u.mu.Lock()
		current := u.changed[key] == asked
		if !current && attempt == 0 {
			// Changed meanwhile: once more.
			u.mu.Unlock()
			continue
		}
		// An answer the application changed under twice is given to
		// whoever asked and not kept: the next read asks again.
		if current {
			u.items[key] = entry
		}
		this.reply, this.err = entry.reply, err
		delete(u.running, key)
		close(this.done)
		u.mu.Unlock()
		return entry.reply, err
	}
}

// forget drops the answer after the application changed.
func (u *desktopAppUpdates) forget(key string) {
	u.mu.Lock()
	delete(u.items, key)
	if u.changed == nil {
		u.changed = map[string]uint64{}
	}
	u.changed[key]++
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
	opts := maintenanceOptions{
		installHTTPSHosts: plan.httpsHosts,
		allowedAPTAppID:   plan.allowedAPTAppID,
		unreviewedPlugin:  plan.unreviewedPlugin,
		desktopApp:        true,
		check:             true,
	}
	installed, latest, text, runErr := runUpdateCheck(ctx, s.configPath, cfg, desktopAppCheckScript(cfg.GuestProfile.Linux, plan.variables), opts)
	if runErr == nil && latest != "" {
		return installed, latest, nil
	}
	return "", "", desktopAppCheckFailure(title, runErr, text, errors.Is(ctx.Err(), context.DeadlineExceeded))
}

// runUpdateCheck runs a check script in its maintenance operation. The
// version lines come on standard output, which only the command writes;
// diagnostics on standard error, where the maintenance proxy also writes
// its refusals from goroutines of its own. text is both, standard output
// first, for the failure's reason.
func runUpdateCheck(ctx context.Context, configPath string, cfg cage.Config, script string, opts maintenanceOptions) (installed, latest, text string, err error) {
	var stdout bytes.Buffer
	var stderr checkDiagnostics
	err = runMaintenanceScriptWith(ctx, configPath, cfg, script, opts, &stdout, &stderr)
	installed, latest, text = readUpdateCheck(stdout.String(), stderr.String())
	return installed, latest, text, err
}

// readUpdateCheck reads the CAGE_INSTALLED and CAGE_LATEST lines of a
// check's standard output and joins both streams for its failure.
func readUpdateCheck(stdout, stderr string) (installed, latest, text string) {
	scanner := bufio.NewScanner(strings.NewReader(stdout))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if value, ok := strings.CutPrefix(line, "CAGE_INSTALLED "); ok {
			installed = value
		} else if value, ok := strings.CutPrefix(line, "CAGE_LATEST "); ok {
			latest = value
		}
	}
	text = stdout
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return installed, latest, text + stderr
}

// checkDiagnostics is a check's standard error, written from more than one
// goroutine.
type checkDiagnostics struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (d *checkDiagnostics) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.buf.Write(p)
}

func (d *checkDiagnostics) String() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.buf.String()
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
		// SSH's own words (ExitOnForwardFailure): the check did not start.
		{"remote port forwarding failed", fmt.Sprintf("原因是环境里的端口 %d 被占用", desktopAppCheckPort), "重启环境后重试"},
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
