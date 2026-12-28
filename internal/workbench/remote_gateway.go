package workbench

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"net/http/httputil"
	"net/url"
	"runtime"
	"strings"
	"sync"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/remotehost"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

const connectionHeader = "X-Cage-Connection"

// notWindowHeader marks a request the desktop gateway forwards for a caller
// that is not this computer's own window: a browser or a phone. The local
// transport adds the window proof to every request it carries, so the
// controller would otherwise take the account name or a system sign-in from
// it as from the window (live test 12-13, F2). The desktop entry refuses such
// callers before this; the mark stays for any request still
// forwarded without the window proof. Its presence alone counts.
const notWindowHeader = "X-Cage-Not-Window"

// gatewayRefusal is a reply the gateway does not pass on.
type gatewayRefusal string

func (e gatewayRefusal) Error() string { return string(e) }

// gatewayFailure is the reply when a request could not be forwarded. A reply
// that takes too long is not a lost connection: the page names the operation
// and this reason for a 504 (error-message.mjs, httpErrorMessage). This
// computer's own backend is never a remote connection.
func gatewayFailure(remote bool, err error) (string, int) {
	var refused gatewayRefusal
	switch {
	case errors.As(err, &refused):
		return "后台返回的内容无效；请重新连接，仍出现时导出诊断包", http.StatusBadGateway
	case usererror.TimedOut(err):
		return "The backend did not answer in time.", http.StatusGatewayTimeout
	case remote:
		return "远程连接已中断；已提交的操作请重连后核对", http.StatusBadGateway
	}
	return "与本机后台的连接已中断；已提交的操作请核对后再试", http.StatusBadGateway
}

type remoteGateway struct {
	mu             sync.Mutex
	remote         bool
	clientOnly     bool
	clientShares   map[string]*clientProjectGrant
	pluginServices *remotePluginSessionServices
	// approvalAsks ask about a remote host's requests on this computer.
	approvalAsks remoteApprovalAsks
	store        *remotehost.Store
	manager      *remotehost.Manager
	desktop      *desktopGateway
}

func newRemoteGateway(profile string) *remoteGateway {
	store := remotehost.NewStore(profile)
	return &remoteGateway{store: store, manager: remotehost.NewManager(store)}
}

func (g *remoteGateway) close() {
	if g.desktop != nil {
		g.desktop.close()
	}
	_ = g.manager.Close()
	g.drainClosedClientShares()
	g.closeRemotePluginServices()
}

func (g *remoteGateway) isRemote() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.remote
}

func (g *remoteGateway) setRemote(remote bool) {
	g.mu.Lock()
	g.remote = remote
	g.mu.Unlock()
}

type ClientContext struct {
	DesktopGateway  bool                       `json:"desktop_gateway,omitempty"`
	WindowOnly      bool                       `json:"window_only,omitempty"`
	Candidate       *desktopCandidate          `json:"candidate,omitempty"`
	ClientOnly      bool                       `json:"client_only"`
	Mode            string                     `json:"mode"`
	ClientPlatform  string                     `json:"client_platform"`
	ConnectionID    string                     `json:"connection_id"`
	State           remotehost.ConnectionState `json:"connection"`
	InstanceID      string                     `json:"instance_id,omitempty"`
	HostID          string                     `json:"host_id,omitempty"`
	HostFingerprint string                     `json:"host_fingerprint,omitempty"`
	ServerPlatform  string                     `json:"server_platform"`
	Name            string                     `json:"name,omitempty"`
}

func (g *remoteGateway) context() ClientContext {
	if g.desktop != nil {
		return g.desktop.context()
	}
	result := ClientContext{Mode: "local", ConnectionID: "local", ClientPlatform: runtime.GOOS, ServerPlatform: runtime.GOOS}
	result.ClientOnly = g.clientOnly
	result.State = g.manager.Snapshot()
	if !g.isRemote() {
		return result
	}
	result.Mode, result.ConnectionID = "remote", result.State.ConnectionID
	result.HostID, result.InstanceID = result.State.HostID, result.State.InstanceID
	result.ServerPlatform = "linux"
	if hosts, err := g.store.List(); err == nil {
		for _, host := range hosts {
			if host.ID == result.HostID {
				result.Name = host.Name
				result.ServerPlatform = host.Platform
				if host.HostKey != nil {
					result.HostFingerprint = host.HostKey.Fingerprint
				}
				break
			}
		}
	}
	if result.State.Manifest != nil {
		result.ServerPlatform = result.State.Manifest.Platform
	}
	return result
}

// clientWrite reports a request that changes what this computer keeps: its SSH
// hosts, and which remote hosts may always use its plugins. Under the lock such
// a write is not the user's: what was typed for the lock may have gone into a
// form beneath it. The rest stays open: reading; choosing, cancelling and
// leaving an environment, which ends at a lock of its own and asks for an
// unlocked account itself where it stops one; and trusted-login, which unlocks.
// Shell preferences and approvals are answered before this (server.go).
func clientWrite(method, path string) bool {
	if method == http.MethodGet || method == http.MethodHead {
		return false
	}
	return path == "hosts" || strings.HasPrefix(path, "hosts/") || path == "ssh-config" || path == "plugins/grants"
}

// viewLocked reports whether the window shows the lock of this computer's
// account. There is nothing to unlock without an account, and a passwordless
// workspace opens by itself. A remote host's workbench has an account of its
// own, while this computer's is locked on purpose (leaveLocal); with no
// environment on screen there is no lock either.
func (s *Server) viewLocked(r *http.Request) bool {
	locked := func(v accountView) bool { return v.Exists && !v.Unlocked && !v.TrustedLocal }
	if d := s.remote.desktop; d != nil {
		v, ok := d.localAccount(r.Context())
		return ok && locked(v)
	}
	return s.account != nil && !s.remote.isRemote() && locked(s.account.viewFor(s.hasTrustedView(r)))
}

func (s *Server) clientRequest(w http.ResponseWriter, r *http.Request) {
	g := s.remote
	if g == nil {
		http.Error(w, "远程连接服务不可用", 503)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/client/")
	if clientWrite(r.Method, path) && s.viewLocked(r) {
		http.Error(w, "请先解锁 Cage lite", http.StatusLocked)
		return
	}
	if path == "ssh-config" {
		s.clientSSHConfig(w, r)
		return
	}
	if path == "browser-extensions" && (r.Method == http.MethodGet || r.Method == http.MethodPost) {
		s.localBrowserExtensions(w, r)
		return
	}
	if path == "project-shares" || strings.HasPrefix(path, "project-shares/") {
		s.clientProjectShareRequest(w, r, path)
		return
	}
	// Remote hosts' use of this computer's plugins is this computer's to list.
	if path == "plugins/grants" {
		s.clientPluginGrants(w, r)
		return
	}
	if path == "plugins/sync" || path == "plugins/bridge" {
		s.clientPluginsRequest(w, r, path)
		return
	}
	if path == "commit" || path == "disconnect" || path == "local" {
		defer g.drainClosedClientShares()
		defer g.drainClosedRemotePluginServices()
	}
	if path == "trusted-login" {
		r = r.WithContext(context.WithValue(r.Context(), localWindowKey{}, s.fromLocalWindow(r)))
	}
	if g.desktop != nil && g.desktop.handle(path, w, r) {
		return
	}
	switch {
	case r.Method == "GET" && path == "context":
		jsonReply(w, g.context())
	case r.Method == "GET" && path == "connection":
		jsonReply(w, g.context().State)
	case r.Method == "GET" && path == "hosts":
		hosts, err := g.store.List()
		if err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, map[string]any{"hosts": hosts})
	case (r.Method == "POST" && path == "hosts") || (r.Method == "PUT" && strings.HasPrefix(path, "hosts/")):
		var host remotehost.HostProfile
		if !readJSON(w, r, &host) {
			return
		}
		if r.Method == "PUT" {
			host.ID = strings.TrimPrefix(path, "hosts/")
		} else {
			host.ID = ""
		}
		if g.desktop != nil {
			g.desktop.change.Lock()
			defer g.desktop.change.Unlock()
		}
		if host.ID != "" && g.hostInUse(host.ID) {
			http.Error(w, "请先断开这台主机，再修改连接配置", 409)
			return
		}
		saved, err := g.store.Upsert(host)
		if err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, saved)
	case r.Method == "DELETE" && strings.HasPrefix(path, "hosts/"):
		id := strings.TrimPrefix(path, "hosts/")
		if g.desktop != nil {
			g.desktop.change.Lock()
			defer g.desktop.change.Unlock()
		}
		if g.hostInUse(id) {
			http.Error(w, "请先断开这台主机，再删除本机连接配置", 409)
			return
		}
		if err := g.store.Delete(id); err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, map[string]bool{"ok": true})
	case r.Method == "POST" && path == "connect":
		var input struct {
			HostID     string `json:"host_id"`
			Deploy     bool   `json:"deploy,omitempty"`
			Passphrase string `json:"passphrase"`
		}
		if !readJSON(w, r, &input) {
			return
		}
		secret := []byte(input.Passphrase)
		input.Passphrase = ""
		state, err := g.manager.Connect(input.HostID, remotehost.ConnectSecrets{Passphrase: secret, Deploy: input.Deploy})
		clear(secret)
		if err != nil {
			clear(secret)
			requestError(w, err)
			return
		}
		g.setRemote(true)
		w.WriteHeader(http.StatusAccepted)
		jsonReply(w, state)
	case r.Method == "POST" && (path == "disconnect" || path == "local"):
		if path == "local" && g.clientOnly {
			http.Error(w, "轻量客户端仅连接远程环境", 409)
			return
		}
		var input struct {
			ConnectionID string `json:"connection_id"`
		}
		if !readJSON(w, r, &input) {
			return
		}
		if err := g.manager.Disconnect(input.ConnectionID); err != nil {
			requestError(w, err)
			return
		}
		if path == "local" {
			g.setRemote(false)
		}
		jsonReply(w, g.context())
	default:
		http.NotFound(w, r)
	}
}

func (g *remoteGateway) hostInUse(id string) bool {
	c := g.context()
	inUse := func(state remotehost.ConnectionState) bool {
		return state.HostID == id && (state.State == "connecting" || state.State == "connected")
	}
	return inUse(c.State) || (c.Candidate != nil && inUse(c.Candidate.Connection))
}

func requestConnection(r *http.Request) string {
	if value := r.Header.Get(connectionHeader); value != "" {
		return value
	}
	return r.URL.Query().Get("connection")
}

// routeRemote runs after local Host/Origin/session authentication and before
// the local account gate. Only business API requests cross SSH: neither the
// remote server's scripts nor its bootstrap/update routes enter the client.
func (s *Server) routeRemote(w http.ResponseWriter, r *http.Request) bool {
	if s.remote == nil || !strings.HasPrefix(r.URL.Path, "/api/") {
		return false
	}
	if strings.HasPrefix(r.URL.Path, "/api/client/") {
		s.clientRequest(w, r)
		return true
	}
	switch r.URL.Path {
	case "/api/session", "/api/launch", "/api/handoff":
		return false
	case "/api/remote/manifest":
		if s.remote.desktop != nil {
			http.NotFound(w, r)
			return true
		}
		return false
	}
	if r.URL.Path == "/api/diagnostics/events" {
		return false
	}
	var session *remotehost.Session
	remote := true
	var err error
	if desktop := s.remote.desktop; desktop != nil {
		session, remote, err = desktop.acquire(requestConnection(r))
	} else if !s.remote.isRemote() {
		if s.clientOnly && r.URL.Path != "/api/diagnostics/events" {
			http.Error(w, "请先连接远程主机", 409)
			return true
		}
		if id := requestConnection(r); id != "" && id != "local" {
			http.Error(w, "连接已经切换，请重新打开当前工作台", 409)
			return true
		}
		return false
	} else {
		session, err = s.remote.manager.Acquire(requestConnection(r))
	}
	// The local transport authenticates to its controller on behalf of the
	// gateway: the requesting window is checked before that credential is
	// forwarded (upstream dda5db38).
	if !remote && strings.HasPrefix(r.URL.Path, "/api/host-tools/approvals/") && r.URL.Path != "/api/host-tools/approvals/channel" && !s.approvalFromWindow(r) {
		http.Error(w, "请在本机 Cage lite 窗口处理授权请求", http.StatusForbidden)
		return true
	}
	// The local transport carries this computer's window proof for any
	// caller: a keyless reset and 删除账户 pass only from that window, and
	// never to another computer. Any other caller is marked
	// below (notWindowHeader).
	window := s.hasTrustedView(r)
	if r.URL.Path == "/api/account/forgot-reset" || r.URL.Path == "/api/account/delete" {
		if remote || !window || requestInitiator(r) == jobInitiatorAgent {
			http.Error(w, errProofLocalOnly.Error(), http.StatusForbidden)
			return true
		}
	}
	// A remote host's questions reach this computer over its approval
	// channel, never as a window's event stream.
	if remote && (r.URL.Path == "/api/projects/client-share" || strings.HasPrefix(r.URL.Path, "/api/host-tools/approvals/") || r.URL.Path == "/api/host-tools/client-bridge") {
		http.NotFound(w, r)
		return true
	}
	// Installing a draft and syncing a plugin only ever widen what runs on
	// the remote host. The agent channel is refused here as well, so a remote
	// host from before its own check does not install what the agent sent
	// (cage-13 R3). /api/host-tools needs its body read and is left to the
	// remote host.
	if remote && r.Method == http.MethodPost && requestInitiator(r) == jobInitiatorAgent {
		switch r.URL.Path {
		case "/api/host-tools/drafts/install":
			refuseAgent(w, usererror.Fail("安装插件草稿", "原因是 Agent 通道不能安装插件草稿", "在 Cage lite 窗口的「待审核草稿」里安装", nil))
			return true
		case "/api/host-tools/sync":
			refuseAgent(w, usererror.Fail("同步插件", "原因是 Agent 通道不能安装插件", "从连着这台主机的 Cage lite 窗口同步", nil))
			return true
		}
	}
	if remote && r.Method == http.MethodPost && (r.URL.Path == "/api/host-tools" || r.URL.Path == "/api/host-tools/sync" || r.URL.Path == "/api/host-tools/drafts/install" || r.URL.Path == "/api/host-tools/drafts/discard") && !s.hasTrustedView(r) {
		http.Error(w, "请在本机 Cage lite 窗口管理远程插件", http.StatusForbidden)
		return true
	}
	if r.URL.Path == "/api/agent-awake" && (remote || r.Method == http.MethodPost && !window) {
		httpFailure(w, errAwakeElsewhere, http.StatusForbidden)
		return true
	}
	if remote && (r.URL.Path == "/api/environment/storage" || r.URL.Path == "/api/environment/storage/recover") {
		http.Error(w, "请在虚拟机所在电脑上调整环境存储", http.StatusForbidden)
		return true
	}
	if err != nil {
		http.Error(w, "连接不可用或已切换，请重新选择工作环境", 409)
		return true
	}
	if remote && session != nil {
		s.remote.ensureRemotePluginServices(session, s.remote.context().Name, s.hostViewProfile())
	}
	if r.URL.Path == "/api/diagnostics/export" {
		if !s.diagnosticMu.TryLock() {
			http.Error(w, "正在导出另一份诊断包，请稍候", http.StatusConflict)
			return true
		}
		defer s.diagnosticMu.Unlock()
	}
	if remote && strings.HasPrefix(r.URL.Path, "/api/mobile/") {
		http.Error(w, "手机只连接当前电脑的环境", http.StatusForbidden)
		return true
	}
	if remote && (r.URL.Path == "/api/mobile-pair" || strings.HasPrefix(r.URL.Path, "/api/mobile-pair/")) {
		http.Error(w, "请切换到这台电脑的本机环境，再管理手机配对", http.StatusForbidden)
		return true
	}
	// The files saved on this computer and what was taken off the 下载
	// lists are this computer's, kept per remote instance.
	if remote && ((r.Method == "GET" && (r.URL.Path == "/api/browser/files/saved" || r.URL.Path == "/api/browser/files/removed")) ||
		(r.Method == "POST" && r.URL.Path == "/api/browser/files/remove")) {
		profile, err := clientDownloadProfile(s.profile, ClientContext{Mode: "remote", InstanceID: session.Ref.InstanceID})
		if err != nil {
			requestError(w, err)
			return true
		}
		switch r.URL.Path {
		case "/api/browser/files/saved":
			serveSavedDownloads(w, profile)
		case "/api/browser/files/removed":
			jsonReply(w, readRemovedDownloads(profile))
		default:
			serveRemoveDownloads(w, r, profile)
		}
		return true
	}
	target, err := url.Parse(session.Origin)
	if err != nil {
		http.Error(w, "远程入口无效", 502)
		return true
	}
	ctx, cancel := context.WithCancel(r.Context())
	stop := context.AfterFunc(session.Context, cancel)
	defer func() { stop(); cancel() }()
	proxy := &httputil.ReverseProxy{
		Transport:     session.Transport,
		FlushInterval: -1,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(target)
			p.Out.Host = target.Host
			p.Out.Header.Del(connectionHeader)
			p.Out.Header.Del(notWindowHeader)
			if !window {
				p.Out.Header.Set(notWindowHeader, "1")
			}
			query := p.Out.URL.Query()
			query.Del("connection")
			p.Out.URL.RawQuery = query.Encode()
		},
		ModifyResponse: func(response *http.Response) error {
			response.Header.Del("Set-Cookie")
			response.Header.Del("Content-Security-Policy")
			response.Header.Del("Access-Control-Allow-Origin")
			response.Header.Set("X-Content-Type-Options", "nosniff")
			if response.StatusCode == http.StatusOK && response.Request.URL.Path == "/api/diagnostics/export" && strings.HasPrefix(response.Header.Get("Content-Type"), "application/zip") {
				return s.addDesktopDiagnosticResponse(response)
			}
			if response.StatusCode >= 300 && response.StatusCode < 400 {
				return gatewayRefusal("remote redirects are refused")
			}
			if downloadID := strings.TrimSuffix(strings.TrimPrefix(response.Request.URL.Path, "/api/browser/files/downloads/"), "/content"); strings.HasSuffix(response.Request.URL.Path, "/content") && browserFileID.MatchString(downloadID) {
				name := "download"
				_, parameters, err := mime.ParseMediaType(response.Header.Get("Content-Disposition"))
				if err == nil && browserDownloadName(parameters["filename"]) {
					name = parameters["filename"]
				}
				response.Header.Set("Content-Type", "application/octet-stream")
				response.Header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
				return nil
			}
			if response.StatusCode != http.StatusSwitchingProtocols && response.StatusCode != http.StatusNoContent {
				contentType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
				if err != nil {
					return gatewayRefusal("remote response has no supported content type")
				}
				switch contentType {
				case "application/json", "text/plain", "text/event-stream", "application/octet-stream", "application/zip", "image/png", "image/jpeg", "image/webp":
				case "application/x-tar":
					// The files copied in the environment, for the Windows
					// shell's clipboard (cage clipboard-files receive); no
					// other answer may be an archive.
					id, ok := strings.CutPrefix(r.URL.Path, "/api/clipboard/files/")
					if !ok || !browserFileID.MatchString(id) || r.Method != http.MethodGet || response.StatusCode != http.StatusOK {
						return gatewayRefusal("remote archive is only allowed for clipboard file downloads")
					}
				case "image/svg+xml":
					if r.Method != http.MethodGet || r.URL.Path != hostPluginIconPath || response.StatusCode != http.StatusOK {
						return gatewayRefusal("remote SVG is only allowed for plugin icons")
					}
					// The gateway strips upstream policies. Apply our own sandbox to the icon.
					response.Header.Set("Content-Security-Policy", hostPluginIconCSP)
				default:
					return gatewayRefusal("remote active content is refused")
				}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			var merge diagnosticMergeError
			if errors.As(err, &merge) {
				_ = diagnostics.New(s.profile).Record("error", "diagnostics", "desktop log merge failed: "+merge.Error())
				http.Error(w, merge.Error(), http.StatusInternalServerError)
				return
			}
			message, status := gatewayFailure(remote, err)
			http.Error(w, message, status)
		},
	}
	proxy.ServeHTTP(w, r.WithContext(ctx))
	return true
}
