package workbench

import (
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
)

// The diagnostic events of a report: what computer Cage runs on (system), and
// how its operations end (job). They say which step failed and why in the
// words of the interface, without the names those carry: a node, a project, a
// file, an address.

// telemetrySystem is the computer, reported once and when it changes.
type telemetrySystem struct {
	Version    string `json:"version,omitempty"`
	OS         string `json:"os,omitempty"`
	Build      string `json:"build,omitempty"`
	GPU        string `json:"gpu,omitempty"`
	Integrated bool   `json:"integrated,omitempty"`
	MemoryGB   int    `json:"memory_gb,omitempty"`
	// Display is how the environment's screen was drawn when it last ran.
	Display string `json:"display,omitempty"`
}

type telemetryJob struct {
	Job    string `json:"job,omitempty"`
	Result string `json:"result,omitempty"`
	Secs   int64  `json:"secs,omitempty"`
	Stage  string `json:"stage,omitempty"`
	Lead   string `json:"lead,omitempty"`
	Reason string `json:"reason,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// telemetryRunning is the operation under way at the last look. Found when
// Cage starts again, it was cut short with Cage itself.
type telemetryRunning struct {
	Job     string `json:"job"`
	Stage   string `json:"stage,omitempty"`
	Started int64  `json:"started"`
	Seen    int64  `json:"seen"`
}

const (
	jobResultOK          = "ok"
	jobResultFailed      = "failed"
	jobResultBlocked     = "blocked" // nothing failed: the user has a step to take
	jobResultCanceled    = "canceled"
	jobResultInterrupted = "interrupted"
)

// telemetryJobs are the operations reported whatever their end, with the last
// line of an error nobody recognized: they work on Cage's own parts, not on
// the user's projects or proxies. The others are reported when they fail.
var telemetryJobs = map[string]bool{
	"start": true, "setup": true, "rebuild": true, "environment-update": true, "environment-tools": true,
	"claude-desktop-install": true, "claude-desktop-update": true, "claude-desktop-repair": true,
}

// telemetryMachine is what does not change while Cage runs. Tests replace it.
var telemetryMachine = sync.OnceValue(func() telemetrySystem {
	system := telemetrySystem{Version: telemetryText(version.CurrentBuild().Version, 64), OS: runtime.GOOS, Build: host.OSBuild(), MemoryGB: host.MemGiB()}
	switch runtime.GOOS {
	case "darwin":
		system.OS = "macos"
	case "windows":
		if gpu, err := vm.ProbeHostGPU(); err == nil {
			system.GPU, system.Integrated = telemetryText(gpu.Name, 128), gpu.Integrated
		}
	}
	return system
})

// telemetrySystem is the computer now; Display is empty while the environment
// does not run.
func (s *Server) telemetrySystem() telemetrySystem {
	system := telemetryMachine()
	s.mu.Lock()
	ready := s.ready
	s.mu.Unlock()
	if ready {
		system.Display = "software"
		if use, ok := s.runningGPUDisplay(true); ok {
			system.Display = use.Renderer
		}
	}
	return system
}

// jobEvent is how job ended, stuck at stage when it did not succeed.
func jobEvent(job Job, stage string, now time.Time) (telemetryEvent, bool) {
	event := telemetryEvent{T: now.Unix(), Kind: "job", telemetryJob: telemetryJob{Job: job.Kind, Result: jobResultOK, Secs: jobSeconds(job, now)}}
	failed := job.Error != ""
	switch {
	case job.Canceled:
		event.Result = jobResultCanceled
	case failed:
		event.Result = jobResultFailed
		if job.Failure == nil {
			event.Lead, event.Reason, event.Detail = jobNameBefore(job.Kind)+"失败", "原因未识别", job.Error
			break
		}
		if job.Failure.Level == usererror.LevelInfo {
			event.Result = jobResultBlocked
		}
		// Reason, not NamedReason: without the node's name.
		event.Lead, event.Reason, event.Detail = job.Failure.Lead, job.Failure.Reason, job.Failure.Raw
	}
	always := telemetryJobs[job.Kind]
	if !always && event.Result != jobResultFailed {
		return telemetryEvent{}, false
	}
	if !always {
		event.Detail = ""
	}
	if event.Result != jobResultOK {
		event.Stage = telemetryText(stage, 80)
	}
	event.Lead, event.Reason, event.Detail = telemetryText(event.Lead, 80), telemetryText(event.Reason, 240), telemetryText(event.Detail, 160)
	return event, true
}

func jobSeconds(job Job, now time.Time) int64 {
	if job.started.IsZero() {
		return 0
	}
	return max(int64(now.Sub(job.started)/time.Second), 0)
}

// jobStuckAt is the step a job is at, or was at when it ended.
func jobStuckAt(job Job) string {
	for _, step := range job.Steps {
		if step.State == "running" || step.State == "failed" {
			return step.Label
		}
	}
	return stuckStep(job)
}

var quotedName = regexp.MustCompile(`「[^」]*」`)

// telemetryText is a line of the interface without what it names: quoted
// names go, and paths, addresses and credentials as in the logs.
func telemetryText(text string, limit int) string {
	text = quotedName.ReplaceAllString(diagnostics.Redact(text), "「…」")
	text = strings.Join(strings.Fields(strings.ToValidUTF8(text, "")), " ")
	if utf8.RuneCountInString(text) > limit {
		text = string([]rune(text)[:limit-1]) + "…"
	}
	return text
}

// diagnose queues what changed about the computer, and an operation the last
// run of Cage did not live to end. first: this run has not looked before.
func (q *telemetryQueue) diagnose(system telemetrySystem, job Job, stage string, first bool, now time.Time) bool {
	changed := false
	if system.Display == "" {
		system.Display = q.System.Display
	}
	if system != q.System {
		q.System, changed = system, true
		q.Pending = append(q.Pending, telemetryEvent{T: now.Unix(), Kind: "system", telemetrySystem: system})
	}
	if last := q.Running; first && last != nil {
		q.Running, changed = nil, true
		q.Pending = append(q.Pending, telemetryEvent{T: last.Seen, Kind: "job", telemetryJob: telemetryJob{
			Job: last.Job, Result: jobResultInterrupted, Secs: max(last.Seen-last.Started, 0), Stage: last.Stage}})
	}
	if !job.Running || !telemetryJobs[job.Kind] {
		changed = changed || q.Running != nil
		q.Running = nil
		return changed
	}
	q.Running = &telemetryRunning{Job: job.Kind, Stage: telemetryText(stage, 80), Started: now.Unix() - jobSeconds(job, now), Seen: now.Unix()}
	return true
}
