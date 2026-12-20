package workbench

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// Opening and closing a plugin desktop application touch its own display
// service alone, so they run beside the workbench's job, one at a time per
// application. Install, update and remove stay jobs (desktop_apps.go). The
// application's status reply reports the operation (desktopAppState Busy,
// Action, Message, Error, Failure), and its page shows the outcome.

// desktopAppSessionAllowedDuringJob reports whether opening or closing the
// application target may run beside job: refused while the environment
// stops, restarts or changes, and while this application has a job of its
// own.
func desktopAppSessionAllowedDuringJob(job Job, target string) bool {
	if !job.Running {
		return true
	}
	switch job.Kind {
	case "desktop-app-install", "desktop-app-update", "desktop-app-repair", "desktop-app-remove", "desktop-app-clear":
		return job.Target != "" && job.Target != target
	case "claude-desktop-install", "claude-desktop-update", "claude-desktop-repair", "claude-desktop-start", "claude-desktop-stop",
		"desktop-instance-start", "desktop-instance-stop",
		"environment-tools", "tailscale-install",
		"safety", "network-recovery", "proxy", "proxy-update", "proxy-network", "project":
		return true
	default:
		return false
	}
}

type desktopAppOp struct {
	id      string
	action  string
	running bool
	message string
	failure *usererror.Failure
	cancel  context.CancelFunc
	done    chan struct{}
	// aborted: canceled by a job on the application (maintain), which waits
	// until the opening's guest unit is stopped as well.
	aborted bool
}

// desktopAppOpReply answers 打开 and 关闭: Local marks an operation outside
// the job queue, followed through the application's status.
type desktopAppOpReply struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Target  string `json:"target"`
	Running bool   `json:"running"`
	Message string `json:"message"`
	Local   bool   `json:"local"`
}

// desktopAppOpStatus is what the status reply carries of the application's
// last operation: one in flight, or the failure of the last one.
type desktopAppOpStatus struct {
	id      string
	busy    bool
	action  string
	message string
	failure *usererror.Failure
}

type desktopAppOpManager struct {
	mu  sync.Mutex
	ops map[string]*desktopAppOp
	// held names, by application, the job changing it or its data
	// (maintain): no opening or closing starts until it ends.
	held   map[string]*desktopAppHold
	closed bool
}

type desktopAppHold struct{ action string }

func (m *desktopAppOpManager) snapshot(appID string) desktopAppOpStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	op := m.ops[appID]
	switch {
	case op == nil:
		return desktopAppOpStatus{}
	case op.running:
		return desktopAppOpStatus{id: op.id, busy: true, action: op.action, message: op.message}
	case op.failure != nil:
		copied := *op.failure
		copied.Tools = append([]string(nil), op.failure.Tools...)
		return desktopAppOpStatus{id: op.id, action: op.action, failure: &copied}
	}
	return desktopAppOpStatus{}
}

func (m *desktopAppOpManager) clearError(appID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if op := m.ops[appID]; op != nil && !op.running {
		op.failure = nil
	}
}

// maintain holds the application for a job that changes it or its data
// (action: install, update, repair, remove or clear). Under the same lock
// that registers an opening or closing, it first refuses new ones, then
// cancels the one in flight; it returns once that one has ended, an opening
// with its guest unit stopped. release ends the hold once the job is done
// with the application, its data cleared included.
func (m *desktopAppOpManager) maintain(appID, action string) (release func()) {
	hold := &desktopAppHold{action: action}
	m.mu.Lock()
	if m.held == nil {
		m.held = make(map[string]*desktopAppHold)
	}
	m.held[appID] = hold
	var done chan struct{}
	if op := m.ops[appID]; op != nil && op.running {
		op.aborted = true
		op.cancel()
		done = op.done
	}
	m.mu.Unlock()
	if done != nil {
		<-done
	}
	m.clearError(appID)
	var once sync.Once
	return func() {
		once.Do(func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.held[appID] == hold {
				delete(m.held, appID)
			}
		})
	}
}

// desktopAppHeldMessage refuses an opening or closing while a job changes
// the application.
func desktopAppHeldMessage(title, action string) error {
	switch action {
	case "install":
		return fmt.Errorf("%s 正在安装，请稍候", title)
	case "update":
		return fmt.Errorf("%s 正在更新，请稍候", title)
	case "repair":
		return fmt.Errorf("%s 正在修复，请稍候", title)
	case "remove":
		return fmt.Errorf("%s 正在卸载，请稍候", title)
	case "clear":
		return fmt.Errorf("正在清除 %s 的数据，请稍候", title)
	}
	return errJobBusy
}

// cancelAll ends every operation: the environment is stopping.
func (m *desktopAppOpManager) cancelAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, op := range m.ops {
		if op.running {
			op.cancel()
		} else {
			op.failure = nil
		}
	}
}

// close ends every operation and refuses new ones: the workbench is closing.
func (m *desktopAppOpManager) close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	for _, op := range m.ops {
		if op.running {
			op.cancel()
		}
	}
}

// start runs action ("start" or "stop") on the application in the
// background. The same action already in flight is answered with that
// operation; the other one, or a job that may not run beside it, is refused.
// abort, when set, runs after run if a job on the application canceled it
// (maintain), before that job goes on.
func (m *desktopAppOpManager) start(s *Server, target desktopAppTarget, action string, run func(context.Context) error, abort func()) (desktopAppOpReply, int, error) {
	title := target.app.Title
	if job := s.jobs.snapshot(); !desktopAppSessionAllowedDuringJob(job, target.key()) {
		return desktopAppOpReply{}, http.StatusConflict, errJobBusy
	}
	activity, finish, err := s.beginActivity(context.Background())
	if err != nil {
		return desktopAppOpReply{}, http.StatusServiceUnavailable, err
	}
	message := "正在关闭 " + title + "…"
	if action == "start" {
		message = "正在打开 " + title + "…"
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		finish()
		return desktopAppOpReply{}, http.StatusServiceUnavailable, errJobsClosed
	}
	if hold := m.held[target.id]; hold != nil {
		m.mu.Unlock()
		finish()
		return desktopAppOpReply{}, http.StatusConflict, desktopAppHeldMessage(title, hold.action)
	}
	if existing := m.ops[target.id]; existing != nil && existing.running {
		m.mu.Unlock()
		finish()
		if existing.action == action {
			return desktopAppOpReply{ID: existing.id, Kind: "desktop-app-" + action, Target: target.key(), Running: true, Message: existing.message, Local: true}, http.StatusOK, nil
		}
		if existing.action == "stop" {
			return desktopAppOpReply{}, http.StatusConflict, fmt.Errorf("%s 正在关闭，请稍候", title)
		}
		return desktopAppOpReply{}, http.StatusConflict, fmt.Errorf("%s 正在打开，请稍候", title)
	}
	if m.ops == nil {
		m.ops = make(map[string]*desktopAppOp)
	}
	ctx, cancel := context.WithCancel(activity)
	op := &desktopAppOp{id: randomToken()[:12], action: action, running: true, message: message, cancel: cancel, done: make(chan struct{})}
	m.ops[target.id] = op
	m.mu.Unlock()

	go func() {
		defer func() {
			cancel()
			close(op.done)
			finish()
		}()
		runErr := run(ctx)
		m.mu.Lock()
		aborted := op.aborted
		m.mu.Unlock()
		if aborted && abort != nil {
			abort()
		}
		failure := desktopAppOpFailure(title, action, runErr)
		if failure != nil {
			diagnostics.Log("error", "desktop-app", fmt.Sprintf("%s %s: %v", target.id, action, runErr))
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.ops[target.id] != op {
			return
		}
		op.running = false
		op.message = ""
		op.failure = failure
	}()
	return desktopAppOpReply{ID: op.id, Kind: "desktop-app-" + action, Target: target.key(), Running: true, Message: message, Local: true}, http.StatusOK, nil
}

// desktopAppOpFailure is what the page shows of an operation's error: none
// when it was canceled, else the failure in the interface's format.
func desktopAppOpFailure(title, action string, err error) *usererror.Failure {
	if err == nil || errors.Is(err, context.Canceled) {
		return nil
	}
	if f, ok := usererror.AsFailure(err); ok {
		copied := *f
		copied.Tools = append([]string(nil), f.Tools...)
		return &copied
	}
	if action == "stop" {
		return usererror.Unrecognized("关闭 "+title, lastErrorLine(err.Error()), "重启环境", err, usererror.ToolRestart, usererror.ToolDiagnostics)
	}
	return usererror.Unrecognized("打开 "+title, lastErrorLine(err.Error()), "重新打开", err, usererror.ToolOpenApp, usererror.ToolDiagnostics)
}
