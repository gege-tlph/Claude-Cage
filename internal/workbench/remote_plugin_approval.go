package workbench

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Lee-xeo/Claude-Cage/internal/desktop"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/remotehost"
	"golang.org/x/net/http/httpguts"
)

const (
	remoteApprovalProtocol   = "cage-approval-v1"
	remoteApprovalFrameLimit = 64 << 10
	remoteApprovalPingEvery  = 20 * time.Second
)

// remoteApprovalPrompt carries structured call facts from the remote server to
// the connected desktop client. The client validates all strings locally and
// formats its own dialog wording with its locally stored host name.
type remoteApprovalPrompt struct {
	Kind      string `json:"kind"` // "command" or "tool"
	Plugin    string `json:"plugin,omitempty"`
	Tool      string `json:"tool,omitempty"`
	Project   string `json:"project,omitempty"`
	Dir       string `json:"dir,omitempty"`
	Shell     string `json:"shell,omitempty"`
	Command   string `json:"command,omitempty"`
	Arguments string `json:"arguments,omitempty"`
	FromView  bool   `json:"from_view,omitempty"`
	// OnceOnly says the question offers no "always allow"; ForceAsk is
	// upstream's name for the same, sent and read too.
	OnceOnly bool `json:"once_only,omitempty"`
	ForceAsk bool `json:"force_ask,omitempty"`
}

// offersAlways says whether the question for p offers "always allow": for
// every request but one asked about every time.
func (p remoteApprovalPrompt) offersAlways() bool {
	return !p.OnceOnly && !p.ForceAsk
}

type approvalFrame struct {
	Type       string                `json:"type"`
	ID         string                `json:"id,omitempty"`
	Prompt     *remoteApprovalPrompt `json:"prompt,omitempty"`
	TimeoutSec int                   `json:"timeout_sec,omitempty"`
	Scope      string                `json:"scope,omitempty"`
	Answered   bool                  `json:"answered,omitempty"`
}

type approvalReply struct {
	scope    desktop.Scope
	answered bool
}

type remoteApprovalConn struct {
	stream  io.ReadWriteCloser
	writeMu sync.Mutex
	closed  chan struct{}
	once    sync.Once
	mu      sync.Mutex
	pending map[string]chan approvalReply
}

func newRemoteApprovalConn(stream io.ReadWriteCloser) *remoteApprovalConn {
	return &remoteApprovalConn{
		stream:  stream,
		closed:  make(chan struct{}),
		pending: map[string]chan approvalReply{},
	}
}

func (c *remoteApprovalConn) close() {
	c.once.Do(func() {
		close(c.closed)
		_ = c.stream.Close()
		c.mu.Lock()
		for id, ch := range c.pending {
			close(ch)
			delete(c.pending, id)
		}
		c.mu.Unlock()
	})
}

func (c *remoteApprovalConn) send(frame approvalFrame) error {
	data, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	if len(data) > remoteApprovalFrameLimit {
		return errors.New("approval frame too large")
	}
	data = append(data, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	select {
	case <-c.closed:
		return io.ErrClosedPipe
	default:
	}
	_, err = c.stream.Write(data)
	return err
}

func (c *remoteApprovalConn) ask(ctx context.Context, prompt remoteApprovalPrompt) (desktop.Scope, bool) {
	id := randomToken()[:24]
	ch := make(chan approvalReply, 1)
	c.mu.Lock()
	select {
	case <-c.closed:
		c.mu.Unlock()
		return desktop.Deny, false
	default:
		c.pending[id] = ch
	}
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	timeoutSec := int(hostApprovalWait / time.Second)
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := int(time.Until(deadline).Seconds()); remaining > 0 && remaining < timeoutSec {
			timeoutSec = remaining
		}
	}
	if err := c.send(approvalFrame{Type: "ask", ID: id, Prompt: &prompt, TimeoutSec: timeoutSec}); err != nil {
		c.close()
		return desktop.Deny, false
	}

	select {
	case reply, ok := <-ch:
		if !ok {
			return desktop.Deny, false
		}
		return reply.scope, reply.answered
	case <-ctx.Done():
		_ = c.send(approvalFrame{Type: "cancel", ID: id})
		return desktop.Deny, false
	case <-c.closed:
		return desktop.Deny, false
	}
}

func (c *remoteApprovalConn) readLoop() {
	defer c.close()
	scanner := bufio.NewScanner(c.stream)
	scanner.Buffer(make([]byte, 4096), remoteApprovalFrameLimit)
	for scanner.Scan() {
		var frame approvalFrame
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
			return
		}
		switch frame.Type {
		case "pong":
		case "answer":
			scope, ok := parseApprovalScope(frame.Scope)
			if !ok {
				scope = desktop.Deny
			}
			c.mu.Lock()
			ch := c.pending[frame.ID]
			delete(c.pending, frame.ID)
			c.mu.Unlock()
			if ch != nil {
				ch <- approvalReply{scope: scope, answered: frame.Answered}
			}
		}
	}
}

func (c *remoteApprovalConn) pingLoop(ctx context.Context) {
	ticker := time.NewTicker(remoteApprovalPingEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			c.close()
			return
		case <-c.closed:
			return
		case <-ticker.C:
			if err := c.send(approvalFrame{Type: "ping"}); err != nil {
				c.close()
				return
			}
		}
	}
}

// remoteApprovalHub holds the approval streams of the desktop clients
// connected to the remote server: several computers can be at the same time.
type remoteApprovalHub struct {
	mu    sync.Mutex
	conns []*remoteApprovalConn
}

func (h *remoteApprovalHub) attach(conn *remoteApprovalConn) {
	h.mu.Lock()
	h.conns = append(h.conns, conn)
	h.mu.Unlock()
}

func (h *remoteApprovalHub) detach(conn *remoteApprovalConn) {
	h.mu.Lock()
	h.conns = slices.DeleteFunc(h.conns, func(c *remoteApprovalConn) bool { return c == conn })
	h.mu.Unlock()
}

func (h *remoteApprovalHub) connected() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.ContainsFunc(h.conns, func(conn *remoteApprovalConn) bool {
		select {
		case <-conn.closed:
			return false
		default:
			return true
		}
	})
}

// ask puts the question to every connected client. The first answer counts
// and withdraws the question from the others. A client whose connection is
// stuck holds up neither the others nor the end of ctx.
func (h *remoteApprovalHub) ask(ctx context.Context, prompt remoteApprovalPrompt) (desktop.Scope, bool) {
	h.mu.Lock()
	conns := slices.Clone(h.conns)
	h.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	replies := make(chan approvalReply, len(conns))
	for _, conn := range conns {
		go func() {
			scope, answered := conn.ask(ctx, prompt)
			replies <- approvalReply{scope, answered}
		}()
	}
	for range conns {
		select {
		case reply := <-replies:
			if reply.answered {
				return reply.scope, true
			}
		case <-ctx.Done():
			return desktop.Deny, false
		}
	}
	return desktop.Deny, false
}

func (h *remoteApprovalHub) close() {
	h.mu.Lock()
	conns := h.conns
	h.conns = nil
	h.mu.Unlock()
	for _, conn := range conns {
		conn.close()
	}
}

func parseApprovalScope(value string) (desktop.Scope, bool) {
	switch value {
	case "deny":
		return desktop.Deny, true
	case "once":
		return desktop.Once, true
	case "always":
		return desktop.Always, true
	default:
		return desktop.Deny, false
	}
}

func formatApprovalScope(scope desktop.Scope) string {
	switch scope {
	case desktop.Once:
		return "once"
	case desktop.Always:
		return "always"
	default:
		return "deny"
	}
}

// remoteApprovalChannel upgrades an SSH-authenticated desktop client request
// into a bidirectional approval stream for host/guest tool confirmations.
func (s *Server) remoteApprovalChannel(w http.ResponseWriter, r *http.Request) {
	if !s.hasRemoteDesktopView(r) {
		http.Error(w, "需要远程桌面客户端身份", http.StatusForbidden)
		return
	}
	if !httpguts.HeaderValuesContainsToken(r.Header["Connection"], "Upgrade") ||
		!strings.EqualFold(r.Header.Get("Upgrade"), remoteApprovalProtocol) {
		http.Error(w, "需要升级到审批通道", http.StatusUpgradeRequired)
		return
	}
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, "无法建立审批通道", http.StatusInternalServerError)
		return
	}
	if _, err := io.WriteString(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+remoteApprovalProtocol+"\r\n\r\n"); err != nil {
		_ = conn.Close()
		return
	}
	if err := rw.Flush(); err != nil {
		_ = conn.Close()
		return
	}
	stream := &hijackedStream{ReadWriteCloser: conn, reader: rw.Reader}
	client := newRemoteApprovalConn(stream)
	s.remoteApprovals.attach(client)
	defer func() {
		s.remoteApprovals.detach(client)
		client.close()
	}()
	go client.pingLoop(s.lifetimeContext())
	client.readLoop()
}

type hijackedStream struct {
	io.ReadWriteCloser
	reader *bufio.Reader
}

func (h *hijackedStream) Read(p []byte) (int, error) { return h.reader.Read(p) }

// validateRemoteApprovalPrompt re-validates every string on the client side
// before displaying a native OS confirmation dialog.
func validateRemoteApprovalPrompt(p remoteApprovalPrompt) error {
	check := func(s string, maxLen int) error {
		if len(s) > maxLen {
			return errors.New("approval prompt exceeds length limit")
		}
		if strings.ContainsFunc(s, func(r rune) bool {
			return (unicode.IsControl(r) && r != '\n' && r != '\t') || unicode.Is(unicode.Cf, r)
		}) {
			return errors.New("approval prompt contains control or invisible characters")
		}
		return nil
	}
	switch p.Kind {
	case "command":
		if strings.TrimSpace(p.Command) == "" || strings.TrimSpace(p.Dir) == "" {
			return errors.New("command approval prompt is incomplete")
		}
		if err := check(p.Command, hostApprovalCommandMax); err != nil {
			return err
		}
		if err := check(p.Dir, 1024); err != nil {
			return err
		}
		// Lines below the screen's edge would be cut off unseen, whatever
		// version the server is.
		if hostApprovalLines(p.Command)+hostApprovalLines(p.Dir) > hostApprovalLineMax {
			return errors.New("approval prompt has more lines than the dialog can show")
		}
		if err := check(p.Shell, 32); err != nil {
			return err
		}
		return check(p.Project, 1024)
	case "tool":
		if strings.TrimSpace(p.Plugin) == "" || strings.TrimSpace(p.Tool) == "" {
			return errors.New("tool approval prompt is incomplete")
		}
		if err := check(p.Plugin, 80); err != nil {
			return err
		}
		if err := check(p.Tool, 200); err != nil {
			return err
		}
		if p.Plugin == hostCommandsPlugin && hostApprovalLines(p.Arguments) > hostApprovalLineMax {
			return errors.New("approval prompt has more lines than the dialog can show")
		}
		return check(p.Arguments, hostApprovalCommandMax)
	default:
		return errors.New("unknown approval prompt kind")
	}
}

// remoteHostLabel is the name this computer keeps for the remote host.
func remoteHostLabel(hostName string) string {
	if label := strings.TrimSpace(hostName); label != "" {
		return label
	}
	return "远程主机"
}

// approvalRunsRemote names where a remote host's request runs, in a system
// dialog.
const approvalRunsRemote = "运行于　远程主机 · 系统账户"

// formatRemoteApprovalDialog builds the system dialog's text locally on the
// client, naming the remote host from this computer's own records so a
// compromised remote server cannot pass for this computer. Names and values,
// a line each, then the request as sent.
func formatRemoteApprovalDialog(hostName string, p remoteApprovalPrompt) (title, msg string) {
	label := remoteHostLabel(hostName)
	if p.Kind == "command" {
		lines := []string{"远程主机　" + label}
		// A host-mode command may come without a project.
		if strings.TrimSpace(p.Project) != "" {
			lines = append(lines, "项目　"+approvalProjectName(p.Project))
		}
		lines = append(lines, "目录　"+p.Dir)
		// The remote host's default shell is its own: named only when chosen.
		if p.Shell != "" {
			lines = append(lines, "命令行　"+p.Shell)
		}
		lines = append(lines, approvalRunsRemote)
		if !p.offersAlways() {
			lines = append(lines, "授权　每次确认")
		}
		return fmt.Sprintf("允许在远程主机「%s」上运行命令？", label), strings.Join(lines, "\n") + "\n\n命令\n" + p.Command
	}
	title = fmt.Sprintf("允许远程主机「%s」上的 Claude 使用插件？", label)
	if p.FromView {
		title = fmt.Sprintf("允许远程主机「%s」上的插件页面使用工具？", label)
	}
	return title, hostToolApprovalMessage(label, p.Plugin, p.Tool, p.Arguments, p.FromView, !p.offersAlways(), approvalRunsRemote, nil)
}

// remoteApprovalUIRequest is what the window shows for a remote host's
// request, the host named from this computer's records.
func remoteApprovalUIRequest(hostName string, p remoteApprovalPrompt) uiApprovalRequest {
	req := uiApprovalRequest{
		Kind:      p.Kind,
		Target:    "remote",
		HostName:  remoteHostLabel(hostName),
		Plugin:    p.Plugin,
		Tool:      p.Tool,
		Project:   p.Project,
		Dir:       p.Dir,
		Shell:     p.Shell,
		Command:   p.Command,
		Arguments: p.Arguments,
		FromView:  p.FromView,
		ForceAsk:  !p.offersAlways(),
	}
	if p.Kind == "command" {
		req.ProjectName = approvalProjectName(p.Project)
	}
	if p.Kind == "command" || p.Plugin == hostCommandsPlugin {
		req.Permissions = hostCommandsPermissions
	}
	return req
}

// remoteApprovalAsks are the ways this desktop computer asks about a remote
// host's request: in the Cage lite window when one is there (ui, with wait
// marking a request waiting for its turn), else in a system dialog (native).
type remoteApprovalAsks struct {
	native approvalAsk
	ui     uiApprovalAsk
	wait   func() func()
	// notice tells the window about an answer already given.
	notice func(text string) bool
}

// runRemoteApprovalClient attaches to a remote server's approval channel and
// asks on this desktop computer until ctx ends.
func runRemoteApprovalClient(ctx context.Context, session *remotehost.Session, hostName string, asks remoteApprovalAsks) {
	if asks.native == nil {
		asks.native = desktop.AskScope
	}
	backoff := 500 * time.Millisecond
	for {
		if ctx.Err() != nil || session.Context.Err() != nil {
			return
		}
		err := serveRemoteApprovalOnce(ctx, session, hostName, asks)
		if ctx.Err() != nil || session.Context.Err() != nil {
			return
		}
		if err != nil {
			diagnostics.Log("info", "host-tools", "remote approval channel ended: "+err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-session.Context.Done():
			return
		case <-time.After(backoff):
			if backoff < 5*time.Second {
				backoff *= 2
			}
		}
	}
}

func serveRemoteApprovalOnce(ctx context.Context, session *remotehost.Session, hostName string, asks remoteApprovalAsks) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopSession := context.AfterFunc(session.Context, cancel)
	defer stopSession()

	req, err := http.NewRequestWithContext(runCtx, http.MethodPost, session.Origin+"/api/host-tools/approvals/channel", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", remoteApprovalProtocol)
	res, err := session.Transport.RoundTrip(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusLocked || res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusForbidden {
		// Remote account is locked or older server does not support approvals yet.
		return fmt.Errorf("status %d", res.StatusCode)
	}
	stream, ok := res.Body.(io.ReadWriteCloser)
	if res.StatusCode != http.StatusSwitchingProtocols || !ok || !strings.EqualFold(res.Header.Get("Upgrade"), remoteApprovalProtocol) {
		return fmt.Errorf("unexpected upgrade response %d", res.StatusCode)
	}
	stopStream := context.AfterFunc(runCtx, func() { _ = stream.Close() })
	defer stopStream()

	var writeMu sync.Mutex
	send := func(frame approvalFrame) error {
		data, err := json.Marshal(frame)
		if err != nil {
			return err
		}
		data = append(data, '\n')
		writeMu.Lock()
		defer writeMu.Unlock()
		_, err = stream.Write(data)
		return err
	}

	var dialogMu sync.Mutex
	var cancelsMu sync.Mutex
	cancels := map[string]context.CancelFunc{}
	defer func() {
		cancelsMu.Lock()
		for _, fn := range cancels {
			fn()
		}
		cancelsMu.Unlock()
	}()

	scanner := bufio.NewScanner(stream)
	scanner.Buffer(make([]byte, 4096), remoteApprovalFrameLimit)
	for scanner.Scan() {
		var frame approvalFrame
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
			return err
		}
		switch frame.Type {
		case "ping":
			if err := send(approvalFrame{Type: "pong"}); err != nil {
				return err
			}
		case "cancel":
			cancelsMu.Lock()
			fn := cancels[frame.ID]
			delete(cancels, frame.ID)
			cancelsMu.Unlock()
			if fn != nil {
				fn()
			}
		case "ask":
			if frame.ID == "" || frame.Prompt == nil {
				continue
			}
			prompt := *frame.Prompt
			if err := validateRemoteApprovalPrompt(prompt); err != nil {
				_ = send(approvalFrame{Type: "answer", ID: frame.ID, Scope: "deny", Answered: true})
				continue
			}
			wait := hostApprovalWait
			if frame.TimeoutSec > 0 && time.Duration(frame.TimeoutSec)*time.Second < wait {
				wait = time.Duration(frame.TimeoutSec) * time.Second
			}
			askCtx, askCancel := context.WithTimeout(runCtx, wait)
			cancelsMu.Lock()
			cancels[frame.ID] = askCancel
			cancelsMu.Unlock()

			id := frame.ID
			go func() {
				defer func() {
					askCancel()
					cancelsMu.Lock()
					delete(cancels, id)
					cancelsMu.Unlock()
				}()
				if asks.wait != nil {
					defer asks.wait()()
				}
				dialogMu.Lock()
				defer dialogMu.Unlock()
				if askCtx.Err() != nil {
					_ = send(approvalFrame{Type: "answer", ID: id, Scope: "deny", Answered: false})
					return
				}
				always := prompt.offersAlways()
				var scope desktop.Scope
				var answered bool
				if asks.ui != nil {
					scope, answered = asks.ui(askCtx, remoteApprovalUIRequest(hostName, prompt))
				}
				if !answered {
					title, msg := formatRemoteApprovalDialog(hostName, prompt)
					scope, answered = asks.native(askCtx, title, msg, always)
				}
				if askCtx.Err() != nil {
					scope = desktop.Deny
				}
				if scope == desktop.Always && !always {
					scope = desktop.Once
				}
				_ = send(approvalFrame{Type: "answer", ID: id, Scope: formatApprovalScope(scope), Answered: answered})
			}()
		}
	}
	return scanner.Err()
}
