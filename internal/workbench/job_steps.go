package workbench

import (
	"strings"
	"time"
)

// Long jobs name their steps (with one fixed sentence for many
// minutes, people cannot tell an update that works from one that hangs, and
// may quit in the middle). The job plans the list; the guest script
// (CAGE_STEP lines, guest.go) or the job itself begins each step. Status
// carries the list with each step's time, the job's elapsed time and how
// long no output has come, so the window can show 2/8 · 3:12 and, honestly,
// 已 2 分钟没有新进展.

// JobStep is one planned step of a job.
type JobStep struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	// State is "" (not begun), running, done or failed.
	State string `json:"state,omitempty"`
	// Ms is how long a done or failed step took, or a running step so far.
	Ms      int64 `json:"ms,omitempty"`
	started time.Time
	ended   time.Time
}

// jobStepLabels: only these fixed names are shown; a step key from guest
// output that is not planned is ignored.
var jobStepLabels = map[string]string{
	"sources":  "软件源",
	"chromium": "Chromium",
	"display":  "显示组件",
	"devtools": "开发工具",
	"editor":   "编辑器",
	"claude":   "Claude Code",
	"restart":  "重启浏览器与编辑器",
	"network":  "联网检查",
	// The direct display's parts (gpuSteps).
	"gpu-packages": "软件包",
	"gpu-kernel":   "启动内核",
	"gpu-service":  "显示服务",
}

// gpuSteps are the parts of the direct display (GPU 加速 or the software
// display) a guest script installs (gpu-display-setup.sh). No job plans
// them: the base environment is built with them, and the script runs at
// every start, finds everything in place and names none, except in an
// environment made by an earlier version, once. The first one a job without
// steps of its own hears begins the list, and the job says what it is doing;
// gpuStepsDone ends the list and gives the job its message back.
var gpuSteps = []string{"gpu-packages", "gpu-kernel", "gpu-service"}

const (
	gpuStepsDone    = "gpu-done"
	gpuStepsMessage = "正在安装显示组件…"
	// gpuRestartMarker: the guest installed the parts at this boot, under a
	// kernel without the device's driver; the start boots once more to show
	// them (startEnvironmentDisk).
	gpuRestartMarker = "CAGE_GPU_DISPLAY restart"
	// gpuStateMarker, then on or off: whether the guest's outputs' service
	// runs at this boot (gpu-display-setup.sh). The last one a job's output
	// carried counts (gpuDisplayState).
	gpuStateMarker = "CAGE_GPU_DISPLAY "
)

// gpuDisplayState is the last state gpuStateMarker gave in the job's
// output: "on", "off", or "" when none came.
func (e *jobExecution) gpuDisplayState() string {
	e.owner.mu.Lock()
	defer e.owner.mu.Unlock()
	return e.gpuDisplay
}

// takeGPURestart reports, once, whether the job's output carried
// gpuRestartMarker.
func (e *jobExecution) takeGPURestart() bool {
	e.owner.mu.Lock()
	defer e.owner.mu.Unlock()
	asked := e.gpuRestart
	e.gpuRestart = false
	return asked
}

// beginGPUStepsLocked: see gpuSteps. It reports whether key is now planned.
func (m *jobManager) beginGPUStepsLocked(key string) bool {
	if len(m.state.Steps) > 0 || !m.state.Running {
		return false
	}
	found := false
	steps := make([]JobStep, 0, len(gpuSteps))
	for _, name := range gpuSteps {
		found = found || name == key
		steps = append(steps, JobStep{Key: name, Label: jobStepLabels[name]})
	}
	if !found {
		return false
	}
	m.state.Steps = steps
	m.gpuSteps, m.gpuStepsResume = true, m.state.Message
	if m.state.Message != gpuStepsMessage {
		m.state.Message = gpuStepsMessage
		m.state.Stage = jobStage(m.state.Kind, gpuStepsMessage)
		m.log.progress(m.state)
	}
	return true
}

func (m *jobManager) endGPUStepsLocked() {
	if !m.gpuSteps {
		return
	}
	m.gpuSteps = false
	m.state.Steps = nil
	// A message the job has set since stays.
	if m.state.Running && m.state.Message == gpuStepsMessage && m.gpuStepsResume != gpuStepsMessage {
		m.state.Message = m.gpuStepsResume
		m.state.Stage = jobStage(m.state.Kind, m.gpuStepsResume)
		m.log.progress(m.state)
	}
}

// jobStepMessages: the job's message while the step runs, when the step's
// own code sets none.
var jobStepMessages = map[string]string{
	"sources":  "正在更新软件源",
	"chromium": "正在更新 Chromium",
	"display":  "正在更新显示组件",
	"devtools": "正在更新开发工具",
	"editor":   "正在更新编辑器",
	"claude":   "正在更新 Claude Code",
}

const jobStepMarker = "CAGE_STEP "

func (e *jobExecution) planSteps(keys ...string) {
	e.owner.mu.Lock()
	defer e.owner.mu.Unlock()
	if e.id == "" || e.owner.state.ID != e.id || !e.owner.state.Running {
		return
	}
	steps := make([]JobStep, 0, len(keys))
	for _, key := range keys {
		steps = append(steps, JobStep{Key: key, Label: jobStepLabels[key]})
	}
	e.owner.state.Steps = steps
}

// beginStep ends the running step as done and begins key. A key the job did
// not plan changes nothing, so shared code (synchronizeEnvironment) can name
// its steps whichever job runs it.
func (e *jobExecution) beginStep(key string) {
	e.owner.mu.Lock()
	defer e.owner.mu.Unlock()
	if e.id != "" && e.owner.state.ID == e.id {
		e.owner.beginStepLocked(key)
	}
}

func (m *jobManager) beginStepLocked(key string) {
	if !m.state.Running {
		return
	}
	if key == gpuStepsDone {
		m.endGPUStepsLocked()
		return
	}
	m.beginGPUStepsLocked(key)
	at := -1
	for i, step := range m.state.Steps {
		if step.Key == key {
			at = i
		}
	}
	if at < 0 || m.state.Steps[at].State != "" {
		return
	}
	now := time.Now()
	// Copy on write: a snapshot handed out earlier keeps its own list.
	steps := append([]JobStep(nil), m.state.Steps...)
	for i := range steps {
		if steps[i].State == "running" {
			steps[i].State, steps[i].ended = "done", now
		}
	}
	steps[at].State, steps[at].started = "running", now
	m.state.Steps = steps
	m.state.outputAt = now
	if message := jobStepMessages[key]; message != "" {
		m.state.Message = message
		m.state.Stage = jobStage(m.state.Kind, message)
		m.log.progress(m.state)
	}
}

// stepLine reads a CAGE_STEP line from the job's output. Called with m.mu
// held, from the output consumer.
func (m *jobManager) stepLine(line string) bool {
	key, ok := strings.CutPrefix(strings.TrimSpace(line), jobStepMarker)
	if !ok {
		return false
	}
	m.beginStepLocked(strings.TrimSpace(key))
	return true
}

// finishStepsLocked closes the running step as the job ends.
func (m *jobManager) finishStepsLocked(succeeded bool) {
	now := time.Now()
	m.state.ended = now
	m.gpuSteps = false
	if len(m.state.Steps) == 0 {
		return
	}
	// A job that succeeded without a planned step (the network check while
	// the network is paused) lists only what ran; a failed one keeps the
	// steps it never reached (contract audit 12-14).
	steps := make([]JobStep, 0, len(m.state.Steps))
	for _, step := range m.state.Steps {
		if step.State == "running" {
			step.State, step.ended = "failed", now
			if succeeded {
				step.State = "done"
			}
		}
		if succeeded && step.State == "" {
			continue
		}
		steps = append(steps, step)
	}
	m.state.Steps = steps
}

// withTimes fills the durations of a job copy as of now.
func (job Job) withTimes(now time.Time) Job {
	if job.started.IsZero() {
		return job
	}
	end := now
	if !job.Running && !job.ended.IsZero() {
		end = job.ended
	}
	job.ElapsedMs = end.Sub(job.started).Milliseconds()
	if job.Running && !job.outputAt.IsZero() {
		job.QuietMs = now.Sub(job.outputAt).Milliseconds()
	}
	if len(job.Steps) > 0 {
		steps := append([]JobStep(nil), job.Steps...)
		for i := range steps {
			switch {
			case steps[i].started.IsZero():
			case steps[i].ended.IsZero():
				steps[i].Ms = now.Sub(steps[i].started).Milliseconds()
			default:
				steps[i].Ms = steps[i].ended.Sub(steps[i].started).Milliseconds()
			}
		}
		job.Steps = steps
	}
	return job
}
