package workbench

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

// Ferry is a sing-box panel an organisation runs for its exits. In the
// "从 Ferry 配置" first run the employee's own subscription is imported and
// applied first, then Ferry is reached through that route only, so a panel
// the host network cannot reach still works:
//
//	POST <server>/cage/v1/login  {"username","password"}
//	  -> {"user","sub_url","exits":[{"name","region"}]}
const (
	ferryMaxReply = 1 << 20
	ferryMaxExits = 300
	ferryMaxState = 4 << 20
)

var ferryRegionCode = regexp.MustCompile(`^[A-Z]{2}$`)

// ferryClientFor gives the client Ferry requests use: the relay hop of the
// applied route (see ferryHopClient), never the host network. Tests replace it.
var ferryClientFor = func(s *Server) (*http.Client, error) {
	client, err := s.ferryHopClient()
	if err != nil {
		return nil, err
	}
	client.CheckRedirect = ferryNoRedirect
	return client, nil
}

// errFerryRedirect: the address sends to another one. The password does not
// go there.
var errFerryRedirect = errors.New("Ferry 地址发生跳转，已停止")

func ferryNoRedirect(*http.Request, []*http.Request) error { return errFerryRedirect }

// ferryImport saves the exits as a source, as POST /api/proxy/import does.
// Tests replace it.
var ferryImport = func(s *Server, input proxyInput, pauseVersion *uint64) error {
	return s.ferrySaveExits(input, pauseVersion)
}

// ferrySaveExits imports the exits, or on a later sign-in updates the source
// imported before in place: its node IDs, and so the chain, stay.
func (s *Server) ferrySaveExits(input proxyInput, pauseVersion *uint64) error {
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		return err
	}
	if i := ferryKnownSource(p, loadFerryState(s.profile), input); i >= 0 {
		src := p.Sources[i]
		if err := s.ferryParkAccounts(src); err != nil {
			return err
		}
		if src.URL != input.URL {
			if err := s.changeProxy("edit", proxyInput{ID: src.ID, Name: src.Name, URL: input.URL, Interval: src.Interval, viaFerry: true}, pauseVersion); err != nil {
				return err
			}
		}
		err := s.changeProxy("refresh", proxyInput{ID: src.ID, viaFerry: true}, pauseVersion)
		s.ferryRememberSource(src.ID)
		s.ferryResumeStoppedExits(src.ID)
		return err
	}
	input.viaFerry, input.KeepPause = true, true
	err = s.changeProxy("import", input, pauseVersion)
	// An import can fail after the store was saved (the network check after
	// the apply): the source is there all the same, and recorded, or the
	// exit watcher, the follow and the revoke cleanup would ignore it until
	// the next sign-in (audit 12-12 M3).
	if p, e := managedproxy.Load(s.profile); e == nil {
		for i := len(p.Sources) - 1; i >= 0; i-- {
			if p.Sources[i].Name == input.Name && p.Sources[i].URL == input.URL {
				s.ferryRememberSource(p.Sources[i].ID)
				s.ferryResumeStoppedExits(p.Sources[i].ID)
				break
			}
		}
	}
	return err
}

// ferryKnownSource is the source a sign-in updates in place, or -1: the one
// ferry.json names, else one with Ferry's name and this very subscription. A
// source of the user's that only shares the name keeps its subscription.
func ferryKnownSource(p managedproxy.Store, state ferryState, input proxyInput) int {
	if i := ferrySourceIndex(p, state); i >= 0 && p.Sources[i].URL != "" {
		return i
	}
	for i, src := range p.Sources {
		if src.Name == input.Name && src.URL != "" && src.URL == input.URL {
			return i
		}
	}
	return -1
}

func (s *Server) ferryRememberSource(id string) {
	if _, err := s.ferryUpdateState(func(state *ferryState) bool {
		if state.Source == id {
			return false
		}
		state.Source = id
		return true
	}); err != nil {
		diagnostics.Log("warn", "ferry", "Ferry 状态未能保存："+err.Error())
	}
}

// ferryFollowExit handles an update of the Ferry source that drops the exit
// the route uses: the organisation renamed it or moved the user to another
// exit. Instead of the update being refused while the old exit may stop
// working, the route moves to Ferry's new exit (same region, then same
// protocol, then Ferry's order) and keeps its relay hops, fixed or auto. A
// route whose exit is not Ferry's is the user's choice and is left alone.
func (s *Server) ferryFollowExitOn(action string, p managedproxy.Store, index int, in proxyInput, data []byte, usage string) (managedproxy.Store, bool) {
	if action != "refresh" {
		return p, false
	}
	return s.ferryFollowExit(p, index, in, data, usage)
}

func (s *Server) ferryFollowExit(p managedproxy.Store, index int, in proxyInput, data []byte, usage string) (managedproxy.Store, bool) {
	if index < 0 || p.Selected == "" {
		return p, false
	}
	src := p.Sources[index]
	if state := loadFerryState(s.profile); state.Source == "" || state.Source != src.ID {
		return p, false
	}
	var old managedproxy.Node
	found := false
	for _, n := range src.Nodes {
		if n.ID == p.Selected {
			old, found = n, true
		}
	}
	if !found {
		return p, false
	}
	next := p
	next.Sources = append([]managedproxy.Source(nil), p.Sources...)
	chain := append([]string(nil), p.Chain...)
	hops := copyRouteHops(p.RouteHops)
	next.Selected, next.Chain, next.RouteHops = "", nil, nil
	if err := next.Import(in.Name, in.URL, data, in.ID, in.Interval, usage); err != nil {
		return p, false
	}
	if _, kept := next.Find(old.ID); kept {
		return p, false
	}
	// An auto 前置's chosen nodes lose the ones this update dropped, as a
	// plain update of the source does; the new exit is none of them.
	gone := map[string]bool{}
	for _, n := range src.Nodes {
		gone[n.ID] = true
	}
	for _, n := range next.Sources[index].Nodes {
		delete(gone, n.ID)
	}
	pooled := map[string]bool{}
	for _, hop := range hops {
		if hop.Relay == nil || len(hop.Relay.NodeIDs) == 0 {
			continue
		}
		kept := make([]string, 0, len(hop.Relay.NodeIDs))
		for _, id := range hop.Relay.NodeIDs {
			if !gone[id] {
				kept = append(kept, id)
				pooled[id] = true
			}
		}
		if len(kept) == 0 {
			return p, false
		}
		hop.Relay.NodeIDs = kept
	}
	exit := ferryNearestExit(old, next.Sources[index].Nodes, next.BlockedNodes(), pooled)
	if exit == "" {
		return p, false
	}
	if len(hops) > 0 {
		hops[len(hops)-1].NodeID = exit
		next.Selected, next.RouteHops = exit, hops
	} else {
		if len(chain) > 0 {
			chain[len(chain)-1] = exit
		}
		next.Selected, next.Chain = exit, chain
	}
	if _, err := next.Route(); err != nil {
		return p, false
	}
	// An exit Ferry still lists but import skipped (an invalid endpoint)
	// stays on the source with its reason; the Ferry card names it.
	skipped := ""
	for _, issue := range next.Sources[index].Skipped {
		if issue.Name == old.Name {
			skipped = issue.Reason
		}
	}
	if skipped != "" {
		diagnostics.Log("info", "ferry", "Ferry 的当前出口导入时被跳过（"+skipped+"），代理链改用最近的出口")
	} else {
		diagnostics.Log("info", "ferry", "Ferry 的出口已变更，代理链改用新出口")
	}
	return next, true
}

// ferryExitReplaced says an update of the Ferry source put another exit in
// the place of old, the one in use before it: the route moved to another node
// (ferryFollowExit), or the node kept its name, and so its ID, and has another
// server or port now. New credentials alone are the same exit, and so is a node
// that only has another name: an exit whose address changed by itself must not
// be taken for a replaced one then.
func ferryExitReplaced(old, now managedproxy.Node) bool {
	// Compared as text: a saved config reads numbers back as float64, a
	// downloaded one has them as int.
	if now.ID != old.ID {
		unnamed := func(n managedproxy.Node) string {
			config := maps.Clone(n.Config)
			delete(config, "name")
			text, _ := json.Marshal(config)
			return n.Type + string(text)
		}
		return unnamed(now) != unnamed(old)
	}
	endpoint := func(n managedproxy.Node) string {
		return strings.ToLower(fmt.Sprint(n.Config["server"], " ", n.Config["port"]))
	}
	return endpoint(now) != endpoint(old)
}

// ferryNearestExit is Ferry's exit closest to one it dropped: that very exit
// under another name, then the same region, then the same protocol, then
// Ferry's order. "" when none is left.
func ferryNearestExit(old managedproxy.Node, nodes []managedproxy.Node, blocked map[string]string, skip map[string]bool) string {
	region := flagRegion(old.Name)
	exit, best := "", -1
	for _, n := range nodes {
		if blocked[n.ID] != "" || skip[n.ID] {
			continue
		}
		score := 0
		if !ferryExitReplaced(old, n) {
			score += 4
		}
		if region != "" && flagRegion(n.Name) == region {
			score += 2
		}
		if n.Type == old.Type {
			score++
		}
		if score > best {
			exit, best = n.ID, score
		}
	}
	return exit
}

// ferryFollowAccounts moves the accounts whose exit an update of the Ferry
// source dropped to Ferry's nearest new exit, as ferryFollowExit moves the
// environment's route. before is the source's nodes
// before the update; the store on disk has them after it, so an update put
// off or not applied changes no account. Sessions that run follow with their
// link (accountMoves).
func (s *Server) ferryFollowAccounts(sourceID string, before []managedproxy.Node) {
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		return
	}
	index := slices.IndexFunc(p.Sources, func(src managedproxy.Source) bool { return src.ID == sourceID })
	if index < 0 {
		return
	}
	nodes := p.Sources[index].Nodes
	gone := map[string]managedproxy.Node{}
	for _, n := range before {
		if !slices.ContainsFunc(nodes, func(m managedproxy.Node) bool { return m.ID == n.ID }) {
			gone[n.ID] = n
		}
	}
	if len(gone) == 0 {
		return
	}
	blocked := p.BlockedNodes()
	replace := func(id string) (string, bool) {
		old, dropped := gone[id]
		if !dropped {
			return "", false
		}
		next := ferryNearestExit(old, nodes, blocked, nil)
		return next, next != ""
	}
	m := &s.claudeAccounts
	m.mu.Lock()
	defer m.mu.Unlock()
	list, err := s.loadClaudeAccounts()
	if err != nil {
		return
	}
	var moved []string
	for i := range list.Accounts {
		if next, ok := replace(list.Accounts[i].ProxyNodeID); ok {
			list.Accounts[i].ProxyNodeID, list.Accounts[i].ProxyViaID = next, ""
			moved = append(moved, list.Accounts[i].ID)
		}
	}
	if next, ok := replace(list.PendingProxyNode); ok {
		list.PendingProxyNode, list.PendingProxyVia = next, ""
		moved = append(moved, list.PendingLogin)
	}
	if len(moved) > 0 && s.saveClaudeAccounts(list) == nil {
		s.accountMoves.add(moved...)
		diagnostics.Log("info", "ferry", fmt.Sprintf("Ferry 的出口已变更，%d 个账号改用新出口", len(moved)))
	}
}

// errFerryExitStopped: an account's Ferry exit stopped when this computer was
// signed out of Ferry (StoppedExits).
var errFerryExitStopped = errors.New("使用账号失败，原因是它的 Ferry 出口已停用。解决建议：登录 Ferry，或重新选择账号出口。")

// ferryExitStopped says the account exit is a Ferry exit that stopped at a
// sign-out: this computer is still signed out, or the exit is gone from the
// store.
func (s *Server) ferryExitStopped(p managedproxy.Store, exit string) bool {
	if exit == "" {
		return false
	}
	state := loadFerryState(s.profile)
	if _, stopped := state.StoppedExits[exit]; !stopped {
		return false
	}
	_, found := p.Find(exit)
	return !found || state.Cleanup
}

// ferryStoppedExit is a Ferry exit an account was on when this computer was
// signed out, with the Ferry and the user it was theirs on.
type ferryStoppedExit struct {
	Name   string `json:"name"`
	Server string `json:"server,omitempty"`
	User   string `json:"user,omitempty"`
}

// ferryNoteStoppedExits records the Ferry exits of source that accounts use,
// at a sign-out and before a cleanup removes the source. An error stops the
// cleanup, which is tried again later: removing the source unrecorded would
// leave the accounts without their reason and without the way back (review
// 12-12).
func (s *Server) ferryNoteStoppedExits(src managedproxy.Source) error {
	m := &s.claudeAccounts
	m.mu.Lock()
	list, err := s.loadClaudeAccounts()
	m.mu.Unlock()
	if err != nil {
		return err
	}
	ids := []string{list.PendingProxyNode}
	for _, a := range list.Accounts {
		ids = append(ids, a.ProxyNodeID)
	}
	used := map[string]string{}
	for _, id := range ids {
		for _, n := range src.Nodes {
			if n.ID == id {
				used[id] = n.Name
			}
		}
	}
	if len(used) == 0 {
		return nil
	}
	_, err = s.ferryUpdateState(func(state *ferryState) bool {
		changed := false
		for id, name := range used {
			// One noted already keeps the user it was noted for.
			if _, noted := state.StoppedExits[id]; noted {
				continue
			}
			if state.StoppedExits == nil {
				state.StoppedExits = map[string]ferryStoppedExit{}
			}
			state.StoppedExits[id] = ferryStoppedExit{Name: name, Server: state.Server, User: state.User}
			changed = true
		}
		return changed
	})
	return err
}

// ferryParkAccounts keeps the accounts whose exit of src stopped at a sign-out
// from going on to the exit of the same name of another Ferry or user, which
// is about to take its place and its node ID: they get an ID no node has, and
// their card goes on saying the exit stopped, until the user picks another or
// the one they were on signs in again (ferryResumeStoppedExits).
func (s *Server) ferryParkAccounts(src managedproxy.Source) error {
	state := loadFerryState(s.profile)
	parked := map[string]string{}
	for id, e := range state.StoppedExits {
		if !state.owns(e) && sourceHasNode(src, id) {
			sum := sha256.Sum256([]byte("stopped\x00" + ferryServerKey(e.Server) + "\x00" + e.User + "\x00" + id))
			parked[id] = hex.EncodeToString(sum[:12])
		}
	}
	if len(parked) == 0 {
		return nil
	}
	m := &s.claudeAccounts
	m.mu.Lock()
	defer m.mu.Unlock()
	list, err := s.loadClaudeAccounts()
	if err != nil {
		return err
	}
	// The records first: an account on an ID without one has no way back.
	if _, err := s.ferryUpdateState(func(state *ferryState) bool {
		for id, to := range parked {
			state.StoppedExits[to] = state.StoppedExits[id]
		}
		return true
	}); err != nil {
		return err
	}
	changed := false
	for i := range list.Accounts {
		if to := parked[list.Accounts[i].ProxyNodeID]; to != "" {
			list.Accounts[i].ProxyNodeID, list.Accounts[i].ProxyViaID, changed = to, "", true
		}
	}
	if to := parked[list.PendingProxyNode]; to != "" {
		list.PendingProxyNode, list.PendingProxyVia, changed = to, "", true
	}
	if changed {
		if err := s.saveClaudeAccounts(list); err != nil {
			return err
		}
	}
	_, err = s.ferryUpdateState(func(state *ferryState) bool {
		for id := range parked {
			delete(state.StoppedExits, id)
		}
		return true
	})
	return err
}

// owns: e was an exit of the Ferry and the user signed in to last.
func (state ferryState) owns(e ferryStoppedExit) bool {
	return ferryServerKey(e.Server) == ferryServerKey(state.Server) && strings.EqualFold(strings.TrimSpace(e.User), strings.TrimSpace(state.User))
}

// ferryNoteStopped records them for the cleanup. Tests replace it.
var ferryNoteStopped = func(s *Server, src managedproxy.Source) error { return s.ferryNoteStoppedExits(src) }

// ferryResumeStoppedExits puts the accounts on stopped Ferry exits on the
// Ferry source imported again, only when it is clearly the same exit (they
// were kept for their region): a sign-in to
// the same Ferry as the same user, and the exit of the same name, else one
// of the same region. Otherwise the account stays on 「Ferry 出口已停用」
// until the user picks; records of another Ferry or user wait for theirs.
// The route is applied as any account change is.
func (s *Server) ferryResumeStoppedExits(sourceID string) {
	state := loadFerryState(s.profile)
	stopped := state.StoppedExits
	if len(stopped) == 0 {
		return
	}
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		return
	}
	index := slices.IndexFunc(p.Sources, func(src managedproxy.Source) bool { return src.ID == sourceID })
	if index < 0 || len(p.Sources[index].Nodes) == 0 {
		return
	}
	nodes, blocked := p.Sources[index].Nodes, p.BlockedNodes()
	resumed := map[string]bool{}
	replace := func(id string) (string, bool) {
		e, ok := stopped[id]
		if !ok || !state.owns(e) {
			return "", false
		}
		if _, still := p.Find(id); still {
			resumed[id] = true // The exit the account kept works again.
			return "", false
		}
		for _, n := range nodes {
			if n.Name == e.Name && blocked[n.ID] == "" {
				resumed[id] = true
				return n.ID, true
			}
		}
		if region := flagRegion(e.Name); region != "" {
			for _, n := range nodes {
				if flagRegion(n.Name) == region && blocked[n.ID] == "" {
					resumed[id] = true
					return n.ID, true
				}
			}
		}
		return "", false
	}
	m := &s.claudeAccounts
	m.mu.Lock()
	list, err := s.loadClaudeAccounts()
	inUse := map[string]bool{}
	if err == nil {
		var moved []string
		for i := range list.Accounts {
			if next, ok := replace(list.Accounts[i].ProxyNodeID); ok {
				list.Accounts[i].ProxyNodeID, list.Accounts[i].ProxyViaID = next, ""
				moved = append(moved, list.Accounts[i].ID)
			}
			inUse[list.Accounts[i].ProxyNodeID] = true
		}
		if next, ok := replace(list.PendingProxyNode); ok {
			list.PendingProxyNode, list.PendingProxyVia = next, ""
			moved = append(moved, list.PendingLogin)
		}
		inUse[list.PendingProxyNode] = true
		if len(moved) > 0 {
			if err = s.saveClaudeAccounts(list); err == nil {
				s.accountMoves.add(moved...)
			}
		}
	}
	m.mu.Unlock()
	if err != nil {
		return
	}
	// Records an account came back from, or no account is on any more (another
	// exit was chosen), go; the others stay.
	if _, err := s.ferryUpdateState(func(state *ferryState) bool {
		changed := false
		for id := range state.StoppedExits {
			if resumed[id] || !inUse[id] {
				delete(state.StoppedExits, id)
				changed = true
			}
		}
		if len(state.StoppedExits) == 0 {
			state.StoppedExits = nil
		}
		return changed
	}); err != nil {
		diagnostics.Log("warn", "ferry", "Ferry 状态未能保存："+err.Error())
	}
}

// copyRouteHops copies hops deep enough to change a hop's node or a group's
// chosen nodes without touching the store they came from.
func copyRouteHops(hops []managedproxy.RouteHop) []managedproxy.RouteHop {
	out := make([]managedproxy.RouteHop, len(hops))
	for i, h := range hops {
		out[i].NodeID = h.NodeID
		if h.Relay != nil {
			relay := *h.Relay
			relay.NodeIDs = append([]string(nil), h.Relay.NodeIDs...)
			out[i].Relay = &relay
		}
	}
	return out
}

// flagRegion reads the flag a Ferry node name starts with ("🇦🇺 悉尼") as
// its region code.
func flagRegion(name string) string {
	r := []rune(strings.TrimSpace(name))
	const a, z = 0x1F1E6, 0x1F1FF
	if len(r) >= 2 && r[0] >= a && r[0] <= z && r[1] >= a && r[1] <= z {
		return string([]rune{'A' + r[0] - a, 'A' + r[1] - a})
	}
	return ""
}

// ferryState is what the profile keeps of Ferry (ferry.json): the address and
// user last signed in with, their exits, and the source the exits were
// imported as.
type ferryState struct {
	Server string      `json:"server,omitempty"`
	User   string      `json:"user,omitempty"`
	Exits  []ferryExit `json:"exits,omitempty"`
	Source string      `json:"source,omitempty"`
	// RelaySource is the relay subscription (前置订阅) the sign-in went
	// through, by ID: one the user renamed is still found (audit 12-12 I3).
	RelaySource string `json:"relay_source,omitempty"`
	// Session is this computer's Ferry session (ferry_session.go), a
	// credential: it never leaves the backend. SessionEnded: Ferry ended it.
	Session      string `json:"session,omitempty"`
	SessionEnded bool   `json:"session_ended,omitempty"`
	// AccountOff is Ferry's "disabled" or "expired" from the last report.
	AccountOff string `json:"account_off,omitempty"`
	// ExitsRev is Ferry's version of the exits, from the last report.
	ExitsRev string `json:"exits_rev,omitempty"`
	// DeviceSeed stands in for a machine ID the system does not have.
	DeviceSeed string `json:"device_seed,omitempty"`
	// LastServer and LastUser are what was last typed to sign in, kept even
	// when the sign-in failed or the page was left, so the Ferry pages open
	// with them filled in. Never the password.
	LastServer string `json:"last_server,omitempty"`
	LastUser   string `json:"last_user,omitempty"`
	// MaxDevices is how many computers the account may be signed in on at
	// once (0: any number), from Ferry's last answer. With a limit each
	// computer has its own subscription, and signing out stops its exits.
	MaxDevices int `json:"max_devices,omitempty"`
	// Events is Ferry's version of the account the long poll waits on
	// (ferry_events.go), opaque.
	Events string `json:"events,omitempty"`
	// Revoked is when this computer was signed out (ferry_revoke.go), and
	// RevokedOwn that it was here, with 退出 Ferry. Cleanup: the Ferry source is
	// still there. With the route at one of its exits it stays, the network
	// held closed, for the next sign-in to go on from (ferry_use.go); else it
	// is still to be removed. Fallback names the node a version before 0.3.7
	// moved the route to.
	Revoked    int64 `json:"revoked,omitempty"`
	RevokedOwn bool  `json:"revoked_own,omitempty"`
	// Untried is an exit of Ferry's a sign-in put on that has not answered yet:
	// nobody's exit so far, so another of Ferry's may take its place.
	Untried string `json:"untried,omitempty"`
	// ExitSeen is the exit whose place last passed a check: where it was, when
	// the organisation has replaced it since.
	ExitSeen *ferryExitSeen `json:"exit_seen,omitempty"`
	// ExitMoved is the exit the person is still to accept where it is now.
	ExitMoved *ferryExitMoved `json:"exit_moved,omitempty"`
	Cleanup   bool            `json:"cleanup,omitempty"`
	Fallback  string          `json:"fallback,omitempty"`
	// SubscriptionOff: signed out, still on Ferry's shared exits, and Ferry no
	// longer serves them (the account got a limit of computers, 2026-11-30):
	// signing in again gives this computer its own.
	SubscriptionOff bool `json:"subscription_off,omitempty"`
	// StoppedExits are the Ferry exits Claude accounts were on when this
	// computer was signed out (node ID → name). The accounts keep them, not
	// moved to a relay in another region: their card says
	// so, and the next sign-in puts them on Ferry's exits again.
	StoppedExits map[string]ferryStoppedExit `json:"stopped_ferry_exits,omitempty"`
	// Telemetry: the organisation asks for the report (ferry_telemetry.go) and
	// lists its accounts, from Ferry's last answer; nil: it does not.
	Telemetry *ferryTelemetryPolicy `json:"telemetry,omitempty"`
	// Plugins: the organisation turned some off (ferry_plugins.go), from
	// Ferry's last answer.
	Plugins *ferryPluginPolicy `json:"plugins,omitempty"`
}

func loadFerryState(profile string) ferryState {
	state, _ := readFerryState(profile)
	return state
}

// readFerryState also says when the state is there but cannot be read now,
// which is not the same as no Ferry.
func readFerryState(profile string) (ferryState, error) {
	var state ferryState
	if profile == "" {
		return state, nil
	}
	raw, err := ferryFileRetry(func() ([]byte, error) { return os.ReadFile(filepath.Join(profile, "ferry.json")) })
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	// Room for what a sign-in may keep: up to 300 exits with long names,
	// escaped (review 12-12 #3: 64 KiB called a valid file damaged).
	if len(raw) > ferryMaxState {
		return state, fmt.Errorf("%w: too large", errFerryStateDamaged)
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		return ferryState{}, fmt.Errorf("%w: %v", errFerryStateDamaged, err)
	}
	return state, nil
}

// errFerryStateDamaged: ferry.json is there and was read, but is not Ferry's
// state (cut off, damaged), unlike a file that cannot be read now.
var errFerryStateDamaged = errors.New("ferry.json is damaged")

func saveFerryState(profile string, state ferryState) error {
	if profile == "" {
		return nil
	}
	// writePrivate waits while another read holds the file (durable.Replace).
	return writePrivate(filepath.Join(profile, "ferry.json"), state)
}

// ferryFileRetry runs a read of ferry.json again for a moment while Windows
// says the file is busy: a read that meets the replacement of the file fails
// with "Access is denied" too, and the state read as missing (the card reads
// it every few seconds, the long poll, the heartbeat and the watcher too).
// The write side waits in writePrivate (durable.Replace).
func ferryFileRetry(op func() ([]byte, error)) ([]byte, error) {
	raw, err := op()
	for try := 0; err != nil && ferryFileBusy(err) && try < ferryFileRetries; try++ {
		time.Sleep(ferryFileWait)
		raw, err = op()
	}
	return raw, err
}

// How often and how long a busy ferry.json is tried again (about a second
// in all; a read of it takes well under a millisecond).
const (
	ferryFileRetries = 40
	ferryFileWait    = 25 * time.Millisecond
)

// ferryFileBusy: Windows refused the file for another open handle.
func ferryFileBusy(err error) bool {
	if runtime.GOOS != "windows" || errors.Is(err, os.ErrNotExist) {
		return false
	}
	return errors.Is(err, os.ErrPermission) || strings.Contains(err.Error(), "used by another process")
}

// ferryUpdateState reads ferry.json, lets change edit it, and saves it when
// change says so, all under one lock: the heartbeat, a sign-in, a sign-out
// and the device seed each change fields of the same file.
func (s *Server) ferryUpdateState(change func(*ferryState) bool) (ferryState, error) {
	s.ferryStateMu.Lock()
	defer s.ferryStateMu.Unlock()
	// A damaged ferry.json (cut off, not JSON) is kept aside as
	// ferry.json.bad-<time> and the state starts afresh: refusing every
	// write would leave a sign-in without its session for good. One that
	// cannot be read now (in use, no access) is not written over (audit
	// 12-12 L8, review #6).
	state, err := readFerryState(s.profile)
	if errors.Is(err, errFerryStateDamaged) {
		path := filepath.Join(s.profile, "ferry.json")
		bad := fmt.Sprintf("%s.bad-%d", path, time.Now().Unix())
		if e := os.Rename(path, bad); e != nil {
			return state, err
		}
		diagnostics.Log("warn", "ferry", "ferry.json 已损坏，另存为 "+filepath.Base(bad)+" 后重新记录")
		state, err = ferryState{}, nil
	}
	if err != nil {
		return state, err
	}
	if !change(&state) {
		return state, nil
	}
	return state, saveFerryState(s.profile, state)
}

// ferryStatus is GET /api/ferry: the address and user to prefill, the exits
// of the last sign-in and the source they were imported as, whether this
// computer is signed in (never the session itself), and its ID for Ferry.
func (s *Server) ferryStatus(w http.ResponseWriter, r *http.Request) {
	state := loadFerryState(s.profile)
	exits := state.Exits
	if exits == nil {
		exits = []ferryExit{}
	}
	lastServer, lastUser := state.LastServer, state.LastUser
	if lastServer == "" {
		lastServer = state.Server
	}
	if lastUser == "" {
		lastUser = state.User
	}
	// Both files as they are now: the page asks right after a change.
	use := s.syncFerryUse()
	var moved *ferryExitMoved
	untried := false
	if p, err := managedproxy.Load(s.profile); err == nil {
		moved = s.ferryMovedExit(p)
		untried = state.Untried != "" && state.Untried == p.Selected
	}
	jsonReply(w, map[string]any{"server": state.Server, "user": state.User, "exits": exits, "source": state.Source, "relay_source": state.RelaySource,
		"last_server": lastServer, "last_user": lastUser,
		"signed_in": state.Session != "", "session_ended": state.SessionEnded, "account_off": state.AccountOff, "device": s.ferryDevice(),
		"device_name": ferryDeviceName(), "max_devices": state.MaxDevices,
		"managed": use.on, "held": use.held, "exit_moved": moved, "exit_untried": untried,
		"revoked": state.Revoked != 0, "revoked_own": state.RevokedOwn, "cleanup": state.Cleanup, "fallback": state.Fallback, "subscription_off": state.SubscriptionOff,
		"exit_ok": s.ferryExitState(), "telemetry": state.telemetryOn()})
}

type ferryExit struct {
	Name   string `json:"name"`
	Region string `json:"region"`
}

type ferryLoginReply struct {
	User   string      `json:"user"`
	SubURL string      `json:"sub_url"`
	Exits  []ferryExit `json:"exits"`
	// Session: this computer's new Ferry session; never sent to the page.
	Session string `json:"session"`
	// MaxDevices: the account's limit of computers, 0 for none. State: what
	// the long poll waits on first.
	MaxDevices int    `json:"max_devices"`
	State      string `json:"state"`
	// SeatReused: Ferry gave this computer its own place back (same device
	// or old session), with the same link and credentials; false for a new
	// place or an account without a limit. Older Ferry servers leave it out.
	SeatReused *bool `json:"seat_reused"`
	// Telemetry: see ferryState.
	Telemetry *ferryTelemetryPolicy `json:"telemetry"`
	Plugins   *ferryPluginPolicy    `json:"plugins"`
}

// ferryDeviceLimit is Ferry's 409 device_limit: the account is signed in on
// as many computers as it may be, this one not among them. The page lists
// them so one can be signed out (POST /api/ferry/devices/revoke).
type ferryDeviceLimit struct {
	Limit   int           `json:"limit"`
	Devices []ferryDevice `json:"devices"`
}

func (e *ferryDeviceLimit) Error() string { return "已登录的电脑数已达上限" }

// ferryDevice is a computer signed in to the account, as Ferry lists it: a
// random ID of Ferry's (not the hardware ID), the computer's name, when it
// last reported (0: never) and whether Ferry counts it online.
type ferryDevice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	LastSeen int64  `json:"last_seen"`
	Online   bool   `json:"online"`
}

const ferryMaxDevices = 100

func ferryParseDeviceLimit(raw []byte) (*ferryDeviceLimit, error) {
	var answer ferryDeviceLimit
	if err := json.Unmarshal(raw, &answer); err != nil || answer.Limit < 0 || len(answer.Devices) > ferryMaxDevices {
		return nil, errors.New("Ferry 的回答无法识别")
	}
	for i, d := range answer.Devices {
		if d.ID == "" || len(d.ID) > 64 || !utf8.ValidString(d.ID) || strings.ContainsFunc(d.ID, unicode.IsControl) || d.LastSeen < 0 {
			return nil, errors.New("Ferry 的回答无法识别")
		}
		answer.Devices[i].Name = cleanFerryDeviceName(d.Name)
	}
	if answer.Devices == nil {
		answer.Devices = []ferryDevice{}
	}
	return &answer, nil
}

// ferryHostname gives the computer's name. Tests replace it.
var ferryHostname = os.Hostname

// ferryDeviceName is how the Ferry console names this computer: its
// computer name, as Windows settings show it. For display
// only: Ferry tells computers apart by ferryDevice.
func ferryDeviceName() string {
	name, err := ferryHostname()
	if err != nil || strings.TrimSpace(name) == "" {
		name = os.Getenv("COMPUTERNAME")
	}
	return cleanFerryDeviceName(name)
}

// cleanFerryDeviceName is a name as Ferry takes it: no control characters,
// trimmed, at most 64 characters.
func cleanFerryDeviceName(name string) string {
	if !utf8.ValidString(name) {
		name = strings.ToValidUTF8(name, "")
	}
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name))
	if r := []rune(name); len(r) > 64 {
		name = strings.TrimSpace(string(r[:64]))
	}
	return name
}

// ferryError is a Ferry answer shown to the user as it is; status is what
// the workbench API answers with.
type ferryError struct {
	status  int
	message string
}

func (e *ferryError) Error() string { return e.message }

// ferryUnreachable: the request got no answer from Ferry, or could not go out
// (no route applied). The sign-in answers it with X-Cage-Recovery
// ferry-unreachable, so the page can try the relay it measured instead of the
// route in use.
type ferryUnreachable struct {
	status   int
	message  string
	timedOut bool
	cause    error
}

func (e *ferryUnreachable) Error() string { return e.message }
func (e *ferryUnreachable) Unwrap() error { return e.cause }

// ferryWrongAddress: a server answered the sign-in, and it is not Ferry. The
// page asks for the address again (X-Cage-Recovery ferry-address).
type ferryWrongAddress struct{ message string }

func (e *ferryWrongAddress) Error() string { return e.message }

// ferryNotFerry says so of an answer that is none of Ferry's: every refusal of
// its sign-in is JSON with an error code. A server error or a limit may come
// from a proxy before a Ferry that is there.
func ferryNotFerry(status int, raw []byte) error {
	var answer struct {
		Error string `json:"error"`
	}
	if status >= http.StatusInternalServerError || status == http.StatusTooManyRequests ||
		status != http.StatusOK && json.Unmarshal(raw, &answer) == nil && answer.Error != "" {
		return nil
	}
	return &ferryWrongAddress{fmt.Sprintf("无法登录 Ferry：这个地址不是 Ferry（HTTP %d）", status)}
}

// ferryReachFailure says why a request did not reach Ferry: the certificate,
// the local core, the 前置 (hop, its name when known) that could not reach
// Ferry or resolve its name, a dropped connection, or a timeout.
func ferryReachFailure(err error, timedOut bool, hop string) *ferryUnreachable {
	// Each sentence whole, with the 前置's name when known: the interface
	// finds the English of the whole sentence (en.json has both forms).
	viaRelay := func(plain, named string) string {
		if hop == "" {
			return plain
		}
		return named
	}
	var dial *net.OpError
	var dns *net.DNSError
	var authority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	var verify *tls.CertificateVerificationError
	text := "无法连接 Ferry"
	switch {
	case errors.As(err, &authority), errors.As(err, &hostname), errors.As(err, &invalid), errors.As(err, &verify):
		text = "无法连接 Ferry：Ferry 的证书验证未通过"
	case errors.As(err, &dial) && dial.Op == "dial":
		text = "无法连接 Ferry：连不上本机代理核心"
	case timedOut || usererror.TimedOut(err):
		text = viaRelay("无法连接 Ferry：经前置连接 Ferry 超时", fmt.Sprintf("无法连接 Ferry：经前置 %s 连接 Ferry 超时", hop))
	case errors.As(err, &dns) || strings.Contains(err.Error(), "no such host"):
		text = viaRelay("无法连接 Ferry：经前置解析不了 Ferry 的域名", fmt.Sprintf("无法连接 Ferry：经前置 %s 解析不了 Ferry 的域名", hop))
	case errors.As(err, &dial) && strings.HasPrefix(dial.Op, "socks"):
		// The core answered the CONNECT with a failure: the 前置 could not
		// reach Ferry.
		text = viaRelay("无法连接 Ferry：经前置连不上 Ferry 服务器", fmt.Sprintf("无法连接 Ferry：经前置 %s 连不上 Ferry 服务器", hop))
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), usererror.ConnReset(err):
		text = "无法连接 Ferry：Ferry 中途断开了连接"
	}
	return &ferryUnreachable{status: http.StatusBadGateway, message: text, timedOut: timedOut, cause: err}
}

// ferryEndpoint joins an API path onto the server address the user entered.
func ferryEndpoint(server, path string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(server))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.Opaque != "" {
		return "", &ferryError{http.StatusBadRequest, "Ferry 地址需要完整的 HTTPS 网址"}
	}
	return u.JoinPath(path).String(), nil
}

func (s *Server) ferryLogin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Server   string `json:"server"`
		Username string `json:"username"`
		Password string `json:"password"`
		// RelaySource: the relay subscription the page will chain with,
		// checked as well as the one the sign-in went through.
		RelaySource string `json:"relay_source"`
		// RelayNode: the 前置 the page measured. The sign-in goes through it,
		// the route in use stays.
		RelayNode string `json:"relay_node"`
	}
	if !readJSON(w, r, &in, 64<<10) {
		return
	}
	s.ferryRememberTyped(in.Server, in.Username)
	// The exits are imported by a job: with one running (a cleanup after this
	// computer was signed out, a new link), signing in now would leave a
	// session without its exits.
	if s.busy() {
		http.Error(w, errJobBusy.Error(), http.StatusConflict)
		return
	}
	if err := s.ferryReachThrough(in.RelayNode); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	reply, err := s.ferrySignIn(r.Context(), in.Server, in.Username, in.Password)
	if err != nil {
		var fe *ferryError
		var full *ferryDeviceLimit
		if errors.As(err, &full) {
			// JSON, unlike the other refusals: the page lists the computers.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "device_limit", "message": full.Error(), "limit": full.Limit, "devices": full.Devices})
			return
		}
		var wrong *ferryWrongAddress
		if errors.As(err, &wrong) {
			w.Header().Set("X-Cage-Recovery", ferryAddressRecovery)
			http.Error(w, wrong.message, http.StatusBadGateway)
			return
		}
		var unreachable *ferryUnreachable
		if errors.As(err, &unreachable) {
			w.Header().Set("X-Cage-Recovery", ferryUnreachableRecovery)
			http.Error(w, unreachable.message, unreachable.status)
			return
		}
		if errors.As(err, &fe) {
			http.Error(w, fe.message, fe.status)
			return
		}
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	// Ferry's own subscription is the exits, not a relay: a 前置订阅 that is
	// Ferry's (same host and port as the subscription it sends) is refused.
	// Only the relay this sign-in went through counts: a wrong link the
	// user is replacing may still be there (it goes once nothing uses it),
	// and must not refuse the corrected one (review 12-12 #3).
	p, err := managedproxy.Load(s.profile)
	relayID := ""
	if err == nil {
		relayID = ferryRelaySourceID(p, loadFerryState(s.profile).RelaySource, s.ferryActiveMember)
	}
	if err == nil && (ferryRelayIsFerry(p, reply.SubURL, relayID) || ferryRelayIsFerry(p, reply.SubURL, in.RelaySource)) {
		w.Header().Set("X-Cage-Recovery", ferryRelayIsFerryRecovery)
		http.Error(w, errFerryRelayIsFerry.Error(), http.StatusConflict)
		return
	}
	// The page chains with the one it named, whichever the sign-in went
	// through: one left over from a try before must not take its place.
	if slices.ContainsFunc(p.Sources, func(src managedproxy.Source) bool {
		return in.RelaySource != "" && src.ID == in.RelaySource && src.IsRelaySubscription()
	}) {
		relayID = in.RelaySource
	}
	if relayID != "" {
		s.ferryRememberRelay(relayID)
	}
	// The subscription link is a credential: like every saved source it stays
	// in the backend (proxy status shows only its host). The exits are
	// imported here as a source of their own, through the applied route.
	input := proxyInput{Name: ferrySourceName, URL: reply.SubURL, Interval: ferryRefreshHours}
	if err := checkProxyInput("import", input); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if _, err := proxyCorePath(); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	s.mu.Lock()
	pauseVersion := s.safety.pauseVersion
	s.mu.Unlock()
	// Signed in already: a job that started meanwhile (a monitor round's
	// update) is waited for a little, so the session does not stay without
	// its exits (audit 12-12 L2).
	job, err := s.submitJobWithInitiator(requestInitiator(r), "proxy", func() error { return ferryImport(s, input, &pauseVersion) })
	for wait := time.Now().Add(ferryImportWait); errors.Is(err, errJobBusy) && time.Now().Before(wait) && r.Context().Err() == nil; {
		time.Sleep(250 * time.Millisecond)
		job, err = s.submitJobWithInitiator(requestInitiator(r), "proxy", func() error { return ferryImport(s, input, &pauseVersion) })
	}
	switch {
	case errors.Is(err, errJobsClosed):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	case errors.Is(err, errJobBusy):
		http.Error(w, err.Error(), http.StatusConflict)
		return
	case err != nil:
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"job": job, "user": reply.User, "source": ferrySourceName, "exits": reply.Exits})
}

// ferryRememberTyped keeps the address and user name of a sign-in before it
// is tried (LastServer, LastUser): what a sane form would send, nothing else.
func (s *Server) ferryRememberTyped(server, username string) {
	server, username = strings.TrimSpace(server), strings.TrimSpace(username)
	if _, err := ferryEndpoint(server, "cage/v1/login"); err != nil || username == "" || utf8.RuneCountInString(username) > 40 {
		return
	}
	if _, err := s.ferryUpdateState(func(state *ferryState) bool {
		if state.LastServer == server && state.LastUser == username {
			return false
		}
		state.LastServer, state.LastUser = server, username
		return true
	}); err != nil {
		diagnostics.Log("warn", "ferry", "Ferry 状态未能保存："+err.Error())
	}
}

const ferryRelaySourceName = managedproxy.RelaySourceName

var errFerryRelayIsFerry = errors.New("前置订阅不能用 Ferry 的订阅链接")

// The sign-in's X-Cage-Recovery codes: the page matches these, not the
// message, which it shows translated.
const (
	ferryRelayIsFerryRecovery = "ferry-relay-is-ferry"
	ferryUnreachableRecovery  = "ferry-unreachable"
	ferryAddressRecovery      = "ferry-address"
)

// ferryRelayIsFerry: the relay subscription relayID (ferryRelaySourceID) is
// served from the host and port Ferry sends its own subscription from.
func ferryRelayIsFerry(p managedproxy.Store, subURL, relayID string) bool {
	sub, err := url.Parse(subURL)
	if err != nil || sub.Host == "" || relayID == "" {
		return false
	}
	for _, src := range p.Sources {
		if src.ID != relayID {
			continue
		}
		if relay, err := url.Parse(src.URL); err == nil && strings.EqualFold(relay.Host, sub.Host) {
			return true
		}
	}
	return false
}

// ferryActiveMember is the node an auto 前置 of the running core uses now.
func (s *Server) ferryActiveMember(group string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return readRelayGroupActive(ctx, s.profile, group)
}

// ferryRememberRelay records the relay subscription of this sign-in by ID.
func (s *Server) ferryRememberRelay(id string) {
	if _, err := s.ferryUpdateState(func(state *ferryState) bool {
		if state.RelaySource == id {
			return false
		}
		state.RelaySource = id
		return true
	}); err != nil {
		diagnostics.Log("warn", "ferry", "Ferry 状态未能保存："+err.Error())
	}
}

// ferryRelaySourceID is the relay subscription the route reaches Ferry
// through (its 前置, or the lone node), else the last one imported; "" when
// there is none. A relay subscription is one named 前置订阅, or the one
// recorded at the last sign-in (renamed since).
func ferryRelaySourceID(p managedproxy.Store, recorded string, active func(group string) string) string {
	relay := func(src managedproxy.Source) bool {
		return src.IsRelaySubscription() || recorded != "" && src.ID == recorded && src.URL != ""
	}
	node, ok, err := p.RelayNode(active)
	if err != nil || !ok {
		node = p.Selected
	}
	for _, src := range p.Sources {
		if relay(src) && sourceHasNode(src, node) {
			return src.ID
		}
	}
	for i := len(p.Sources) - 1; i >= 0; i-- {
		if relay(p.Sources[i]) {
			return p.Sources[i].ID
		}
	}
	return ""
}

// ferryImportWait is how long a sign-in waits for a job that started after
// it was checked. Tests replace it.
var ferryImportWait = 15 * time.Second

// The source the exits are imported as, and how often it is refreshed
// (Ferry answers with Profile-Update-Interval: 12).
const (
	ferrySourceName   = "Ferry"
	ferryRefreshHours = 12
)

// ferrySignIn signs in and remembers the address, the user and their exits.
func (s *Server) ferrySignIn(ctx context.Context, server, username, password string) (ferryLoginReply, error) {
	login, err := ferryEndpoint(server, "cage/v1/login")
	if err != nil {
		return ferryLoginReply{}, err
	}
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return ferryLoginReply{}, &ferryError{http.StatusBadRequest, "请填写 Ferry 用户名和密码"}
	}
	client, err := ferryClientFor(s)
	if err != nil {
		return ferryLoginReply{}, &ferryUnreachable{status: http.StatusConflict, message: err.Error(), cause: err}
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	// Whether this computer held its place on the account: unknown when
	// ferry.json cannot be read now, and then taken as held, so an older
	// Ferry (no seat_reused) is never told to free it (review 12-12 #1).
	state, readErr := readFerryState(s.profile)
	held := readErr != nil || ferryHeldSeat(state, server, username)
	device := s.ferryDevice()
	if device == "" {
		// No ID of its own to sign in with: never one shared with others.
		return ferryLoginReply{}, &ferryError{http.StatusInternalServerError, "Ferry 登录未能保存：ferry.json 无法写入"}
	}
	// The session is that Ferry's credential: never sent to another one.
	session := state.Session
	if ferryServerKey(state.Server) != ferryServerKey(server) {
		session = ""
	}
	reply, err := ferryPostLogin(ctx, client, login, username, password, session, device, ferryDeviceName())
	if unreachable := (*ferryUnreachable)(nil); errors.As(err, &unreachable) && unreachable.cause != nil {
		// Name the 前置 the sign-in went through.
		err = ferryReachFailure(unreachable.cause, unreachable.timedOut, s.ferryHopName())
	}
	if reply.SeatReused != nil {
		held = *reply.SeatReused
	}
	if err != nil && reply.Session != "" {
		if held && (state.Server == "" || ferryServerKey(state.Server) == ferryServerKey(server)) {
			// Ferry gave this computer's own place a new session: the old one
			// is gone. Signing it out would end the place its exits run on
			// (audit 12-12 M1), so the new session is kept and nothing is
			// imported; the card shows why.
			s.ferryKeepSession(state.Session, reply)
		} else {
			// A place this sign-in took for an answer Cage cannot use goes
			// back (best effort; signing in again gets the same place anyway).
			ferryGiveBack(ctx, client, server, reply.Session)
		}
	}
	if err != nil {
		return ferryLoginReply{}, err
	}
	if _, err := s.ferryUpdateState(func(state *ferryState) bool {
		state.Server, state.User, state.Exits = strings.TrimSpace(server), username, reply.Exits
		// A Ferry without sessions answers none: this computer is then not
		// signed in, as before.
		state.Session, state.SessionEnded, state.AccountOff, state.ExitsRev = reply.Session, false, "", ""
		state.MaxDevices, state.Events = max(reply.MaxDevices, 0), reply.State
		state.Telemetry, state.Plugins = reply.Telemetry.clean(), reply.Plugins.clean()
		// Signed in again after being signed out: the exits are this
		// computer's again and the Ferry source, if still there, is updated
		// in place instead of removed.
		state.Revoked, state.RevokedOwn, state.Cleanup, state.Fallback, state.SubscriptionOff = 0, false, false, "", false
		return true
	}); err != nil {
		// The session cannot be kept: the sign-in did not happen here. A
		// place it newly took goes back; this computer's own stays.
		diagnostics.Log("warn", "ferry", "Ferry 状态未能保存："+err.Error())
		if !held && reply.Session != "" {
			ferryGiveBack(ctx, client, server, reply.Session)
		}
		return ferryLoginReply{}, &ferryError{http.StatusInternalServerError, "Ferry 登录未能保存：ferry.json 无法写入"}
	}
	s.ferryRevokedAt.Store(0) // A page opened from now on has nothing to say.
	// The network is not held any more, and still closed: the import of the
	// exits ends with the check that opens it.
	s.syncFerryUse()
	s.ferryEventsSync()
	s.companyPluginsSync()
	return reply, nil
}

// ferryHeldSeat says this computer already had its place on the account it
// signs in to: Ferry then gives that place a new session rather than a new
// place. Signed in before (or its session ended, the place stays), or its
// exits are imported and it was not signed out of a limited account since.
// Only for a Ferry that does not say so itself (seat_reused).
func ferryHeldSeat(state ferryState, server, username string) bool {
	if ferryServerKey(state.Server) != ferryServerKey(server) || !strings.EqualFold(strings.TrimSpace(state.User), strings.TrimSpace(username)) {
		return false
	}
	return state.Session != "" || state.SessionEnded || state.Source != "" && state.Revoked == 0 && !state.Cleanup
}

// ferryGiveBack signs out a session Cage cannot keep, with an empty body:
// Ferry keeps a place it just gave back, and frees a new one.
func ferryGiveBack(ctx context.Context, client *http.Client, server, session string) {
	if logout, err := ferryEndpoint(server, "cage/v1/logout"); err == nil {
		_, _, _ = ferryRequest(ctx, client, logout, session, []byte("{}"))
	}
}

// ferryServerKey is a Ferry address as the same server: the host in lower
// case, the port, the path without a trailing slash. A different spelling of
// the same address must not read as another account's place.
func ferryServerKey(server string) string {
	u, err := url.Parse(strings.TrimSpace(server))
	if err != nil || u.Host == "" {
		return strings.ToLower(strings.TrimRight(strings.TrimSpace(server), "/"))
	}
	port := u.Port()
	if port == "" || port == "443" && strings.EqualFold(u.Scheme, "https") {
		port = ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Hostname()) + ":" + port + strings.TrimRight(u.Path, "/")
}

// ferryKeepSession keeps the session Ferry gave a sign-in it could not
// finish, in place of the one it replaced. Ferry ends the old one at this
// very sign-in, and its long poll may hear that first (401 session_ended):
// the new session is kept then too, or the place would be left with no
// session here to sign it out.
func (s *Server) ferryKeepSession(old string, reply ferryLoginReply) {
	if _, err := s.ferryUpdateState(func(state *ferryState) bool {
		ended := old != "" && state.Session == "" && state.SessionEnded
		if state.Session != old && !ended {
			return false
		}
		state.Session, state.SessionEnded, state.Events = reply.Session, false, reply.State
		if reply.MaxDevices > 0 {
			state.MaxDevices = reply.MaxDevices
		}
		return true
	}); err != nil {
		diagnostics.Log("warn", "ferry", "Ferry 状态未能保存："+err.Error())
	}
	s.ferryEventsSync()
}

// ferryPostLogin signs in with this computer's ID, its name for the Ferry
// console and its previous session (empty on a first sign-in): Ferry replaces
// that session with a new one, so signing in again does not count the
// computer twice.
func ferryPostLogin(ctx context.Context, client *http.Client, endpoint, username, password, session, device, deviceName string) (ferryLoginReply, error) {
	body, _ := json.Marshal(map[string]string{"username": username, "password": password, "session": session, "device": device, "device_name": deviceName,
		"version": version.CurrentBuild().Version})
	status, raw, err := ferryPost(ctx, client, endpoint, body)
	if errors.Is(err, errFerryRedirect) {
		return ferryLoginReply{}, &ferryWrongAddress{"无法登录 Ferry：这个地址会跳转到别的网址"}
	}
	if err != nil {
		return ferryLoginReply{}, err
	}
	if status == http.StatusConflict {
		var answer struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &answer) == nil && answer.Error == "device_limit" {
			full, err := ferryParseDeviceLimit(raw)
			if err != nil {
				return ferryLoginReply{}, err
			}
			return ferryLoginReply{}, full
		}
	}
	if status != http.StatusOK {
		if err := ferryNotFerry(status, raw); err != nil {
			return ferryLoginReply{}, err
		}
		return ferryLoginReply{}, ferryStatusError(status, raw)
	}
	var reply ferryLoginReply
	if err := json.Unmarshal(raw, &reply); err != nil {
		return ferryLoginReply{}, ferryNotFerry(status, raw)
	}
	if err := reply.check(); err != nil {
		// Ferry signed the computer in all the same (a place of a limited
		// account): the session goes back with the error, to be signed out
		// or kept (ferrySignIn).
		return ferryLoginReply{Session: reply.Session, MaxDevices: reply.MaxDevices, State: reply.State, SeatReused: reply.SeatReused}, err
	}
	return reply, nil
}

func (r ferryLoginReply) check() error {
	if !subscriptionURL(r.SubURL) {
		return errors.New("Ferry 返回的订阅链接无效")
	}
	if len(r.Exits) == 0 {
		return &ferryError{http.StatusConflict, "Ferry 账号没有可用出口"}
	}
	if len(r.Exits) > ferryMaxExits {
		return errors.New("Ferry 返回的出口过多")
	}
	for _, exit := range r.Exits {
		if strings.TrimSpace(exit.Name) == "" || len(exit.Name) > 240 || !utf8.ValidString(exit.Name) || exit.Region != "" && !ferryRegionCode.MatchString(exit.Region) {
			return errors.New("Ferry 返回的出口无效")
		}
	}
	return nil
}

// ferryStatusError turns Ferry's {"error":code} into words.
func ferryStatusError(status int, raw []byte) error {
	var answer struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(raw, &answer)
	switch {
	case status == http.StatusUnauthorized || answer.Error == "bad_login":
		return &ferryError{http.StatusUnprocessableEntity, "Ferry 用户名或密码错误"}
	case answer.Error == "disabled":
		return &ferryError{http.StatusForbidden, "Ferry 账号已停用"}
	case answer.Error == "expired":
		return &ferryError{http.StatusForbidden, "Ferry 账号已过期"}
	case answer.Error == "upgrade_required":
		return &ferryError{http.StatusForbidden, "这个 Ferry 账号需要新版 Cage"}
	case answer.Error == "unknown_device":
		return &ferryError{http.StatusNotFound, "这台电脑已不在 Ferry 的登录列表中"}
	case status == http.StatusTooManyRequests:
		return &ferryError{http.StatusTooManyRequests, "Ferry 登录尝试过多，请稍后再试"}
	}
	return fmt.Errorf("Ferry 返回 HTTP %d", status)
}

func ferryPost(ctx context.Context, client *http.Client, endpoint string, body []byte) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return 0, nil, ferryReachFailure(err, ctx.Err() != nil, "")
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, ferryMaxReply+1))
	if err != nil || len(raw) > ferryMaxReply {
		return 0, nil, errors.New("Ferry 的回答中断或过大")
	}
	return res.StatusCode, raw, nil
}

func sourceHasNode(src managedproxy.Source, id string) bool {
	for _, n := range src.Nodes {
		if n.ID == id {
			return true
		}
	}
	return false
}

// ferrySourceIndex is where the Ferry source is in p, or -1.
func ferrySourceIndex(p managedproxy.Store, state ferryState) int {
	if state.Source == "" {
		return -1
	}
	for i, src := range p.Sources {
		if src.ID == state.Source {
			return i
		}
	}
	return -1
}

// Everything Cage says to Ferry — the sign-in and the exits' subscription —
// goes through the relay hop alone: the applied route without
// its exit, the way the first run reached Ferry. An exit that stopped working
// (Ferry withdrew it, or the user's own exit) then cannot cut Cage off from
// Ferry and the replacement it offers. A route of one node is used as it is.
func (s *Server) ferryHopClient() (*http.Client, error) {
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		return nil, err
	}
	p, err := managedproxy.Applied(s.profile, cfg.ProxyURL, cfg.ProxyRevision)
	if err != nil {
		return nil, err
	}
	active := func(group string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return readRelayGroupActive(ctx, s.profile, group)
	}
	if via := s.ferryViaNode(p); via != "" {
		cfg.ProxyURL, err = p.HopEndpoint(via)
	} else {
		cfg.ProxyURL, err = ferryHopEndpoint(p, cfg.ProxyURL, active)
	}
	if err != nil {
		return nil, err
	}
	key := cfg.ProxyURL + "|" + strconv.FormatBool(cfg.TLSClientHelloSplit)
	transport, err := s.ferryHop.transportFor(key, func() (ferryDial, error) {
		e, err := cage.NewEgress(cfg)
		if err != nil {
			return nil, err
		}
		return e.DialContext, nil
	})
	if err != nil {
		return nil, err
	}
	// A client of its own each time (callers set its timeout and redirects);
	// the transport, and so its connections, are shared.
	return &http.Client{Transport: transport, Timeout: 30 * time.Second, CheckRedirect: managedproxy.SubscriptionRedirect}, nil
}

type ferryDial = func(ctx context.Context, network, addr string) (net.Conn, error)

// ferryHopIdle is how long a connection to Ferry may wait for the next
// request: the long poll comes again at once, so its connection lives on.
// Well below Ferry's own idle close (120 s): a POST (the heartbeat, a
// sign-in) sent on a connection Ferry is closing just then fails, and Go
// does not send a POST again.
const ferryHopIdle = 60 * time.Second

// ferryHopCache is the one transport Ferry requests use for the relay hop
// in use. A transport per request left every connection open, held by its
// goroutines with no idle timeout, through the relay and on Ferry: one more
// each long poll, all day (audit 12-12 H2). A new hop closes the old
// transport's idle connections; any still busy close after ferryHopIdle.
type ferryHopCache struct {
	mu        sync.Mutex
	key       string
	transport *http.Transport
}

func (c *ferryHopCache) transportFor(key string, dial func() (ferryDial, error)) (*http.Transport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.transport != nil && c.key == key {
		return c.transport, nil
	}
	d, err := dial()
	if err != nil {
		return nil, err
	}
	if c.transport != nil {
		c.transport.CloseIdleConnections()
	}
	c.key = key
	c.transport = &http.Transport{
		Proxy:               nil,
		DialContext:         d,
		TLSHandshakeTimeout: 20 * time.Second,
		IdleConnTimeout:     ferryHopIdle,
		MaxIdleConnsPerHost: 2,
	}
	return c.transport, nil
}

// ferryHopName is the name of the 前置 Ferry requests go through, for
// failure text; "" when the route has none, or it cannot be read.
func (s *Server) ferryHopName() string {
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		return ""
	}
	p, err := managedproxy.Applied(s.profile, cfg.ProxyURL, cfg.ProxyRevision)
	if err != nil {
		return ""
	}
	id, ok := s.ferryViaNode(p), true
	if id == "" {
		id, ok, err = p.RelayNode(s.ferryActiveMember)
	}
	if err != nil || !ok {
		return ""
	}
	if n, found := p.Find(id); found {
		return n.Name
	}
	return ""
}

// ferryHopEndpoint is the core endpoint of the route without its exit
// (managedproxy.RelayEndpoint), or the route's own for one node.
func ferryHopEndpoint(p managedproxy.Store, route string, active func(group string) string) (string, error) {
	endpoint, ok, err := p.RelayEndpoint(active)
	if err != nil || !ok {
		return route, err
	}
	return endpoint, nil
}

// ferryOwnEndpoints are the "host:port"s Cage itself talks to for Ferry: the
// panel it signed in to (the long poll, the heartbeat) and the Ferry
// source's subscription.
func ferryOwnEndpoints(profile string) map[string]bool {
	state := loadFerryState(profile)
	own := map[string]bool{}
	add := func(raw string) {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" {
			return
		}
		port := u.Port()
		if port == "" {
			port = "443"
		}
		own[strings.ToLower(u.Hostname())+":"+port] = true
	}
	if state.Server == "" && state.Source == "" {
		return own
	}
	add(state.Server)
	if p, err := managedproxy.Load(profile); err == nil {
		if i := ferrySourceIndex(p, state); i >= 0 {
			add(p.Sources[i].URL)
		}
	}
	return own
}

// ferrySourceClient is the client for the Ferry source: its import and
// updates at a sign-in (viaFerry) and its later updates. host_download
// (the 「通过主机网络更新」 tool) still uses this computer's network.
// Without a relay hop to go through (no route applied, its 前置 blocked)
// the download fails with why, rather than going out over this computer's
// network, which Ferry is not reached over from China and which would show
// Ferry's address to it (audit 12-12 L4).
func (s *Server) ferrySourceClient(action string, p managedproxy.Store, index int, in proxyInput) (*http.Client, bool, error) {
	if in.HostDownload {
		return nil, false, nil
	}
	known := action == "refresh" && index >= 0 && ferrySourceIndex(p, loadFerryState(s.profile)) == index
	if !in.viaFerry && !known {
		return nil, false, nil
	}
	client, err := s.ferryHopClient()
	if errors.Is(err, managedproxy.ErrLocalProxyNode) {
		// A 前置 on a local proxy port (the user's own proxy app) has no
		// node credential of its own: the download goes the ordinary way,
		// which reaches that proxy, as before.
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return client, true, nil
}

// ferryServedAgain: the Ferry source downloaded, so Ferry serves this
// computer's link again; a 「需要重新登录 Ferry」 from an earlier cage_only
// answer no longer holds (audit 12-12 L3).
func (s *Server) ferryServedAgain() {
	if _, err := s.ferryUpdateState(func(state *ferryState) bool {
		if !state.SubscriptionOff {
			return false
		}
		state.SubscriptionOff = false
		return true
	}); err != nil {
		diagnostics.Log("warn", "ferry", "Ferry 状态未能保存："+err.Error())
	}
}

// The Ferry exit in use is probed through its whole route every few minutes.
// After two failed probes in a row the Ferry source is updated at once
// (through the relay, see ferrySourceClient), so an exit Ferry withdrew — the
// user moved to another department, the node disabled — is replaced within
// minutes instead of at the next 12-hour update. Tests replace these.
var (
	ferryWatchEvery = 5 * time.Minute
	ferryWatchRetry = 30 * time.Second
	// While an expired account's exit still works, the subscription is
	// updated at most this often: Ferry may keep sending the old expiry.
	ferryExpiredUpdateEvery = time.Hour
	ferryProbe              = func(ctx context.Context, profile, nodeID string) error {
		_, _, err := measureProxyDelay(ctx, profile, nodeID)
		return err
	}
	ferryCoreReady = func(ctx context.Context, s *Server, p managedproxy.Store) bool {
		cfg, err := loadConfig(s.configPath)
		if err != nil {
			return false
		}
		if _, err := managedproxy.Applied(s.profile, cfg.ProxyURL, cfg.ProxyRevision); err != nil {
			return false
		}
		return managedproxy.Running(ctx, s.profile, p)
	}
	// ferryUpdateNow updates the Ferry source in a job. urgent: the exit in
	// use already failed, so the update goes in at once. Otherwise it keeps
	// the scheduled update's rules (an update must not cut
	// off what runs): it applies at once only when the exit in use or a fixed
	// hop changed, else it waits until the core is idle. Ferry's exits_rev
	// changes with any node of the department, most of them not this
	// computer's exit.
	ferryUpdateNow = func(s *Server, sourceID string, urgent bool) bool {
		_, err := s.submitJob("proxy-update", func() error {
			return s.changeProxy("refresh", proxyInput{ID: sourceID, scheduled: !urgent}, nil)
		})
		return err == nil
	}
)

type ferryWatchState struct {
	mu       sync.Mutex
	next     time.Time
	failures int
	running  bool
	// The last update for an expired account whose exit worked.
	expiredUpdate time.Time
}

// ferryWatchExit starts a probe when one is due. The network monitor calls
// it every round; the probe runs on its own so the round is not held up.
func (s *Server) ferryWatchExit() {
	// The long poll runs while there is a session (from the start, too), and
	// a cleanup a job held up, or one pending since Cage last ran, goes now.
	s.ferryEventsSync()
	s.syncFerryUse()
	s.ferryCleanupIfDue()
	w := &s.ferryWatch
	w.mu.Lock()
	if w.running || time.Now().Before(w.next) {
		w.mu.Unlock()
		return
	}
	w.running = true
	w.mu.Unlock()
	go func() {
		wait := s.ferryWatchOnce()
		w.mu.Lock()
		w.running, w.next = false, time.Now().Add(wait)
		w.mu.Unlock()
	}()
}

// ferryWatchOnce probes the Ferry exit once and says when to probe again.
// After it, a report to Ferry goes out when one is due (ferryReportIfDue).
func (s *Server) ferryWatchOnce() time.Duration {
	defer s.ferryReportIfDue()
	w := &s.ferryWatch
	failed := func(n int) {
		w.mu.Lock()
		w.failures = n
		w.mu.Unlock()
	}
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		return ferryWatchEvery
	}
	state := loadFerryState(s.profile)
	index := ferrySourceIndex(p, state)
	// Signed out of a limited account, or on shared exits Ferry stopped
	// serving: updating the subscription cannot bring them back.
	if index < 0 || !sourceHasNode(p.Sources[index], p.Selected) || state.Cleanup || state.SubscriptionOff {
		failed(0)
		s.ferryNoteExit("", false)
		return ferryWatchEvery
	}
	exitName := ""
	if n, ok := p.Find(p.Selected); ok {
		exitName = n.Name
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if !ferryCoreReady(ctx, s, p) {
		// Look again soon: the core may be about to start.
		failed(0)
		return ferryWatchRetry
	}
	expired := usageExpired(p.Sources[index].Usage, time.Now())
	probeErr := ferryProbe(ctx, s.profile, p.Selected)
	s.ferryNoteExit(exitName, probeErr == nil)
	if probeErr == nil {
		failed(0)
		s.ferryExitWorks()
		// Working again after the account expired: renewed. Update the
		// subscription so its expiry, which the card shows, is current.
		// A disabled user whose node has not cut them off yet keeps the old
		// expiry, so this is not repeated every round.
		w.mu.Lock()
		due := time.Since(w.expiredUpdate) >= ferryExpiredUpdateEvery
		w.mu.Unlock()
		// At once: the card says 已到期或停用 until the usage is saved.
		if expired && due && !s.busy() && ferryUpdateNow(s, p.Sources[index].ID, true) {
			w.mu.Lock()
			w.expiredUpdate = time.Now()
			w.mu.Unlock()
		}
		return ferryWatchEvery
	}
	if expired {
		// Ferry still serves the subscription of an expired or disabled user
		// but its nodes refuse them: updating would change nothing.
		failed(0)
		return ferryWatchEvery
	}
	w.mu.Lock()
	w.failures++
	failures := w.failures
	w.mu.Unlock()
	if failures < 2 || s.busy() || !ferryUpdateNow(s, p.Sources[index].ID, true) {
		return ferryWatchRetry
	}
	failed(0)
	diagnostics.Log("warn", "ferry", "Ferry 出口连不上，已提前更新 Ferry 订阅")
	return ferryWatchEvery
}

// usageExpired says the subscription's user has expired: its
// Subscription-Userinfo expire is past. Ferry gives a disabled user expire=1.
func usageExpired(usage string, now time.Time) bool {
	for _, field := range strings.Split(usage, ";") {
		key, value, ok := strings.Cut(strings.TrimSpace(field), "=")
		if ok && key == "expire" {
			n, err := strconv.ParseInt(value, 10, 64)
			return err == nil && n > 0 && n <= now.Unix()
		}
	}
	return false
}
