package workbench

import (
	"context"
	"errors"
	"fmt"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"runtime/debug"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	jobInitiatorHeader  = "X-Cage-Initiator"
	jobInitiatorAgent   = "agent"
	jobInitiatorDesktop = "desktop"
	jobInitiatorSetup   = "setup"
)

// ProxyImportResult counts what an import or update took. The skipped nodes
// themselves stay in proxy.status, out of every status poll.
type ProxyImportResult struct {
	SourceID string `json:"source_id"`
	Imported int    `json:"imported"`
	Skipped  int    `json:"skipped"`
}

type Job struct {
	ProxyImport *ProxyImportResult `json:"proxy_import,omitempty"`
	// ProxyCheckPending: the route was applied with the environment stopped;
	// its network check runs when the environment starts.
	ProxyCheckPending  bool           `json:"proxy_check_pending,omitempty"`
	Canceled           bool           `json:"canceled,omitempty"`
	NetworkCheckFailed bool           `json:"network_check_failed,omitempty"`
	SettingsSaved      bool           `json:"settings_saved,omitempty"`
	SetupProgress      *SetupProgress `json:"setup_progress,omitempty"`
	ID                 string         `json:"id"`
	Kind               string         `json:"kind"`
	Target             string         `json:"target,omitempty"` // a plugin desktop application's job: "<plugin>/<app>"; an account browser's: its display
	Initiator          string         `json:"initiator,omitempty"`
	Running            bool           `json:"running"`
	Message            string         `json:"message"`
	Error              string         `json:"error,omitempty"`
	Recovery           string         `json:"recovery,omitempty"`
	Workspace          string         `json:"workspace,omitempty"`
	Log                string         `json:"log,omitempty"`
	// SupersededBy names the job that replaced this one; a running job
	// replaced by a stop is recorded as canceled.
	SupersededBy string `json:"superseded_by,omitempty"`
	// CanceledBy names the initiator ("agent", "desktop", "setup") that
	// canceled or superseded this job.
	CanceledBy string `json:"canceled_by,omitempty"`
	// Stage is the short name of the current step for the status bar; the
	// message goes to the operation log (job_stage.go).
	Stage string `json:"stage,omitempty"`
	// Failure is the failure in three lines (level, reason, next step,
	// tools) when the error carries one; Error stays its joined text.
	Failure *usererror.Failure `json:"failure,omitempty"`
	// Steps, ElapsedMs and QuietMs: job_steps.go. QuietMs is how long no
	// output came, while the job runs.
	Steps     []JobStep `json:"steps,omitempty"`
	ElapsedMs int64     `json:"elapsed_ms,omitempty"`
	QuietMs   int64     `json:"quiet_ms,omitempty"`
	// StageMs is how long the running job has said the same message: the
	// step under way, whatever the ones before it took.
	StageMs int64 `json:"stage_ms,omitempty"`
	// A failed core start rolls back to this revision. Only its stopped
	// proxy may use this job's error as the reason it is offline.
	stoppedProxyRevision string
	started              time.Time
	ended                time.Time
	outputAt             time.Time
	stageAt              time.Time
}

var (
	errJobBusy    = errors.New("另一个操作仍在进行，请稍候")
	errJobsClosed = errors.New("后台正在更新，请重新打开 Cage lite。")
)

// jobManager owns accepted work independently of HTTP requests. The operation
// lock is shared with synchronous workbench operations and monitoring.
type jobManager struct {
	mu           sync.Mutex
	state        Job
	previous     Job
	cancel       context.CancelFunc
	cancelBy     string
	active       *jobExecution
	afterSuccess func() error
	// decorate adds to a failure what only the server knows (the Ferry
	// restore tool). It must not call this manager or acquire Server.mu.
	decorate func(*usererror.Failure)
	// ended hears of every job that ended, with the step it was at. The same
	// limits as for decorate.
	ended   func(job Job, stage string)
	closed  bool
	workers sync.WaitGroup
	log     jobLog
	// gpuSteps: the running job's step list is the one a guest script began
	// (job_steps.go gpuSteps); gpuStepsResume is the job's message before.
	gpuSteps       bool
	gpuStepsResume string
}

// prepare runs synchronously only for a new admission. Neither prepare nor
// afterSuccess may call this manager. afterSuccess must not acquire Server.mu:
// submission can hold Server.mu while waiting for the manager's lock.
func (m *jobManager) submit(operation sync.Locker, kind string, pauseVersion uint64, prepare func() error, afterSuccess func() error, run func() error) (Job, error) {
	return m.submitWithInitiator(operation, kind, "", pauseVersion, prepare, afterSuccess, run)
}

func (m *jobManager) submitWithInitiator(operation sync.Locker, kind, initiator string, pauseVersion uint64, prepare func() error, afterSuccess func() error, run func() error) (Job, error) {
	return m.submitWithInitiatorTarget(operation, kind, "", initiator, pauseVersion, prepare, afterSuccess, run)
}

func (m *jobManager) submitWithInitiatorTarget(operation sync.Locker, kind, target, initiator string, pauseVersion uint64, prepare func() error, afterSuccess func() error, run func() error) (Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return Job{}, errJobsClosed
	}
	if m.state.Running {
		if kind == "stop" && m.state.Kind == "stop" {
			// Logout can join a pending stop and request account locking once
			// that same stop succeeds. A plain repeated stop cannot undo it.
			if afterSuccess != nil {
				m.afterSuccess = afterSuccess
			}
			return m.state, nil
		}
		if kind != "stop" {
			return Job{}, fmt.Errorf("%w：当前正在%s。请等待完成，或先停止当前操作。", errJobBusy, jobName(m.state.Kind))
		}
	}
	if prepare != nil {
		if err := prepare(); err != nil {
			return Job{}, err
		}
	}
	if m.cancel != nil {
		if m.cancelBy == "" && initiator != "" {
			m.cancelBy = initiator
		}
		m.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.afterSuccess = afterSuccess
	previous := m.state
	if previous.Canceled && previous.CanceledBy == "" && m.cancelBy != "" {
		previous.CanceledBy = m.cancelBy
	}
	m.cancelBy = ""
	started := time.Now()
	m.state = Job{ID: randomToken()[:12], Kind: kind, Target: target, Initiator: initiator, Running: true, Message: "正在准备…", Stage: jobName(kind), started: started, outputAt: started, stageAt: started}
	m.previous = supersededJob(previous, m.state)
	m.log.begin(m.previous, m.state)
	execution := &jobExecution{owner: m, id: m.state.ID, ctx: ctx, pauseVersion: pauseVersion, shared: sharedJobKind(kind)}
	execution.log = diagnostics.NewStreamWithConsumer(diagnostics.Default(), "task/"+kind, "info", func(line string) {
		if m.state.ID == execution.id {
			m.state.Log += line
			if len(m.state.Log) > 24000 {
				m.state.Log = m.state.Log[len(m.state.Log)-24000:]
			}
		}
	}, func(line string) bool {
		if m.state.ID == execution.id {
			m.state.outputAt = time.Now()
			if strings.TrimSpace(line) == gpuRestartMarker {
				execution.gpuRestart = true
				return true
			}
			if state, ok := strings.CutPrefix(strings.TrimSpace(line), gpuStateMarker); ok && (state == "on" || state == "off") {
				execution.gpuDisplay = state
				return true
			}
			if m.stepLine(line) {
				return true
			}
			if previous := m.state.SetupProgress; previous != nil && installSteps(previous.Phase) != nil {
				if p := parseDesktopInstallProgress(line, previous); p != nil {
					m.state.SetupProgress = p
					execution.progressUpdated = time.Now()
					// Each step once in the operation log.
					if p.Label != previous.Label {
						m.log.add(m.state, p.Label, "")
					}
				}
				return desktopInstallStatusLine(line)
			}
			if m.state.SetupProgress != nil {
				if p := nextSetupProgress(line, m.state.SetupProgress); p != nil {
					previous := m.state.SetupProgress
					if p.System == "" {
						p.System = previous.System
					}
					now := time.Now()
					if p.Operation != "verify" && p.Label == previous.Label && p.Total == previous.Total && p.Received != nil && previous.Received != nil && *p.Received >= *previous.Received && !execution.progressUpdated.IsZero() {
						p.BytesPerSecond = transferRate(*p.Received-*previous.Received, now.Sub(execution.progressUpdated), previous.BytesPerSecond)
					}
					execution.progressUpdated = now
					m.state.SetupProgress = p
					if strings.HasPrefix(line, "CAGE_") {
						return true
					}
				}
			}
		}
		return false
	})
	if initiator != "" {
		diagnostics.Log("info", "task", kind+" started ("+initiator+")")
	} else {
		diagnostics.Log("info", "task", kind+" started")
	}
	m.workers.Add(1)
	go func() {
		defer m.workers.Done()
		defer cancel()
		operation.Lock()
		defer operation.Unlock()
		m.mu.Lock()
		if m.state.ID != execution.id {
			m.mu.Unlock()
			return
		}
		if ctx.Err() != nil {
			m.finishLocked(execution, ctx.Err())
			m.mu.Unlock()
			return
		}
		m.active = execution
		m.mu.Unlock()
		err := func() (err error) {
			defer func() {
				if failure := recover(); failure != nil {
					diagnostics.Log("error", "task", fmt.Sprintf("panic: %v\n%s", failure, debug.Stack()))
					panic(failure)
				}
			}()
			return run()
		}()
		m.mu.Lock()
		defer m.mu.Unlock()
		m.finishLocked(execution, err)
	}()
	return m.state, nil
}

// Progress lines read from one pipe buffer arrive microseconds apart. Such an
// interval measures nothing, and a zero one gives +Inf or NaN, which JSON
// cannot encode; keep the earlier rate instead.
func transferRate(bytes int64, elapsed time.Duration, previous float64) float64 {
	if elapsed < 50*time.Millisecond {
		return previous
	}
	return float64(bytes) / elapsed.Seconds()
}

func (m *jobManager) finishLocked(execution *jobExecution, err error) {
	if execution.log != nil {
		_ = execution.log.Close()
	}
	if m.active == execution {
		m.active = nil
	}
	if m.state.ID != execution.id {
		return
	}
	if err == nil {
		err = execution.ctx.Err()
	}
	if err == nil && m.afterSuccess != nil {
		err = m.afterSuccess()
	}
	m.cancel, m.afterSuccess = nil, nil
	cancelBy := m.cancelBy
	m.cancelBy = ""
	m.state.Running = false
	m.finishStepsLocked(err == nil)
	stage := jobStuckAt(m.state)
	switch {
	case errors.Is(err, context.Canceled):
		m.state.Canceled = true
		if m.state.CanceledBy == "" && cancelBy != "" {
			m.state.CanceledBy = cancelBy
		}
		m.state.Message = "已取消"
		if m.state.SettingsSaved {
			m.state.Message = "设置已保存，后续操作已取消"
		}
		if m.state.CanceledBy != "" {
			diagnostics.Log("info", "task", m.state.Kind+" canceled ("+m.state.CanceledBy+")")
		} else {
			diagnostics.Log("info", "task", m.state.Kind+" canceled")
		}
	case err != nil:
		m.state.stoppedProxyRevision = execution.stoppedProxyRevision
		// The failure's own copy goes to the job; the original keeps the
		// wrappers (network check, project share) the checks below look for.
		original := err
		// A wrapper that adds its own words (「静态 IP 基准未保存…：」) keeps
		// the joined text; only an error that reads as the failure is shown
		// in three lines.
		if failure, ok := usererror.AsFailure(err); ok && err.Error() == failure.Error() {
			copied := *failure
			copied.StuckAt(stuckStep(m.state))
			if m.decorate != nil {
				m.decorate(&copied)
			}
			m.state.Failure = &copied
			err = &copied
		}
		m.state.Error = usererror.Display(jobName(m.state.Kind), err, "打开“操作日志”查看失败记录；仍无法处理时，"+failureHelp).Error()
		var projectFailure *projectShareError
		if errors.As(original, &projectFailure) {
			m.state.Recovery = projectFailure.Recovery
			m.state.Workspace = projectFailure.Path
		}
		var routeRemoved *managedproxy.RouteRemovedError
		if errors.As(original, &routeRemoved) {
			m.state.Recovery = "proxy-route-removed"
		}
		var recoveryFailure *jobRecoveryError
		if m.state.Recovery == "" && errors.As(original, &recoveryFailure) {
			m.state.Recovery = recoveryFailure.Recovery
		}
		m.state.Message = jobNameBefore(m.state.Kind) + "失败"
		var networkFailure networkCheckError
		var draftPending staticDraftPendingError
		if (m.state.Kind == "start" || m.state.Kind == "rebuild") && errors.As(original, &networkFailure) {
			m.state.NetworkCheckFailed = true
			m.state.Message = "环境已启动，联网检查未通过"
		} else if m.state.SettingsSaved {
			m.state.Message = "设置已保存，等待环境恢复"
			if errors.As(original, &draftPending) {
				m.state.Message = "已保存待验证的静态 IP"
			} else if errors.As(original, &networkFailure) {
				m.state.Message = "设置已保存，环境已启动，联网检查未通过"
			}
		}
		diagnostics.Log("error", "task", fmt.Sprintf("%s: %v; cause=%s", m.state.Kind, err, usererror.Causes(err)))
	default:
		m.state.Message = "已完成"
		if m.state.SettingsSaved {
			m.state.Message = "设置已应用"
		}
		if m.state.Kind == "proxy" {
			m.state.ProxyImport = execution.proxyImport
			m.state.ProxyCheckPending = execution.proxyCheckPending
			if r := m.state.ProxyImport; r != nil && r.Skipped > 0 {
				m.state.Message = fmt.Sprintf("已导入 %d 个节点，跳过 %d 个", r.Imported, r.Skipped)
			} else if m.state.ProxyCheckPending {
				m.state.Message = "节点已应用；启动环境后完成联网检查"
			}
		}
		diagnostics.Log("info", "task", m.state.Kind+" completed")
	}
	m.state.Stage = finishedStage(m.state)
	m.log.end(m.state)
	if m.ended != nil {
		m.ended(m.state, stage)
	}
}

func jobName(kind string) string {
	names := map[string]string{
		"rebuild": "重建本机虚拟机",
		"start":   "启动环境", "stop": "停止环境", "setup": "准备环境", "settings": "应用设置", "project": "连接项目文件夹", "storage": "迁移环境目录", "restore": "恢复配置", "resources": "应用资源配置", "safety": "检查联网条件", "network-recovery": "恢复联网", "proxy": "应用代理节点", "proxy-update": "更新订阅", "proxy-network": "恢复代理连接", "environment-update": "更新环境组件", "environment-tools": "更新环境工具", "claude-desktop-install": "安装 Claude Desktop", "claude-desktop-update": "更新 Claude Desktop", "claude-desktop-repair": "修复 Claude Desktop", "claude-desktop-start": "打开 Claude Desktop", "claude-desktop-stop": "关闭 Claude Desktop", "claude-desktop-remove": "卸载 Claude Desktop", "claude-desktop-clear": "清除 Claude Desktop 的数据", "desktop-instance-reopen": "重新打开 Desktop", "desktop-instance-start": "打开 Claude Desktop",
		"desktop-instance-browser": "打开账号浏览器", "desktop-instance-browser-ip": "打开账号浏览器", "desktop-instance-browser-claude": "打开账号浏览器", "desktop-instance-browser-resume": "返回授权页", "device-reset": "重置环境与换机", "device-reset-restore": "恢复旧环境", deviceImportJob: deviceImportAction, "account-delete": "删除全部数据",
		"desktop-app-install": "安装应用", "desktop-app-update": "更新应用", "desktop-app-repair": "修复应用", "desktop-app-remove": "卸载应用", "desktop-app-clear": "清除应用数据",
	}
	if name := names[kind]; name != "" {
		return name
	}
	return "本次操作"
}

// jobNameBefore is jobName with Chinese text to follow: a name ending in a
// Latin letter or digit (安装 Claude Desktop) keeps a space before it, as the
// rest of the interface writes 「Claude Desktop 已…」.
func jobNameBefore(kind string) string {
	name := jobName(kind)
	if last := name[len(name)-1]; last < utf8.RuneSelf && (unicode.IsLetter(rune(last)) || unicode.IsDigit(rune(last))) {
		return name + " "
	}
	return name
}

// supersededJob keeps the replaced job queryable, so a caller polling its own
// job learns that another submission replaced it instead of losing the record.
func supersededJob(previous, next Job) Job {
	if previous.ID == "" {
		return Job{}
	}
	previous.SupersededBy = next.ID
	if previous.Running {
		previous.Running = false
		previous.Canceled = true
		previous.SetupProgress = nil
		if previous.CanceledBy == "" && next.Initiator != "" {
			previous.CanceledBy = next.Initiator
		}
		previous.Message = "已取消：已被" + jobNameBefore(next.Kind) + "替换"
		if previous.SettingsSaved {
			previous.Message = "设置已保存，后续操作已被" + jobNameBefore(next.Kind) + "取消"
		}
		logMsg := previous.Kind + " canceled; superseded by " + next.Kind
		if previous.CanceledBy != "" {
			logMsg += " (" + previous.CanceledBy + ")"
		}
		diagnostics.Log("info", "task", logMsg)
	} else if previous.Canceled && previous.CanceledBy == "" && next.Initiator != "" {
		previous.CanceledBy = next.Initiator
	}
	return previous
}

// find returns the latest job or the job it replaced.
func (m *jobManager) find(id string) (Job, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, job := range []Job{m.state, m.previous} {
		if id != "" && job.ID == id {
			return job, true
		}
	}
	return Job{}, false
}

func (m *jobManager) snapshot() Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.withTimes(time.Now())
}

// execution returns the operation that is actually running, including an old
// operation that has been cancelled by a stop but has not returned yet. Not a
// shared job's (sharedJobKind): short operations run beside it, and must
// neither end with its context nor write into its log and progress; they get
// the empty execution, as when no job runs. The shared job itself uses
// ownExecution.
func (m *jobManager) execution() *jobExecution {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active != nil && !m.active.shared {
		return m.active
	}
	return &jobExecution{owner: m, ctx: context.Background()}
}

// ownExecution is execution() for the running job's own code, shared or not:
// while its run function runs, the active execution is its own (another job's
// worker becomes active only after this one has returned).
func (m *jobManager) ownExecution() *jobExecution {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active != nil {
		return m.active
	}
	return &jobExecution{owner: m, ctx: context.Background()}
}

func (m *jobManager) cancelRunning() string {
	return m.cancelRunningBy("")
}

func (m *jobManager) cancelRunningBy(source string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.Kind != "stop" && m.cancel != nil {
		if source != "" && m.cancelBy == "" {
			m.cancelBy = source
		}
		m.cancel()
	}
	if m.active != nil {
		return m.active.id
	}
	return ""
}

// cancelRunningKind cancels the running job only when it is of kind, of target
// (jobs that have one) and, when id is given, that very job. The check and the cancel share the manager's
// lock with admission, so a job admitted meanwhile is never the one canceled.
// false: no such job runs, and nothing changed.
func (m *jobManager) cancelRunningKind(kind, target, id, source string) (Job, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.state.Running || m.state.Kind != kind || m.state.Target != target || m.cancel == nil || (id != "" && m.state.ID != id) {
		return Job{}, false
	}
	if source != "" && m.cancelBy == "" {
		m.cancelBy = source
	}
	m.cancel()
	return m.state, true
}

// close seals admission before waiting, so no worker can be added concurrently
// with Wait. Superseded workers are included even while waiting for operation.
func (m *jobManager) close() {
	m.mu.Lock()
	m.closed = true
	if m.cancel != nil {
		if m.cancelBy == "" {
			m.cancelBy = jobInitiatorDesktop
		}
		m.cancel()
	}
	m.mu.Unlock()
	m.workers.Wait()
}

type jobExecution struct {
	owner           *jobManager
	id              string
	ctx             context.Context
	pauseVersion    uint64
	shared          bool // holds the operation lock shared (sharedJobKind)
	log             *diagnostics.Stream
	progressUpdated time.Time
	// savedAnnounced: the first progress after the settings were saved said
	// so; later steps name only themselves.
	savedAnnounced bool
	// gpuRestart: the output carried gpuRestartMarker (takeGPURestart).
	// Guarded by owner.mu.
	gpuRestart bool
	// gpuDisplay: the last gpuStateMarker state (gpuDisplayState). Guarded
	// by owner.mu.
	gpuDisplay string
	// What a proxy job imported and whether its network check waits for the
	// environment; published on success only. Guarded by owner.mu.
	proxyImport       *ProxyImportResult
	proxyCheckPending bool
	// The revision a failed core start rolled back to; published on failure
	// only. Guarded by owner.mu.
	stoppedProxyRevision string
}

func (e *jobExecution) message(message string) {
	e.owner.mu.Lock()
	defer e.owner.mu.Unlock()
	if e.id != "" && e.owner.state.ID == e.id && e.owner.state.Running {
		// That the settings were saved is said once at the start, and again
		// only if the job fails or is canceled (finish, supersede); a job that
		// succeeds ends with 设置已应用.
		if e.owner.state.SettingsSaved && !e.savedAnnounced {
			e.savedAnnounced = true
			message = "设置已保存，" + message
		}
		e.owner.sayLocked(message)
	}
}

// sayLocked sets the running job's message, and its stage with it. The
// step's time (StageMs) goes on through the same message said again.
func (m *jobManager) sayLocked(message string) {
	if message != m.state.Message {
		m.state.stageAt = time.Now()
	}
	m.state.Message = message
	m.state.Stage = jobStage(m.state.Kind, message)
	m.log.progress(m.state)
}

func (e *jobExecution) importedProxySource(src managedproxy.Source) {
	e.owner.mu.Lock()
	defer e.owner.mu.Unlock()
	e.proxyImport = &ProxyImportResult{SourceID: src.ID, Imported: len(src.Nodes), Skipped: len(src.Skipped)}
}

func (e *jobExecution) proxyCoreStopped(revision string) {
	e.owner.mu.Lock()
	defer e.owner.mu.Unlock()
	e.stoppedProxyRevision = revision
}

func (e *jobExecution) proxyCheckWaits() {
	e.owner.mu.Lock()
	defer e.owner.mu.Unlock()
	e.proxyCheckPending = true
}

func (e *jobExecution) settingsSaved() {
	e.owner.mu.Lock()
	defer e.owner.mu.Unlock()
	if e.id != "" && e.owner.state.ID == e.id && e.owner.state.Running {
		e.owner.state.SettingsSaved = true
	}
}

func (e *jobExecution) Write(data []byte) (int, error) {
	e.owner.mu.Lock()
	defer e.owner.mu.Unlock()
	if e.id != "" && e.owner.state.ID == e.id && e.owner.state.Running {
		if e.log != nil {
			_, _ = e.log.Write(data)
		}
	}
	return len(data), nil
}
