package workbench

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// While a computer uses Ferry, its organisation decides where the environment
// goes out. From the first Ferry exit applied to it until 「不再使用 Ferry」:
//
//   - The route ends at an exit of Ferry's. Only the 前置 before it is the
//     user's to change. A request for any other exit is refused, whoever makes
//     it: the page, an agent, the command line (ferryKeepsExit).
//   - Signed out, here or from elsewhere, the exit answers nobody. The route
//     stays on it and the network is held closed, so nothing goes out by
//     another address. The next sign-in ends that.
//
// ferry.json and the node store say all of it. ferryUse is a copy in memory
// for what is asked under s.mu and every second.
type ferryUse struct {
	// on: Ferry decides the exit.
	on bool
	// held: signed out, the route still at Ferry's exit: the network is closed.
	held bool
	// own: signed out here, with 退出 Ferry; else by Ferry or from another
	// computer. at is when.
	own bool
	at  time.Time
	// connecting: no route is applied, only a node Ferry is reached through.
	connecting bool
}

// ferryUseOf reads it from the node store and Ferry's state.
func ferryUseOf(p managedproxy.Store, state ferryState) ferryUse {
	use := ferryUse{held: state.Cleanup && ferryInRoute(p, state), connecting: ferryConnecting(p)}
	use.on = state.Session != "" || state.SessionEnded || use.held
	if use.held {
		use.own = state.RevokedOwn
		use.at = time.Unix(state.Revoked, 0).UTC()
	}
	return use
}

// ferryConnecting: the node applied is only there for Ferry to be reached
// through it. It is no exit: the network stays closed until a route is applied.
func ferryConnecting(p managedproxy.Store) bool {
	return p.Connecting != "" && p.Connecting == p.Selected && len(p.Chain) < 2 && len(p.RouteHops) < 2
}

// ferryInRoute: the saved route goes through the Ferry source. UsesSource
// leaves out a node used alone.
func ferryInRoute(p managedproxy.Store, state ferryState) bool {
	i := ferrySourceIndex(p, state)
	return i >= 0 && (p.UsesSource(p.Sources[i].ID) || sourceHasNode(p.Sources[i], p.Selected))
}

// ferryExitOf: id is one of the exits Ferry gives this computer.
func ferryExitOf(p managedproxy.Store, state ferryState, id string) bool {
	i := ferrySourceIndex(p, state)
	return i >= 0 && id != "" && sourceHasNode(p.Sources[i], id)
}

// syncFerryUse reads it again, after a change of ferry.json or of the route,
// and each round of the network monitor. What cannot be read now keeps what is
// known. An outage's record and its rechecks end with the hold: it has a
// reason of its own.
// Whoever finds the hold closes the network.
func (s *Server) syncFerryUse() ferryUse {
	use, open := s.readFerryUse()
	if (use.held || use.connecting) && open {
		if err := s.closeProxyGate(ferryHeldReason(use)); err != nil {
			// Not renewed while held: the grant ends within its lease.
			diagnostics.Log("warn", "ferry", "The network could not be closed at the sign-out: "+err.Error())
		}
	}
	return use
}

// readFerryUse is syncFerryUse's reading; open: the hold is new, or the network
// is open in spite of it. One at a time: an older reading never takes the place
// of a newer one.
func (s *Server) readFerryUse() (use ferryUse, open bool) {
	s.ferryUseMu.Lock()
	defer s.ferryUseMu.Unlock()
	state, stateErr := readFerryState(s.profile)
	p, storeErr := managedproxy.Load(s.profile)
	for try := 0; storeErr != nil && try < 5; try++ {
		// Windows says it is busy while a job replaces it.
		time.Sleep(20 * time.Millisecond)
		p, storeErr = managedproxy.Load(s.profile)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.profile == "" || stateErr != nil || storeErr != nil {
		return s.ferryUse, false
	}
	was := s.ferryUse.held || s.ferryUse.connecting
	s.ferryUse = ferryUseOf(p, state)
	if s.ferryUse.held || s.ferryUse.connecting {
		s.safety.interruption, s.recovery = nil, networkRecovery{}
	}
	return s.ferryUse, !was || s.safety.Gate != nil && s.safety.Gate.Mode == cage.GateOpen
}

// networkHeldLocked: the network stays closed whatever a check says: the user
// paused it, this computer is signed out of Ferry, or no route is applied but
// the node Ferry is reached through. Caller holds s.mu.
func (s *Server) networkHeldLocked() bool {
	return s.networkPaused || s.ferryUse.held || s.ferryUse.connecting
}

// networkHoldLocked names the hold for the page, agents and the command line:
// "ferry_signed_out" (退出 Ferry here) or "ferry_revoked" (from elsewhere), ""
// without one. network_paused stays the user's own pause: a check ends that,
// and never this. Caller holds s.mu.
func (s *Server) networkHoldLocked() string {
	switch {
	case !s.ferryUse.held:
		return ""
	case s.ferryUse.own:
		return networkHoldSignedOut
	}
	return networkHoldRevoked
}

const (
	networkHoldSignedOut = "ferry_signed_out"
	networkHoldRevoked   = "ferry_revoked"
)

func (s *Server) ferryHeld() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ferryUse.held || s.ferryUse.connecting
}

func ferryHeldReason(use ferryUse) string {
	if !use.held {
		return "尚未配置有效节点"
	}
	if use.own {
		return "已退出 Ferry"
	}
	return "这台电脑已被 Ferry 注销"
}

// ferryHeldFailure is why action has to wait while this computer is signed
// out, or has no route yet; nil otherwise. action "": starting the environment.
func (s *Server) ferryHeldFailure(action string) *usererror.Failure {
	s.mu.Lock()
	use := s.ferryUse
	s.mu.Unlock()
	const next = "在网络与代理中导入订阅并选择节点"
	switch {
	case use.connecting && action == "":
		return proxyRequirementFailure(managedproxy.ErrNoNodeSelected)
	case use.connecting:
		return usererror.Fail(action, "原因是还没有选择节点", next, managedproxy.ErrNoNodeSelected, usererror.ToolSettingsNetwork)
	case !use.held:
		return nil
	}
	reason := "原因是这台电脑已被 Ferry 注销"
	if use.own {
		reason = "原因是这台电脑已退出 Ferry"
	}
	return usererror.Fail(action, reason, "登录 Ferry", nil, usererror.ToolFerrySignIn, usererror.ToolFerryRelay)
}

// ferryAdvice puts what can be done under Ferry in the place of advice that
// needs a choice of nodes: 网络与代理 has none then, only 更换前置, and what
// is wrong with the exit is for the organisation. Called with the jobs' lock
// held: it reads the files, never s.mu.
func (s *Server) ferryAdvice(f *usererror.Failure) {
	at := slices.Index(f.Tools, usererror.ToolSettingsNetwork)
	if at < 0 && !f.Route || slices.Contains(f.Tools, usererror.ToolInterfaceAuto) {
		return
	}
	state := loadFerryState(s.profile)
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		return
	}
	use := ferryUseOf(p, state)
	switch {
	case !use.on:
		return
	case use.held:
		// Whatever failed went to an exit that answers nobody.
		f.Next, f.Tools = "登录 Ferry", []string{usererror.ToolFerrySignIn, usererror.ToolFerryRelay}
		return
	case at < 0 || strings.Contains(f.Next, "确认新出口") || slices.ContainsFunc(f.Tools, func(tool string) bool { return slices.Contains(ownRepairs, tool) }):
		return
	case s.ferryMovedExit(p) != nil && strings.Contains(f.Next, "IP 变化规则"):
		f.Next = ferryMovedNext
		return
	case !ferryExitOf(p, state, p.Selected):
		// On a node of one's own still: the card leads to Ferry's exits.
		if i := ferrySourceIndex(p, state); !ferryNodeAdvice.MatchString(f.Next) {
			return
		} else if i < 0 || len(p.Sources[i].Nodes) == 0 {
			f.Next, f.Tools = "登录 Ferry", []string{usererror.ToolFerrySignIn}
		} else {
			f.Next, f.Tools = "恢复 Ferry 代理链", []string{usererror.ToolFerryRestore, usererror.ToolSettingsNetwork}
		}
		return
	}
	switch {
	case strings.Contains(f.Next, "确认断网"):
		// The update dropped the 前置 in use; the route is not given up for it.
		f.Next, f.Tools = "更换前置", []string{usererror.ToolFerryRelay}
		return
	case strings.Contains(f.Next, "境外节点"):
		f.Next = "联系公司的管理员"
	case strings.HasSuffix(f.Next, "后继续安装") && ferryNodeAdvice.MatchString(f.Next):
		f.Next = "更换前置后继续安装"
	case strings.HasSuffix(f.Next, "后重试") && ferryNodeAdvice.MatchString(f.Next):
		f.Next = "更换前置后重试"
	case ferryNodeAdvice.MatchString(f.Next):
		f.Next = "更换前置"
	}
	f.Tools = slices.Clone(f.Tools)
	f.Tools[at] = usererror.ToolFerryRelay
}

// ownRepairs mend what failed by themselves: the way downloads are made, an
// account's own exit. Another 前置 would not. A network card's stays also while
// signed out: without the card the core does not start, for the sign-in neither.
var ownRepairs = []string{usererror.ToolSplitRetry, usererror.ToolTLS12Retry, usererror.ToolAccountExit}

// ferryFailed is a failure answered at once, as a job's is shown.
func (s *Server) ferryFailed(err error) error {
	f, ok := usererror.AsFailure(err)
	if !ok || err.Error() != f.Error() {
		return err
	}
	copied := *f
	s.ferryFailureTools(&copied)
	return &copied
}

// ferryNodeAdvice is advice that names something only a user with a proxy of
// their own can change.
var ferryNodeAdvice = regexp.MustCompile(`节点|订阅|前置|出口|网络与代理|IP 变化规则|服务商|自选`)

// errFerryKeepsExit: a route to an exit that is not Ferry's.
var errFerryKeepsExit = usererror.Because("原因是正在使用 Ferry，出口由公司指定", "更换前置", nil, usererror.ToolFerryRelay)

// ferryKeepsExit refuses to move the environment from previous to p when that
// would take it off the exits Ferry gives this computer. What stays allowed
// besides them: the exit in use, whatever comes before it; the route a try of
// Ferry's exits began from, when none of them worked; and, before Ferry has
// given any exit, a 前置, which the sign-in needs to reach Ferry.
func (s *Server) ferryKeepsExit(p, previous managedproxy.Store) error {
	if p.Selected == previous.Selected {
		return nil
	}
	state, err := readFerryState(s.profile)
	s.mu.Lock()
	use, left := s.ferryUse, s.ferryLeft
	s.mu.Unlock()
	if err != nil {
		if use.on {
			return errFerryKeepsExit
		}
		return nil
	}
	if ferryExitOf(p, state, p.Selected) {
		return nil
	}
	if use = ferryUseOf(previous, state); !use.on {
		return nil
	}
	if !use.held && left != "" && left == p.Selected {
		return nil
	}
	if i := ferrySourceIndex(p, state); i < 0 || len(p.Sources[i].Nodes) == 0 {
		if slices.ContainsFunc(p.Sources, func(src managedproxy.Source) bool {
			return (src.IsRelaySubscription() || src.ID == state.RelaySource) && sourceHasNode(src, p.Selected)
		}) {
			return nil
		}
	}
	return errFerryKeepsExit
}

// ferryRouteApplied notes an applied route: what a try of Ferry's exits began
// from, and that Ferry is reached through the route's own 前置 again.
func (s *Server) ferryRouteApplied(p, previous managedproxy.Store) {
	state := loadFerryState(s.profile)
	at, was := ferryExitOf(p, state, p.Selected), ferryExitOf(previous, state, previous.Selected)
	s.mu.Lock()
	switch {
	case !at:
		s.ferryLeft = ""
	case !was && previous.Selected != "" && !ferryConnecting(previous):
		s.ferryLeft = previous.Selected
	}
	untried := ""
	if at && (!was || state.Untried != "") {
		untried = p.Selected
	}
	relay := ""
	if at && len(p.Chain)+len(p.RouteHops) > 1 {
		s.ferryVia = ""
		relay = hopSource(p)
	}
	s.mu.Unlock()
	if moved := s.ferryMoved.Load(); moved != nil && moved.Node != p.Selected {
		s.setFerryMoved(nil)
	}
	if untried != state.Untried {
		if _, err := s.ferryUpdateState(func(st *ferryState) bool { st.Untried = untried; return true }); err != nil {
			diagnostics.Log("warn", "ferry", "Ferry 状态未能保存："+err.Error())
		}
	}
	if relay != "" {
		s.ferryRememberRelay(relay)
	}
	s.syncFerryUse()
}

// hopSource is the source of the 前置 before the route's exit, "" for none.
func hopSource(p managedproxy.Store) string {
	id := ""
	if n := len(p.RouteHops); n > 1 {
		hop := p.RouteHops[n-2]
		if hop.Relay != nil && hop.Relay.SourceID != "" {
			return hop.Relay.SourceID
		}
		if id = hop.NodeID; hop.Relay != nil && len(hop.Relay.NodeIDs) > 0 {
			id = hop.Relay.NodeIDs[0]
		}
	} else if n := len(p.Chain); n > 1 {
		id = p.Chain[n-2]
	}
	for _, src := range p.Sources {
		if id != "" && sourceHasNode(src, id) {
			return src.ID
		}
	}
	return ""
}

// ferryExitWorks: a Ferry exit in use answered. There is no way back to the
// route before it any more.
func (s *Server) ferryExitWorks() {
	s.mu.Lock()
	s.ferryLeft = ""
	s.mu.Unlock()
	if loadFerryState(s.profile).Untried == "" {
		return
	}
	if _, err := s.ferryUpdateState(func(st *ferryState) bool { st.Untried = ""; return true }); err != nil {
		diagnostics.Log("warn", "ferry", "Ferry 状态未能保存："+err.Error())
	}
}

// ferrySameExit: two routes end at one of Ferry's servers, over two protocols.
func ferrySameExit(a, b managedproxy.Store, state ferryState) bool {
	from, was := a.Find(a.Selected)
	to, is := b.Find(b.Selected)
	return was && is && from.ID != to.ID && ferryExitOf(a, state, from.ID) && ferryExitOf(b, state, to.ID) && b.NodeSite(from) == b.NodeSite(to)
}

// ferryAccountExit refuses an exit outside Ferry for a Claude account while
// Ferry decides the environment's: an account follows the environment or takes
// another of Ferry's exits. One it has already stays until it is changed.
func (s *Server) ferryAccountExit(exit, current string) error {
	if exit == "" || exit == current {
		return nil
	}
	state, err := readFerryState(s.profile)
	if err != nil {
		return err
	}
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		return err
	}
	if !ferryUseOf(p, state).on || ferryExitOf(p, state, exit) {
		return nil
	}
	return usererror.Fail("更换账号出口", "原因是正在使用 Ferry", "跟随环境，或选 Ferry 的出口", nil)
}

// pausedByHand: the user paused the network, rather than a stop of the
// environment.
func (s *Server) pausedByHand() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.networkPaused && !s.networkPausedAt.IsZero()
}

// ferryReachThrough has the requests to Ferry go through the node id, a 前置
// the sign-in page measured, until a chain with a 前置 of its own is applied:
// the route in use, and with it the exit, stays as it is. "" for the route's.
func (s *Server) ferryReachThrough(id string) error {
	if id != "" {
		p, err := managedproxy.Load(s.profile)
		if err != nil {
			return err
		}
		if _, err := p.HopEndpoint(id); err != nil || ferryExitOf(p, loadFerryState(s.profile), id) {
			return &ferryError{http.StatusBadRequest, "前置节点无效，请重新选择"}
		}
	}
	s.mu.Lock()
	s.ferryVia = id
	s.mu.Unlock()
	return nil
}

// ferryViaNode is that node while p has it, else "".
func (s *Server) ferryViaNode(p managedproxy.Store) string {
	s.mu.Lock()
	id := s.ferryVia
	s.mu.Unlock()
	if _, ok := p.Find(id); !ok {
		return ""
	}
	return id
}

// ferryCoreUp starts the core on the route in use when it is stopped, as an
// environment that is stopped leaves it: signing out of Ferry goes through its
// 前置. The network stays closed.
func (s *Server) ferryCoreUp(parent context.Context) {
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		return
	}
	p, err := managedproxy.Applied(s.profile, cfg.ProxyURL, cfg.ProxyRevision)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, ferryCoreWait)
	defer cancel()
	probe, done := context.WithTimeout(ctx, 2*time.Second)
	running := proxyCoreRunning(probe, s.profile, p)
	done()
	if running {
		return
	}
	job, err := s.submitJob("proxy", func() error {
		return s.applyProxy(p, cfg, proxyApplyOptions{checkAfterAttach: true})
	})
	if err != nil {
		return
	}
	for ctx.Err() == nil {
		if now, found := s.jobs.find(job.ID); !found || !now.Running {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

const ferryCoreWait = 30 * time.Second

// ferryLeave is POST /api/ferry/leave, 「不再使用 Ferry」: this computer signs
// out if it still is signed in, the Ferry source and what Cage keeps of Ferry
// go, and the proxy is the user's again. No other node takes the exit's place
// by itself: the network stays closed until the user applies one.
func (s *Server) ferryLeave(w http.ResponseWriter, r *http.Request) {
	if !readJSON(w, r, &struct{}{}) {
		return
	}
	if s.busy() {
		http.Error(w, "另一个操作仍在进行，请稍候", http.StatusConflict)
		return
	}
	// Best effort, as before 删除全部数据: Ferry may be gone for good.
	s.ferrySignOutQuietly(r.Context())
	s.launchRequest(w, r, "proxy", s.ferryRemove)
}

func (s *Server) ferryRemove() error {
	lead := "停用 Ferry"
	state, err := readFerryState(s.profile)
	if err != nil && !errors.Is(err, errFerryStateDamaged) {
		return usererror.Fail(lead, "原因是 ferry.json 无法读取", "重试", err)
	}
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		return err
	}
	if index := ferrySourceIndex(p, state); index >= 0 {
		if err := ferryNoteStopped(s, p.Sources[index]); err != nil {
			return proxyActionFailure(lead, err)
		}
		if err := s.changeProxy("delete", proxyInput{ID: p.Sources[index].ID, leavingFerry: true}, nil); err != nil {
			return proxyActionFailure(lead, err)
		}
	}
	s.ferryTelemetryForget()
	// What the organisation turned off, and the accounts that are its own, stay:
	// leaving must not be the way to export them (companyOff).
	if _, err := s.ferryUpdateState(func(st *ferryState) bool {
		*st = ferryState{RelaySource: st.RelaySource, DeviceSeed: st.DeviceSeed, LastServer: st.LastServer, LastUser: st.LastUser,
			StoppedExits: st.StoppedExits, Telemetry: st.Telemetry, Plugins: st.Plugins}
		return true
	}); err != nil {
		return usererror.Fail(lead, "原因是 ferry.json 无法写入", "重试", err)
	}
	s.ferryRevokedAt.Store(0)
	s.mu.Lock()
	s.ferryLeft, s.ferryVia = "", ""
	s.mu.Unlock()
	s.setFerryMoved(nil)
	s.syncFerryUse()
	s.ferryEventsSync()
	s.companyPluginsSync()
	diagnostics.Log("info", "ferry", "Ferry was removed from this computer")
	return nil
}

// ferryExitMoved is an exit that is where the exit rule does not allow it: the
// organisation moved it to another country, or its address changed. The network
// is closed until the person accepts it (ferryTakeExit).
type ferryExitMoved struct {
	Node string `json:"node"`
	// Countries by their two-letter codes, "" for not known.
	From string `json:"from"`
	To   string `json:"to"`
}

// setFerryMoved records it, nil for none, for the next start of Cage as well:
// an environment left running keeps its network closed, and nothing checks it
// again before the person answers.
func (s *Server) setFerryMoved(moved *ferryExitMoved) {
	if s.ferryMoved.Swap(moved) == nil && moved == nil {
		return
	}
	if _, err := s.ferryUpdateState(func(st *ferryState) bool {
		if moved == st.ExitMoved || moved != nil && st.ExitMoved != nil && *moved == *st.ExitMoved {
			return false
		}
		st.ExitMoved = moved
		return true
	}); err != nil {
		diagnostics.Log("warn", "ferry", "Ferry 状态未能保存："+err.Error())
	}
}

// noteFerryExit records what a check found of the exit in use: allowed by the
// rule, or not and where it is instead. True when the person is to accept it.
func (s *Server) noteFerryExit(cfg cage.Config, state cage.CheckState, loc Location) bool {
	if state == cage.CheckUnknown {
		return false
	}
	if state == cage.CheckPassed {
		s.setFerryMoved(nil)
		s.ferryRememberExit(cfg, loc.CountryCode)
		return false
	}
	observed := loc.exitLocation()
	if allowed, _ := (cage.ExitPolicy{Scope: "any"}).Evaluate(loc.IP, &observed); allowed != cage.CheckPassed {
		s.setFerryMoved(nil)
		return false // Mainland China, or not known where: nobody can accept that.
	}
	return s.askFerryExit(cfg, s.exitRuleCountry(cfg.ExitPolicy), loc.CountryCode)
}

// ferryExitSeen is an exit and the country it was in.
type ferryExitSeen struct {
	Node    string `json:"node"`
	Country string `json:"country"`
}

// ferryRememberExit keeps where Ferry's exit in use passed a check.
func (s *Server) ferryRememberExit(cfg cage.Config, country string) {
	s.mu.Lock()
	on := s.ferryUse.on
	s.mu.Unlock()
	key := cfg.ProxyRevision + " " + country
	if last, _ := s.ferrySeen.Load().(string); !on || last == key || country == "" {
		return
	}
	node := s.ferryAnswerableExit(cfg)
	if node == "" {
		return
	}
	if _, err := s.ferryUpdateState(func(st *ferryState) bool {
		if st.ExitSeen != nil && *st.ExitSeen == (ferryExitSeen{node, country}) {
			return false
		}
		st.ExitSeen = &ferryExitSeen{node, country}
		return true
	}); err != nil {
		diagnostics.Log("warn", "ferry", "Ferry 状态未能保存："+err.Error())
		return
	}
	s.ferrySeen.Store(key)
}

// ferryAnswerableExit is the exit of cfg when it is one Ferry gives this
// computer now, "" for any other: its rule is the user's to change.
func (s *Server) ferryAnswerableExit(cfg cage.Config) string {
	p, err := managedproxy.Applied(s.profile, cfg.ProxyURL, cfg.ProxyRevision)
	state := loadFerryState(s.profile)
	if err != nil || !ferryUseOf(p, state).on || !ferryExitOf(p, state, p.Selected) {
		return ""
	}
	return p.Selected
}

// ferryExitStaysIn: a rule for a state or a city refuses loc, which is in its
// country all the same. The organisation may move its exit within that.
func (s *Server) ferryExitStaysIn(rule cage.ExitPolicy, loc Location) bool {
	if rule.Mode != "dynamic" || rule.Scope != "region" && rule.Scope != "city" || rule.CountryCode == "" || !strings.EqualFold(rule.CountryCode, loc.CountryCode) {
		return false
	}
	cfg, err := loadConfig(s.configPath)
	return err == nil && s.ferryAnswerableExit(cfg) != ""
}

// noteMovedAddress looks up where Ferry's exit is that a check refused, its
// address not the one a static rule names, for the person to accept it there.
// Called once the network is closed: the lookup can take a while.
func (s *Server) noteMovedAddress(ctx context.Context, cfg cage.Config, ip, refusal string) {
	if refusal != exitpolicy.StaticIPMismatch || s.ferryAnswerableExit(cfg) == "" {
		return
	}
	if loc, err := s.locationForIP(ctx, cfg, ip); err == nil {
		s.noteFerryExit(cfg, cage.CheckFailed, loc)
	}
}

// askFerryExit has the Ferry card ask for the exit in use, moved between two
// countries. False when the card has no say in it.
func (s *Server) askFerryExit(cfg cage.Config, from, to string) bool {
	node := s.ferryAnswerableExit(cfg)
	if node == "" {
		return false
	}
	s.setFerryMoved(&ferryExitMoved{Node: node, From: from, To: to})
	return true
}

// exitRuleCountry is where the exit was that rule names, "" when not known.
func (s *Server) exitRuleCountry(rule cage.ExitPolicy) string {
	rule = rule.Normalized()
	if rule.Mode == "static" {
		old, _ := s.exitPlacements.Get(rule.IP)
		return old.CountryCode
	}
	return rule.CountryCode
}

// ferryMovedExit is that record while the route still ends at its node.
func (s *Server) ferryMovedExit(p managedproxy.Store) *ferryExitMoved {
	moved := s.ferryMoved.Load()
	if moved == nil || moved.Node != p.Selected || loadFerryState(s.profile).Cleanup {
		return nil
	}
	return moved
}

// ferryExitAccept is POST /api/ferry/exit: the person accepts the exit where
// it is now, in the country the page showed.
func (s *Server) ferryExitAccept(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Country string `json:"country"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if f := s.ferryHeldFailure("恢复外网"); f != nil {
		httpFailure(w, f, http.StatusConflict)
		return
	}
	if len(in.Country) != 2 {
		http.Error(w, "缺少 country：请填写 ferry.status 返回的 exit_moved.to", http.StatusBadRequest)
		return
	}
	s.launchRequest(w, r, "safety", func() error { return s.ferryTakeExit(in.Country) })
}

// ferryTakeExit binds the exit rule to the exit in use as it is measured now,
// then checks the network. In another country than the accepted one, the person
// is asked again.
func (s *Server) ferryTakeExit(country string) error {
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		return err
	}
	p, err := managedproxy.Applied(s.profile, cfg.ProxyURL, cfg.ProxyRevision)
	if err != nil {
		return err
	}
	if !ferryExitOf(p, loadFerryState(s.profile), p.Selected) {
		return usererror.Fail("更换 Ferry 出口", "原因是当前出口不是 Ferry 的", "恢复 Ferry 代理链", nil, usererror.ToolFerryRestore)
	}
	s.setMessage("正在绑定 Ferry 更换后的出口…")
	s.mu.Lock()
	prefs := s.preferences
	s.mu.Unlock()
	ctx := s.operationContext()
	unbound := cfg
	unbound.ExitPolicy = cage.ExitPolicy{Mode: cfg.ExitPolicy.Normalized().Mode, Scope: "country"}.Normalized()
	loc, err := probeEnvironmentLocation(ctx, cfg, s.locationOptions(prefs, unbound, false))
	if err != nil {
		return err
	}
	// Where the checks put this address, which the card showed: another service
	// may say otherwise, and they would refuse what was accepted here.
	s.mu.Lock()
	if known := s.locations[loc.IP]; known.CountryCode != "" && time.Since(known.CheckedAt) < time.Hour {
		loc = known
	} else if s.locations != nil {
		s.locations[loc.IP] = loc
	}
	s.mu.Unlock()
	if now := cfg.ExitPolicy.Normalized(); !now.NeedsBinding() && !p.AwaitsBinding(now) {
		if state, _ := s.checkExitLocation(now, loc.IP, loc); state == cage.CheckPassed {
			s.setFerryMoved(nil) // Back where the rule allows it.
			if !s.vmRunning() {
				return nil
			}
			return s.runManualSafetyCheck()
		}
	}
	rule := unbound.ExitPolicy.BindMissing(loc.exitLocation())
	if err := exitVerdict(s.checkExitLocation(rule, loc.IP, loc)); err != nil {
		return err
	}
	if loc.CountryCode != country {
		s.askFerryExit(cfg, country, loc.CountryCode)
		return ferryMovedFailure(country, loc.CountryCode)
	}
	if p.ExitPolicies == nil {
		p.ExitPolicies = map[string]cage.ExitPolicy{}
	}
	delete(p.ReplacedExits, p.Selected)
	p.ExitPolicies[p.Selected] = rule
	// With a new revision, as an apply gives, or the running environment would
	// not take another address (rebindReplacedExit).
	old := cfg
	p.Revision = managedproxy.Token()
	cfg.ExitPolicy, cfg.ProxyRevision = rule, p.Revision
	if err := writePrivate(s.configPath, cfg); err != nil {
		return err
	}
	if err := p.Save(s.profile); err != nil {
		_ = writePrivate(s.configPath, old)
		return err
	}
	s.setFerryMoved(nil)
	if !s.vmRunning() {
		return nil
	}
	client, err := s.gateClient()
	if err != nil {
		return err
	}
	state, err := client.SyncProxyRevision(ctx)
	if err != nil {
		return err
	}
	s.publishGate(state)
	return s.runManualSafetyCheck()
}

// ferryMovedFailure: Ferry's exit is in another country now.
func ferryMovedFailure(from, to string) error {
	return exitRefused{usererror.Because("原因是"+cage.MovedExit(from, to), ferryMovedNext, nil, usererror.ToolSettingsNetwork)}
}

const ferryMovedNext = cage.AcceptMovedExit
