package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

var (
	validateProxyCore    = managedproxy.Validate
	startProxyCore       = managedproxy.Start
	fetchProxySource     = managedproxy.Fetch
	proxyCorePath        = managedproxy.CorePath
	readRelayGroupActive = managedproxy.ActiveMember
)

// proxyStoppedReason is why networking stays closed while the built-in proxy
// the user stopped stays stopped (gateCloseReasons in safety-state.mjs).
const proxyStoppedReason = "内置代理已停止"

type proxyInput struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	URL          string `json:"url"`
	Content      string `json:"content"`
	Interval     int    `json:"interval_hours"`
	HostDownload bool   `json:"host_download"`
	// Relay: what is imported is the 前置 of the Ferry steps (Source.Relay).
	Relay bool `json:"relay"`
	// ViaNode downloads this once through the selected node (the
	// 「经所选节点更新」 tool), whatever the preference says.
	ViaNode    bool                    `json:"via_node"`
	NodeID     string                  `json:"node_id"`
	NodeIDs    []string                `json:"node_ids"`
	Hops       []managedproxy.RouteHop `json:"hops"`
	Port       int                     `json:"port"`
	Server     string                  `json:"server"`
	ServerPort int                     `json:"server_port"`
	// RealityMLKEM sets a VLESS REALITY node's support-x25519mlkem768:
	// "source" follows the source, "on" and "off" are kept across refreshes.
	RealityMLKEM string `json:"reality_mlkem"`
	// Action may repeat the operation named by the request path, which
	// scripted callers tend to send (#763); a different value is rejected.
	Action string `json:"action"`
	// Like imports the subscription of a 前置 once more, as a source of its own:
	// 更换前置 with nothing new filled in, whose link the page never sees. The
	// one in use stays until the new one is shown to work.
	Like string `json:"like"`
	// KeepPause: a pause the user made by hand outlives this change, as the
	// Ferry steps ask for: they change the route without being asked to resume.
	KeepPause bool `json:"keep_pause"`
	// ConnectOnly applies a 前置 with no route in use, only for the Ferry steps
	// to measure the nodes and to sign in through it: it is no exit, and the
	// network stays closed (ferryConnecting).
	ConnectOnly bool `json:"connect_only"`
	// leavingFerry deletes the Ferry source under the route that ends at it
	// (ferryRemove).
	leavingFerry bool
	// viaFerry marks an import or update Cage makes for its Ferry sign-in:
	// the subscription is fetched through the relay hop, like the sign-in,
	// since this computer's network may not reach Ferry.
	viaFerry bool
	// ConfirmRefresh identifies the failed job whose subscription was
	// reviewed: the update applies that download, dropping the route (#1136).
	ConfirmRefresh string `json:"confirm_refresh"`
	// scheduled marks the timed update (refreshProxySubscriptions): one that
	// changes the nodes waits until nothing goes through the core.
	scheduled bool
	// deferred is the download a scheduled update put off, applied now.
	deferred *deferredProxyRefresh
}

// A scheduled subscription update whose nodes changed while the network was
// in use (an update must not cut off what is running). The
// download waits in memory, like pendingProxyRefresh, and is applied once
// the core carries no connection, or at once when the network is not open.
// updated is the source's last update when it was put off: any update since
// (by hand, Ferry's, a confirmed one) makes this download stale. Each source
// has its own, so one that waits holds up no other source's updates.
type deferredProxyRefresh struct {
	sourceID, sourceURL string
	updated             time.Time
	data                []byte
	usage               string
	fetched             time.Time
	// retry is the earliest next try after a job found the core in use
	// again: every job stops the running network monitor.
	retry time.Time
}

const deferredRefreshRetry = time.Minute

// current says the download is still its source's newest content. After the
// source's update interval it is not: the source is due again.
func (d *deferredProxyRefresh) current(p managedproxy.Store) bool {
	return slices.ContainsFunc(p.Sources, func(src managedproxy.Source) bool {
		return src.ID == d.sourceID && src.URL == d.sourceURL && src.Updated.Equal(d.updated) &&
			time.Since(d.fetched) < time.Duration(src.Interval)*time.Hour
	})
}

// dropStaleRefreshes frees the downloads that can no longer be applied.
func (s *Server) dropStaleRefreshes(p managedproxy.Store) {
	maps.DeleteFunc(s.deferredProxyRefreshes, func(_ string, d *deferredProxyRefresh) bool { return !d.current(p) })
}

// proxyCarriesConnections says the running core has a connection open. A
// core that does not answer carries none worth waiting for: the update goes
// in. Cage's own connections to Ferry (the long poll, held open almost all
// the time, the heartbeat, the Ferry source's download) are not counted:
// nobody uses them, and counting them would keep a put-off update from ever
// going in while signed in to Ferry. Tests replace it.
var proxyCarriesConnections = func(ctx context.Context, profile string) bool {
	var reply proxyConnectionList
	if err := managedproxy.API(ctx, profile, "GET", "/connections", nil, &reply); err != nil {
		return false
	}
	return reply.carriesOthersThan(ferryOwnEndpoints(profile))
}

// proxyConnectionList is the part of the core's /connections this reads.
type proxyConnectionList struct {
	Connections []struct {
		Metadata struct {
			Host        string `json:"host"`
			IP          string `json:"destinationIP"`
			Port        string `json:"destinationPort"`
			InboundUser string `json:"inboundUser"`
		} `json:"metadata"`
	} `json:"connections"`
}

// carriesOthersThan says a connection is open to anything but own
// ("host:port"). Cage reaches Ferry with a node's credential (ferryHopClient),
// so a connection of the environment's own credential is the user's even when
// it goes to the Ferry host.
func (l proxyConnectionList) carriesOthersThan(own map[string]bool) bool {
	for _, c := range l.Connections {
		m := c.Metadata
		// Ferry at an IP address has no host name in the metadata. node-*
		// is also an account route's credential: an account's own traffic
		// to Ferry's address would count as Cage's (accepted, it is rare).
		to := m.Host
		if to == "" {
			to = m.IP
		}
		mine := own[strings.ToLower(to)+":"+m.Port] && (m.InboundUser == "" || strings.HasPrefix(m.InboundUser, "node-"))
		if !mine {
			return true
		}
	}
	return false
}

// refreshChangesNodesInUse says an update changes a node something uses
// now: a fixed hop of the environment's route, its exit (Ferry moving the
// route to a new exit, say), or an account's exit or 前置. Such an update is
// not put off, even while the core is busy: the old node may be gone. The
// candidates of an auto 前置 may wait; its group fails over by itself.
func (s *Server) refreshChangesNodesInUse(next managedproxy.Store) bool {
	saved, err := managedproxy.Load(s.profile)
	if err != nil {
		return true
	}
	fixed := func(p managedproxy.Store) ([]string, error) {
		hops, err := p.ResolveRoute()
		ids := make([]string, len(hops))
		for i, hop := range hops {
			ids[i] = hop.NodeID
			if hop.Relay != nil {
				ids[i] = "group:" + hop.GroupName
			}
		}
		return ids, err
	}
	before, err := fixed(saved)
	if err != nil {
		return true
	}
	after, err := fixed(next)
	if err != nil || !slices.Equal(before, after) {
		return true
	}
	used := slices.Clone(before)
	if list, err := s.loadClaudeAccounts(); err == nil {
		for _, a := range list.Accounts {
			used = append(used, a.ProxyNodeID, a.ProxyViaID)
		}
		used = append(used, list.PendingProxyNode, list.PendingProxyVia)
	}
	for _, id := range used {
		if id == "" || strings.HasPrefix(id, "group:") {
			continue
		}
		old, had := saved.Find(id)
		now, has := next.Find(id)
		if had != has {
			return true
		}
		// Compared as stored: a saved config reads numbers back as float64,
		// a downloaded one has them as int.
		before, err1 := json.Marshal(old.Config)
		after, err2 := json.Marshal(now.Config)
		if had && (err1 != nil || err2 != nil || !bytes.Equal(before, after)) {
			return true
		}
	}
	return false
}

// editChangesNodesInUse says an edit of a node changes what the core dials
// now: the environment's route, Ferry's chain and 前置 included, with every
// candidate of a 前置 group, or the route of an account, now or at the last
// apply. Unreadable, it counts as in use.
func (s *Server) editChangesNodesInUse(next managedproxy.Store) bool {
	saved, err := managedproxy.Load(s.profile)
	if err != nil {
		return true
	}
	scope := s.nodeScope(nil)
	scope.AccountRoutes = append(scope.AccountRoutes, saved.AccountRoutes...)
	changed, err := saved.ChangesNodesInUse(next, scope)
	return err != nil || changed
}

// proxyInUse says applying new nodes now would cut something off: the
// environment runs, its network is open and the core carries a connection.
func (s *Server) proxyInUse() bool {
	if !s.vmRunning() {
		return false
	}
	s.mu.Lock()
	open := s.safety.Gate != nil && s.safety.Gate.Mode == cage.GateOpen
	s.mu.Unlock()
	if !open {
		return false
	}
	ctx, cancel := context.WithTimeout(s.lifetimeContext(), 3*time.Second)
	defer cancel()
	return proxyCarriesConnections(ctx, s.profile)
}

// canApplyQuietly says a change that nobody waits for can go in now. It cuts
// nothing off, and it does not end a closed network's own recheck, which is
// only for the configuration the network closed with.
func (s *Server) canApplyQuietly() bool {
	if !s.vmRunning() {
		return true
	}
	s.mu.Lock()
	recovering := s.recovery.RunID != ""
	s.mu.Unlock()
	return !recovering && !s.proxyInUse()
}

// runtimeUnchanged says p renders the same core configuration as the store
// on disk, the one the running core was started from.
func (s *Server) runtimeUnchanged(p managedproxy.Store) bool {
	saved, err := managedproxy.Load(s.profile)
	if err != nil {
		return false
	}
	before, err := saved.Runtime(s.profile)
	if err != nil {
		return false
	}
	after, err := p.Runtime(s.profile)
	return err == nil && bytes.Equal(before, after)
}

// How long the core may take to answer before an update takes it for stopped.
// A busy computer can miss the first limit, so a check that only ran out of
// time gets the second one. Tests replace them.
var proxyCoreAnswerLimits = []time.Duration{2 * time.Second, 10 * time.Second}

// proxyCoreRuns says the core runs p's route, so an update that changes
// nothing in it has nothing to apply. A core that carries connections of the
// open network runs, however slowly it answers: it is never restarted for
// such an update.
func (s *Server) proxyCoreRuns(ctx context.Context, p managedproxy.Store) bool {
	for _, limit := range proxyCoreAnswerLimits {
		check, cancel := context.WithTimeout(ctx, limit)
		running := proxyCoreRunning(check, s.profile, p)
		timedOut := errors.Is(check.Err(), context.DeadlineExceeded)
		cancel()
		if running {
			return true
		}
		if !timedOut {
			break
		}
	}
	return s.proxyInUse()
}

// The full check after an update that changed nothing, and the one after a
// change was applied. Tests replace them.
var (
	safetyCheckAfterUpdate = (*Server).runSafetyCheck
	safetyCheckAfterApply  = (*Server).runSafetyCheck
)

// recheckClosedNetwork is the rest of an update the user started when the core
// runs and its nodes did not change: if the network is closed, it runs the
// full check, the only thing that opens it again. The core and the open
// network stay as they are, and so does a pause, whenever the user made it. A
// lost uplink has its own recovery, which binds the core to the new one first.
func (s *Server) recheckClosedNetwork(cfg cage.Config) error {
	s.mu.Lock()
	skip := s.networkHeldLocked() || s.closing || s.proxyNetworkLost
	s.mu.Unlock()
	if skip || !s.vmRunning() {
		return nil
	}
	// Saved already, whatever the rest comes to.
	s.jobs.execution().settingsSaved()
	client, err := s.gateClient()
	if err != nil {
		return networkNotRestored(err)
	}
	ctx, cancel := context.WithTimeout(s.operationContext(), 5*time.Second)
	defer cancel()
	state, err := client.Status(ctx)
	if err == nil && state.Mode != cage.GateOpen && state.Configuration != cfg.Fingerprint() {
		// An earlier apply saved its node but could not tell the gate, which
		// then refuses every check.
		state, err = client.SyncProxyRevision(ctx)
	}
	if err != nil {
		return networkNotRestored(err)
	}
	s.publishGate(state)
	if state.Mode == cage.GateOpen {
		return nil
	}
	s.mu.Lock()
	pending := s.recovery
	s.mu.Unlock()
	scheduled := s.keepRecovery(pending, state, cfg.Fingerprint())
	s.setMessage("正在重新检查环境与出口，通过后自动恢复联网…")
	err = safetyCheckAfterUpdate(s)
	if scheduled {
		// This was the scheduled recheck's attempt too: when it failed, the
		// next one is still due.
		err = s.finishNetworkRecovery(pending, err)
	}
	s.mu.Lock()
	paused := s.networkHeldLocked()
	s.mu.Unlock()
	if paused && s.operationContext().Err() == nil {
		return nil // Paused meanwhile: the update is saved, and the pause stays.
	}
	err = usererror.Own(err)
	if f, ok := err.(*usererror.Failure); ok && f.Lead == "" {
		f.Lead = "联网检查未通过" // not the update
	}
	return networkNotRestored(err)
}

// networkNotRestored adds to a failed check that the change itself is saved.
func networkNotRestored(err error) error {
	if _, structured := usererror.AsFailure(err); err == nil || structured || errors.Is(err, context.Canceled) {
		return err
	}
	return fmt.Errorf("代理节点已保存，外网尚未恢复；请重新检查联网条件：%w", usererror.Display("恢复联网", err, "请重新检测；仍失败时导出诊断包。"))
}

// Keep only the last manually requested conflicting refresh in memory. Its
// subscription can contain node credentials and must not be sent to the UI.
type pendingProxyRefresh struct {
	jobID, sourceID, sourceURL, revision string
	// localHandle: the content-bound handle of the configuration a local
	// import read. Only an import-local with that handle may confirm it, and
	// a pending refresh (empty) only a refresh.
	localHandle string
	updated     time.Time
	data        []byte
	usage       string
}

func (s *Server) proxyStatus(w http.ResponseWriter, r *http.Request) {
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		requestError(w, err)
		return
	}
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		requestError(w, err)
		return
	}
	blocked := p.BlockedNodes()
	sources := []any{}
	ferry := s.ferryRelaySources(p)
	listed := map[string]map[string]any{}
	for _, src := range p.Sources {
		nodes := []any{}
		for _, n := range src.Nodes {
			node := map[string]any{"id": n.ID, "name": n.Name, "type": n.Type}
			listed[n.ID] = node
			if n.SupportsRealityMLKEM() {
				mode := "source"
				if n.RealityMLKEM != nil {
					mode = "off"
					if *n.RealityMLKEM {
						mode = "on"
					}
				}
				node["reality_mlkem"] = mode
			}
			if src.URL == "" {
				// Local nodes can be edited in place, so the form shows their
				// address. Credentials and other options are never returned.
				// A WireGuard node with several peers is changed through YAML.
				if server, port, ok := n.SingleAddress(); ok {
					node["server"], node["port"] = server, port
				} else {
					node["multiple_endpoints"] = true
				}
			}
			if reason := blocked[n.ID]; reason != "" {
				node["blocked_reason"] = reason
			}
			if p.LocalRelay(n.ID) {
				node["relay"] = true
			}
			if slices.Contains(ferry, src.ID) {
				node["site"] = p.NodeSite(n)
			}
			nodes = append(nodes, node)
		}
		host := ""
		if u, e := url.Parse(src.URL); e == nil {
			host = u.Hostname()
		}
		sources = append(sources, map[string]any{"id": src.ID, "name": src.Name, "remote": src.URL != "", "host": host, "interval_hours": src.Interval, "updated_at": src.Updated, "error": src.Error, "usage": src.Usage, "nodes": nodes, "skipped": src.Skipped, "ferry": slices.Contains(ferry, src.ID), "relay": src.IsRelaySubscription()})
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	_, appliedErr := managedproxy.Applied(s.profile, cfg.ProxyURL, cfg.ProxyRevision)
	active := appliedErr == nil
	running := proxyCoreRunning(ctx, s.profile, p)
	connecting := ""
	if ferryConnecting(p) {
		// No route is applied: the node is no exit.
		connecting, active, p.Selected, p.Chain, p.RouteHops = p.Selected, false, "", nil, nil
	}
	if active && running {
		// A node saved without a restart of the core: 待应用 until it starts.
		if pending, err := p.Pending(s.profile); err == nil {
			for id, node := range listed {
				if pending.Node(id) {
					node["pending"] = true
				}
			}
		}
	}
	state, label := "unconfigured", "尚未配置"
	_, selected := p.Find(p.Selected)
	if selected {
		state, label = "unapplied", "尚未应用"
	}
	if active {
		state, label = "stopped", "代理已停止"
		if running {
			state, label = "prepared", "待启动环境"
			if s.vmRunning() {
				state, label = "paused", "外网未放行"
				if client, e := s.gateClient(); e == nil {
					if gate, e := client.Status(ctx); e == nil {
						if gate.Mode == cage.GateChecking {
							state, label = "checking", "正在检查"
						} else if gate.Mode == cage.GateOpen && gate.Report != nil && gate.Report.Authorizes(gate.RunID, cfg.Fingerprint(), time.Now()) == nil && time.Now().Before(gate.Until) {
							state, label = "ready", "已联网"
						}
					}
				}
			}
		}
	}
	var version struct {
		Version string `json:"version"`
	}
	if running {
		_ = managedproxy.API(ctx, s.profile, "GET", "/version", nil, &version)
	}
	_, coreErr := proxyCorePath()
	coreError := ""
	if coreErr != nil {
		coreError = coreErr.Error()
	}
	route, routeErr := p.Route()
	if route == nil {
		route = append([]string{}, p.Chain...)
	}
	routeHops, hopErr := p.ResolveRoute()
	if hopErr != nil {
		routeHops = make([]managedproxy.ResolvedHop, 0, len(p.RouteHops))
		for _, hop := range p.RouteHops {
			routeHops = append(routeHops, managedproxy.ResolvedHop{NodeID: hop.NodeID, Relay: hop.Relay})
		}
		if len(routeHops) == 0 && len(route) > 0 {
			for _, id := range route {
				routeHops = append(routeHops, managedproxy.ResolvedHop{NodeID: id})
			}
		}
	} else if running {
		for i := range routeHops {
			if routeHops[i].Relay != nil && routeHops[i].GroupName != "" {
				routeHops[i].ActiveNodeID = readRelayGroupActive(ctx, s.profile, routeHops[i].GroupName)
			}
		}
	}
	// The 前置 a Ferry exit goes through as an account exit: a node's name,
	// or the auto 前置 (the interface names it).
	accountVia, accountViaAuto := "", false
	if hopErr == nil && len(routeHops) >= 2 {
		if hop := routeHops[len(routeHops)-2]; hop.Relay != nil {
			accountViaAuto = true
		} else if n, ok := p.Find(hop.NodeID); ok {
			accountVia = n.Name
		}
	}
	routeError := ""
	if routeErr != nil && selected {
		routeError = routeErr.Error()
		if errors.Is(routeErr, managedproxy.ErrLocalProxyNode) {
			state, label = "migration_required", "需要迁移代理节点"
		}
	} else if state == "stopped" {
		// The core of the rolled-back route did not start: that job's error
		// is the reason it is stopped.
		last := s.jobs.snapshot()
		if last.Kind == "proxy" && last.stoppedProxyRevision == p.Revision && p.Revision != "" {
			routeError = last.Error
		}
	}
	s.mu.Lock()
	udpOpen := s.udpOpenLocked()
	s.mu.Unlock()
	// restart_to_apply: a route applied now gives the environment another
	// proxy address, so a running one restarts (applyProxy). The interface asks
	// first; a route applied behind the same address, also after the last one
	// went with its source, keeps it running.
	jsonReply(w, map[string]any{"restart_to_apply": cfg.ProxyURL != p.Endpoint(), "route": route, "route_hops": routeHops, "route_error": routeError, "sources": sources, "selected": p.Selected, "connecting": connecting, "port": p.Port, "running": running, "active": active, "state": state, "state_label": label, "network_open": state == "ready", "core_available": coreErr == nil, "core_error": coreError, "version": version.Version, "revision": p.Revision, "bootstrap_dns": strings.Join(p.NodeResolvers(), "、"), "udp_blocked": !udpOpen, "ipv6_blocked": true, "local_relays": append([]int{}, p.LocalRelays...), "account_via": accountVia, "account_via_auto": accountViaAuto})
}
func (s *Server) proxyMutation(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("action") == "import-local" && !s.requireLocalConfigAccess(w, r) {
		return
	}
	var input proxyInput
	if !readJSON(w, r, &input, 12<<20) {
		return
	}
	action := r.PathValue("action")
	allowed := map[string]bool{"import": true, "import-local": true, "refresh": true, "edit": true, "edit-node": true, "delete": true, "select": true, "restart": true, "stop": true, "route": true}
	if !allowed[action] {
		http.NotFound(w, r)
		return
	}
	if input.Action != "" && input.Action != action {
		http.Error(w, "字段 action 与请求路径不一致：此接口执行 "+action+"，可省略 action", http.StatusBadRequest)
		return
	}
	if err := checkProxyInput(action, input); err != nil {
		w.Header().Set("X-Cage-Recovery", agentCapabilitiesRecovery)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if proxyCoreActions[action] {
		if _, err := proxyCorePath(); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
	}
	s.mu.Lock()
	pauseVersion := s.safety.pauseVersion
	s.mu.Unlock()
	lead := s.proxyLeadAction(action, input)
	s.launchRequest(w, r, "proxy", func() error { return proxyActionFailure(lead, s.changeProxy(action, input, &pauseVersion)) })
}

// Every operation that validates or starts the bundled core fails before a job
// is queued when the core is missing; delete, edit and stop still work.
var proxyCoreActions = map[string]bool{"import": true, "import-local": true, "refresh": true, "edit-node": true, "select": true, "restart": true, "route": true}

// checkProxyInput rejects malformed input synchronously, so API callers get a
// 4xx instead of an accepted job that fails. Messages already shown by the
// workbench keep their wording, and translation. Checks against saved sources
// and nodes stay in changeProxy, which runs serialized with other operations.
func checkProxyInput(action string, in proxyInput) error {
	if in.ConfirmRefresh != "" && (action != "refresh" && action != "import-local" || in.Content != "" || in.URL != "" || in.HostDownload) {
		return errors.New("确认更新时仅需提供来源 id 和首次更新的作业 confirm_refresh")
	}
	if in.Relay && (action != "import" && action != "import-local" || in.ConfirmRefresh != "") {
		return errors.New("relay 只用于 proxy.import 和 proxy.import-local")
	}
	switch action {
	case "import":
		if in.ID != "" {
			return errors.New("proxy.import 不按 id 导入：GET /api/proxy/local-configs 列出的配置只能在本机 Cage lite 窗口中导入；请在 content 中提供整份配置，或在 url 中提供订阅链接")
		}
		if name := strings.TrimSpace(in.Name); name == "" || len(name) > 100 {
			return errors.New("请填写 1–100 字节的来源名称")
		}
		if in.Interval < 0 || in.Interval > 168 {
			return errors.New("更新间隔应为 0–168 小时，0 表示手动更新")
		}
		if in.Like != "" {
			if in.URL != "" || in.Content != "" {
				return errors.New("like 不能与 url 或 content 同时使用")
			}
			return nil
		}
		if in.URL == "" && strings.TrimSpace(in.Content) == "" {
			return errors.New("缺少 content 或 url：content 填写整份 Clash/Mihomo 配置或节点分享链接文本，url 填写 HTTPS 订阅链接")
		}
		if in.URL != "" && !subscriptionURL(in.URL) {
			return errors.New("订阅需要完整的 HTTPS 网址，不支持地址内用户名和密码")
		}
		if len(in.Content) > managedproxy.MaxImport {
			return errors.New("配置为空或超过 8 MiB")
		}
	case "import-local":
		if in.ID == "" {
			return errors.New("缺少 id：请填写 GET /api/proxy/local-configs 返回的配置 id")
		}
	case "refresh", "edit", "edit-node", "delete":
		if in.ID == "" {
			return errors.New("缺少 id：请填写 proxy.status 返回的来源 id")
		}
		if len(in.Content) > managedproxy.MaxImport {
			return errors.New("配置为空或超过 8 MiB")
		}
		if action == "edit" {
			if strings.TrimSpace(in.Name) == "" || len(in.Name) > 100 || in.Interval < 0 || in.Interval > 168 {
				return errors.New("名称或更新间隔无效")
			}
			if in.URL != "" && !subscriptionURL(in.URL) {
				return errors.New("订阅需要完整的 HTTPS 网址")
			}
		}
		if action == "edit-node" {
			if in.NodeID == "" {
				return errors.New("缺少 node_id：请填写 proxy.status 返回的节点 ID")
			}
			switch in.RealityMLKEM {
			case "":
			case "source", "on", "off":
				// The key exchange alone; an address with it is checked below.
				if in.Server == "" && in.ServerPort == 0 {
					return nil
				}
			default:
				return errors.New("reality_mlkem 只能选择 source、on 或 off")
			}
			// The same check as import: brackets only around an IPv6
			// address, an international name in its ASCII form.
			if _, err := managedproxy.NormalizeNodeAddress(in.Server, in.ServerPort); err != nil {
				return err
			}
		}
	case "select":
		if len(in.NodeIDs) > 0 || len(in.Hops) > 0 {
			return errors.New("proxy.select 只接受 node_id；多跳代理链请使用 proxy.route 的 node_ids 或 hops")
		}
		if in.NodeID == "" {
			return errors.New("缺少 node_id：请填写 proxy.status 返回的节点 ID")
		}
	case "route":
		if in.NodeID != "" {
			return errors.New("proxy.route 只接受 node_ids 或 hops：按入口到最终出口的顺序填写节点 ID 或中转组")
		}
		if len(in.NodeIDs) > 0 && len(in.Hops) > 0 {
			return errors.New("node_ids 与 hops 只能填写一个")
		}
		if len(in.NodeIDs) == 0 && len(in.Hops) == 0 {
			return errors.New("请至少选择一个最终出口")
		}
		if len(in.Hops) > 0 {
			if in.Hops[len(in.Hops)-1].Relay != nil {
				return errors.New("最终出口必须为单个固定节点，不能使用自动切换组")
			}
			for _, hop := range in.Hops {
				hasNode := hop.NodeID != ""
				hasRelay := hop.Relay != nil
				if hasNode == hasRelay {
					return errors.New("代理链配置无效，请重新配置代理")
				}
				if hasRelay {
					if hop.Relay.Strategy != managedproxy.RelayStrategyFallback && hop.Relay.Strategy != managedproxy.RelayStrategyURLTest {
						return errors.New("自动切换中转策略无效，请选择故障转移或最低延迟")
					}
					hasSource := strings.TrimSpace(hop.Relay.SourceID) != ""
					hasNodes := len(hop.Relay.NodeIDs) > 0
					if hasSource == hasNodes {
						return errors.New("自动切换中转组需要指定来源或自选节点列表")
					}
				}
			}
		}
	}
	if in.ConnectOnly && action != "select" {
		return errors.New("connect_only 只用于 proxy.select")
	}
	if (action == "select" || action == "restart" || action == "route") && in.Port != 0 && (in.Port < 1024 || in.Port > 65535) {
		return errors.New("代理端口应为 1024–65535")
	}
	return nil
}

func subscriptionURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

// subscriptionsViaNode: subscriptions are set to download through the
// selected node, and one is applied.
func (s *Server) subscriptionsViaNode(cfg cage.Config) bool {
	s.mu.Lock()
	viaNode := s.preferences.SubscriptionsViaNode
	s.mu.Unlock()
	return viaNode && cfg.RequireManagedProxy(s.profile) == nil
}

func (s *Server) subscriptionClient(host bool) (*http.Client, error) {
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		return nil, err
	}
	if host {
		return managedproxy.BootstrapClient(), nil
	}
	if err = cfg.RequireManagedProxy(s.profile); err != nil {
		return nil, err
	}
	e, err := cage.NewEgress(cfg)
	if err != nil {
		return nil, err
	}
	return &http.Client{Transport: &http.Transport{Proxy: nil, DialContext: e.DialContext}, Timeout: 30 * time.Second, CheckRedirect: managedproxy.SubscriptionRedirect}, nil
}
func (s *Server) changeProxy(action string, in proxyInput, resumeVersion *uint64) (result error) {
	// A later manual mutation supersedes any outstanding confirmation.
	// Automatic refreshes compare the source timestamp and applied revision below.
	if resumeVersion != nil && in.ConfirmRefresh == "" {
		s.pendingProxyRefresh = nil
	}
	defer func() {
		if len(s.deferredProxyRefreshes) == 0 {
			return
		}
		if saved, err := managedproxy.Load(s.profile); err == nil {
			s.dropStaleRefreshes(saved)
		}
	}()
	if in.scheduled || in.deferred != nil {
		// Whichever step failed, the source waits before it is downloaded
		// again. A cancelled job changed nothing: its download can still go in.
		defer func() {
			if result == nil || errors.Is(result, context.Canceled) {
				return
			}
			if in.deferred != nil {
				delete(s.deferredProxyRefreshes, in.ID)
			}
			s.proxySourceAttempted(in.ID)
		}()
	}
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		return err
	}
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		return err
	}
	ctx := s.operationContext()
	// Nobody asked for this change and waits for its result.
	automatic := resumeVersion == nil
	// resume is resumeVersion for the apply alone: the rest of this change is
	// the user's all the same.
	resume := resumeVersion
	if in.KeepPause && s.pausedByHand() {
		resume = nil
	}
	var localHandle string
	ferryRelay := in.Relay
	if action == "import-local" {
		localHandle = in.ID
		// Resolve the content-bound handle again inside the serialized job.
		// Never accept a path, subscription URL, or raw node secrets from the UI.
		confirm := in.ConfirmRefresh
		in, err = s.localProxyConfig(in.ID, ferryRelay)
		if err != nil {
			return err
		}
		if confirm != "" {
			// Re-importing a saved local source that dropped a hop of the
			// applied route is confirmed as a refresh is: the content that
			// job read replaces the source and the route is cleared (#1574).
			action, in = "refresh", proxyInput{ID: in.ID, ConfirmRefresh: confirm}
		}
	}
	if action == "stop" {
		if err = s.closeProxyGate(proxyStoppedReason); err != nil {
			return err
		}
		s.mu.Lock()
		s.coreRestart.stopped, s.coreRestart.armed = true, false
		s.mu.Unlock()
		return managedproxy.Stop(s.profile)
	}
	if action == "select" || action == "restart" || action == "route" {
		if action == "route" {
			if len(in.Hops) > 0 {
				if err := p.SetRouteHops(in.Hops); err != nil {
					return err
				}
			} else {
				if len(in.NodeIDs) == 0 {
					return errors.New("请至少选择一个最终出口")
				}
				p.Chain = append([]string(nil), in.NodeIDs...)
				p.Selected = p.Chain[len(p.Chain)-1]
				p.RouteHops = nil
				// A one-node route is the interface's single-exit mode. It keeps
				// the exit's imported dialer-proxy hops, as select does, instead of
				// overriding them with a direct connection (#345).
				if len(p.Chain) == 1 {
					p.Chain = nil
				}
				if _, err := p.Route(); err != nil {
					return err
				}
			}
		}
		if action == "select" {
			if _, ok := p.Find(in.NodeID); !ok {
				return errors.New("所选节点已不存在，请刷新列表")
			}
			if in.ConnectOnly {
				if p.Selected != "" && !ferryConnecting(p) {
					return errors.New("已有应用中的节点，不能只连接前置")
				}
				p.Selected, p.Chain, p.RouteHops, p.Connecting = in.NodeID, nil, nil, in.NodeID
				return s.applyProxy(p, cfg, proxyApplyOptions{selectExit: true, checkAfterAttach: true, connectOnly: true})
			}
			// select 表示单节点出口：替换（而非改写）现有链，避免把所选节点
			// 追加到已含该节点的链里造成重复；需要多跳请使用 route。
			p.Selected = in.NodeID
			p.Chain = nil
			p.RouteHops = nil
		}
		if in.Port != 0 {
			if in.Port < 1024 || in.Port > 65535 {
				return errors.New("代理端口应为 1024–65535")
			}
			p.Port = in.Port
		}
		if automatic && action == "restart" {
			return s.applyAutomatically(p, cfg)
		}
		return s.applyProxy(p, cfg, proxyApplyOptions{resumeVersion: resume, selectExit: action != "restart"})
	}
	_, oldRouteErr := p.Route()
	migrating := errors.Is(oldRouteErr, managedproxy.ErrLocalProxyNode)
	index := -1
	for i, src := range p.Sources {
		if src.ID == in.ID {
			index = i
			break
		}
	}
	prunedRelayNodes := 0
	var ferryExit managedproxy.Node // the exit in use, when Ferry's source is updated
	if action == "refresh" && index >= 0 && ferrySourceIndex(p, loadFerryState(s.profile)) == index {
		// Accounts on a Ferry exit this update drops move with it.
		sourceID, before := p.Sources[index].ID, slices.Clone(p.Sources[index].Nodes)
		if i := slices.IndexFunc(before, func(n managedproxy.Node) bool { return n.ID == p.Selected }); i >= 0 {
			ferryExit = before[i]
		}
		defer func() {
			// The update can be applied although the network check after it
			// failed. ferryFollowAccounts goes by the store on disk.
			s.ferryFollowAccounts(sourceID, before)
			if result == nil {
				s.ferryServedAgain()
			}
		}()
	}
	// What a scheduled update downloaded, kept for putting it off.
	var downloaded *deferredProxyRefresh
	if action == "delete" {
		if index < 0 {
			return errors.New("订阅来源不存在")
		}
		if in.leavingFerry {
			if state := loadFerryState(s.profile); ferryInRoute(p, state) || ferryConnecting(p) {
				p.Selected, p.Chain, p.RouteHops = "", nil, nil
			}
		} else if state := loadFerryState(s.profile); ferrySourceIndex(p, state) == index && ferryUseOf(p, state).on {
			return errFerryKeepsExit
		}
		if p.UsesSource(p.Sources[index].ID) {
			if p.HasRelayGroups() {
				return errSourceInUse
			}
			return errors.New("该来源包含当前代理链中的节点，请先选择并应用其他来源的节点")
		}
		p.Sources = append(p.Sources[:index], p.Sources[index+1:]...)
		if _, ok := p.Find(p.Selected); !ok {
			p.Selected = ""
			p.Chain = nil
			p.RouteHops = nil
		}
	} else if action == "edit-node" {
		// Address and port of a locally imported node can change in place; the
		// credentials and protocol options stay as imported (#204). Nodes of a
		// subscription are rewritten by its next refresh, so only their REALITY
		// key exchange choice, which a refresh keeps, can be set.
		if err := checkProxyInput(action, in); err != nil {
			return err
		}
		if index < 0 {
			return errors.New("订阅来源不存在")
		}
		src := &p.Sources[index]
		if src.URL != "" && in.Server != "" {
			return errors.New("订阅节点会在更新订阅时被覆盖，请在服务商处修改；只能编辑本地导入的节点")
		}
		var node *managedproxy.Node
		for i := range src.Nodes {
			if src.Nodes[i].ID == in.NodeID {
				node = &src.Nodes[i]
				break
			}
		}
		if node == nil {
			return errors.New("节点不存在")
		}
		if in.RealityMLKEM != "" {
			if !node.SupportsRealityMLKEM() {
				return errors.New("仅支持为 VLESS REALITY 节点设置密钥交换方式")
			}
			node.RealityMLKEM = nil
			if in.RealityMLKEM != "source" {
				enabled := in.RealityMLKEM == "on"
				node.RealityMLKEM = &enabled
			}
		}
		if in.Server != "" {
			// The server and port the node dials: a WireGuard node's one
			// peer. SetNodeAddress checks them as import does.
			if err := p.SetNodeAddress(*node, in.Server, in.ServerPort); err != nil {
				return err
			}
		}
		candidate := p
		if candidate.Selected == "" {
			candidate.Selected = in.NodeID
		}
		if err = validateProxyCore(ctx, s.profile, candidate); err != nil {
			return err
		}
	} else if action == "edit" {
		if index < 0 {
			return errors.New("订阅来源不存在")
		}
		if strings.TrimSpace(in.Name) == "" || len(in.Name) > 100 || in.Interval < 0 || in.Interval > 168 {
			return errors.New("名称或更新间隔无效")
		}
		if in.URL != "" && in.URL != p.Sources[index].URL && !in.viaFerry {
			// Another subscription there would be another exit under Ferry's name.
			if state := loadFerryState(s.profile); ferrySourceIndex(p, state) == index && ferryUseOf(p, state).on {
				return errFerryKeepsExit
			}
		}
		p.Sources[index].Name = strings.TrimSpace(in.Name)
		p.Sources[index].Interval = in.Interval
		if in.URL != "" {
			u, e := url.Parse(in.URL)
			if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
				return errors.New("订阅需要完整的 HTTPS 网址")
			}
			p.Sources[index].URL = in.URL
		}
		return p.Save(s.profile)
	} else {
		var data []byte
		usage := ""
		if action == "refresh" {
			if index < 0 {
				if localHandle != "" {
					return localImportConfirmExpired()
				}
				return errors.New("订阅来源不存在")
			}
			src := p.Sources[index]
			if in.ConfirmRefresh != "" {
				pending := s.pendingProxyRefresh
				if pending == nil || pending.localHandle != localHandle || pending.jobID != in.ConfirmRefresh || pending.sourceID != src.ID ||
					pending.sourceURL != src.URL || !pending.updated.Equal(src.Updated) || pending.revision != p.Revision {
					if localHandle != "" {
						return localImportConfirmExpired()
					}
					return errors.New("这次更新的确认已过期，请重新更新来源")
				}
				data, usage = pending.data, pending.usage
				defer func() {
					if result == nil {
						s.pendingProxyRefresh = nil
					}
				}()
			} else if in.deferred != nil {
				if in.deferred.sourceID != src.ID || in.deferred.sourceURL != src.URL || !in.deferred.updated.Equal(src.Updated) {
					return errors.New("订阅来源已变更，请重新更新")
				}
				data, usage = in.deferred.data, in.deferred.usage
			} else if src.URL == "" {
				// A local source is updated from new YAML in place. The source ID
				// and node names keep node IDs, selection and exit bindings (#507).
				if strings.TrimSpace(in.Content) == "" {
					return errors.New("本地来源需要提供新的配置内容才能更新")
				}
				data = []byte(in.Content)
			} else if in.Content != "" {
				return errors.New("订阅来源从订阅链接更新，不能用粘贴的内容替换")
			}
			in.Name, in.URL, in.Interval = src.Name, src.URL, src.Interval
		} else {
			if in.Like != "" {
				like := slices.IndexFunc(p.Sources, func(src managedproxy.Source) bool { return src.ID == in.Like })
				if like < 0 || p.Sources[like].URL == "" || ferrySourceIndex(p, loadFerryState(s.profile)) == like {
					return errors.New("订阅来源不存在")
				}
				in.URL, in.Interval = p.Sources[like].URL, p.Sources[like].Interval
			}
			data = []byte(in.Content)
			if action != "import-local" {
				in.ID = ""
			}
		}
		if in.URL != "" && action != "import-local" && in.ConfirmRefresh == "" && in.deferred == nil {
			s.setMessage("正在下载节点订阅…")
			// The Ferry source goes through the relay hop; every other
			// subscription over this computer's network unless set to go through
			// the selected node (and one is applied). host_download forces
			// this computer's network, as the 「通过主机网络更新」 tool does.
			client, viaRelay, e := s.ferrySourceClient(action, p, index, in)
			viaHost := false
			if !viaRelay && e == nil {
				viaHost = !in.ViaNode && (in.HostDownload || !s.subscriptionsViaNode(cfg))
				client, e = s.subscriptionClient(viaHost)
				if e != nil && !viaHost {
					e = subscriptionNeedsNode(action, e, in.ID)
				}
			}
			if e != nil {
				s.proxySourceFailure(in.ID, e)
				return e
			}
			defer client.CloseIdleConnections()
			data, usage, err = fetchProxySource(ctx, client, in.URL)
			if err != nil {
				previous := 0
				if index >= 0 {
					previous = len(p.Sources[index].Nodes)
				}
				lead := proxyActionLeads[action]
				if lead == "" {
					lead = "更新订阅"
				}
				nodeReady := cfg.RequireManagedProxy(s.profile) == nil
				if f := s.ferryCageOnlyFailure(lead, err, p, index); f != nil {
					err = f
				} else if f := subscriptionFailureVia(lead, err, viaHost, viaRelay, nodeReady, previous, in.ID); f != nil {
					err = f
				}
				if index >= 0 {
					p.Sources[index].Error = err.Error()
					p.Sources[index].Attempted = time.Now()
					_ = p.Save(s.profile)
				}
				return err
			}
		}
		if action == "refresh" && in.deferred == nil {
			// Whatever becomes of it, this is newer than a put-off download.
			delete(s.deferredProxyRefreshes, in.ID)
		}
		if in.scheduled {
			downloaded = &deferredProxyRefresh{sourceID: in.ID, sourceURL: in.URL, updated: p.Sources[index].Updated, data: data, usage: usage, fetched: time.Now()}
		}
		importSource := p.ImportWithPruned
		if action == "refresh" && in.ConfirmRefresh != "" {
			// The subscription is already downloaded through the current route;
			// the network closes below only after the new nodes validate.
			importSource = p.ImportDroppingRoute
		}
		if next, followed := s.ferryFollowExitOn(action, p, index, in, data, usage); followed {
			p = next
		} else if prunedRelayNodes, err = importSource(in.Name, in.URL, data, in.ID, in.Interval, usage); err != nil {
			// A manual update, or a local import of a saved source, keeps
			// what it read for the user's confirmation (confirm_refresh), in
			// memory only.
			var removed *managedproxy.RouteRemovedError
			if (action == "refresh" || action == "import-local") && index >= 0 && resumeVersion != nil && errors.As(err, &removed) {
				src := p.Sources[index]
				s.pendingProxyRefresh = &pendingProxyRefresh{
					localHandle: localHandle, jobID: s.jobs.execution().id, sourceID: src.ID, sourceURL: src.URL,
					updated: src.Updated, revision: p.Revision, data: data, usage: usage,
				}
			}
			if f := importFailure(action, err); f != nil {
				err = f
			} else if f := routeRemovedFailure(action, err, in.ID); f != nil {
				err = f
			}
			s.proxySourceFailure(in.ID, err)
			return err
		}
		if now, ok := p.Find(p.Selected); ok && ferryExit.ID != "" {
			followExitPolicy(&p, ferryExit, now, cfg.ExitPolicy, ferryUseOf(p, loadFerryState(s.profile)).on, s.exitCountry(ferryExit.ID))
		}
		at := len(p.Sources) - 1
		if index >= 0 && in.ID != "" {
			at = index
		}
		if ferryRelay {
			p.Sources[at].Relay = true
		}
		added := p.Sources[at]
		if resumeVersion != nil {
			s.jobs.execution().importedProxySource(added)
		}
		candidate := p
		if _, ok := candidate.Find(candidate.Selected); !ok || migrating {
			// Validate new nodes without switching the saved environment chain.
			// The first node that is a valid exit on its own. A local relay
			// listed first is only a hop, and must not roll back the whole
			// source (#595); validation then does not depend on YAML order.
			candidate.Selected, candidate.Chain = "", nil
			candidate.RouteHops = nil
			onlyRelays := true
			for _, n := range added.Nodes {
				onlyRelays = onlyRelays && p.LocalRelay(n.ID)
				try := candidate
				try.Selected = n.ID
				if _, routeErr := try.Route(); routeErr == nil && candidate.Selected == "" {
					candidate = try
				}
			}
			// Otherwise validation reports why the first node cannot exit.
			if candidate.Selected == "" && !onlyRelays {
				candidate.Selected = added.Nodes[0].ID
			}
		}
		// A source of local relays alone has no exit to validate with; relays
		// take no options beyond address and credentials.
		if candidate.Selected != "" {
			if err = validateProxyCore(ctx, s.profile, candidate); err != nil {
				s.proxySourceFailure(in.ID, err)
				return err
			}
		}
		if _, ok := p.Find(p.Selected); !ok {
			p.Selected = ""
		}
	}
	if migrating {
		// Even a refreshed node with the same ID must be explicitly applied.
		p.Revision = ""
		return p.Save(s.profile)
	}
	if cfg.ProxyRevision != "" && cfg.ProxyRevision == p.Revision && cfg.ProxyURL == p.Endpoint() {
		if p.Selected == "" && !in.leavingFerry {
			// A confirmed update that drops the route would leave Ferry's exit.
			saved, err := managedproxy.Load(s.profile)
			if err != nil {
				return err
			}
			if err := s.ferryKeepsExit(p, saved); err != nil {
				return err
			}
		}
		if p.Selected == "" {
			reason := "当前节点已被移除，请选择新节点"
			if in.leavingFerry {
				reason = "已不再使用 Ferry，请选择新节点"
			}
			if err = s.closeProxyGate(reason); err != nil {
				return err
			}
			if err = managedproxy.Stop(s.profile); err != nil {
				return err
			}
			return p.Save(s.profile)
		}
		if action == "delete" && !s.editChangesNodesInUse(p) {
			// Nothing goes through its nodes: the core keeps running, and every
			// connection through it. Its next start leaves them out.
			return p.Save(s.profile)
		}
		if action == "edit-node" {
			// Editing a node never ends a pause, as updating its source does
			// not. A node nothing dials now is saved without restarting the
			// core, so no connection through it is cut off.
			resume = nil
			if !s.editChangesNodesInUse(p) {
				if err = p.Save(s.profile); err != nil {
					return err
				}
				s.setMessage("节点已保存，代理核心下次启动时应用")
				return nil
			}
		}
		if action == "refresh" && in.ConfirmRefresh == "" {
			if s.runtimeUnchanged(p) {
				running := s.proxyCoreRuns(ctx, p)
				if err = ctx.Err(); err != nil {
					return err
				}
				if err = p.Save(s.profile); err != nil {
					return err
				}
				s.setMessage("订阅已更新，节点没有变化")
				userStarted := resumeVersion != nil
				switch {
				case !running && userStarted:
					// Nothing to cut off: start the core that stopped.
					return s.applyProxy(p, cfg, proxyApplyOptions{})
				case !running && s.proxyCoreWanted():
					// So do Cage's own updates, but not one that was stopped
					// on purpose.
					return s.applyAutomatically(p, cfg)
				case userStarted:
					return s.recheckClosedNetwork(cfg)
				}
				// An update that changes nothing the core runs keeps the core,
				// and every connection through it, as they are.
				return nil
			}
			own := in.scheduled || in.deferred != nil
			if own && !s.proxyCoreWanted() {
				saved, err := managedproxy.Load(s.profile)
				if err != nil {
					return err
				}
				if !s.proxyCoreRuns(ctx, saved) {
					if err = ctx.Err(); err != nil {
						return err
					}
					// The core's next start takes the nodes from the store.
					if err = p.Save(s.profile); err != nil {
						return err
					}
					if p.FollowedRule != nil {
						cfg.ExitPolicy = *p.FollowedRule
						if err = writePrivate(s.configPath, cfg); err != nil {
							return err
						}
					}
					s.setMessage("订阅已更新，代理核心启动时应用")
					return nil
				}
			}
			if own && !s.refreshChangesNodesInUse(p) && !s.canApplyQuietly() {
				if in.deferred != nil {
					// In use again since the monitor's check: it stays put off.
					in.deferred.retry = time.Now().Add(deferredRefreshRetry)
				} else {
					if s.deferredProxyRefreshes == nil {
						s.deferredProxyRefreshes = map[string]*deferredProxyRefresh{}
					}
					s.deferredProxyRefreshes[in.ID] = downloaded
					if pending := s.pendingProxyRefresh; pending != nil && pending.sourceID == in.ID {
						s.pendingProxyRefresh = nil // older than this download
					}
				}
				s.setMessage("订阅有更新，空闲时应用")
				diagnostics.Log("info", "proxy", "subscription update deferred until the core is idle")
				return nil
			}
		}
		if action == "refresh" {
			// Updating a subscription never ends a pause, however early it
			// was made. Without one, the full check below still follows.
			resume = nil
		}
		if automatic {
			err = s.applyAutomatically(p, cfg)
		} else {
			err = s.applyProxy(p, cfg, proxyApplyOptions{resumeVersion: resume})
		}
		if err != nil {
			return err
		}
		if prunedRelayNodes > 0 {
			s.setMessage(fmt.Sprintf("已更新订阅，并从自动前置移除 %d 个已下线节点", prunedRelayNodes))
		}
		return nil
	}
	if err = p.Save(s.profile); err != nil {
		return err
	}
	if prunedRelayNodes > 0 {
		s.setMessage(fmt.Sprintf("已更新订阅，并从自动前置移除 %d 个已下线节点", prunedRelayNodes))
	}
	return nil
}

func (s *Server) proxySourceFailure(id string, failure error) {
	s.changeProxySource(id, func(src *managedproxy.Source) {
		src.Error = failure.Error()
		src.Attempted = time.Now()
	})
}

func (s *Server) proxySourceAttempted(id string) {
	s.changeProxySource(id, func(src *managedproxy.Source) { src.Attempted = time.Now() })
}

func (s *Server) changeProxySource(id string, change func(*managedproxy.Source)) {
	if id == "" {
		return
	}
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		return
	}
	for i := range p.Sources {
		if p.Sources[i].ID == id {
			change(&p.Sources[i])
			_ = p.Save(s.profile)
			return
		}
	}
}
func (s *Server) closeProxyGate(reason string) error {
	if !s.vmRunning() {
		return nil
	}
	return s.revokeNetworkNow(reason, false)
}

type proxyApplyOptions struct {
	// resumeVersion is set only by an explicit request to resume networking.
	// Without it a pause stays, including one made during environment
	// startup while the core restarts.
	resumeVersion *uint64
	// selectExit takes the exit policy the newly selected node carries.
	selectExit bool
	// connectOnly: the node is only there for Ferry to be reached through it.
	connectOnly bool
	// checkAfterAttach keeps the gate closed after the core restarts. The
	// environment's start checks the network once its services answer.
	checkAfterAttach bool
}

// applyAutomatically is applyProxy for a change Cage makes by itself. Nobody
// is there to check the network again after it, so if the network was open, or
// waiting for its own recheck, and the check fails for a reason that can pass,
// the network is checked again by itself. A check that says no (an exit that
// is not allowed, say) is final.
func (s *Server) applyAutomatically(p managedproxy.Store, cfg cage.Config) error {
	s.mu.Lock()
	recheck := s.recovery.RunID != "" || s.safety.Gate != nil && s.safety.Gate.Mode == cage.GateOpen
	s.mu.Unlock()
	return s.applyAndRecheck(p, cfg, recheck)
}

// exitRefused is a check that ended before it had a report, because the exit
// does not meet the rules: as final as a critical check that failed.
type exitRefused struct{ error }

func (e exitRefused) Unwrap() error { return e.error }

// exitVerdict is a verdict on the exit as an error, nil when it passed. Only
// a failed one is final: an unknown one can pass the next time.
func exitVerdict(state cage.CheckState, message string) error {
	switch state {
	case cage.CheckPassed:
		return nil
	case cage.CheckFailed:
		return exitRefused{errors.New(message)}
	}
	return errors.New(message)
}

// applyAndRecheck is applyProxy, then with recheck a check of the network by
// itself when the one after the apply fails for a reason that can pass.
func (s *Server) applyAndRecheck(p managedproxy.Store, cfg cage.Config, recheck bool) error {
	err := s.applyProxy(p, cfg, proxyApplyOptions{})
	if err == nil || !recheck || errors.Is(err, context.Canceled) || !s.vmRunning() {
		return err
	}
	if _, refused := errors.AsType[exitRefused](err); refused {
		return err
	}
	s.mu.Lock()
	report := s.safety.Report
	s.mu.Unlock()
	if report != nil && slices.ContainsFunc(report.Checks, func(c cage.SafetyCheck) bool { return c.Critical && c.State == cage.CheckFailed }) {
		return err
	}
	client, e := s.gateClient()
	if e != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(s.lifetimeContext(), 5*time.Second)
	defer cancel()
	if state, e := client.Status(ctx); e == nil {
		s.publishGate(state)
		s.scheduleRecheck(state)
	}
	return err
}

func (s *Server) applyProxy(p managedproxy.Store, old cage.Config, opt proxyApplyOptions) (returned error) {
	ctx := s.operationContext()
	previous, err := managedproxy.Load(s.profile)
	if err != nil {
		return err
	}
	if !opt.connectOnly {
		before := previous
		if opt.selectExit {
			if ferryConnecting(previous) {
				before.Selected = "" // It was no exit to stay at.
			}
			p.Connecting = ""
		}
		if err := s.ferryKeepsExit(p, before); err != nil {
			return err
		}
	}
	s.setMessage("正在验证节点配置…")
	// The core resolves with the same endpoints as guest DNS and the DNS check.
	p.GuestDNS, p.BootstrapDNS = old.DNSEndpoints(), old.BootstrapEndpoints()
	// Every account's route as the accounts and Ferry's source stand now.
	p.ViaRelaySources, p.AccountVias = s.accountRoutes(p)
	// With the list unreadable, the routes in use at the last apply stay.
	if routes, ok := s.accountRoutesInUse(); ok {
		p.AccountRoutes = routes
	}
	if err := validateProxyCore(ctx, s.profile, p); err != nil {
		return err
	}
	// Changing the endpoint requires an environment restart; node-only switches
	// keep its SSH sessions and VM alive and revoke the gate synchronously.
	restartVM := s.vmRunning() && old.ProxyURL != p.Endpoint()
	if err := s.closeProxyGate("代理节点切换中，旧连接及检测授权已关闭"); err != nil {
		return err
	}
	if restartVM {
		if err := s.stopEnvironment(); err != nil {
			return err
		}
	}
	s.setMessage("正在应用内置代理节点…")
	if err := managedproxy.Stop(s.profile); err != nil {
		return err
	}
	committed := false
	defer func() {
		if returned != nil && !committed {
			_ = previous.Save(s.profile)
			_ = writePrivate(s.configPath, old)
		} else {
			returned = networkNotRestored(returned)
		}
	}()
	p.Revision = managedproxy.Token()
	cfg := old
	cfg.ExitPolicy = selectProxyExitPolicy(&p, previous, old.ExitPolicy, opt.selectExit, ferrySameExit(previous, p, loadFerryState(s.profile)))
	if err := p.Save(s.profile); err != nil {
		return err
	}
	cfg.ProxyURL = p.Endpoint()
	cfg.ProxyRevision = p.Revision
	if err := writePrivate(s.configPath, cfg); err != nil {
		return err
	}
	if err := startProxyCore(ctx, s.profile, p); err != nil {
		s.jobs.execution().proxyCoreStopped(previous.Revision)
		return err
	}
	committed = true
	s.mu.Lock()
	s.coreRestart.stopped, s.coreRestart.armed = false, false
	s.mu.Unlock()
	s.ferryRouteApplied(p, previous)
	s.jobs.execution().settingsSaved()
	if opt.resumeVersion != nil {
		if err := s.resumeNetworkIntentAt(*opt.resumeVersion); err != nil {
			return err
		}
	}
	s.mu.Lock()
	// Only an explicit request may resume networking, and a later pause wins even
	// when it arrived while subscription download or core startup was pending.
	paused := s.networkHeldLocked()
	s.proxyNetworkLost = false
	s.proxyNetworkRetry = time.Time{}
	s.proxyNetworkFailures = 0
	s.exitProbeError = ""
	s.locationError = ""
	s.location = nil
	s.safety.Report = nil
	s.mu.Unlock()
	if s.vmRunning() {
		client, err := s.gateClient()
		if err != nil {
			return err
		}
		state, err := client.SyncProxyRevision(ctx)
		if err != nil {
			return err
		}
		s.publishGate(state)
		if paused || opt.checkAfterAttach {
			return nil
		}
		s.setMessage("节点已应用，正在重新检查环境出口…")
		return safetyCheckAfterApply(s)
	}
	if restartVM {
		return s.startEnvironment(false)
	}
	s.setMessage("节点已应用；启动环境后完成联网检查")
	if opt.resumeVersion != nil {
		s.jobs.execution().proxyCheckWaits()
	}
	return nil
}

// Delay targets. A single target can time out through a working node (for
// example when the exit's route to one CDN is degraded), so a timeout on the
// primary target is retried once on the fallback before blaming the node.
const (
	proxyDelayPrimaryURL  = "https://www.gstatic.com/generate_204"
	proxyDelayFallbackURL = "https://cp.cloudflare.com/generate_204"
)

// measureProxyDelay times one node and returns the target that answered.
// Only a timeout falls back: an unloaded node or an upstream connection error
// would fail the same way on any target. Tests replace it.
var measureProxyDelay = func(ctx context.Context, profile, nodeID string) (int, string, error) {
	delay, err := managedproxy.ProbeDelay(ctx, profile, nodeID, proxyDelayPrimaryURL)
	if err == nil {
		return delay, proxyDelayPrimaryURL, nil
	}
	if !managedproxy.DelayTimedOut(err) || ctx.Err() != nil {
		return 0, "", managedproxy.DelayError(err)
	}
	delay, fallbackErr := managedproxy.ProbeDelay(ctx, profile, nodeID, proxyDelayFallbackURL)
	if fallbackErr == nil {
		return delay, proxyDelayFallbackURL, nil
	}
	if managedproxy.DelayTimedOut(fallbackErr) {
		// Both targets timed out: report the timeout, not the fallback's state.
		return 0, "", managedproxy.DelayError(err)
	}
	return 0, "", managedproxy.DelayError(fallbackErr)
}

// delayTarget names the measured target in replies only when it differs from
// the primary, so the usual reply shape stays unchanged.
func delayTarget(target string) string {
	if target == proxyDelayPrimaryURL {
		return ""
	}
	return target
}

const (
	// Batch measurement shares the core with live traffic. A small pool keeps
	// upstream connection bursts bounded; the cap bounds one request's duration.
	proxyDelayWorkers = 4
	proxyDelayMaxIDs  = 300
)

// proxyDelayCoreGone is the Failure of a node that was not measured because
// the core did not answer: it says nothing about the node.
const proxyDelayCoreGone = "core"

type proxyDelayResult struct {
	NodeID string `json:"node_id"`
	Delay  int    `json:"delay,omitempty"`
	Target string `json:"target,omitempty"`
	Error  string `json:"error,omitempty"`
	// Failure: the DelayFailure code (unloaded, timeout, upstream) or
	// proxyDelayCoreGone, if any.
	Failure string `json:"failure,omitempty"`
}

// delayFailureCode is the fixed code of a delay test that failed, or "".
func delayFailureCode(err error) string {
	if managedproxy.CoreUnreachable(err) {
		return proxyDelayCoreGone
	}
	var failure *managedproxy.DelayFailure
	if errors.As(err, &failure) {
		return failure.Code
	}
	return ""
}

type proxyDelayReply struct {
	Delay  int    `json:"delay"`
	Target string `json:"target,omitempty"`
}

// delayTestError answers a test that could not measure any node: the
// computer's network, or the core. 400 is for a node that does not work, and
// a test of several goes on to the next one after it.
func delayTestError(w http.ResponseWriter, err error) {
	diagnostics.Log("error", "api", fmt.Sprintf("%v; cause=%s", err, usererror.Causes(err)))
	failureHeader(w, err)
	http.Error(w, err.Error(), http.StatusConflict)
}

// proxyDelayInput can bound a test of several nodes, for a caller that asks
// again for the nodes in no result: a request forwarded to the backend fails
// after 30 seconds without a reply.
type proxyDelayInput struct {
	proxyInput
	// WithinMS: after this long no further node is started; those under way
	// are measured to their end, ten seconds at most.
	WithinMS int `json:"within_ms"`
	// SettleMS after the first node that works, and ByMS after the start, the
	// reply goes out without the nodes under way.
	SettleMS int `json:"settle_ms"`
	ByMS     int `json:"by_ms"`
}

// proxyDelay measures one node (node_id, reply {"delay", "target"}) or several
// (node_ids, reply {"results", "best"}). It never changes the selected node:
// "best" is the fastest successful node, which the caller may apply with
// proxy.select, so the usual exit and network checks still run. A node that a
// bound of proxyDelayInput left unmeasured is in no result.
func (s *Server) proxyDelay(w http.ResponseWriter, r *http.Request) {
	var in proxyDelayInput
	if !readJSON(w, r, &in) {
		return
	}
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		requestError(w, err)
		return
	}
	if len(in.NodeIDs) == 0 {
		if _, ok := p.Find(in.NodeID); !ok {
			requestError(w, errors.New("节点不存在"))
			return
		}
		if reason := p.BlockedNodes()[in.NodeID]; reason != "" {
			requestError(w, errors.New(reason))
			return
		}
		if err := s.ensureProxyInterfaceBeforeUse(r.Context(), in.NodeID); err != nil {
			delayTestError(w, err)
			return
		}
		delay, target, err := measureProxyDelay(r.Context(), s.profile, in.NodeID)
		if managedproxy.CoreUnreachable(err) {
			delayTestError(w, err)
			return
		}
		if err != nil {
			if code := delayFailureCode(err); code != "" {
				w.Header().Set("X-Cage-Proxy-Delay", code)
			}
			requestError(w, err)
			return
		}
		if in.NodeID == p.Selected {
			s.ferryExitWorks()
		}
		jsonReply(w, proxyDelayReply{Delay: delay, Target: delayTarget(target)})
		return
	}
	if in.NodeID != "" {
		requestError(w, errors.New("node_id 与 node_ids 只能填写一个"))
		return
	}
	if len(in.NodeIDs) > proxyDelayMaxIDs {
		requestError(w, fmt.Errorf("一次最多测速 %d 个节点", proxyDelayMaxIDs))
		return
	}
	seen := map[string]bool{}
	for _, id := range in.NodeIDs {
		if _, ok := p.Find(id); !ok {
			requestError(w, errors.New("节点不存在"))
			return
		}
		if seen[id] {
			requestError(w, errors.New("测速列表包含重复节点"))
			return
		}
		seen[id] = true
	}
	blocked := p.BlockedNodes()
	tested := make([]string, 0, len(in.NodeIDs))
	for _, id := range in.NodeIDs {
		if blocked[id] == "" {
			tested = append(tested, id)
		}
	}
	if err := s.ensureProxyInterfaceBeforeUse(r.Context(), tested...); err != nil {
		delayTestError(w, err)
		return
	}
	results := make([]proxyDelayResult, len(in.NodeIDs))
	failures := make([]error, len(in.NodeIDs))
	ctx, giveUp := context.WithCancel(r.Context())
	defer giveUp()
	after := func(ms int, end func()) {
		if ms > 0 {
			timer := time.AfterFunc(time.Duration(ms)*time.Millisecond, end)
			context.AfterFunc(ctx, func() { timer.Stop() })
		}
	}
	after(in.ByMS, giveUp)
	late := make(chan struct{})
	after(in.WithinMS, func() { close(late) })
	settle := sync.OnceFunc(func() { after(in.SettleMS, giveUp) })
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range min(proxyDelayWorkers, len(in.NodeIDs)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				id := in.NodeIDs[i]
				if reason := blocked[id]; reason != "" {
					results[i] = proxyDelayResult{NodeID: id, Error: reason}
					continue
				}
				delay, target, err := measureProxyDelay(ctx, s.profile, id)
				if err != nil && ctx.Err() != nil {
					continue // given up: this says nothing about the node
				}
				results[i] = proxyDelayResult{NodeID: id, Delay: delay, Target: delayTarget(target)}
				if err != nil {
					results[i], failures[i] = proxyDelayResult{NodeID: id, Error: err.Error(), Failure: delayFailureCode(err)}, err
				} else if delay > 0 {
					settle()
				}
			}
		}()
	}
dispatch:
	for i := range in.NodeIDs {
		select {
		case <-ctx.Done():
			break dispatch
		case <-late:
			break dispatch
		default:
		}
		select {
		case <-ctx.Done():
			break dispatch
		case <-late:
			break dispatch
		case jobs <- i:
		}
	}
	close(jobs)
	wg.Wait()
	if err := r.Context().Err(); err != nil {
		requestError(w, errors.New("测速已取消"))
		return
	}
	results = slices.DeleteFunc(results, func(result proxyDelayResult) bool { return result.NodeID == "" })
	best := ""
	bestDelay := 0
	for _, result := range results {
		if result.Error == "" && result.Delay > 0 && (best == "" || result.Delay < bestDelay) {
			best, bestDelay = result.NodeID, result.Delay
		}
	}
	// As for one node: without the core nothing was measured.
	if gone := slices.IndexFunc(failures, managedproxy.CoreUnreachable); best == "" && gone >= 0 {
		delayTestError(w, failures[gone])
		return
	}
	jsonReply(w, map[string]any{"results": results, "best": best})
}
func (s *Server) proxyConnections(w http.ResponseWriter, r *http.Request) {
	var response struct {
		Upload      int64 `json:"uploadTotal"`
		Download    int64 `json:"downloadTotal"`
		Connections []struct {
			ID       string `json:"id"`
			Upload   int64  `json:"upload"`
			Download int64  `json:"download"`
			Metadata struct {
				Network string `json:"network"`
				Host    string `json:"host"`
				IP      string `json:"destinationIP"`
				Port    string `json:"destinationPort"`
			} `json:"metadata"`
		} `json:"connections"`
	}
	if err := managedproxy.API(r.Context(), s.profile, "GET", "/connections", nil, &response); err != nil {
		// available=false: the counters are unknown, not zero (speed shows —).
		jsonReply(w, map[string]any{"connections": []any{}, "uploadTotal": 0, "downloadTotal": 0, "available": false})
		return
	}
	items := []any{}
	for i, c := range response.Connections {
		if i >= 100 {
			break
		}
		host := c.Metadata.Host
		if host == "" {
			host = c.Metadata.IP
		}
		items = append(items, map[string]any{"id": c.ID, "host": host, "port": c.Metadata.Port, "network": c.Metadata.Network, "upload": c.Upload, "download": c.Download})
	}
	jsonReply(w, map[string]any{"connections": items, "uploadTotal": response.Upload, "downloadTotal": response.Download})
}
func (s *Server) proxyLogs(w http.ResponseWriter, r *http.Request) {
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		requestError(w, err)
		return
	}
	// Whitelisted lifecycle messages avoid publishing upstream raw log lines,
	// which can contain subscription secrets, credentials and host paths.
	lines := []string{"环境公网 UDP、IPv6、ICMP：阻断"}
	s.mu.Lock()
	if s.udpOpenLocked() {
		lines = []string{"环境公网 UDP：经出口节点转发", "环境公网 IPv6、ICMP：阻断"}
	}
	s.mu.Unlock()
	lines = append(lines, "业务 DNS：经选定节点转发", "代理基础设施 DNS："+strings.Join(p.NodeResolvers(), "、")+"（主机网络，并行查询）")
	if proxyInterfaceCoreRunning(r.Context(), s.profile, p) {
		lines = append(lines, "内置核心运行中；已读回当前节点选择")
		if p.HasRelayGroups() {
			lines = append(lines, "自动前置：已启用")
		}
		if cfg, cfgErr := loadConfig(s.configPath); cfgErr == nil && s.proxyStore.Applied(s.profile, cfg.ProxyURL, cfg.ProxyRevision) == nil {
			if bindErr := s.checkProxyInterfaceBinding(r.Context()); bindErr != nil && !os.IsNotExist(bindErr) {
				lines = append(lines, bindErr.Error())
			}
		}
	} else {
		lines = append(lines, "内置核心未就绪；不会直连回退")
		if _, err := proxyCorePath(); err != nil {
			lines = append(lines, err.Error())
		}
	}
	for _, src := range p.Sources {
		lines = append(lines, src.Updated.Format("2006-01-02 15:04")+" · "+src.Name+" · "+src.Error)
	}
	s.mu.Lock()
	if issue := s.currentNetworkErrorLocked(); issue != "" {
		lines = append(lines, issue)
	}
	s.mu.Unlock()
	jsonReply(w, map[string]any{"lines": lines})
}
func (s *Server) refreshProxySubscriptions() {
	s.ferryWatchExit()
	if s.busy() {
		return
	}
	p, err := s.proxyStore.Load(s.profile)
	if err != nil {
		return
	}
	// An account route the user confirmed, but an earlier job kept from
	// applying, goes in first; one nobody confirmed waits (canApplyQuietly).
	confirmed := s.accountRoutesPending.Load()
	if confirmed || s.accountRoutesWaiting.Load() && s.canApplyQuietly() {
		s.accountRoutesPending.Store(false)
		s.accountRoutesWaiting.Store(false)
		s.applyAccountRoutesNow(confirmed)
		return
	}
	s.dropStaleRefreshes(p)
	// Signed out, Ferry does not serve this computer's subscription.
	signedOut := -1
	if state := loadFerryState(s.profile); state.Cleanup {
		signedOut = ferrySourceIndex(p, state)
	}
	// A source whose update is put off is not downloaded again meanwhile;
	// the other sources are.
	for i, src := range p.Sources {
		if i != signedOut && s.deferredProxyRefreshes[src.ID] == nil && src.URL != "" && src.Interval > 0 && time.Since(src.Updated) >= time.Duration(src.Interval)*time.Hour && time.Since(src.Attempted) > 15*time.Minute {
			if _, err := p.Route(); errors.Is(err, managedproxy.ErrLocalProxyNode) {
				return
			}
			// Nothing is attempted while its route is not up (startup
			// included): the source stays due for the next round instead of
			// failing and waiting 15 minutes.
			if !s.subscriptionRouteReady(p, i) {
				continue
			}
			// Downloads the way a manual update does (subscriptionsViaNode).
			_, _ = s.submitJob("proxy-update", func() error {
				return proxyActionFailure("refresh", s.changeProxy("refresh", proxyInput{ID: src.ID, scheduled: true}, nil))
			})
			return
		}
	}
	// Put-off updates go in one at a time, the oldest first, once nothing
	// would be cut off. The job imports the download into the sources as they
	// are then, and only if its own source has not changed since.
	var next *deferredProxyRefresh
	for _, d := range s.deferredProxyRefreshes {
		if time.Now().After(d.retry) && (next == nil || d.fetched.Before(next.fetched)) {
			next = d
		}
	}
	if next != nil && s.canApplyQuietly() {
		_, _ = s.submitJob("proxy-update", func() error {
			return proxyActionFailure("refresh", s.changeProxy("refresh", proxyInput{ID: next.sourceID, deferred: next}, nil))
		})
	}
}

// subscriptionRouteReady: a scheduled download of source index can go now.
// One over this computer's network always can. One through the applied node
// (subscriptionsViaNode) or the Ferry source's through its 前置 needs that
// route applied and its core answering.
func (s *Server) subscriptionRouteReady(p managedproxy.Store, index int) bool {
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		return false
	}
	if ferrySourceIndex(p, loadFerryState(s.profile)) != index && !s.subscriptionsViaNode(cfg) {
		return true
	}
	if s.proxyStore.Applied(s.profile, cfg.ProxyURL, cfg.ProxyRevision) != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(s.lifetimeContext(), 2*time.Second)
	defer cancel()
	return proxyCoreRunning(ctx, s.profile, p)
}

// Before serving requests, retire an older core that could still expose local
// nodes through the environment group or through per-account credentials.
func (s *Server) retireLocalProxyCore() error {
	path := filepath.Join(managedproxy.Dir(s.profile), "config.yaml")
	file, statErr := os.Stat(path)
	if statErr != nil {
		return nil
	}
	_, err := managedproxy.BoundInterface(path)
	if !errors.Is(err, managedproxy.ErrLocalProxyNode) {
		return nil
	}
	_ = s.closeProxyGate(err.Error())
	// CLI operations can replace the generated file while the gate is closing.
	current, err := os.Stat(path)
	if err != nil || !os.SameFile(file, current) {
		return nil
	}
	if err := managedproxy.Stop(s.profile); err != nil {
		return err
	}
	// The source records used for migration remain in sources.json. Without
	// the retired runtime the next core start must render the filtered store.
	if current, err := os.Stat(path); err == nil && os.SameFile(file, current) {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	s.mu.Lock()
	s.proxyNetworkLost = true
	s.proxyInterfaceLost, s.proxyInterfaceError = false, ""
	s.mu.Unlock()
	return nil
}

const proxyNotReadyReason = "内置代理未就绪"

// A host agent started by 0.2.6 or earlier can outlive an update, and a gate
// the old workbench closed keeps that version's wording.
const legacyProxyNotReadyReason = "内置代理未就绪；外网保持关闭"

func proxyNotReady(reason string) bool {
	return reason == proxyNotReadyReason || reason == legacyProxyNotReadyReason
}

func (s *Server) checkProxyHealth() {
	s.checkProxyHealthWith(managedproxy.RunningStage)
}

func (s *Server) checkProxyHealthWith(runningStage func(context.Context, string, managedproxy.Store) string) {
	if s.busy() {
		return
	}
	cfg, err := loadConfig(s.configPath)
	if !s.vmRunning() {
		return
	}
	if err != nil {
		_ = s.closeProxyGate("代理配置无法读取")
		return
	}
	// Every five seconds: reuse the parse while the store bytes are unchanged.
	p, err := s.proxyStore.Load(s.profile)
	ctx, cancel := context.WithTimeout(s.lifetimeContext(), 2*time.Second)
	defer cancel()
	reason := proxyNotReadyReason
	stage := ""
	if err != nil {
		stage = "store.load"
	} else if _, routeErr := p.Route(); errors.Is(routeErr, managedproxy.ErrLocalProxyNode) {
		reason = routeErr.Error()
		stage = "route.local_node"
	} else if s.proxyStore.Applied(s.profile, cfg.ProxyURL, cfg.ProxyRevision) != nil {
		stage = "store.unapplied"
	} else {
		stage = runningStage(ctx, s.profile, p)
		coreReady := stage == ""
		if coreReady {
			s.proxyCoreAnswered()
		}
		// An already closed gate is not revoked again (upstream c39e92f4);
		// a core that stopped answering is still restarted.
		if s.observeCoreForRecovery(ctx, cfg.Fingerprint(), coreReady) {
			if strings.HasPrefix(stage, "readiness.") {
				s.restartUnresponsiveProxyCore(stage)
			}
			return
		}
		if coreReady {
			return
		}
	}
	s.mu.Lock()
	previouslyOpen := s.safety.Gate != nil && s.safety.Gate.Mode == cage.GateOpen
	previousError := s.safety.monitorError
	s.mu.Unlock()
	_ = s.closeProxyGate(reason)
	s.mu.Lock()
	s.safety.monitorError = reason
	if s.recovery.RunID != "" {
		s.recovery = networkRecovery{}
	}
	s.mu.Unlock()
	if previouslyOpen || previousError != reason {
		diagnostics.Log("warn", "proxy", "proxy health check failed; egress gate closed (stage="+stage+")")
	}
	if strings.HasPrefix(stage, "readiness.") {
		s.restartUnresponsiveProxyCore(stage)
	}
}

// observeCoreForRecovery returns true if the live gate is already closed.
// An unhealthy core must not revoke an already closed gate again: that would
// replace its epoch and discard the outstanding recovery or policy failure.
func (s *Server) observeCoreForRecovery(ctx context.Context, configuration string, coreReady bool) bool {
	s.mu.Lock()
	gate := s.safety.Gate
	existing := s.recovery
	pauseVersion := s.safety.pauseVersion
	s.mu.Unlock()
	if gate == nil || gate.Mode != cage.GateClosed || gate.Configuration != configuration {
		return false
	}
	if coreReady && !existing.coreUnavailable && (!proxyNotReady(gate.Reason) ||
		recoveryMatches(existing, *gate, configuration, false, pauseVersion)) {
		return false // A steady healthy tick cannot advance the queue.
	}
	client, err := s.gateClient()
	if err != nil {
		return false
	}
	state, err := client.Status(ctx)
	if err != nil {
		return false
	}
	s.publishGate(state)
	if state.Mode != cage.GateClosed || state.Configuration != configuration {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.networkHeldLocked() || s.closing || !s.ready || state.Report == nil ||
		s.safety.pauseVersion != pauseVersion || s.recovery != existing ||
		s.safety.Gate == nil || s.safety.Gate.RunID != state.RunID || s.safety.Gate.Epoch != state.Epoch {
		return true
	}
	if recoveryMatches(existing, state, configuration, false, pauseVersion) {
		s.recovery.coreUnavailable = !coreReady
		now := time.Now()
		if coreReady && existing.coreUnavailable && !existing.coreRecoveryAdvanced &&
			existing.Attempts > 0 && existing.Next.After(now.Add(15*time.Second)) {
			s.recovery.coreRecoveryAdvanced = true
			s.recovery.Next = now
			diagnostics.Log("info", "network", "proxy core ready; pending full recheck advanced")
		}
		return true
	}
	if coreReady && proxyNotReady(state.Reason) {
		s.recovery = networkRecovery{
			RunID: state.RunID, Configuration: state.Configuration, Epoch: state.Epoch,
			PauseVersion: pauseVersion, Next: time.Now().Add(15 * time.Second),
		}
		diagnostics.Log("warn", "network", "temporary monitoring failure; full recheck scheduled: "+state.Reason)
	}
	return true
}
