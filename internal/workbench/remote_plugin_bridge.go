package workbench

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/desktop"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/remotehost"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/net/http/httpguts"
)

const (
	remotePluginBridgeProtocol   = "cage-plugin-bridge-v1"
	remotePluginBridgeFrameLimit = 4 << 20
	remotePluginBridgePingEvery  = 20 * time.Second
	remotePluginBridgeCallWait   = 3 * time.Minute
	remotePluginBridgeStartWait  = 25 * time.Second
	remotePluginBridgeAnswerWait = 10 * time.Second
	// How often a shared plugin's saved settings are compared with those its
	// program runs with.
	remotePluginBridgeSettingsEvery = 3 * time.Second
	// The waits between attempts to connect, see bridgeRetryWait. A
	// connection as old as Stable was a good one; Stable is longer than Slow
	// so that two clients taking turns never count as good.
	remotePluginBridgeRetryMin  = 500 * time.Millisecond
	remotePluginBridgeRetryMax  = 5 * time.Second
	remotePluginBridgeRetrySlow = time.Minute
	remotePluginBridgeStable    = 2 * time.Minute
)

type bridgePluginSpec struct {
	Name        string      `json:"name"`
	DisplayName string      `json:"display_name,omitempty"`
	Tools       []*mcp.Tool `json:"tools"`
}

type bridgeFrame struct {
	// Type is register, registered, call, cancel, result, ping, pong, or
	// replaced: the server's last word to a client whose place another took.
	Type      string                    `json:"type"`
	ID        string                    `json:"id,omitempty"`
	Plugins   []bridgePluginSpec        `json:"plugins,omitempty"`
	Accepted  []hostbridge.ToolInfo     `json:"accepted,omitempty"`
	Skipped   []hostbridge.ProxySkipped `json:"skipped,omitempty"`
	Tool      string                    `json:"tool,omitempty"`
	Arguments json.RawMessage           `json:"arguments,omitempty"`
	Result    *mcp.CallToolResult       `json:"result,omitempty"`
	Error     string                    `json:"error,omitempty"`
}

type hostClientBridgeView struct {
	Name        string                    `json:"name"`
	DisplayName string                    `json:"display_name,omitempty"`
	Tools       []hostbridge.ToolInfo     `json:"tools,omitempty"`
	Skipped     []hostbridge.ProxySkipped `json:"skipped,omitempty"`
}

type bridgeCallReply struct {
	result *mcp.CallToolResult
	err    error
}

type serverBridgeConn struct {
	stream  io.ReadWriteCloser
	writeMu sync.Mutex
	closed  chan struct{}
	once    sync.Once

	mu      sync.Mutex
	pending map[string]chan bridgeCallReply
	plugins []bridgePluginSpec
	views   []hostClientBridgeView
}

func newServerBridgeConn(stream io.ReadWriteCloser) *serverBridgeConn {
	return &serverBridgeConn{
		stream:  stream,
		closed:  make(chan struct{}),
		pending: map[string]chan bridgeCallReply{},
	}
}

func (c *serverBridgeConn) close() {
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

func (c *serverBridgeConn) send(frame bridgeFrame) error {
	data, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	if len(data) > remotePluginBridgeFrameLimit {
		return errors.New("bridge frame exceeds size limit")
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

func (c *serverBridgeConn) callTool(ctx context.Context, name string, args json.RawMessage) (*mcp.CallToolResult, error) {
	id := randomToken()[:24]
	ch := make(chan bridgeCallReply, 1)
	c.mu.Lock()
	select {
	case <-c.closed:
		c.mu.Unlock()
		return nil, errors.New("the tool is no longer available")
	default:
		c.pending[id] = ch
	}
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	if err := c.send(bridgeFrame{Type: "call", ID: id, Tool: name, Arguments: args}); err != nil {
		c.close()
		return nil, errors.New("the tool became unavailable before running")
	}

	timer := time.NewTimer(remotePluginBridgeCallWait)
	defer timer.Stop()
	select {
	case reply, ok := <-ch:
		if !ok {
			return nil, errors.New("the tool became unavailable while running")
		}
		return reply.result, reply.err
	case <-ctx.Done():
		_ = c.send(bridgeFrame{Type: "cancel", ID: id})
		return nil, ctx.Err()
	case <-timer.C:
		_ = c.send(bridgeFrame{Type: "cancel", ID: id})
		return nil, hostbridge.ErrCallTimedOut
	case <-c.closed:
		return nil, errors.New("the tool became unavailable while running")
	}
}

// replaced tells the client that another took its place, so that it does not
// connect again and take it back, and closes the connection. The client hangs
// up when it reads this; closing first could discard it unread.
func (c *serverBridgeConn) replaced() {
	stuck := time.AfterFunc(2*time.Second, c.close)
	defer stuck.Stop()
	if c.send(bridgeFrame{Type: "replaced"}) != nil {
		c.close()
	}
	<-c.closed
}

// serverClientPluginBridge manages the reverse-bridged client plugins attached
// to this server's hostbridge.Bridge.
type serverClientPluginBridge struct {
	// applying keeps what the tool server offers in step with active: a
	// connection that ends late must not withdraw its successor's plugins.
	applying sync.Mutex
	mu       sync.Mutex
	active   *serverBridgeConn
}

func (b *serverClientPluginBridge) attach(conn *serverBridgeConn) {
	b.mu.Lock()
	previous := b.active
	b.active = conn
	b.mu.Unlock()
	if previous != nil && previous != conn {
		go previous.replaced()
	}
}

func (b *serverClientPluginBridge) detach(conn *serverBridgeConn, bridge *hostbridge.Bridge) {
	b.mu.Lock()
	removed := false
	if b.active == conn {
		b.active = nil
		removed = true
	}
	b.mu.Unlock()
	if removed && bridge != nil {
		b.applyToBridge(bridge)
	}
}

func (b *serverClientPluginBridge) close() {
	b.mu.Lock()
	active := b.active
	b.active = nil
	b.mu.Unlock()
	if active != nil {
		active.close()
	}
}

func (b *serverClientPluginBridge) applyToBridge(bridge *hostbridge.Bridge) ([]hostbridge.ToolInfo, []hostbridge.ProxySkipped) {
	b.applying.Lock()
	defer b.applying.Unlock()
	b.mu.Lock()
	active := b.active
	b.mu.Unlock()
	if active == nil {
		if bridge != nil {
			bridge.SetEphemeral()
		}
		return nil, nil
	}
	active.mu.Lock()
	specs := slices.Clone(active.plugins)
	active.mu.Unlock()

	var allTools []*mcp.Tool
	toolOwner := map[string]string{}
	for _, spec := range specs {
		for _, tool := range spec.Tools {
			if tool == nil {
				continue
			}
			allTools = append(allTools, tool)
			if _, exists := toolOwner[tool.Name]; !exists {
				toolOwner[tool.Name] = spec.Name
			}
		}
	}
	var taken, takenPrompts map[string]bool
	if bridge != nil {
		taken = bridge.BaseToolNames()
		takenPrompts = bridge.BasePromptNames()
	}
	proxy, err := hostbridge.NewProxyPlugin(allTools, taken, active.callTool)
	if err != nil {
		if bridge != nil {
			bridge.SetEphemeral()
		}
		return nil, []hostbridge.ProxySkipped{{Name: "*", Reason: err.Error()}}
	}
	accepted := proxy.ToolList()
	skipped := proxy.Skipped()

	acceptedByPlugin := map[string][]hostbridge.ToolInfo{}
	for _, item := range accepted {
		owner := toolOwner[item.Name]
		acceptedByPlugin[owner] = append(acceptedByPlugin[owner], item)
	}
	promptGroups := make([]hostbridge.ProxyPromptGroup, 0, len(specs))
	for _, spec := range specs {
		var names []string
		for _, item := range acceptedByPlugin[spec.Name] {
			names = append(names, item.Name)
		}
		promptGroups = append(promptGroups, hostbridge.ProxyPromptGroup{
			Name:        spec.Name,
			DisplayName: spec.DisplayName,
			Tools:       names,
		})
	}
	proxy.SetPluginPrompts(promptGroups, takenPrompts)
	if bridge != nil {
		bridge.SetEphemeral(proxy)
	}
	skippedByPlugin := map[string][]hostbridge.ProxySkipped{}
	for _, item := range skipped {
		owner := toolOwner[item.Name]
		skippedByPlugin[owner] = append(skippedByPlugin[owner], item)
	}
	views := make([]hostClientBridgeView, 0, len(specs))
	for _, spec := range specs {
		views = append(views, hostClientBridgeView{
			Name:        spec.Name,
			DisplayName: spec.DisplayName,
			Tools:       acceptedByPlugin[spec.Name],
			Skipped:     skippedByPlugin[spec.Name],
		})
	}
	active.mu.Lock()
	active.views = views
	active.mu.Unlock()
	return accepted, skipped
}

func (b *serverClientPluginBridge) views() []hostClientBridgeView {
	b.mu.Lock()
	active := b.active
	b.mu.Unlock()
	if active == nil {
		return nil
	}
	active.mu.Lock()
	defer active.mu.Unlock()
	return slices.Clone(active.views)
}

func (s *Server) reattachClientPluginBridge(bridge *hostbridge.Bridge) {
	if bridge == nil {
		return
	}
	s.clientBridge.applyToBridge(bridge)
}

// remoteClientPluginBridge accepts an SSH-authenticated desktop client upgrade
// that exposes selected client-side host plugins to the remote Claude bridge.
func (s *Server) remoteClientPluginBridge(w http.ResponseWriter, r *http.Request) {
	if !s.hasRemoteDesktopView(r) {
		http.Error(w, "需要远程桌面客户端身份", http.StatusForbidden)
		return
	}
	if !httpguts.HeaderValuesContainsToken(r.Header["Connection"], "Upgrade") ||
		!strings.EqualFold(r.Header.Get("Upgrade"), remotePluginBridgeProtocol) {
		http.Error(w, "需要升级到反向插件通道", http.StatusUpgradeRequired)
		return
	}
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, "无法建立反向插件通道", http.StatusInternalServerError)
		return
	}
	if _, err := io.WriteString(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+remotePluginBridgeProtocol+"\r\n\r\n"); err != nil {
		_ = conn.Close()
		return
	}
	if err := rw.Flush(); err != nil {
		_ = conn.Close()
		return
	}
	stream := &hijackedStream{ReadWriteCloser: conn, reader: rw.Reader}
	client := newServerBridgeConn(stream)
	s.clientBridge.attach(client)
	defer func() {
		s.mu.Lock()
		var bridge *hostbridge.Bridge
		if s.hostTools != nil {
			bridge = s.hostTools.bridge
		}
		s.mu.Unlock()
		s.clientBridge.detach(client, bridge)
		client.close()
	}()

	go func() {
		ticker := time.NewTicker(remotePluginBridgePingEvery)
		defer ticker.Stop()
		for {
			select {
			case <-s.lifetimeContext().Done():
				client.close()
				return
			case <-client.closed:
				return
			case <-ticker.C:
				if err := client.send(bridgeFrame{Type: "ping"}); err != nil {
					client.close()
					return
				}
			}
		}
	}()

	scanner := bufio.NewScanner(client.stream)
	scanner.Buffer(make([]byte, 8192), remotePluginBridgeFrameLimit)
	for scanner.Scan() {
		var frame bridgeFrame
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
			return
		}
		switch frame.Type {
		case "pong":
		case "register":
			client.mu.Lock()
			client.plugins = frame.Plugins
			client.mu.Unlock()
			s.mu.Lock()
			var bridge *hostbridge.Bridge
			if s.hostTools != nil {
				bridge = s.hostTools.bridge
			}
			s.mu.Unlock()
			accepted, skipped := s.clientBridge.applyToBridge(bridge)
			if err := client.send(bridgeFrame{Type: "registered", Accepted: accepted, Skipped: skipped}); err != nil {
				return
			}
		case "result":
			client.mu.Lock()
			ch := client.pending[frame.ID]
			delete(client.pending, frame.ID)
			client.mu.Unlock()
			if ch != nil {
				var err error
				if frame.Error != "" {
					err = errors.New(frame.Error)
				}
				ch <- bridgeCallReply{result: frame.Result, err: err}
			}
		}
	}
}

// --- Client-side reverse bridge manager ---

type clientBridgePluginItem struct {
	Name        string   `json:"name"`
	DisplayName string   `json:"display_name,omitempty"`
	Version     string   `json:"version,omitempty"`
	Description string   `json:"description,omitempty"`
	Permissions []string `json:"permissions"`
	Shared      bool     `json:"shared"`
	// Running says the remote host can use the plugin now: its program is up,
	// the channel is connected and the remote host confirmed it.
	Running bool                      `json:"running"`
	Tools   []hostbridge.ToolInfo     `json:"tools,omitempty"`
	Skipped []hostbridge.ProxySkipped `json:"skipped,omitempty"`
	Problem string                    `json:"problem,omitempty"`
}

type clientBridgeStatus struct {
	Supported bool                     `json:"supported"`
	Connected bool                     `json:"connected"`
	Plugins   []clientBridgePluginItem `json:"plugins"`
	// Error is why the channel is down while plugins are shared.
	Error string `json:"error,omitempty"`
}

type clientPluginBridgeManager struct {
	session    *remotehost.Session
	hostName   string
	profileDir string
	ask        approvalAsk
	uiAsk      uiApprovalAsk
	uiWait     func() func()
	uiNotice   func(text string) bool
	grants     *hostGrants
	// settingsEvery is how often the saved settings are compared with those
	// the shared plugins run with.
	settingsEvery time.Duration

	ctx     context.Context
	cancel  context.CancelFunc
	closing sync.Once

	mu       sync.Mutex
	shared   map[string]bool
	running  map[string]*sharedPlugin
	problems map[string]string
	accepted map[string][]hostbridge.ToolInfo
	skipped  map[string][]hostbridge.ProxySkipped
	// registered are the plugins the remote host last confirmed over link.
	registered map[string]bool
	// loop keeps the channel connected while a plugin is shared; loopDone is
	// closed when the last one started has ended.
	loop     *clientBridgeLoop
	loopDone chan struct{}
	link     *clientBridgeLink
	// linkErr is why the channel is not usable, until it is again.
	linkErr string
	// changed is closed, and replaced, when link, linkErr or loop changes.
	changed chan struct{}
}

// sharedPlugin is a plugin of this computer running for the remote host.
type sharedPlugin struct {
	*hostbridge.External
	// settings identifies the settings the program last started with.
	settings atomic.Value
	// applying serializes applySettings for this plugin.
	applying sync.Mutex
	// ctx ends when the plugin is no longer shared, and its calls with it.
	ctx context.Context
	end context.CancelFunc
}

// clientBridgeLoop is the goroutine that keeps the channel connected.
type clientBridgeLoop struct {
	cancel context.CancelFunc
	wake   chan struct{}
	done   chan struct{}
}

// clientBridgeLink is one connection of the reverse plugin channel.
type clientBridgeLink struct {
	stream  io.ReadWriteCloser
	writeMu sync.Mutex
	// waiting are the registrations not answered yet, oldest first; answered
	// says one has been. Both are guarded by the manager's mu.
	waiting  []bridgeRegistration
	answered bool
}

// bridgeRegistration is what one register frame offered.
type bridgeRegistration struct {
	plugins map[string]bool
	owner   map[string]string
}

func newClientPluginBridgeManager(session *remotehost.Session, hostName, profileDir string, ask approvalAsk) *clientPluginBridgeManager {
	if ask == nil {
		ask = desktop.AskScope
	}
	ctx, cancel := context.WithCancel(session.Context)
	m := &clientPluginBridgeManager{
		session:       session,
		hostName:      hostName,
		profileDir:    profileDir,
		ask:           ask,
		grants:        &hostGrants{path: filepath.Join(profileDir, "host-grants.json")},
		settingsEvery: remotePluginBridgeSettingsEvery,
		ctx:           ctx,
		cancel:        cancel,
		shared:        map[string]bool{},
		running:       map[string]*sharedPlugin{},
		problems:      map[string]string{},
		accepted:      map[string][]hostbridge.ToolInfo{},
		skipped:       map[string][]hostbridge.ProxySkipped{},
		registered:    map[string]bool{},
		changed:       make(chan struct{}),
	}
	context.AfterFunc(ctx, m.closeAll)
	return m
}

func (m *clientPluginBridgeManager) close() {
	m.cancel()
	m.closeAll()
}

// closeAll ends the channel and the programs, once ctx has ended: nothing is
// started after that. Every caller returns only when it is done.
func (m *clientPluginBridgeManager) closeAll() {
	m.closing.Do(func() {
		m.mu.Lock()
		plugins := make([]*sharedPlugin, 0, len(m.running))
		for name, plugin := range m.running {
			plugins = append(plugins, plugin)
			delete(m.running, name)
		}
		done := m.stopLoopLocked()
		m.mu.Unlock()
		if done != nil {
			<-done
		}
		for _, plugin := range plugins {
			plugin.stop()
		}
	})
}

func (m *clientPluginBridgeManager) pluginsDir() string {
	return filepath.Join(m.profileDir, "plugins")
}

var (
	errBridgeNeedsSecret  = errors.New("需要密钥设置的本机插件暂不支持反向共享给远程主机")
	errBridgeSettingsRead = errors.New("读不出这个插件保存的设置，没有启动它；请检查 plugin-settings.json 的权限后重新打开共享")
)

// pluginEnv gives the variables of the plugin's saved settings, by the same
// rules as when it runs for this computer. Secrets are not shared: a plugin
// that requires one is refused, an optional one is left out.
func (m *clientPluginBridgeManager) pluginEnv(manifest hostbridge.Manifest) ([]string, error) {
	settings := pluginSettingsOf(manifest)
	if len(settings) == 0 {
		return nil, nil
	}
	if slices.ContainsFunc(settings, func(setting hostbridge.Setting) bool {
		return setting.Required && setting.Type == hostbridge.SettingSecret
	}) {
		return nil, errBridgeNeedsSecret
	}
	saved, err := loadPluginSettings(m.profileDir)
	if err != nil {
		// Running on defaults could allow what the user turned off.
		return nil, errBridgeSettingsRead
	}
	return pluginSettingsVars(manifest, saved[manifest.Name], nil)
}

// bridgeSettingsState identifies the outcome of pluginEnv.
func bridgeSettingsState(env []string, err error) string {
	if err != nil {
		return "error\n" + err.Error()
	}
	return "env\n" + strings.Join(env, "\n")
}

// bridgePluginProblem says why a shared plugin did not start.
func bridgePluginProblem(err error) error {
	if missing, ok := errors.AsType[*hostbridge.MissingSettingsError](err); ok {
		return errors.New(pluginSettingsMissingMessage(missing.Settings))
	}
	for _, known := range []error{errBridgeNeedsSecret, errBridgeSettingsRead} {
		if errors.Is(err, known) {
			return known
		}
	}
	return err
}

func (m *clientPluginBridgeManager) newSharedPlugin(manifest hostbridge.Manifest, dir string) *sharedPlugin {
	plugin := &sharedPlugin{External: &hostbridge.External{Manifest: manifest, Dir: dir, Approve: m.localApprove(manifest)}}
	plugin.ctx, plugin.end = context.WithCancel(m.ctx)
	plugin.Env = func(context.Context) ([]string, error) {
		env, err := m.pluginEnv(manifest)
		plugin.settings.Store(bridgeSettingsState(env, err))
		return env, err
	}
	return plugin
}

// stop ends the plugin's calls and its program.
func (p *sharedPlugin) stop() {
	p.end()
	p.Close()
}

// sharedPlugins are the plugins running for the remote host, by name.
func (m *clientPluginBridgeManager) sharedPlugins() []*sharedPlugin {
	m.mu.Lock()
	defer m.mu.Unlock()
	plugins := make([]*sharedPlugin, 0, len(m.running))
	for _, plugin := range m.running {
		plugins = append(plugins, plugin)
	}
	slices.SortFunc(plugins, func(a, b *sharedPlugin) int { return strings.Compare(a.Manifest.Name, b.Manifest.Name) })
	return plugins
}

// applySettings starts again the plugins whose saved settings are no longer
// those their program runs with, as saving them does for this computer's own
// use. The file is compared because another Cage process may have saved it.
// It reports whether a program was started again, and so what is registered
// may have changed.
func (m *clientPluginBridgeManager) applySettings(ctx context.Context, plugins []*sharedPlugin) bool {
	restarted := false
	for _, plugin := range plugins {
		if ctx.Err() != nil {
			break
		}
		if m.applyPluginSettings(ctx, plugin) {
			restarted = true
		}
	}
	return restarted
}

// applyPluginSettings is applySettings for one plugin. Starting it again waits
// for its calls, but not those of the others.
func (m *clientPluginBridgeManager) applyPluginSettings(ctx context.Context, plugin *sharedPlugin) bool {
	plugin.applying.Lock()
	defer plugin.applying.Unlock()
	name := plugin.Manifest.Name
	env, err := m.pluginEnv(plugin.Manifest)
	if ctx.Err() != nil || errors.Is(err, errBridgeSettingsRead) || len(pluginSettingsOf(plugin.Manifest)) == 0 || plugin.settings.Load() == bridgeSettingsState(env, err) {
		return false
	}
	startCtx, cancel := context.WithTimeout(ctx, remotePluginBridgeStartWait)
	err = plugin.Restart(startCtx, nil)
	cancel()
	if err != nil && ctx.Err() != nil {
		// Cut short, not failed: the next comparison starts it.
		plugin.settings.Store("")
	}
	m.mu.Lock()
	current := m.running[name] == plugin
	if current {
		delete(m.problems, name)
		if err != nil && ctx.Err() == nil {
			m.problems[name] = bridgePluginProblem(err).Error()
		}
	}
	m.mu.Unlock()
	if !current {
		// No longer shared since it was stopped for the restart.
		plugin.stop()
	}
	return true
}

func (m *clientPluginBridgeManager) localApprove(manifest hostbridge.Manifest) func(context.Context, hostbridge.ToolRequest) error {
	approvals := newHostApprovals()
	approvals.ask = m.ask
	approvals.uiAsk, approvals.uiWait, approvals.uiNotice = m.uiAsk, m.uiWait, m.uiNotice
	approvals.grants = m.grants
	approvals.permissions = map[string][]string{manifest.Name: manifest.Permissions}
	label := remoteHostLabel(m.hostName)
	return func(ctx context.Context, request hostbridge.ToolRequest) error {
		title := fmt.Sprintf("允许远程主机「%s」使用你这台电脑上的插件？", label)
		msg := hostToolApprovalMessage(label, request.Plugin, request.Tool, request.Arguments, false, false, approvalRunsHere, manifest.Permissions)
		ui := uiApprovalRequest{
			Kind:        "tool",
			Target:      "remote_to_local",
			HostName:    label,
			Plugin:      request.Plugin,
			Tool:        request.Tool,
			Arguments:   request.Arguments,
			Permissions: manifest.Permissions,
		}
		return approvals.decide(ctx, hostGrantRemotePlugin+request.Plugin, manifest.Permissions, request.Arguments, len(request.Arguments), title, msg, remoteApprovalPrompt{}, ui)
	}
}

func (m *clientPluginBridgeManager) setShared(ctx context.Context, name string, shared bool) (clientBridgeStatus, error) {
	if !m.session.Manifest.Capabilities["client_plugin_bridge"] {
		return m.snapshot(), errors.New("此远程 Cage lite 尚不支持本机插件反向桥接")
	}
	if !hostbridge.ValidPluginName(name) {
		return m.snapshot(), errors.New("插件名称无效")
	}
	if !shared {
		m.mu.Lock()
		delete(m.shared, name)
		plugin := m.running[name]
		delete(m.running, name)
		delete(m.problems, name)
		delete(m.accepted, name)
		delete(m.skipped, name)
		delete(m.registered, name)
		var done <-chan struct{}
		if len(m.running) == 0 {
			done = m.stopLoopLocked()
		}
		m.mu.Unlock()
		if plugin != nil {
			plugin.stop()
		}
		if done != nil {
			<-done
		} else {
			_ = m.registerCurrent()
		}
		return m.snapshot(), nil
	}

	dir := filepath.Join(m.pluginsDir(), name)
	manifest, err := hostbridge.LoadManifest(dir)
	if err != nil || manifest.Name != name {
		return m.snapshot(), errors.New("本机没有找到这个插件")
	}
	if manifest.Kind != hostbridge.KindHost {
		return m.snapshot(), errors.New("只有本机插件需要反向桥接；环境内插件会自动同步到远程")
	}
	if !manifest.Supported() || manifest.Unavailable(version.PluginEngine, true) != "" {
		return m.snapshot(), errors.New("这个插件不支持当前本机系统或版本")
	}
	if len(manifest.ServerCommand()) == 0 {
		return m.snapshot(), errors.New("这个插件没有提供可供 Claude 调用的 MCP 工具")
	}
	if transferApart(name) {
		return m.snapshot(), errors.New("容器迁移只能在环境所在的电脑上使用，不能共享给远程主机")
	}
	if hostbridge.CommandUsesProjectDir(manifest.ServerCommand()) {
		return m.snapshot(), errors.New("依赖本机当前项目目录的插件暂不支持反向桥接")
	}

	m.mu.Lock()
	already := m.running[name]
	m.shared[name] = true
	if already == nil {
		delete(m.problems, name)
	}
	m.mu.Unlock()

	if already == nil {
		plugin := m.newSharedPlugin(manifest, dir)
		startCtx, cancel := context.WithTimeout(ctx, remotePluginBridgeStartWait)
		err := plugin.Start(startCtx)
		cancel()
		if err != nil {
			plugin.stop()
			err = bridgePluginProblem(err)
			m.mu.Lock()
			// Another request may have started it meanwhile.
			if m.running[name] == nil {
				delete(m.shared, name)
				m.problems[name] = err.Error()
			}
			m.mu.Unlock()
			return m.snapshot(), err
		}
		m.mu.Lock()
		if m.ctx.Err() != nil || !m.shared[name] {
			m.mu.Unlock()
			plugin.stop()
			return m.snapshot(), errors.New("远程连接已变化")
		}
		if m.running[name] == nil {
			m.running[name] = plugin
			plugin = nil
		}
		m.mu.Unlock()
		if plugin != nil {
			plugin.stop()
		}
	}

	m.mu.Lock()
	if m.running[name] != nil {
		m.startLoopLocked()
	}
	m.mu.Unlock()
	if err := m.registerCurrent(); err != nil {
		return m.snapshot(), err
	}
	// A channel that is refused or lost is tried again until sharing ends, so
	// it is a state the snapshot tells, not a failure of this change.
	m.awaitChannel(ctx)
	return m.snapshot(), nil
}

// signalLocked wakes the callers of awaitChannel.
func (m *clientPluginBridgeManager) signalLocked() {
	close(m.changed)
	m.changed = make(chan struct{})
}

// startLoopLocked keeps the channel connected from now on. Where that is
// already so but the channel is down, it is tried again at once.
func (m *clientPluginBridgeManager) startLoopLocked() {
	if m.ctx.Err() != nil {
		return
	}
	if m.loop != nil {
		if m.link == nil {
			m.linkErr = ""
			select {
			case m.loop.wake <- struct{}{}:
			default:
			}
		}
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	loop := &clientBridgeLoop{cancel: cancel, wake: make(chan struct{}, 1), done: make(chan struct{})}
	previous := m.loopDone
	m.loop, m.loopDone, m.linkErr = loop, loop.done, ""
	go m.keepChannel(ctx, loop, previous)
}

// stopLoopLocked ends the channel and the attempts to connect it. The result,
// if any, is closed once nothing of it runs.
func (m *clientPluginBridgeManager) stopLoopLocked() <-chan struct{} {
	if m.loop != nil {
		m.loop.cancel()
		m.loop = nil
	}
	m.clearLinkLocked("")
	return m.loopDone
}

// clearLinkLocked forgets the connection and what was registered over it.
func (m *clientPluginBridgeManager) clearLinkLocked(reason string) {
	m.link, m.linkErr = nil, reason
	clear(m.registered)
	clear(m.accepted)
	clear(m.skipped)
	m.signalLocked()
}

// awaitChannel waits a moment for the remote host to answer what was
// registered, or for the reason it cannot.
func (m *clientPluginBridgeManager) awaitChannel(ctx context.Context) {
	timer := time.NewTimer(remotePluginBridgeAnswerWait)
	defer timer.Stop()
	for {
		m.mu.Lock()
		settled := m.loop == nil || m.linkErr != "" || m.link != nil && m.link.answered && len(m.link.waiting) == 0
		changed := m.changed
		m.mu.Unlock()
		if settled {
			return
		}
		select {
		case <-changed:
		case <-timer.C:
			return
		case <-ctx.Done():
			return
		case <-m.ctx.Done():
			return
		}
	}
}

// errBridgeReplaced is the remote host serving another client's plugins now.
var errBridgeReplaced = errors.New("另一个 Cage lite 客户端正在向这台远程主机共享插件，本机的共享已停止；关闭后重新打开共享可换回本机")

// bridgeRetryWait is how long to wait after an attempt and how long the wait
// before it was. A refused attempt, as while the remote account is locked,
// costs little and is repeated within seconds. Connections that keep ending
// soon after they were accepted, as when an older remote host hands the
// channel to another client, are given more and more time.
func bridgeRetryWait(before time.Duration, accepted bool, lasted time.Duration) time.Duration {
	if before == 0 || accepted && lasted >= remotePluginBridgeStable {
		return remotePluginBridgeRetryMin
	}
	limit := remotePluginBridgeRetryMax
	if accepted {
		limit = remotePluginBridgeRetrySlow
	}
	return min(before*2, limit)
}

// keepChannel connects the channel, and connects it again whenever it ends,
// until ctx ends or another client takes it over. previous is the end of the
// loop before this one: there is never more than one channel.
func (m *clientPluginBridgeManager) keepChannel(ctx context.Context, loop *clientBridgeLoop, previous <-chan struct{}) {
	defer close(loop.done)
	defer loop.cancel()
	if previous != nil {
		<-previous
	}
	var wait time.Duration
	logged := ""
	for {
		m.applySettings(ctx, m.sharedPlugins())
		started := time.Now()
		link, err := m.connect(ctx)
		accepted := err == nil
		if accepted {
			err = m.serveLink(ctx, link)
		}
		m.mu.Lock()
		if ctx.Err() != nil {
			m.mu.Unlock()
			return
		}
		replaced := errors.Is(err, errBridgeReplaced)
		if replaced {
			m.loop = nil
		}
		m.clearLinkLocked(err.Error())
		m.mu.Unlock()
		// Repeated refusals are logged once.
		if accepted || err.Error() != logged {
			diagnostics.Log("info", "host-tools", "client plugin channel ended: "+err.Error())
		}
		logged = err.Error()
		if replaced {
			return
		}
		wait = bridgeRetryWait(wait, accepted, time.Since(started))
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-loop.wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// connect opens the channel. The error is for the user.
func (m *clientPluginBridgeManager) connect(ctx context.Context) (*clientBridgeLink, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.session.Origin+"/api/host-tools/client-bridge", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", remotePluginBridgeProtocol)
	res, err := m.session.Transport.RoundTrip(req)
	if err != nil {
		return nil, errors.New("连不上远程主机的插件服务，正在自动重试")
	}
	stream, ok := res.Body.(io.ReadWriteCloser)
	if res.StatusCode != http.StatusSwitchingProtocols || !ok || !strings.EqualFold(res.Header.Get("Upgrade"), remotePluginBridgeProtocol) {
		res.Body.Close()
		if res.StatusCode == http.StatusLocked {
			return nil, errors.New("远程账户已锁定，解锁后自动恢复共享")
		}
		return nil, fmt.Errorf("远程主机没有接受插件共享（HTTP %d），正在自动重试", res.StatusCode)
	}
	link := &clientBridgeLink{stream: stream}
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil {
		_ = stream.Close()
		return nil, ctx.Err()
	}
	m.link = link
	return link, nil
}

func encodeBridgeFrame(frame bridgeFrame) ([]byte, error) {
	data, err := json.Marshal(frame)
	if err != nil {
		return nil, err
	}
	if len(data) > remotePluginBridgeFrameLimit {
		return nil, errors.New("bridge frame too large")
	}
	return append(data, '\n'), nil
}

func (l *clientBridgeLink) send(frame bridgeFrame) error {
	data, err := encodeBridgeFrame(frame)
	if err != nil {
		return err
	}
	l.writeMu.Lock()
	defer l.writeMu.Unlock()
	_, err = l.stream.Write(data)
	return err
}

// registerCurrent registers over the connection there is, if any; a later one
// starts by registering.
func (m *clientPluginBridgeManager) registerCurrent() error {
	m.mu.Lock()
	link := m.link
	m.mu.Unlock()
	if link == nil {
		return nil
	}
	return m.register(link)
}

// register tells the remote host which plugins are shared now. The error is a
// registration that cannot be sent at all; a connection that broke is closed,
// for its reader to end.
func (m *clientPluginBridgeManager) register(link *clientBridgeLink) error {
	// Held from reading the plugins to sending them, so the last registration
	// sent is the newest.
	link.writeMu.Lock()
	defer link.writeMu.Unlock()
	var specs []bridgePluginSpec
	registration := bridgeRegistration{plugins: map[string]bool{}, owner: map[string]string{}}
	for _, plugin := range m.sharedPlugins() {
		tools := plugin.ModelTools()
		if len(tools) == 0 {
			continue
		}
		name := plugin.Manifest.Name
		specs = append(specs, bridgePluginSpec{Name: name, DisplayName: plugin.Manifest.DisplayName, Tools: tools})
		registration.plugins[name] = true
		for _, tool := range tools {
			if _, exists := registration.owner[tool.Name]; !exists {
				registration.owner[tool.Name] = name
			}
		}
	}
	data, err := encodeBridgeFrame(bridgeFrame{Type: "register", Plugins: specs})
	if err != nil {
		return err
	}
	m.mu.Lock()
	link.waiting = append(link.waiting, registration)
	m.mu.Unlock()
	if _, err = link.stream.Write(data); err != nil {
		_ = link.stream.Close()
	}
	return nil
}

// followSettings keeps the shared plugins on the saved settings until ctx
// ends.
func (m *clientPluginBridgeManager) followSettings(ctx context.Context, link *clientBridgeLink) {
	ticker := time.NewTicker(m.settingsEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if m.applySettings(ctx, m.sharedPlugins()) {
				_ = m.register(link)
			}
		}
	}
}

// serveLink registers the shared plugins and runs the remote host's calls
// until the connection ends. The error, never nil, is for the user.
func (m *clientPluginBridgeManager) serveLink(ctx context.Context, link *clientBridgeLink) error {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(ctx, func() { _ = link.stream.Close() })
	following := make(chan struct{})
	go func() {
		defer close(following)
		m.followSettings(ctx, link)
	}()
	defer func() {
		cancel()
		stop()
		_ = link.stream.Close()
		<-following
	}()
	lost := errors.New("与远程主机的插件通道已断开，正在自动重连")
	if err := m.register(link); err != nil {
		diagnostics.Log("warn", "host-tools", "client bridge registration: "+err.Error())
		return lost
	}

	var cancelsMu sync.Mutex
	cancels := map[string]context.CancelFunc{}

	scanner := bufio.NewScanner(link.stream)
	scanner.Buffer(make([]byte, 8192), remotePluginBridgeFrameLimit)
	for scanner.Scan() {
		var frame bridgeFrame
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
			diagnostics.Log("warn", "host-tools", "client bridge read error: "+err.Error())
			return lost
		}
		switch frame.Type {
		case "ping":
			if err := link.send(bridgeFrame{Type: "pong"}); err != nil {
				return lost
			}
		case "replaced":
			return errBridgeReplaced
		case "registered":
			m.recordRegistered(link, frame.Accepted, frame.Skipped)
		case "cancel":
			cancelsMu.Lock()
			fn := cancels[frame.ID]
			delete(cancels, frame.ID)
			cancelsMu.Unlock()
			if fn != nil {
				fn()
			}
		case "call":
			callID := frame.ID
			toolName := frame.Tool
			args := frame.Arguments
			// Ends with the connection: nobody is left to answer.
			callCtx, callCancel := context.WithCancel(ctx)
			cancelsMu.Lock()
			cancels[callID] = callCancel
			cancelsMu.Unlock()
			go func() {
				defer func() {
					callCancel()
					cancelsMu.Lock()
					delete(cancels, callID)
					cancelsMu.Unlock()
				}()
				result, err := m.invokeLocalTool(callCtx, toolName, args)
				reply := bridgeFrame{Type: "result", ID: callID, Result: result}
				if err != nil {
					reply.Error = err.Error()
					reply.Result = nil
				}
				_ = link.send(reply)
			}()
		}
	}
	return lost
}

// recordRegistered takes the answer to the oldest registration waiting.
func (m *clientPluginBridgeManager) recordRegistered(link *clientBridgeLink, accepted []hostbridge.ToolInfo, skipped []hostbridge.ProxySkipped) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.link != link || len(link.waiting) == 0 {
		return
	}
	registration := link.waiting[0]
	link.waiting = link.waiting[1:]
	link.answered = true
	m.linkErr = ""
	clear(m.registered)
	clear(m.accepted)
	clear(m.skipped)
	for name := range registration.plugins {
		// One no longer shared is withdrawn by a registration on its way.
		if m.running[name] != nil {
			m.registered[name] = true
		}
	}
	for _, item := range accepted {
		if name := registration.owner[item.Name]; m.registered[name] {
			m.accepted[name] = append(m.accepted[name], item)
		}
	}
	for _, item := range skipped {
		if name := registration.owner[item.Name]; m.registered[name] {
			m.skipped[name] = append(m.skipped[name], item)
		}
	}
	m.signalLocked()
}

func (m *clientPluginBridgeManager) invokeLocalTool(ctx context.Context, toolName string, args json.RawMessage) (*mcp.CallToolResult, error) {
	// In the order they are registered, so a name two plugins use is the
	// tool that was offered.
	for _, plugin := range m.sharedPlugins() {
		if !slices.Contains(plugin.Tools(), toolName) {
			continue
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(plugin.ctx, cancel)()
		// What the user just saved holds for this call already.
		if m.applySettings(ctx, []*sharedPlugin{plugin}) {
			_ = m.registerCurrent()
		}
		return plugin.CallForModel(ctx, toolName, args)
	}
	return nil, errors.New("the requested tool is not available")
}

func (m *clientPluginBridgeManager) snapshot() clientBridgeStatus {
	supported := m.session != nil && m.session.Manifest.Capabilities["client_plugin_bridge"]
	m.mu.Lock()
	connected := m.link != nil && m.link.answered
	linkErr := m.linkErr
	shared := maps.Clone(m.shared)
	running := maps.Clone(m.running)
	problems := maps.Clone(m.problems)
	registered := maps.Clone(m.registered)
	accepted := make(map[string][]hostbridge.ToolInfo, len(m.accepted))
	for k, v := range m.accepted {
		accepted[k] = slices.Clone(v)
	}
	skipped := make(map[string][]hostbridge.ProxySkipped, len(m.skipped))
	for k, v := range m.skipped {
		skipped[k] = slices.Clone(v)
	}
	m.mu.Unlock()

	entries, _ := os.ReadDir(m.pluginsDir())
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	items := []clientBridgePluginItem{}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		dir := filepath.Join(m.pluginsDir(), entry.Name())
		manifest, err := hostbridge.LoadManifest(dir)
		if err != nil || manifest.Name != entry.Name() || manifest.Kind != hostbridge.KindHost {
			continue
		}
		if !manifest.Supported() || manifest.Unavailable(version.PluginEngine, true) != "" || len(manifest.ServerCommand()) == 0 || transferApart(manifest.Name) {
			continue
		}
		item := clientBridgePluginItem{
			Name:        manifest.Name,
			DisplayName: manifest.DisplayName,
			Version:     manifest.Version,
			Description: manifest.Description,
			Permissions: manifest.Permissions,
			Shared:      shared[manifest.Name],
			Running:     registered[manifest.Name] && running[manifest.Name] != nil && running[manifest.Name].Running(),
			Tools:       accepted[manifest.Name],
			Skipped:     skipped[manifest.Name],
			Problem:     problems[manifest.Name],
		}
		if len(item.Tools) == 0 && running[manifest.Name] != nil {
			item.Tools = running[manifest.Name].ToolList()
		}
		items = append(items, item)
	}
	return clientBridgeStatus{
		Supported: supported,
		Connected: connected,
		Plugins:   items,
		Error:     linkErr,
	}
}
