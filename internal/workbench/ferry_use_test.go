package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// ferryUser is a running environment signed in to Ferry: its route is the
// node relay → qa, an exit of the Ferry source, and its network is open. own is
// another node of the user's. checks counts the full checks after an apply.
type ferryUser struct {
	*Server
	gate             *cage.EgressGate
	relay, exit, own string
	checks           *int
}

func signedInServer(t *testing.T, subscription string, max int) ferryUser {
	t.Helper()
	s, gate, _, id := quietFerryServer(t, subscription)
	check := safetyCheckAfterApply
	recheck := safetyCheckAfterUpdate
	t.Cleanup(func() { safetyCheckAfterApply, safetyCheckAfterUpdate = check, recheck })
	checks := 0
	count := func(s *Server) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.networkHeldLocked() {
			t.Error("a check ran while the network is held")
		}
		checks++
		return nil
	}
	safetyCheckAfterApply, safetyCheckAfterUpdate = count, count
	p, _ := managedproxy.Load(s.profile)
	for _, src := range [][2]string{{"relay", ferryRelaySourceName}, {"own", "我的节点"}} {
		if err := p.Import(src[1], "https://"+src[0]+".example/link", []byte(`proxies: [{name: `+src[0]+`, type: socks5, server: 192.0.2.50, port: 5}]`), src[0], 0, ""); err != nil {
			t.Fatal(err)
		}
	}
	user := ferryUser{Server: s, gate: gate, relay: ferryNodeID(t, p, "relay", "relay"), exit: p.Selected, own: ferryNodeID(t, p, "own", "own"), checks: &checks}
	p.Chain = []string{user.relay, user.exit}
	if err := p.Save(s.profile); err != nil {
		t.Fatal(err)
	}
	state := ferryState{Server: "https://ferry.example.com", User: "张三", Session: "session-1", Source: id, RelaySource: "relay", MaxDevices: max, Exits: ferryTestExits}
	if err := saveFerryState(s.profile, state); err != nil {
		t.Fatal(err)
	}
	s.syncFerryUse()
	return user
}

const sameExit = `proxies: [{name: qa, type: socks5, server: 192.0.2.1, port: 1}]`

func (u ferryUser) store(t *testing.T) managedproxy.Store {
	t.Helper()
	p, err := managedproxy.Load(u.profile)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (u ferryUser) status(t *testing.T) map[string]any {
	t.Helper()
	w := request(u.Server, "GET", "/api/status", u.origin, "", true)
	var view map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	return view
}

func (u ferryUser) wait(t *testing.T) Job {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if job := u.jobs.snapshot(); !job.Running {
			u.op.Lock()
			u.op.Unlock()
			return u.jobs.snapshot()
		}
	}
	t.Fatal("the job did not finish")
	return Job{}
}

// Signed out, here or from elsewhere, with a limit of computers or without:
// the route stays at Ferry's exit and the network closes, for a reason of its
// own: no outage, no recheck, no pause of the user's.
func TestFerrySignOutHoldsTheNetworkAtTheExit(t *testing.T) {
	for name, test := range map[string]struct {
		max  int
		own  bool
		hold string
	}{
		"here":                     {2, true, networkHoldSignedOut},
		"elsewhere":                {2, false, networkHoldRevoked},
		"here, without a limit":    {0, true, networkHoldSignedOut},
		"elsewhere, without limit": {0, false, networkHoldRevoked},
	} {
		t.Run(name, func(t *testing.T) {
			u := signedInServer(t, sameExit, test.max)
			before, cfgBefore := u.store(t), mustConfig(t, u.Server).Fingerprint()
			if u.gate.Status().Mode != cage.GateOpen {
				t.Fatal("the network is not open to begin with")
			}
			if test.own {
				u.ferryRevokedAs("session-1", false, true)
			} else {
				u.ferryTakeReport("session-1", http.StatusUnauthorized, ferryReport{Error: "revoked"}, true)
			}
			if job := u.wait(t); job.ID != "" {
				t.Fatalf("a job ran: %+v", job)
			}
			after := u.store(t)
			if routeKey(after) != routeKey(before) || len(after.Sources) != len(before.Sources) || mustConfig(t, u.Server).Fingerprint() != cfgBefore {
				t.Fatalf("the route moved: %s", routeKey(after))
			}
			gate := u.gate.Status()
			view := u.status(t)
			if gate.Mode != cage.GateClosed || view["network_open"] != false || view["network_hold"] != test.hold || view["network_paused"] != false ||
				view["network_interruption"] != nil || view["network_error"] != "" || view["ferry_managed"] != true || view["ferry_signed_out_at"] == nil {
				t.Fatalf("gate %s; hold %v paused %v outage %v error %v managed %v", gate.Mode, view["network_hold"], view["network_paused"], view["network_interruption"], view["network_error"], view["ferry_managed"])
			}
			card := ferryStatusOf(t, u.Server)
			if card["held"] != true || card["managed"] != true || card["revoked_own"] != test.own || card["signed_in"] != false {
				t.Fatalf("%v", card)
			}
			// Another round of the monitor changes nothing.
			u.ferryWatchExit()
			u.monitorSafety()
			u.recoverNetwork()
			if job := u.wait(t); job.ID != "" || u.recovery.RunID != "" {
				t.Fatalf("%+v %+v", job, u.recovery)
			}
		})
	}
}

func mustConfig(t *testing.T, s *Server) cage.Config {
	t.Helper()
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// The hold is kept on disk: Cage opened again, and a gate found open then, are
// held too.
func TestFerryHoldOutlivesCage(t *testing.T) {
	u := signedInServer(t, sameExit, 2)
	state := loadFerryState(u.profile)
	state.Session, state.Cleanup, state.Revoked, state.RevokedOwn = "", true, 1767139200, true
	if err := saveFerryState(u.profile, state); err != nil {
		t.Fatal(err)
	}
	if u.ferryHeld() {
		t.Fatal("known before it was read")
	}
	u.syncFerryUse()
	if !u.ferryHeld() || u.gate.Status().Mode != cage.GateClosed {
		t.Fatal("not held after a restart")
	}
}

// Nothing the user, an agent or Cage does while signed out opens the network or
// takes the environment off the exit; what a stop, a start or a check would do
// to a pause does not touch the hold.
func TestFerryHoldRefusesEveryOtherWayOut(t *testing.T) {
	u := signedInServer(t, sameExit, 2)
	u.ferryRevokedAs("session-1", false, true)
	before := routeKey(u.store(t))
	if w := request(u.Server, "POST", "/api/safety/check", u.origin, "{}", true); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "已退出 Ferry") {
		t.Fatal(w.Code, w.Body.String())
	}
	if err := u.runSafetyCheck(); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"select": `{"node_id":"` + u.relay + `"}`,
		"route":  `{"node_ids":["` + u.relay + `","` + u.own + `"]}`,
	} {
		w := request(u.Server, "POST", "/api/proxy/"+name, u.origin, body, true)
		if w.Code != 200 {
			t.Fatal(name, w.Code, w.Body.String())
		}
		if job := u.wait(t); job.Failure == nil || !strings.Contains(job.Error, "出口由公司指定") || !slices.Contains(job.Failure.Tools, usererror.ToolFerryRelay) {
			t.Fatalf("%s: %+v", name, job)
		}
	}
	id := loadFerryState(u.profile).Source
	for name, body := range map[string]string{
		"delete": `{"id":"` + id + `"}`,
		"edit":   `{"id":"` + id + `","name":"Ferry","url":"https://mine.example/sub","interval_hours":12}`,
	} {
		request(u.Server, "POST", "/api/proxy/"+name, u.origin, body, true)
		if job := u.wait(t); !strings.Contains(job.Error, "出口由公司指定") {
			t.Fatalf("%s: %+v", name, job)
		}
	}
	if routeKey(u.store(t)) != before {
		t.Fatal("the route moved")
	}
	// Another 前置 before the same exit is fine, and opens nothing.
	request(u.Server, "POST", "/api/proxy/route", u.origin, `{"node_ids":["`+u.own+`","`+u.exit+`"]}`, true)
	if job := u.wait(t); job.Error != "" {
		t.Fatal(job.Error)
	}
	if u.store(t).Chain[0] != u.own || *u.checks != 0 || u.gate.Status().Mode != cage.GateClosed || !u.ferryHeld() {
		t.Fatal("another 前置 ended the hold", *u.checks)
	}
	// A start ends a pause of the user's, never this.
	if _, err := u.submitJob("start", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	u.wait(t)
	if err := u.checkNetworkIfWanted(); err != nil || !u.ferryHeld() {
		t.Fatal("a start ended the hold", err)
	}
	// The core that stopped comes back, for the sign-in to go through.
	u.mu.Lock()
	wanted := !u.coreRestart.stopped && !u.networkPaused
	u.mu.Unlock()
	if !wanted || !u.proxyCoreWanted() {
		t.Fatal("the core is not started again while held")
	}
}

// The next sign-in goes on from the same exit: the source is updated in place,
// the hold ends and the check opens the network. A pause the user made by hand
// stays, and so does the route, whatever became of it.
func TestFerrySignInAgainOpensTheNetworkAtTheSameExit(t *testing.T) {
	for name, paused := range map[string]bool{"": false, "paused by hand": true} {
		t.Run(name, func(t *testing.T) {
			f := newLimitFerry(t)
			u := signedInServer(t, sameExit, 2)
			state := loadFerryState(u.profile)
			state.Server = f.URL
			_ = saveFerryState(u.profile, state)
			if paused {
				pauseProxyNetwork(t, u.Server)
			}
			u.ferryRevokedAs("session-1", false, true)
			before := routeKey(u.store(t))
			t.Cleanup(func() { _ = saveFerryState(u.profile, ferryState{}); u.ferryEventsSync() })
			w := request(u.Server, "POST", "/api/ferry/login", u.origin, `{"server":"`+f.URL+`","username":"张三","password":"correct horse","relay_source":"relay","relay_node":"`+u.own+`"}`, true)
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			if job := u.wait(t); job.Error != "" {
				t.Fatal(job.Error)
			}
			if routeKey(u.store(t)) != before || u.ferryHeld() || loadFerryState(u.profile).RevokedOwn {
				t.Fatal("not at the same exit, or still held")
			}
			if want := map[bool]int{false: 1, true: 0}[paused]; *u.checks != want {
				t.Fatalf("%d checks, want %d", *u.checks, want)
			}
			if view := u.status(t); view["network_paused"] != paused || view["network_hold"] != nil {
				t.Fatalf("%v %v", view["network_paused"], view["network_hold"])
			}
			// Ferry was reached through the node the page measured.
			if u.ferryViaNode(u.store(t)) != u.own {
				t.Fatal("the sign-in went through the route's 前置")
			}
		})
	}
}

// Requests to Ferry go through the node the page measured, the route as it is,
// until a chain with a 前置 of its own is applied.
func TestFerryIsReachedThroughTheMeasuredNode(t *testing.T) {
	u := signedInServer(t, sameExit, 2)
	for _, bad := range []string{"nothing", u.exit} {
		if err := u.ferryReachThrough(bad); err == nil {
			t.Fatalf("%s taken as a 前置", bad)
		}
	}
	hop := func() string {
		if _, err := u.ferryHopClient(); err != nil {
			t.Fatal(err)
		}
		key, _, _ := strings.Cut(u.ferryHop.key, "|")
		return key
	}
	p := u.store(t)
	relay, _ := p.NodeEndpoint(u.relay)
	own, _ := p.NodeEndpoint(u.own)
	if hop() != relay {
		t.Fatal("not through the route's 前置")
	}
	if err := u.ferryReachThrough(u.own); err != nil {
		t.Fatal(err)
	}
	if hop() != own || routeKey(u.store(t)) != routeKey(p) {
		t.Fatal("not through the measured node, or the route moved")
	}
	if err := u.changeProxy("route", proxyInput{NodeIDs: []string{u.relay, u.exit}}, nil); err != nil {
		t.Fatal(err)
	}
	if hop() != relay {
		t.Fatal("the new chain's 前置 is not used")
	}
}

// What a computer on Ferry may go out by.
func TestFerryKeepsTheExit(t *testing.T) {
	u := signedInServer(t, sameExit, 2)
	at := u.store(t)
	with := func(chain ...string) managedproxy.Store {
		p := at
		p.Selected, p.Chain = chain[len(chain)-1], nil
		if len(chain) > 1 {
			p.Chain = chain
		}
		return p
	}
	signedIn := loadFerryState(u.profile)
	noExits := at
	noExits.Sources = slices.Clone(at.Sources)
	noExits.Sources[ferrySourceIndex(at, signedIn)].Nodes = nil
	none := func(p managedproxy.Store) managedproxy.Store {
		q := noExits
		q.Selected, q.Chain = p.Selected, p.Chain
		return q
	}
	out := signedIn
	out.Session, out.Cleanup, out.Revoked = "", true, 1
	for name, test := range map[string]struct {
		state    ferryState
		from, to managedproxy.Store
		left     string
		refused  bool
	}{
		"another 前置":                              {state: signedIn, from: at, to: with(u.own, u.exit)},
		"the exit alone":                          {state: signedIn, from: at, to: with(u.exit)},
		"a node of the user's":                    {state: signedIn, from: at, to: with(u.own), refused: true},
		"the 前置 alone":                            {state: signedIn, from: at, to: with(u.relay), refused: true},
		"a chain to a node of the user's":         {state: signedIn, from: at, to: with(u.relay, u.own), refused: true},
		"signed out":                              {state: out, from: at, to: with(u.relay), refused: true},
		"back to the route before the try":        {state: signedIn, from: at, to: with(u.own), left: u.own},
		"back to it by its own hops":              {state: signedIn, from: at, to: with(u.relay, u.own), left: u.own},
		"back to another":                         {state: signedIn, from: at, to: with(u.relay), left: u.own, refused: true},
		"signed out, back to the one before":      {state: out, from: at, to: with(u.own), left: u.own, refused: true},
		"the session ended":                       {state: ferryState{SessionEnded: true, Source: signedIn.Source}, from: at, to: with(u.own), refused: true},
		"on a node of one's own":                  {state: signedIn, from: with(u.own), to: with(u.relay), refused: true},
		"on a node of one's own, applied again":   {state: signedIn, from: with(u.own), to: with(u.own)},
		"on a node of one's own, to Ferry's exit": {state: signedIn, from: with(u.own), to: with(u.relay, u.exit)},
		"no exit yet, a 前置 for the sign-in":       {state: signedIn, from: none(with(u.own)), to: none(with(u.relay))},
		"no exit yet, a node of the user's":       {state: signedIn, from: none(with(u.relay)), to: none(with(u.own)), refused: true},
		"without Ferry":                           {state: ferryState{}, from: at, to: with(u.own)},
		"signed out before 0.3.7, moved":          {state: ferryState{Revoked: 1, Fallback: "relay"}, from: with(u.relay), to: with(u.own)},
		"on shared exits, not signed in":          {state: ferryState{Source: signedIn.Source}, from: at, to: with(u.own)},
	} {
		t.Run(name, func(t *testing.T) {
			if err := saveFerryState(u.profile, test.state); err != nil {
				t.Fatal(err)
			}
			u.mu.Lock()
			u.ferryLeft = test.left
			u.mu.Unlock()
			if err := u.ferryKeepsExit(test.to, test.from); (err != nil) != test.refused {
				t.Fatal(err)
			}
		})
	}
}

// A first try of Ferry's exits that does not work goes back to the route it
// began from; once an exit answered there is no way back.
func TestFerryTryGoesBackToTheRouteBefore(t *testing.T) {
	u := signedInServer(t, sameExit, 2)
	signedIn := loadFerryState(u.profile)
	if err := saveFerryState(u.profile, ferryState{}); err != nil {
		t.Fatal(err)
	}
	route := func(ids ...string) error { return u.changeProxy("route", proxyInput{NodeIDs: ids}, nil) }
	if err := route(u.relay, u.own); err != nil {
		t.Fatal(err)
	}
	if err := saveFerryState(u.profile, signedIn); err != nil {
		t.Fatal(err)
	}
	for _, step := range [][]string{{u.relay, u.exit}, {u.own, u.exit}, {u.relay, u.own}, {u.relay, u.exit}} {
		if err := route(step...); err != nil {
			t.Fatal(step, err)
		}
	}
	u.ferryExitWorks()
	if err := route(u.relay, u.own); err == nil {
		t.Fatal("left an exit that works")
	}
}

// 不再使用 Ferry: the source and the sign-in go, nothing takes the exit's place,
// and the network stays closed until the user applies a node of their own.
func TestFerryLeave(t *testing.T) {
	for name, signedOut := range map[string]bool{"signed out": true, "signed in, Ferry out of reach": false} {
		t.Run(name, func(t *testing.T) {
			f := newLimitFerry(t)
			f.logout = -1
			u := signedInServer(t, sameExit, 2)
			if _, err := u.ferryUpdateState(func(st *ferryState) bool {
				st.Server, st.LastUser, st.DeviceSeed = f.URL, "张三", "seed"
				st.Telemetry, st.Plugins = &ferryTelemetryPolicy{}, &ferryPluginPolicy{Off: []string{companyExportOff}}
				return true
			}); err != nil {
				t.Fatal(err)
			}
			account := strings.Repeat("a", 24)
			if err := u.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{{ID: account, Source: "managed", ProxyNodeID: u.exit, Enabled: true}}}); err != nil {
				t.Fatal(err)
			}
			if signedOut {
				u.ferryRevokedAs("session-1", false, true)
			}
			if w := request(u.Server, "POST", "/api/ferry/leave", u.origin, "{}", true); w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			if job := u.wait(t); job.Error != "" {
				t.Fatal(job.Error)
			}
			p, state := u.store(t), loadFerryState(u.profile)
			if p.Selected != "" || p.Chain != nil || len(p.Sources) != 2 || u.gate.Status().Mode != cage.GateClosed || *u.checks != 0 {
				t.Fatalf("route %s, %d sources, gate %s", routeKey(p), len(p.Sources), u.gate.Status().Mode)
			}
			if state.Session != "" || state.Source != "" || state.Cleanup || state.Revoked != 0 || state.User != "" || state.LastUser != "张三" || state.DeviceSeed != "seed" || state.Plugins == nil {
				t.Fatalf("%+v", state)
			}
			if card := ferryStatusOf(t, u.Server); card["managed"] != false || card["held"] != false {
				t.Fatalf("%v", card)
			}
			if err := u.validateAccountNode(u.exit, ""); !errors.Is(err, errFerryExitStopped) {
				t.Fatal(err)
			}
			request(u.Server, "POST", "/api/proxy/select", u.origin, `{"node_id":"`+u.own+`"}`, true)
			if job := u.wait(t); job.Error != "" || *u.checks != 1 || u.store(t).Selected != u.own {
				t.Fatalf("a node of the user's: %+v, %d checks", job, *u.checks)
			}
		})
	}
}

// Off Ferry's exits a sign-out leaves the route, and only the source goes.
func TestFerrySignOutOffItsExitsOnlyRemovesTheSource(t *testing.T) {
	u := signedInServer(t, sameExit, 2)
	signedIn := loadFerryState(u.profile)
	_ = saveFerryState(u.profile, ferryState{})
	if err := u.changeProxy("select", proxyInput{NodeID: u.own}, nil); err != nil {
		t.Fatal(err)
	}
	_ = saveFerryState(u.profile, signedIn)
	u.ferryRevokedAs("session-1", false, true)
	if job := u.wait(t); job.Error != "" || job.Kind != "proxy" {
		t.Fatalf("%+v", job)
	}
	p, state := u.store(t), loadFerryState(u.profile)
	if p.Selected != u.own || len(p.Sources) != 2 || state.Cleanup || state.Source != "" || u.ferryHeld() {
		t.Fatalf("%s, %d sources, %+v", routeKey(p), len(p.Sources), state)
	}
	// Signed in again before a cleanup ran: it does nothing.
	_ = saveFerryState(u.profile, ferryState{Source: "relay", Session: "session-2"})
	if err := u.ferryCleanUp(); err != nil || len(u.store(t).Sources) != 2 {
		t.Fatal("removed a source without a pending cleanup", err)
	}
}

// Another user of the same Ferry signs in: the source is updated in place, and
// an account that was on the first one's exit does not go on to the new one's
// of the same name. The first one signing in again brings it back.
func TestFerryAccountsWaitForTheirOwnUser(t *testing.T) {
	u := signedInServer(t, sameExit, 2)
	id := loadFerryState(u.profile).Source
	account := strings.Repeat("a", 24)
	if err := u.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{{ID: account, Source: "managed", ProxyNodeID: u.exit, Enabled: true}}}); err != nil {
		t.Fatal(err)
	}
	signIn := func(user string) {
		t.Helper()
		u.ferryRevokedAs(loadFerryState(u.profile).Session, false, true)
		if _, err := u.ferryUpdateState(func(st *ferryState) bool {
			st.User, st.Session, st.Cleanup, st.Revoked, st.RevokedOwn = user, "session-"+user, false, 0, false
			return true
		}); err != nil {
			t.Fatal(err)
		}
		if err := u.ferrySaveExits(proxyInput{Name: ferrySourceName, URL: "https://subscription.example/nodes"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	exitOf := func() string {
		list, err := u.loadClaudeAccounts()
		if err != nil {
			t.Fatal(err)
		}
		return list.Accounts[0].ProxyNodeID
	}
	signIn("李四")
	if ferrySourceIndex(u.store(t), ferryState{Source: id}) < 0 || u.store(t).Selected != u.exit {
		t.Fatal("the source was not updated in place")
	}
	if parked := exitOf(); parked == u.exit || !validClaudeID(parked) || !errors.Is(u.validateAccountNode(parked, ""), errFerryExitStopped) {
		t.Fatalf("the account is on %q", parked)
	}
	signIn("张三")
	if got := exitOf(); got != u.exit || len(loadFerryState(u.profile).StoppedExits) != 0 {
		t.Fatalf("the account is on %q, records %v", got, loadFerryState(u.profile).StoppedExits)
	}
}

// An account follows the environment or takes one of Ferry's exits; the one it
// has stays.
func TestFerryAccountExits(t *testing.T) {
	u := signedInServer(t, sameExit, 2)
	for exit, refused := range map[string]bool{"": false, u.exit: false, u.own: true, u.relay: true} {
		if err := u.ferryAccountExit(exit, ""); (err != nil) != refused {
			t.Errorf("%q: %v", exit, err)
		}
	}
	if err := u.ferryAccountExit(u.own, u.own); err != nil {
		t.Error("the exit it has was refused:", err)
	}
	_ = saveFerryState(u.profile, ferryState{})
	if err := u.ferryAccountExit(u.own, ""); err != nil {
		t.Error("without Ferry:", err)
	}
}

// The core stopped with the environment: signing out starts it on the route in
// use, the network closed.
func TestFerrySignOutStartsAStoppedCore(t *testing.T) {
	f := newLimitFerry(t)
	u := signedInServer(t, sameExit, 2)
	state := loadFerryState(u.profile)
	state.Server = f.URL
	_ = saveFerryState(u.profile, state)
	before := routeKey(u.store(t))
	running := false
	proxyCoreRunning = func(context.Context, string, managedproxy.Store) bool { return running }
	start := startProxyCore
	startProxyCore = func(ctx context.Context, profile string, p managedproxy.Store) error {
		running = true
		return start(ctx, profile, p)
	}
	if w := request(u.Server, "POST", "/api/ferry/logout", u.origin, "{}", true); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if !running || routeKey(u.store(t)) != before || *u.checks != 0 || !u.ferryHeld() {
		t.Fatalf("running %v, %d checks", running, *u.checks)
	}
}

// The organisation moves the exit: a rule for a country goes with it, one for a
// city or none is for the country then. In another one the card asks, and
// accepting binds the rule there.
func TestFerryMovedExitIsAccepted(t *testing.T) {
	for name, test := range map[string]struct {
		rule, followed cage.ExitPolicy
		located        string
	}{
		"country": {rule: cage.ExitPolicy{Mode: "dynamic", Scope: "country", CountryCode: "US"}, followed: cage.ExitPolicy{Mode: "dynamic", Scope: "country", CountryCode: "US"}},
		"city":    {rule: cage.ExitPolicy{Mode: "dynamic", Scope: "city", CountryCode: "US", Region: "Ohio", City: "Columbus"}, followed: cage.ExitPolicy{Mode: "dynamic", Scope: "country", CountryCode: "US"}},
		"any":     {rule: cage.ExitPolicy{Mode: "dynamic", Scope: "any"}, followed: cage.ExitPolicy{Mode: "dynamic", Scope: "country", CountryCode: "US"}, located: "US"},
		"static":  {rule: staticRule, followed: staticRule},
	} {
		t.Run(name, func(t *testing.T) {
			s, id, _ := movedExitServer(t, test.rule, anotherServer)
			if test.located != "" {
				s.location = &Location{CountryCode: test.located}
			}
			runFerryUpdate(t, s, id, true)
			if job := s.jobs.snapshot(); job.Error != "" {
				t.Fatal(job.Error)
			}
			if rule, _ := exitRule(t, s); rule != test.followed {
				t.Fatalf("followed by %+v", rule)
			}
			at := Location{IP: movedIP, CountryCode: "JP", Source: "IP.SB", CheckedAt: time.Now()}
			s.locations = map[string]Location{movedIP: at}
			s.exitPlacements.Remember(cage.ExitLocation{IP: boundIP, CountryCode: "US", Source: "IP.SB"})
			state, reason := s.checkExitPolicy(t.Context(), mustConfig(t, s), movedIP)
			if state != cage.CheckFailed {
				t.Fatal(state, reason)
			}
			s.noteMovedAddress(t.Context(), mustConfig(t, s), movedIP, reason)
			card, _ := ferryStatusOf(t, s)["exit_moved"].(map[string]any)
			if card["from"] != "US" || card["to"] != "JP" {
				t.Fatalf("the card asks for %v", card)
			}
			probe, check := probeEnvironmentLocation, s.attachGuest
			t.Cleanup(func() { probeEnvironmentLocation, s.attachGuest = probe, check })
			probeEnvironmentLocation = func(context.Context, cage.Config, exitpolicy.LookupOptions) (Location, error) { return at, nil }
			s.attachGuest = func() error { return errors.New("no guest") }
			// Not the country the person was shown.
			if err := s.ferryTakeExit("SG"); err == nil || !strings.Contains(err.Error(), "从 SG 换到了 JP") {
				t.Fatal(err)
			}
			if rule, _ := exitRule(t, s); rule != test.followed {
				t.Fatalf("bound to %+v all the same", rule)
			}
			if err := s.ferryTakeExit("JP"); err == nil || !strings.Contains(err.Error(), "no guest") {
				t.Fatal("no check followed:", err)
			}
			rule, waits := exitRule(t, s)
			observed := at.exitLocation()
			if passed, why := rule.Evaluate(movedIP, &observed); passed != cage.CheckPassed || waits || rule.Mode != test.rule.Mode {
				t.Fatalf("%+v: %s, waits %v", rule, why, waits)
			}
			if ferryStatusOf(t, s)["exit_moved"] != nil {
				t.Fatal("the card still asks")
			}
			// The rule is the node's: applying the chain again keeps it.
			p, _ := managedproxy.Load(s.profile)
			if err := s.changeProxy("route", proxyInput{NodeIDs: []string{p.Selected}}, nil); err != nil {
				t.Fatal(err)
			}
			if again, _ := exitRule(t, s); again != rule {
				t.Fatalf("applied again: %+v", again)
			}
		})
	}
}

// Advice that needs a choice of nodes says what can be done under Ferry.
func TestFerryAdvice(t *testing.T) {
	u := signedInServer(t, sameExit, 2)
	network, relay := usererror.ToolSettingsNetwork, usererror.ToolFerryRelay
	at := u.store(t)
	signedIn := loadFerryState(u.profile)
	out := signedIn
	out.Session, out.Cleanup, out.Revoked = "", true, 1
	noExits := signedIn
	noExits.Source = "gone"
	for name, test := range map[string]struct {
		state    ferryState
		own      bool // the route ends at a node of the user's
		next     string
		tools    []string
		route    bool
		want     string
		wantTool []string
	}{
		"another node":         {state: signedIn, next: "换一个节点", tools: []string{network, "reapply"}, want: "更换前置", wantTool: []string{relay, "reapply"}},
		"another node, setup":  {state: signedIn, next: "换一个节点后继续安装", tools: []string{network, "start"}, want: "更换前置后继续安装", wantTool: []string{relay, "start"}},
		"its own advice":       {state: signedIn, next: "继续安装，会重新下载", tools: []string{"start", network}, want: "继续安装，会重新下载", wantTool: []string{"start", relay}},
		"mainland China":       {state: signedIn, next: "换一个境外节点", tools: []string{network}, want: "联系公司的管理员", wantTool: []string{relay}},
		"the exit moved":       {state: signedIn, next: ferryMovedNext, tools: []string{network}, want: ferryMovedNext, wantTool: []string{network}},
		"the exit not located": {state: signedIn, next: "重新检测；仍失败时在「网络与代理」确认新出口", tools: []string{"recheck", network}, want: "重新检测；仍失败时在「网络与代理」确认新出口", wantTool: []string{"recheck", network}},
		"nothing of the proxy": {state: signedIn, next: "重启环境", tools: []string{"restart"}, want: "重启环境", wantTool: []string{"restart"}},
		"the network card":     {state: signedIn, next: "把出口网卡改回自动，或换一张网卡", tools: []string{"interface-auto", network}, want: "把出口网卡改回自动，或换一张网卡", wantTool: []string{"interface-auto", network}},
		"signed out, the card": {state: out, next: "把出口网卡改回自动，或换一张网卡", tools: []string{"interface-auto", network}, want: "把出口网卡改回自动，或换一张网卡", wantTool: []string{"interface-auto", network}},
		"an account's exit":    {state: signedIn, next: "在账号设置里重新选择出口", tools: []string{"account-exit", network}, want: "在账号设置里重新选择出口", wantTool: []string{"account-exit", network}},
		"on one's own node":    {state: signedIn, own: true, next: "换一个节点", tools: []string{network, "reapply"}, want: "恢复 Ferry 代理链", wantTool: []string{"ferry-restore", network}},
		"no exits yet":         {state: noExits, own: true, next: "换一个节点", tools: []string{network, "reapply"}, want: "登录 Ferry", wantTool: []string{usererror.ToolFerrySignIn}},
		"signed out":           {state: out, next: "换一个节点", tools: []string{network, "reapply"}, route: true, want: "登录 Ferry", wantTool: []string{usererror.ToolFerrySignIn, relay}},
		"without Ferry":        {state: ferryState{}, next: "换一个节点", tools: []string{network}, want: "换一个节点", wantTool: []string{network}},
	} {
		t.Run(name, func(t *testing.T) {
			_ = saveFerryState(u.profile, test.state)
			p := at
			if test.own {
				p.Selected, p.Chain = u.own, nil
			}
			if err := p.Save(u.profile); err != nil {
				t.Fatal(err)
			}
			f := usererror.Because("原因是测试", test.next, nil, test.tools...)
			f.Route = test.route
			u.ferryAdvice(f)
			if f.Next != test.want || !slices.Equal(f.Tools, test.wantTool) {
				t.Fatalf("%q %v", f.Next, f.Tools)
			}
		})
	}
}

// 更换前置 with nothing filled in: the subscription in use is downloaded anew as
// a source of its own. Ferry's own is none to be a 前置.
func TestFerryRelayDownloadedAgain(t *testing.T) {
	u := signedInServer(t, `proxies: [{name: fresh, type: socks5, server: 192.0.2.60, port: 6}]`, 2)
	before := u.store(t)
	ferry := loadFerryState(u.profile).Source
	for body, status := range map[string]int{
		`{"name":"x","like":"relay","url":"https://a.example/x"}`: 400,
		`{"name":"x","like":"relay","content":"x"}`:               400,
	} {
		if w := request(u.Server, "POST", "/api/proxy/import", u.origin, body, true); w.Code != status {
			t.Fatal(body, w.Code, w.Body.String())
		}
	}
	for _, id := range []string{ferry, "nothing"} {
		if w := request(u.Server, "POST", "/api/proxy/import", u.origin, `{"name":"x","like":"`+id+`"}`, true); w.Code >= 300 {
			t.Fatal(w.Code, w.Body.String())
		}
		if job := u.wait(t); !strings.Contains(job.Error, "订阅来源不存在") {
			t.Fatal(id, job.Error)
		}
	}
	if w := request(u.Server, "POST", "/api/proxy/import", u.origin, `{"name":"前置订阅","like":"relay","host_download":true,"keep_pause":true}`, true); w.Code >= 300 {
		t.Fatal(w.Code, w.Body.String())
	}
	if job := u.wait(t); job.Error != "" {
		t.Fatal(job.Error)
	}
	p := u.store(t)
	if len(p.Sources) != len(before.Sources)+1 || p.Selected != before.Selected || !slices.Equal(p.Chain, before.Chain) {
		t.Fatalf("%d sources, route %v", len(p.Sources), p.Chain)
	}
	added := p.Sources[len(p.Sources)-1]
	if added.URL != "https://relay.example/link" || added.ID == "relay" || len(added.Nodes) != 1 || added.Nodes[0].Name != "fresh" {
		t.Fatalf("%+v", added)
	}
}

// The user's subscription dropped the 前置 in use: on Ferry its update cannot
// take the route away, with the user's consent neither.
func TestFerryKeepsTheRouteAnUpdateDrops(t *testing.T) {
	u := signedInServer(t, `proxies: [{name: fresh, type: socks5, server: 192.0.2.60, port: 6}]`, 2)
	before := u.store(t)
	u.jobs.decorate = u.ferryFailureTools
	refresh := func(body string) Job {
		t.Helper()
		if w := request(u.Server, "POST", "/api/proxy/refresh", u.origin, body, true); w.Code >= 300 {
			t.Fatal(w.Code, w.Body.String())
		}
		return u.wait(t)
	}
	job := refresh(`{"id":"relay"}`)
	if job.Error == "" || job.Failure == nil || !slices.Contains(job.Failure.Tools, usererror.ToolFerryRelay) {
		t.Fatalf("%+v", job)
	}
	if job = refresh(`{"id":"relay","confirm_refresh":"` + job.ID + `"}`); job.Error == "" {
		t.Fatal("the route went with the update")
	}
	if p := u.store(t); p.Selected != before.Selected || !slices.Equal(p.Chain, before.Chain) {
		t.Fatal(p.Selected, p.Chain)
	}
}

// One exit over two protocols leaves from one address: the page may go from one
// to the other by itself, and to no other exit, on the same server neither. Only
// Ferry's are told apart, and the server is not named.
func TestFerryExitSites(t *testing.T) {
	u := signedInServer(t, sameExit, 2)
	p := u.store(t)
	for i := range p.Sources {
		if p.Sources[i].ID == loadFerryState(u.profile).Source {
			for id, at := range map[string][2]string{"same": {"qa · SS", "192.0.2.1"}, "moved": {"qa · SS", "192.0.2.9"}, "neighbour": {"qb", "192.0.2.1"}} {
				node := p.Sources[i].Nodes[0]
				node.ID, node.Name, node.Config = id, at[0], map[string]any{"name": at[0], "type": "socks5", "server": at[1], "port": 9}
				p.Sources[i].Nodes = append(p.Sources[i].Nodes, node)
			}
		}
	}
	if err := p.Save(u.profile); err != nil {
		t.Fatal(err)
	}
	w := request(u.Server, "GET", "/api/proxy", u.origin, "", true)
	var view struct {
		Sources []struct {
			Ferry bool
			Nodes []struct{ ID, Site string }
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	sites := map[string]string{}
	for _, src := range view.Sources {
		for _, node := range src.Nodes {
			if !src.Ferry && node.Site != "" {
				t.Fatal("the site of a node of the user's")
			}
			sites[node.ID] = node.Site
		}
	}
	if sites[u.exit] == "" || sites[u.exit] != sites["same"] || sites[u.exit] == sites["moved"] || sites[u.exit] == sites["neighbour"] {
		t.Fatalf("%v", sites)
	}
}

func TestHopSource(t *testing.T) {
	u := signedInServer(t, sameExit, 2)
	p := u.store(t)
	for name, test := range map[string]struct {
		chain []string
		hops  []managedproxy.RouteHop
		want  string
	}{
		"a node":             {chain: []string{u.relay, u.exit}, want: "relay"},
		"the last of two":    {chain: []string{u.relay, u.own, u.exit}, want: "own"},
		"the exit alone":     {want: ""},
		"a source by itself": {hops: []managedproxy.RouteHop{{Relay: &managedproxy.RelayGroup{SourceID: "own"}}, {NodeID: u.exit}}, want: "own"},
		"chosen nodes":       {hops: []managedproxy.RouteHop{{Relay: &managedproxy.RelayGroup{NodeIDs: []string{u.own, u.relay}}}, {NodeID: u.exit}}, want: "own"},
	} {
		p.Chain, p.RouteHops = test.chain, test.hops
		if got := hopSource(p); got != test.want {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
}

// siblings are one exit of Ferry's over two protocols, at the server host.
func siblings(host string) string {
	return `{name: qa, type: socks5, server: ` + host + `, port: 1}, {name: "qa · SS", type: socks5, server: ` + host + `, port: 2}`
}

// A search that goes on to the exit's other protocol by itself takes its rule
// along: the exit the company moved is still the person's to accept.
func TestFerryExitKeepsItsRuleOverTwoProtocols(t *testing.T) {
	us := cage.ExitPolicy{Mode: "dynamic", Scope: "country", CountryCode: "US"}
	for name, rule := range map[string]cage.ExitPolicy{"country": us, "static": staticRule} {
		t.Run(name, func(t *testing.T) {
			s, id, _ := movedExitServer(t, rule, siblings("192.0.2.7")+", "+spareNode)
			runFerryUpdate(t, s, id, true)
			if job := s.jobs.snapshot(); job.Error != "" {
				t.Fatal(job.Error)
			}
			p, _ := managedproxy.Load(s.profile)
			first, other, spare := p.Selected, ferryNodeID(t, p, id, "qa · SS"), ferryNodeID(t, p, id, "spare")
			for _, node := range []string{other, first, other} {
				if err := s.changeProxy("route", proxyInput{NodeIDs: []string{node}}, nil); err != nil {
					t.Fatal(err)
				}
				if now, waits := exitRule(t, s); now != rule || waits != (name == "static") {
					t.Fatalf("%+v, waits %v", now, waits)
				}
			}
			// Bound there, it is bound for both.
			at := Location{IP: movedIP, CountryCode: "US", Source: "IP.SB", CheckedAt: time.Now()}
			s.exitPlacements.Remember(cage.ExitLocation{IP: boundIP, CountryCode: "US", Source: "IP.SB"})
			if _, _, err := s.rebindReplacedExit(t.Context(), mustConfig(t, s), at); err != nil {
				t.Fatal(err)
			}
			bound, _ := exitRule(t, s)
			if err := s.changeProxy("route", proxyInput{NodeIDs: []string{first}}, nil); err != nil {
				t.Fatal(err)
			}
			if now, waits := exitRule(t, s); now != bound || waits {
				t.Fatalf("%+v, waits %v", now, waits)
			}
			// Another server is another exit.
			if err := s.changeProxy("route", proxyInput{NodeIDs: []string{spare}}, nil); err != nil {
				t.Fatal(err)
			}
			if now, _ := exitRule(t, s); !now.NeedsBinding() {
				t.Fatalf("%+v", now)
			}
		})
	}
}

// Which country a replaced exit is held to.
func TestFerryReplacedExitCountry(t *testing.T) {
	country := func(code string) cage.ExitPolicy {
		return cage.ExitPolicy{Mode: "dynamic", Scope: "country", CountryCode: code}
	}
	anywhere := cage.ExitPolicy{Mode: "dynamic", Scope: "any"}
	leftover := cage.ExitPolicy{Mode: "dynamic", Scope: "any", CountryCode: "US"}
	for name, test := range map[string]struct {
		rule          cage.ExitPolicy
		located, seen string
		own           bool // not on Ferry any more, on its shared exits
		want          cage.ExitPolicy
	}{
		"a rule's own":                       {rule: country("US"), located: "JP", want: country("US")},
		"no rule, a code left over":          {rule: leftover, located: "JP", want: country("JP")},
		"where it passed before a restart":   {rule: anywhere, seen: "JP", want: country("JP")},
		"where it passed, not where it went": {rule: anywhere, located: "SG", seen: "JP", want: country("JP")},
		"not known":                          {rule: anywhere, want: anywhere},
		"a user's own rule":                  {rule: anywhere, located: "JP", own: true, want: anywhere},
	} {
		t.Run(name, func(t *testing.T) {
			s, id, _ := movedExitServer(t, test.rule, anotherServer)
			if test.located != "" {
				s.location = &Location{CountryCode: test.located}
			}
			if test.seen != "" {
				s.noteFerryExit(mustConfig(t, s), cage.CheckPassed, Location{IP: boundIP, CountryCode: test.seen})
			}
			if test.own {
				notSignedIn(t, s)
			}
			runFerryUpdate(t, s, id, true)
			if job := s.jobs.snapshot(); job.Error != "" {
				t.Fatal(job.Error)
			}
			if rule, _ := exitRule(t, s); rule != test.want {
				t.Fatalf("%+v", rule)
			}
			if test.own {
				// Nor does a card ask that this user does not have.
				if s.noteFerryExit(mustConfig(t, s), cage.CheckFailed, Location{IP: movedIP, CountryCode: "DE"}) || s.ferryMoved.Load() != nil {
					t.Fatal("asked to accept the exit")
				}
			}
		})
	}
}

// The core stopped, the environment running: the update is only saved, and its
// next start holds the exit to its country all the same.
func TestFerrySavedUpdateKeepsTheCountry(t *testing.T) {
	s, id, _ := movedExitServer(t, cage.ExitPolicy{Mode: "dynamic", Scope: "any"}, anotherServer)
	s.location = &Location{CountryCode: "US"}
	s.coreRestart.stopped = true
	running := proxyCoreRunning
	t.Cleanup(func() { proxyCoreRunning = running })
	proxyCoreRunning = func(context.Context, string, managedproxy.Store) bool { return false }
	runFerryUpdate(t, s, id, false)
	want := cage.ExitPolicy{Mode: "dynamic", Scope: "country", CountryCode: "US"}
	if rule, _ := exitRule(t, s); rule != want {
		t.Fatalf("saved %+v", rule)
	}
	if err := s.changeProxy("restart", proxyInput{}, nil); err != nil {
		t.Fatal(err)
	}
	if rule, _ := exitRule(t, s); rule != want {
		t.Fatalf("started with %+v", rule)
	}
}

// A state's or a city's rule: within the country the exit may move.
func TestFerryExitMovesWithinItsCountry(t *testing.T) {
	s, _, _ := movedExitServer(t, cage.ExitPolicy{Mode: "dynamic", Scope: "region", CountryCode: "US", Region: "Ohio"}, anotherServer)
	at := func(country, region string) (cage.CheckState, string) {
		s.locations = map[string]Location{movedIP: {IP: movedIP, CountryCode: country, Region: region, Source: "IP.SB", CheckedAt: time.Now()}}
		return s.checkExitPolicy(t.Context(), mustConfig(t, s), movedIP)
	}
	if state, why := at("US", "Texas"); state != cage.CheckPassed || s.ferryMoved.Load() != nil {
		t.Fatal(state, why)
	}
	// 检测出口 and saving the settings go by the same verdict.
	if state, why := s.checkExitLocation(mustConfig(t, s).ExitPolicy, movedIP, s.locations[movedIP]); state != cage.CheckPassed {
		t.Fatal(state, why)
	}
	if state, why := at("JP", "Tokyo"); state != cage.CheckFailed || !strings.Contains(why, "从 US 换到了 JP") || s.ferryMoved.Load() == nil {
		t.Fatal(state, why)
	}
	// Cage opened again asks the same: nothing checks a closed network by itself.
	if kept := loadFerryState(s.profile).ExitMoved; kept == nil || *kept != *s.ferryMoved.Load() || kept.To != "JP" {
		t.Fatalf("not kept: %+v", kept)
	}
	// Mainland China is nobody's to accept.
	if state, _ := at("CN", "Shanghai"); state != cage.CheckFailed || s.ferryMoved.Load() != nil || loadFerryState(s.profile).ExitMoved != nil {
		t.Fatal("the card goes on asking")
	}
}

// 使用新出口 by the answer the card and the checks go by; and an exit that is
// back where it was needs no answer.
func TestFerryTakeExitGoesByTheCheck(t *testing.T) {
	us := cage.ExitPolicy{Mode: "dynamic", Scope: "country", CountryCode: "US"}
	take := func(t *testing.T, cached string) (*Server, error) {
		s, _, _ := movedExitServer(t, us, anotherServer)
		s.locations = map[string]Location{}
		if cached != "" {
			s.locations[movedIP] = Location{IP: movedIP, CountryCode: cached, Source: "IP.SB", CheckedAt: time.Now()}
		}
		s.ferryMoved.Store(&ferryExitMoved{Node: mustStore(t, s).Selected, From: "US", To: "CA"})
		probe, check := probeEnvironmentLocation, s.attachGuest
		t.Cleanup(func() { probeEnvironmentLocation, s.attachGuest = probe, check })
		probeEnvironmentLocation = func(context.Context, cage.Config, exitpolicy.LookupOptions) (Location, error) {
			return Location{IP: movedIP, CountryCode: "US", Source: "GeoJS", CheckedAt: time.Now()}, nil
		}
		s.attachGuest = func() error { return errors.New("no guest") }
		return s, s.ferryTakeExit("CA")
	}
	s, err := take(t, "CA")
	if rule, _ := exitRule(t, s); err == nil || !strings.Contains(err.Error(), "no guest") || rule.CountryCode != "CA" {
		t.Fatalf("%v, %+v", err, rule)
	}
	if state, why := s.checkExitPolicy(t.Context(), mustConfig(t, s), movedIP); state != cage.CheckPassed {
		t.Fatal("asked again:", why)
	}
	s, err = take(t, "")
	if rule, _ := exitRule(t, s); err == nil || !strings.Contains(err.Error(), "no guest") || rule != us || s.ferryMoved.Load() != nil {
		t.Fatalf("%v, %+v", err, rule)
	}
}

func mustStore(t *testing.T, s *Server) managedproxy.Store {
	t.Helper()
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Signed out while the node store could not be read: whoever reads it next
// closes the network.
func TestFerryHoldClosesWheneverItIsFound(t *testing.T) {
	u := signedInServer(t, sameExit, 2)
	if _, err := u.ferryUpdateState(func(st *ferryState) bool {
		st.Session, st.Cleanup, st.Revoked = "", true, 1
		return true
	}); err != nil {
		t.Fatal(err)
	}
	u.mu.Lock()
	u.ferryUse = ferryUse{on: true, held: true} // Known, and the closure failed.
	u.mu.Unlock()
	if u.gate.Status().Mode != cage.GateOpen {
		t.Fatal("not open")
	}
	u.syncFerryUse()
	if u.gate.Status().Mode != cage.GateClosed {
		t.Fatal("held, and open")
	}
}

// A 前置 applied with no route in use, for the sign-in to go through: it is no
// exit, whatever becomes of the sign-in. Nothing opens the network before a
// route is applied, and the environment starts no sooner than without one.
func TestFerryConnectOnly(t *testing.T) {
	u := signedInServer(t, sameExit, 2)
	post := func(path, body string) Job {
		t.Helper()
		if w := request(u.Server, "POST", path, u.origin, body, true); w.Code >= 300 {
			t.Fatal(path, w.Code, w.Body.String())
		}
		return u.wait(t)
	}
	connect := `{"node_id":"` + u.relay + `","connect_only":true,"keep_pause":true}`
	if job := post("/api/proxy/select", connect); !strings.Contains(job.Error, "已有应用中的节点") {
		t.Fatal("took the place of the route:", job.Error)
	}
	if job := post("/api/ferry/leave", `{}`); job.Error != "" {
		t.Fatal(job.Error)
	}
	*u.checks = 0
	view := func() (selected, connecting string) {
		var proxy struct{ Selected, Connecting string }
		w := request(u.Server, "GET", "/api/proxy", u.origin, "", true)
		if err := json.Unmarshal(w.Body.Bytes(), &proxy); err != nil {
			t.Fatal(err)
		}
		return proxy.Selected, proxy.Connecting
	}
	for range 2 { // Again, too, with another try.
		if job := post("/api/proxy/select", connect); job.Error != "" {
			t.Fatal(job.Error)
		}
	}
	if at, via := view(); at != "" || via != u.relay || *u.checks != 0 || u.gate.Status().Mode != cage.GateClosed {
		t.Fatalf("selected %q, connecting %q, %d checks, %s", at, via, *u.checks, u.gate.Status().Mode)
	}
	if w := request(u.Server, "POST", "/api/safety/check", u.origin, `{}`, true); w.Code != 409 || !strings.Contains(w.Body.String(), "还没有选择节点") {
		t.Fatal(w.Code, w.Body.String())
	}
	if f := u.ferryHeldFailure(""); f == nil || !errors.Is(f, managedproxy.ErrNoNodeSelected) {
		t.Fatal("the environment starts:", f)
	}
	// Another that cannot be applied leaves the first as it was.
	start := startProxyCore
	startProxyCore = func(context.Context, string, managedproxy.Store) error { return errors.New("no core") }
	failed := post("/api/proxy/select", `{"node_id":"`+u.own+`","connect_only":true}`)
	startProxyCore = start
	if at, via := view(); failed.Error == "" || at != "" || via != u.relay || !u.ferryHeld() {
		t.Fatalf("after a failure: %q, connecting %q, held %v", at, via, u.ferryHeld())
	}
	// Kept over a restart of Cage and of the core.
	u.mu.Lock()
	u.ferryUse = ferryUse{}
	u.mu.Unlock()
	if u.syncFerryUse(); !u.ferryHeld() {
		t.Fatal("an exit after a restart")
	}
	if job := post("/api/proxy/restart", `{}`); job.Error != "" || *u.checks != 0 {
		t.Fatal(job.Error, *u.checks)
	}
	// Chosen by the user it is an exit as any other.
	if job := post("/api/proxy/select", `{"node_id":"`+u.relay+`"}`); job.Error != "" {
		t.Fatal(job.Error)
	}
	if at, via := view(); at != u.relay || via != "" || *u.checks != 1 {
		t.Fatalf("selected %q, connecting %q, %d checks", at, via, *u.checks)
	}
}

// An exit of Ferry's put on that has not answered is nobody's exit yet.
func TestFerryUntriedExit(t *testing.T) {
	u := signedInServer(t, sameExit, 2)
	untried := func() bool { return ferryStatusOf(t, u.Server)["exit_untried"] == true }
	safetyCheckAfterApply = func(*Server) error { return errors.New("no answer") }
	apply := func(nodes ...string) {
		t.Helper()
		p := u.store(t)
		p.Selected, p.Chain = nodes[len(nodes)-1], nodes
		_ = u.applyProxy(p, mustConfig(t, u.Server), proxyApplyOptions{selectExit: true})
	}
	if apply(u.own, u.exit); untried() {
		t.Fatal("the exit in use, by another 前置")
	}
	p := u.store(t)
	p.Selected, p.Chain = u.own, nil
	if err := p.Save(u.profile); err != nil {
		t.Fatal(err)
	}
	apply(u.relay, u.exit)
	if apply(u.own, u.exit); !untried() {
		t.Fatal("tried by itself")
	}
	// Signing out answers nothing either.
	u.ferryRevokedAs("session-1", false, true)
	if !untried() {
		t.Fatal("an answer from a sign-out")
	}
	if u.ferryExitWorks(); untried() {
		t.Fatal("still untried after an answer")
	}
}

// routeKey is a route as text, to compare two.
func routeKey(p managedproxy.Store) string {
	raw, _ := json.Marshal([]any{p.Selected, p.Chain, p.RouteHops})
	return string(raw)
}

// awaitFerryCleanup waits for the job a sign-out leaves behind, which writes to
// the profile, before the test's folder goes.
func awaitFerryCleanup(t *testing.T, s *Server) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if !s.jobs.snapshot().Running && !loadFerryState(s.profile).Cleanup {
			s.op.Lock()
			s.op.Unlock()
			return
		}
	}
	t.Error("the cleanup did not finish")
}

// Signed in with only a 前置 connected: it is no exit, for whoever asks, and it
// goes with Ferry.
func TestFerryConnectedNodeNeverBecomesTheExit(t *testing.T) {
	for name, act := range map[string]func(u ferryUser) string{
		"left": func(u ferryUser) string {
			request(u.Server, "POST", "/api/ferry/leave", u.origin, "{}", true)
			return u.wait(t).Error
		},
		"selected": func(u ferryUser) string {
			request(u.Server, "POST", "/api/proxy/select", u.origin, `{"node_id":"`+u.relay+`"}`, true)
			return u.wait(t).Error
		},
		"selected after a try": func(u ferryUser) string {
			request(u.Server, "POST", "/api/proxy/route", u.origin, `{"node_ids":["`+u.relay+`","`+u.exit+`"]}`, true)
			u.wait(t)
			request(u.Server, "POST", "/api/proxy/select", u.origin, `{"node_id":"`+u.relay+`"}`, true)
			return u.wait(t).Error
		},
	} {
		t.Run(name, func(t *testing.T) {
			u := signedInServer(t, sameExit, 2)
			p := u.store(t)
			p.Selected, p.Chain, p.Connecting = u.relay, nil, u.relay
			if err := p.Save(u.profile); err != nil {
				t.Fatal(err)
			}
			u.syncFerryUse()
			failure := act(u)
			if at := u.store(t).Selected; at == u.relay && !u.ferryHeld() || name == "left" && (at != "" || failure != "") || name != "left" && failure == "" {
				t.Fatalf("at %q: %s", at, failure)
			}
		})
	}
}
