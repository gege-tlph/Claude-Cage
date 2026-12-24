package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/desktop"
)

// Approval in the Cage lite window (upstream 0a89cd51, 28fe7ad9, dda5db38,
// 70de0628): the question goes to the trusted window over an event stream,
// and the window answers it. Only the window may: the host agent channel
// carries the same cookie and is refused. Without a window, or once it has
// been gone for uiApprovalDisconnectGrace, the caller falls back to the
// system dialog.

const (
	uiApprovalDisconnectGrace = 2 * time.Second
	uiApprovalHeartbeat       = 20 * time.Second
)

var (
	errApprovalNotFound         = errors.New("授权请求已结束")
	errApprovalAlwaysNotAllowed = errors.New("此请求不支持始终允许")
)

// uiApprovalRequest is what the window shows for one question: the facts the
// host checked, each as it is. Kind is "command" or "tool"; Target is
// "local" (this computer's Claude), "remote" (a remote host's Claude, on the
// remote host) or "remote_to_local" (a remote host using a plugin on this
// computer). A host-mode file tool comes as a tool of the commands plugin,
// with Path and the text it writes.
type uiApprovalRequest struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Target      string `json:"target"`
	HostName    string `json:"host_name,omitempty"`
	Project     string `json:"project,omitempty"`
	ProjectName string `json:"project_name,omitempty"`
	Dir         string `json:"dir,omitempty"`
	Shell       string `json:"shell,omitempty"`
	Command     string `json:"command,omitempty"`
	Stdin       string `json:"stdin,omitempty"`
	Options     string `json:"options,omitempty"`
	// Background says the command goes on after the call returns, for up
	// to TimeLimit seconds.
	Background  bool     `json:"background,omitempty"`
	TimeLimit   int      `json:"time_limit,omitempty"`
	Plugin      string   `json:"plugin,omitempty"`
	Tool        string   `json:"tool,omitempty"`
	Arguments   string   `json:"arguments,omitempty"`
	Path        string   `json:"path,omitempty"`
	Summary     string   `json:"summary,omitempty"`
	Content     string   `json:"content,omitempty"`
	OldText     string   `json:"old_text,omitempty"`
	NewText     string   `json:"new_text,omitempty"`
	Permissions []string `json:"permissions,omitempty"`
	FromView    bool     `json:"from_view,omitempty"`
	// Note is a sentence shown before the facts.
	Note string `json:"note,omitempty"`
	// ForceAsk is a request asked about every time: no "always allow".
	ForceAsk bool `json:"force_ask,omitempty"`
	// Queued is how many more requests wait behind this one.
	Queued     int   `json:"queued,omitempty"`
	TimeoutSec int   `json:"timeout_sec"`
	ExpiresAt  int64 `json:"expires_at"`
	// toolUse is the tool call asked about, "" when it is not known.
	toolUse string
}

type uiApprovalEvent struct {
	kind     string // "request", "resolved" or "notice"
	request  *uiApprovalRequest
	resolved *uiApprovalResolved
	notice   *uiApprovalNotice
}

// uiApprovalNotice is something the window is told about an answer already
// given, such as an "always allow" that could not be kept.
type uiApprovalNotice struct {
	Text string `json:"text"`
}

// uiApprovalResolved is the end of a question. TabID is the terminal whose
// session asked, for the window to mark when nobody answered in time; empty
// when it is not known, as for Claude Desktop and remote hosts.
type uiApprovalResolved struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
	TabID  string `json:"tab_id,omitempty"`
}

type uiApprovalPending struct {
	request uiApprovalRequest
	reply   chan desktop.Scope
}

// uiApprovalBroker puts one question at a time before the windows that
// subscribed. With no window, ask answers answered=false and the caller
// shows the system dialog.
type uiApprovalBroker struct {
	askMu sync.Mutex

	mu          sync.Mutex
	closed      bool
	subscribers map[chan uiApprovalEvent]struct{}
	active      *uiApprovalPending
	emptySince  chan struct{} // closed when subscribers drop to zero; replaced on subscribe
	grace       time.Duration
	// waiting counts the requests that wait for their turn, the one shown
	// included; see wait.
	waiting int
	// tab names the terminal a tool call came from, "" when it is not known.
	// It is asked when the question ends: the terminal's own word about the
	// call takes another way here than the call, and can come after it.
	tab func(toolUse string) string
}

// resolvedLocked tells the windows that pending is over.
func (b *uiApprovalBroker) resolvedLocked(pending *uiApprovalPending, reason string) {
	resolved := &uiApprovalResolved{ID: pending.request.ID, Reason: reason}
	if b.tab != nil && pending.request.toolUse != "" {
		resolved.TabID = b.tab(pending.request.toolUse)
	}
	b.broadcastLocked(uiApprovalEvent{kind: "resolved", resolved: resolved})
}

func (b *uiApprovalBroker) gracePeriod() time.Duration {
	if b.grace > 0 {
		return b.grace
	}
	return uiApprovalDisconnectGrace
}

func (b *uiApprovalBroker) subscribe() (<-chan uiApprovalEvent, func()) {
	ch := make(chan uiApprovalEvent, 8)
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	if b.subscribers == nil {
		b.subscribers = map[chan uiApprovalEvent]struct{}{}
	}
	if len(b.subscribers) == 0 {
		b.emptySince = make(chan struct{})
	}
	b.subscribers[ch] = struct{}{}
	if b.active != nil {
		req := b.active.request
		ch <- uiApprovalEvent{kind: "request", request: &req}
	}
	b.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			b.mu.Lock()
			if _, ok := b.subscribers[ch]; ok {
				delete(b.subscribers, ch)
				close(ch)
				if len(b.subscribers) == 0 && b.emptySince != nil {
					select {
					case <-b.emptySince:
					default:
						close(b.emptySince)
					}
				}
			}
			b.mu.Unlock()
		})
	}
}

func (b *uiApprovalBroker) broadcastLocked(ev uiApprovalEvent) {
	for ch := range b.subscribers {
		select {
		case ch <- ev:
		default:
			// Drop the oldest queued event so the latest is not lost.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- ev:
			default:
			}
		}
	}
}

// wait marks one request as waiting for its turn, until the call it returns.
// A caller marks it before taking its own lock, so the request shown says how
// many wait behind it ("+N").
func (b *uiApprovalBroker) wait() func() {
	b.mu.Lock()
	b.waiting++
	b.queueChangedLocked()
	b.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			b.mu.Lock()
			b.waiting--
			b.queueChangedLocked()
			b.mu.Unlock()
		})
	}
}

func (b *uiApprovalBroker) queueChangedLocked() {
	if b.active == nil || b.closed {
		return
	}
	if queued := max(0, b.waiting-1); queued != b.active.request.Queued {
		b.active.request.Queued = queued
		req := b.active.request
		b.broadcastLocked(uiApprovalEvent{kind: "request", request: &req})
	}
}

func (b *uiApprovalBroker) close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	if b.emptySince != nil {
		select {
		case <-b.emptySince:
		default:
			close(b.emptySince)
		}
	}
	for ch := range b.subscribers {
		close(ch)
		delete(b.subscribers, ch)
	}
	if b.active != nil {
		close(b.active.reply)
		b.active = nil
	}
	b.mu.Unlock()
}

// ask shows req in the windows until one answers or ctx ends. answered is
// false when no window is there to ask, or every window went away for longer
// than the grace period: the caller then asks another way. The end of ctx
// (the wait ran out) is a refusal.
func (b *uiApprovalBroker) ask(ctx context.Context, req uiApprovalRequest) (desktop.Scope, bool) {
	b.askMu.Lock()
	defer b.askMu.Unlock()

	if ctx.Err() != nil {
		return desktop.Deny, true
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return desktop.Deny, true
	}
	if len(b.subscribers) == 0 {
		b.mu.Unlock()
		return desktop.Deny, false
	}
	now := time.Now()
	timeout := hostApprovalWait
	if deadline, ok := ctx.Deadline(); ok {
		if rem := time.Until(deadline); rem > 0 && rem < timeout {
			timeout = rem
		}
	}
	req.ID = randomToken()[:24]
	req.TimeoutSec = max(1, int(timeout.Round(time.Second)/time.Second))
	req.ExpiresAt = now.Add(timeout).UnixMilli()
	req.Queued = max(0, b.waiting-1)
	if len(req.Permissions) > 0 {
		req.Permissions = append([]string(nil), req.Permissions...)
	}

	pending := &uiApprovalPending{
		request: req,
		reply:   make(chan desktop.Scope, 1),
	}
	b.active = pending
	emptyCh := b.emptySince
	copyReq := req
	b.broadcastLocked(uiApprovalEvent{kind: "request", request: &copyReq})
	b.mu.Unlock()

	clearPending := func(reason string) {
		b.mu.Lock()
		if b.active == pending {
			b.active = nil
			b.resolvedLocked(pending, reason)
		}
		b.mu.Unlock()
	}

	var graceTimer *time.Timer
	var graceCh <-chan time.Time
	stopGrace := func() {
		if graceTimer != nil {
			graceTimer.Stop()
			graceTimer = nil
			graceCh = nil
		}
	}
	defer stopGrace()

	for {
		select {
		case scope, ok := <-pending.reply:
			if !ok {
				return desktop.Deny, true
			}
			clearPending("answered")
			return scope, true
		case <-ctx.Done():
			reason := "canceled"
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				reason = "expired"
			}
			clearPending(reason)
			return desktop.Deny, true
		case <-emptyCh:
			// Every window's stream closed. Wait briefly in case the window
			// is reloading before falling back to the system dialog.
			emptyCh = nil
			b.mu.Lock()
			closed := b.closed
			hasSubs := len(b.subscribers) > 0
			if hasSubs {
				emptyCh = b.emptySince
			}
			b.mu.Unlock()
			if closed {
				clearPending("closed")
				return desktop.Deny, true
			}
			if !hasSubs && graceTimer == nil {
				graceTimer = time.NewTimer(b.gracePeriod())
				graceCh = graceTimer.C
			}
		case <-graceCh:
			stopGrace()
			b.mu.Lock()
			if !b.closed && len(b.subscribers) > 0 {
				emptyCh = b.emptySince
				b.mu.Unlock()
				continue
			}
			b.mu.Unlock()
			clearPending("disconnected")
			return desktop.Deny, false
		}
	}
}

// notice tells the windows text about an answer already given. It reports
// whether a window was there to tell.
func (b *uiApprovalBroker) notice(text string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || len(b.subscribers) == 0 {
		return false
	}
	b.broadcastLocked(uiApprovalEvent{kind: "notice", notice: &uiApprovalNotice{Text: text}})
	return true
}

func (b *uiApprovalBroker) respond(id string, scope desktop.Scope) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.active == nil || b.active.request.ID != id {
		return errApprovalNotFound
	}
	if b.active.request.ForceAsk && scope == desktop.Always {
		return errApprovalAlwaysNotAllowed
	}
	pending := b.active
	b.active = nil
	b.resolvedLocked(pending, "answered")
	select {
	case pending.reply <- scope:
	default:
	}
	return nil
}

// approvalFromWindow reports a request from the Cage lite window itself. The
// host agent channel carries the same trusted cookie, and automation must not
// be able to read or answer a question meant for the person at the window.
func (s *Server) approvalFromWindow(r *http.Request) bool {
	return s.hasTrustedView(r) && requestInitiator(r) != jobInitiatorAgent
}

func (s *Server) hostApprovalEvents(w http.ResponseWriter, r *http.Request) {
	if !s.approvalFromWindow(r) {
		http.Error(w, "请在本机 Cage lite 窗口处理授权请求", http.StatusForbidden)
		return
	}
	controller := http.NewResponseController(w)
	defer func() {
		if r.Context().Err() == nil {
			_ = controller.SetWriteDeadline(time.Time{})
		}
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")

	events, unsubscribe := s.uiApprovals.subscribe()
	defer unsubscribe()

	writeSSE := func(chunk string) error {
		_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := w.Write([]byte(chunk)); err != nil {
			return err
		}
		return controller.Flush()
	}
	if err := writeSSE(": connected\n\nretry: 500\n\n"); err != nil {
		return
	}
	life := s.lifetimeContext()
	ticker := time.NewTicker(uiApprovalHeartbeat)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-life.Done():
			return
		case <-ticker.C:
			if err := writeSSE(": heartbeat\n\n"); err != nil {
				return
			}
		case ev, ok := <-events:
			if !ok {
				return
			}
			var payload []byte
			var err error
			switch ev.kind {
			case "request":
				payload, err = json.Marshal(ev.request)
			case "resolved":
				payload, err = json.Marshal(ev.resolved)
			case "notice":
				payload, err = json.Marshal(ev.notice)
			default:
				continue
			}
			if err != nil {
				continue
			}
			if err := writeSSE("event: " + ev.kind + "\ndata: " + string(payload) + "\n\n"); err != nil {
				return
			}
		}
	}
}

func (s *Server) hostApprovalRespond(w http.ResponseWriter, r *http.Request) {
	if !s.approvalFromWindow(r) {
		http.Error(w, "请在本机 Cage lite 窗口处理授权请求", http.StatusForbidden)
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" || strings.Contains(id, "/") {
		http.Error(w, "授权请求标识无效", http.StatusBadRequest)
		return
	}
	var body struct {
		Scope string `json:"scope"`
	}
	if !readJSON(w, r, &body, 4<<10) {
		return
	}
	scope, ok := parseApprovalScope(strings.TrimSpace(body.Scope))
	if !ok {
		http.Error(w, "授权选项无效", http.StatusBadRequest)
		return
	}
	if err := s.uiApprovals.respond(id, scope); err != nil {
		switch {
		case errors.Is(err, errApprovalNotFound):
			http.Error(w, err.Error(), http.StatusNotFound)
		case errors.Is(err, errApprovalAlwaysNotAllowed):
			http.Error(w, err.Error(), http.StatusBadRequest)
		default:
			requestError(w, err)
		}
		return
	}
	jsonReply(w, map[string]bool{"ok": true})
}
