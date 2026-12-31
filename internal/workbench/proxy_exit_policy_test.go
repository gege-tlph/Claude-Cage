package workbench

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

func TestProxySelectionKeepsExitBindingsWithTheirNodes(t *testing.T) {
	s := testServer(t)
	p, _ := managedproxy.Load(s.profile)
	first := p.Selected
	if err := p.Import("other", "", []byte(`proxies: [{name: other, type: socks5, server: 192.0.2.1, port: 2}]`), "other", 0, ""); err != nil {
		t.Fatal(err)
	}
	second := p.Sources[1].Nodes[0].ID
	if err := p.Save(s.profile); err != nil {
		t.Fatal(err)
	}
	cfg, _ := loadConfig(s.configPath)
	// A legacy global anchor has no proven relationship to the selected node.
	cfg.ExitPolicy = cage.ExitPolicy{Mode: "static", Scope: "country", IP: "8.8.8.8"}
	if err := writePrivate(s.configPath, cfg); err != nil {
		t.Fatal(err)
	}
	validate, start := validateProxyCore, startProxyCore
	t.Cleanup(func() { validateProxyCore, startProxyCore = validate, start })
	validateProxyCore = func(context.Context, string, managedproxy.Store) error { return nil }
	fail := false
	startProxyCore = func(context.Context, string, managedproxy.Store) error {
		if fail {
			return errors.New("core startup failed")
		}
		return nil
	}
	selectNode := func(id string) cage.Config {
		t.Helper()
		if err := s.changeProxy("select", proxyInput{NodeID: id}, nil); err != nil {
			t.Fatal(err)
		}
		got, err := loadConfig(s.configPath)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	bind := func(ip string) {
		t.Helper()
		c, _ := loadConfig(s.configPath)
		c.ExitPolicy = c.ExitPolicy.BindMissing(cage.ExitLocation{IP: ip, CountryCode: "US"})
		if err := s.saveExitPolicyConfig(c); err != nil {
			t.Fatal(err)
		}
	}
	if got := selectNode(first); got.ExitPolicy.IP != "" || got.ExitPolicy.Mode != "static" {
		t.Fatalf("first explicit selection inherited legacy global IP: %+v", got.ExitPolicy)
	}
	bind("1.1.1.1")
	if got := selectNode(second); got.ExitPolicy.IP != "" || got.ExitPolicy.Mode != "static" {
		t.Fatalf("new exit inherited another node's IP: %+v", got.ExitPolicy)
	}
	bind("8.8.4.4")
	if got := selectNode(first); got.ExitPolicy.IP != "1.1.1.1" {
		t.Fatalf("return to first exit lost binding: %+v", got.ExitPolicy)
	}
	if err := s.changeProxy("route", proxyInput{NodeIDs: []string{second, first}}, nil); err != nil {
		t.Fatal(err)
	}
	cfg, _ = loadConfig(s.configPath)
	if cfg.ExitPolicy.IP != "1.1.1.1" {
		t.Fatal("transit change reset final exit binding")
	}
	if err := s.changeProxy("restart", proxyInput{}, nil); err != nil {
		t.Fatal(err)
	}
	cfg, _ = loadConfig(s.configPath)
	if cfg.ExitPolicy.IP != "1.1.1.1" {
		t.Fatal("core restart reset exit binding")
	}
	fail = true
	if err := s.changeProxy("select", proxyInput{NodeID: second}, nil); err == nil {
		t.Fatal("failed startup accepted")
	}
	cfg, _ = loadConfig(s.configPath)
	saved, _ := managedproxy.Load(s.profile)
	if saved.Selected != first || cfg.ExitPolicy.IP != "1.1.1.1" {
		t.Fatal("failed switch replaced working exit or binding")
	}
	fail = false
	if got := selectNode(second); got.ExitPolicy.IP != "8.8.4.4" {
		t.Fatalf("second binding was lost: %+v", got.ExitPolicy)
	}
	loc := cage.ExitLocation{IP: "9.9.9.9", CountryCode: "US"}
	cfg, _ = loadConfig(s.configPath)
	if state, _ := cfg.ExitPolicy.Evaluate(loc.IP, &loc); state != cage.CheckFailed {
		t.Fatal("same-node IP drift was accepted")
	}
	cfg.ExitPolicy.IP = "9.9.9.9"
	if err := s.apply(savedProfile{Config: cfg, Preferences: s.preferences}, false); err != nil {
		t.Fatal(err)
	}
	selectNode(first)
	if got := selectNode(second); got.ExitPolicy.IP != "9.9.9.9" {
		t.Fatal("settings edit did not follow the final exit node")
	}
}

const boundIP, movedIP = "8.8.8.8", "8.8.4.4"

var staticRule, unboundRule = cage.ExitPolicy{Mode: "static", Scope: "country", IP: boundIP}, cage.ExitPolicy{Mode: "static", Scope: "country"}

// movedExitServer has rule for the exit in use, the node qa of the Ferry
// source, and nodes as what the next update of the source brings.
func movedExitServer(t *testing.T, rule cage.ExitPolicy, nodes string) (*Server, string, *int) {
	t.Helper()
	s, _, starts, id := quietFerryServer(t, "proxies: ["+nodes+"]")
	check := safetyCheckAfterApply
	t.Cleanup(func() { safetyCheckAfterApply = check })
	safetyCheckAfterApply = func(*Server) error { return nil }
	p, _ := managedproxy.Load(s.profile)
	if err := p.Import("other", "", []byte(`proxies: [{name: relay, type: socks5, server: 192.0.2.50, port: 5}]`), "other", 0, ""); err != nil {
		t.Fatal(err)
	}
	p.ExitPolicies, p.Revision = map[string]cage.ExitPolicy{p.Selected: rule}, "rule"
	if err := p.Save(s.profile); err != nil {
		t.Fatal(err)
	}
	cfg, _ := loadConfig(s.configPath)
	cfg.ExitPolicy, cfg.ProxyRevision = rule, p.Revision
	if err := writePrivate(s.configPath, cfg); err != nil {
		t.Fatal(err)
	}
	client, err := s.gateClient()
	if err != nil {
		t.Fatal(err)
	}
	state, err := client.SyncProxyRevision(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s.publishGate(state)
	if _, err := s.ferryUpdateState(func(st *ferryState) bool { st.Session = "session-1"; return true }); err != nil {
		t.Fatal(err)
	}
	s.syncFerryUse()
	return s, id, starts
}

// notSignedIn: on Ferry's shared exits without its sign-in, any node is the
// user's to choose.
func notSignedIn(t *testing.T, s *Server) {
	t.Helper()
	if _, err := s.ferryUpdateState(func(st *ferryState) bool { st.Session = ""; return true }); err != nil {
		t.Fatal(err)
	}
	s.syncFerryUse()
}

// exitRule is the rule in use, and whether it waits for a replaced exit.
func exitRule(t *testing.T, s *Server) (cage.ExitPolicy, bool) {
	t.Helper()
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.ExitPolicy, s.exitAwaitsBinding(cfg)
}

const (
	anotherNode   = `{name: new, type: socks5, server: 192.0.2.7, port: 1}`
	anotherServer = `{name: qa, type: socks5, server: 192.0.2.7, port: 1}`
	anotherName   = `{name: qa-SS, type: socks5, server: 192.0.2.1, port: 1}`
	spareNode     = `{name: spare, type: socks5, server: 192.0.2.8, port: 1}`
)

// Ferry replaces the exit in use: another node, or another server under the
// same name. A static rule goes on naming the old address and waits to be
// bound. No other change of the source, and no other rule, begins that wait.
func TestFerryReplacingTheExitLeavesTheStaticRuleWaiting(t *testing.T) {
	country := cage.ExitPolicy{Mode: "dynamic", Scope: "country", CountryCode: "US"}
	for name, test := range map[string]struct {
		update            string
		rule              cage.ExitPolicy
		waits, legacy     bool
		stopped, notFerry bool
	}{
		"another node":               {update: anotherNode, rule: staticRule, waits: true},
		"another node, rule unowned": {update: anotherNode, rule: staticRule, waits: true, legacy: true},
		"another server":             {update: anotherServer, rule: staticRule, waits: true},
		"another port":               {update: `{name: qa, type: socks5, server: 192.0.2.1, port: 7}`, rule: staticRule, waits: true},
		"new credentials":            {update: `{name: qa, type: socks5, server: 192.0.2.1, port: 1, username: u, password: p}`, rule: staticRule},
		"a node beside it":           {update: `{name: qa, type: socks5, server: 192.0.2.1, port: 1}, ` + anotherNode, rule: staticRule},
		"another name":               {update: anotherName, rule: staticRule},
		// The renamed exit is not the first one listed.
		"another name, after others":  {update: anotherNode + ", " + spareNode + ", " + anotherName, rule: staticRule},
		"another name, stopped":       {update: anotherName, rule: staticRule, stopped: true},
		"a static rule never bound":   {update: anotherNode, rule: unboundRule},
		"a rule for a country":        {update: anotherNode, rule: country},
		"the core stopped":            {update: anotherNode, rule: staticRule, waits: true, stopped: true},
		"another server, stopped":     {update: anotherServer, rule: staticRule, waits: true, stopped: true},
		"not Ferry's, another server": {update: anotherServer, rule: staticRule, notFerry: true},
	} {
		t.Run(name, func(t *testing.T) {
			s, id, starts := movedExitServer(t, test.rule, test.update)
			if test.notFerry {
				if err := saveFerryState(s.profile, ferryState{Source: "another"}); err != nil {
					t.Fatal(err)
				}
			}
			if test.legacy {
				p, _ := managedproxy.Load(s.profile)
				p.ExitPolicies = nil
				if err := p.Save(s.profile); err != nil {
					t.Fatal(err)
				}
			}
			if test.stopped {
				s.mu.Lock()
				s.coreRestart.stopped = true
				s.mu.Unlock()
				proxyCoreRunning = func(context.Context, string, managedproxy.Store) bool { return false }
				proxyCarriesConnections = func(context.Context, string) bool { return false }
			}
			runFerryUpdate(t, s, id, !test.stopped)
			if job := s.jobs.snapshot(); job.Error != "" {
				t.Fatal(job.Error)
			}
			if test.stopped && *starts != 0 {
				t.Fatal("the core was started")
			}
			if rule, waits := exitRule(t, s); rule != test.rule || waits != test.waits {
				t.Fatalf("rule %+v, waits %v", rule, waits)
			}
			if test.rule != staticRule {
				return
			}
			if test.stopped {
				// Checked before the core starts again: no restart of the
				// environment is asked for.
				client, err := s.gateClient()
				if err != nil {
					t.Fatal(err)
				}
				if _, err := client.BeginCheck(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			// The route applied again by hand, as the retry buttons do.
			p, _ := managedproxy.Load(s.profile)
			if err := s.changeProxy("route", proxyInput{NodeIDs: []string{p.Selected}}, nil); err != nil {
				t.Fatal(err)
			}
			if rule, waits := exitRule(t, s); rule != staticRule || waits != test.waits {
				t.Fatalf("applied again: rule %+v, waits %v", rule, waits)
			}
		})
	}
}

// While the rule waits, nothing but another exit or another rule ends it.
func TestWaitingStaticRuleOutlivesApplyingTheRouteAgain(t *testing.T) {
	for _, node := range []string{anotherNode, anotherServer} {
		s, id, _ := movedExitServer(t, staticRule, node)
		notSignedIn(t, s)
		runFerryUpdate(t, s, id, true)
		p, _ := managedproxy.Load(s.profile)
		exit, relay := p.Selected, p.Sources[1].Nodes[0].ID
		expect := func(name string, want cage.ExitPolicy, wantWaits bool) {
			t.Helper()
			if rule, waits := exitRule(t, s); rule.Normalized() != want || waits != wantWaits {
				t.Fatalf("%s: rule %+v, waits %v", name, rule, waits)
			}
		}
		apply := func(action string, in proxyInput) {
			t.Helper()
			if err := s.changeProxy(action, in, nil); err != nil {
				t.Fatal(err)
			}
		}
		apply("restart", proxyInput{})
		expect("core restarted", staticRule, true)
		apply("select", proxyInput{NodeID: exit})
		expect("chosen again", staticRule, true)
		apply("route", proxyInput{NodeIDs: []string{relay, exit}})
		expect("another relay", staticRule, true)
		apply("select", proxyInput{NodeID: relay})
		expect("another exit", unboundRule, false)
		apply("route", proxyInput{NodeIDs: []string{relay, exit}})
		expect("back again", staticRule, true)

		// Renamed meanwhile, it still waits.
		p, _ = managedproxy.Load(s.profile)
		old, _ := p.Find(exit)
		now := old
		now.ID, now.Name = "renamed", "renamed"
		renamed := p
		followExitPolicy(&renamed, old, now, staticRule, true, "")
		renamed.Selected = now.ID
		if _, left := renamed.ReplacedExits[exit]; left || !renamed.AwaitsBinding(staticRule) {
			t.Fatalf("renamed: %+v", renamed.ReplacedExits)
		}

		// The same rule saved again leaves it alone; another one ends it.
		cfg, _ := loadConfig(s.configPath)
		if err := s.saveExitPolicyConfig(cfg); err != nil {
			t.Fatal(err)
		}
		expect("saved again", staticRule, true)
		// An account on the exit goes by the rule saved for it, if any: the
		// one that waits is the environment's.
		p, _ = managedproxy.Load(s.profile)
		if rule, saved := p.ExitPolicies[exit]; saved != (node == anotherServer) || saved && rule != staticRule {
			t.Fatalf("an account's rule: %+v %v", rule, saved)
		}
		cfg.ExitPolicy.IP = movedIP
		if err := s.saveExitPolicyConfig(cfg); err != nil {
			t.Fatal(err)
		}
		cfg.ExitPolicy = staticRule
		if err := writePrivate(s.configPath, cfg); err != nil {
			t.Fatal(err)
		}
		expect("bound by hand, the old address set later", staticRule, false)
	}
}

// An exit that went by another rule after it was replaced keeps that rule: the
// one that waited does not come back with it.
func TestRuleThatWaitedDoesNotReplaceALaterOne(t *testing.T) {
	country := cage.ExitPolicy{Mode: "dynamic", Scope: "country", CountryCode: "US"}
	for _, node := range []string{anotherNode, anotherServer} {
		s, id, _ := movedExitServer(t, staticRule, node+", "+spareNode)
		notSignedIn(t, s)
		runFerryUpdate(t, s, id, true)
		p, _ := managedproxy.Load(s.profile)
		exit, relay, spare := p.Selected, p.Sources[1].Nodes[0].ID, ferryNodeID(t, p, id, "spare")
		choose := func(node string) {
			t.Helper()
			if err := s.changeProxy("select", proxyInput{NodeID: node}, nil); err != nil {
				t.Fatal(err)
			}
		}
		save := func(rule cage.ExitPolicy) {
			t.Helper()
			cfg, _ := loadConfig(s.configPath)
			cfg.ExitPolicy = rule
			if err := s.saveExitPolicyConfig(cfg); err != nil {
				t.Fatal(err)
			}
		}
		// Another scope is still the rule that waits.
		wider := staticRule
		wider.Scope = "any"
		save(wider)
		choose(spare)
		save(country)
		choose(exit)
		if rule, waits := exitRule(t, s); rule != wider || !waits {
			t.Fatalf("the exit's own rule: %+v %v", rule, waits)
		}
		// Ferry drops the spare exit, and the route comes back by itself.
		choose(spare)
		fetchProxySource = func(context.Context, *http.Client, string) ([]byte, string, error) {
			return []byte("proxies: [" + node + "]"), "", nil
		}
		runFerryUpdate(t, s, id, true)
		if p, _ = managedproxy.Load(s.profile); p.Selected != exit {
			t.Fatalf("followed to %s", p.Selected)
		}
		if rule, waits := exitRule(t, s); rule != country || waits {
			t.Fatalf("followed: %+v %v", rule, waits)
		}
		choose(relay)
		choose(exit)
		if rule, waits := exitRule(t, s); rule != country || waits {
			t.Fatalf("back again: %+v %v", rule, waits)
		}
	}
}

// The new exit is bound only in the country the old address is in.
func TestStaticRuleIsBoundToAReplacedExitInTheSameCountryOnly(t *testing.T) {
	locate := locateReplacedExit
	t.Cleanup(func() { locateReplacedExit = locate })
	for name, test := range map[string]struct {
		now, asked string // where the new exit is, and what a provider says of the old
		passed     string // where the old one was when it last passed
		by         string // and the provider that said so
		ip         string
		bound      bool
		waits      bool
		reason     string
	}{
		"the same country":                   {now: "US", asked: "US", ip: movedIP, bound: true},
		"remembered":                         {now: "US", passed: "US", ip: movedIP, bound: true},
		"another country":                    {now: "JP", asked: "US", ip: movedIP, waits: true, reason: "公司的出口从 US 换到了 JP"},
		"another than remembered":            {now: "JP", passed: "US", by: "IP.SB", ip: movedIP, waits: true, reason: "公司的出口从 US 换到了 JP"},
		"remembered elsewhere, confirmed":    {now: "JP", passed: "US", asked: "US", ip: movedIP, waits: true, reason: "公司的出口从 US 换到了 JP"},
		"the providers disagree":             {now: "SG", passed: "US", asked: "SG", ip: movedIP, waits: true, reason: "回答不一致"},
		"the old one's country is not known": {now: "US", ip: movedIP, waits: true, reason: "查不到原来绑定的静态 IP"},
		"the same address":                   {now: "US", ip: boundIP},
		"the new one's country is not known": {now: "", asked: "US", ip: movedIP, waits: true},
		"mainland China":                     {now: "CN", asked: "CN", ip: movedIP, waits: true},
		"mainland China, the same address":   {now: "CN", asked: "CN", ip: boundIP, waits: true},
	} {
		t.Run(name, func(t *testing.T) {
			s, id, _ := movedExitServer(t, staticRule, anotherNode)
			runFerryUpdate(t, s, id, true)
			if test.passed != "" {
				s.exitPlacements.Remember(cage.ExitLocation{IP: boundIP, CountryCode: test.passed, Source: cmp.Or(test.by, "GeoJS")})
			}
			locateReplacedExit = func(_ context.Context, _ cage.Config, ip string, options exitpolicy.LookupOptions) (Location, error) {
				if ip != boundIP || options.First(ip) != "IP.SB" {
					t.Errorf("asked %q first for %s", options.First(ip), ip)
				}
				if test.asked == "" {
					return Location{}, errors.New("no provider answered")
				}
				return Location{IP: ip, CountryCode: test.asked, Source: "IP.SB"}, nil
			}
			client, err := s.gateClient()
			if err != nil {
				t.Fatal(err)
			}
			before, _ := loadConfig(s.configPath)
			loc := Location{IP: test.ip, CountryCode: test.now, Source: "IP.SB"}
			cfg, changed, err := s.rebindReplacedExit(t.Context(), before, loc)
			if changed != test.bound || (err != nil) != (test.reason != "") || err != nil && !strings.Contains(err.Error(), test.reason) {
				t.Fatalf("changed %v: %v", changed, err)
			}
			if _, refused := errors.AsType[exitRefused](err); refused != strings.Contains(test.reason, "换到了") {
				t.Fatalf("final: %v", refused)
			}
			if f, ok := usererror.AsFailure(err); err != nil && (!ok || !slices.Contains(f.Tools, usererror.ToolSettingsNetwork)) {
				t.Fatalf("no way out offered: %v", err)
			}
			// Nor without the card to accept it on.
			p, _ := managedproxy.Load(s.profile)
			if moved := s.ferryMovedExit(p); (moved != nil) != (err != nil) || moved != nil && moved.To != test.now {
				t.Fatalf("the card asks for %+v", moved)
			}
			want := staticRule
			if test.bound {
				want.IP = movedIP
			}
			rule, waits := exitRule(t, s)
			if rule != want || waits != test.waits || cfg.ExitPolicy != want {
				t.Fatalf("rule %+v, waits %v", rule, waits)
			}
			observed := loc.exitLocation()
			if state, _ := rule.Evaluate(test.ip, &observed); (state == cage.CheckPassed) != (test.bound || !test.waits) {
				t.Fatalf("the exit is %s", state)
			}
			// The running environment takes the rule in force.
			if _, err := client.SyncProxyRevision(t.Context()); err != nil {
				t.Fatal(err)
			}
			// Once bound, an address that changes by itself is not followed.
			if test.bound {
				if _, changed, err := s.rebindReplacedExit(t.Context(), cfg, Location{IP: "9.9.9.9", CountryCode: "US", Source: "IP.SB"}); changed || err != nil {
					t.Fatalf("followed again: %v %v", changed, err)
				}
			}
		})
	}
}

// Two exits can wait at once: Ferry replaced the one in use, the user went to
// another of its exits, and Ferry replaced that one too.
func TestEachReplacedExitWaitsByItself(t *testing.T) {
	s, id, _ := movedExitServer(t, staticRule, anotherNode+", "+spareNode)
	runFerryUpdate(t, s, id, true)
	p, _ := managedproxy.Load(s.profile)
	first, spare := p.Selected, ferryNodeID(t, p, id, "spare")
	if err := s.changeProxy("select", proxyInput{NodeID: spare}, nil); err != nil {
		t.Fatal(err)
	}
	cfg, _ := loadConfig(s.configPath)
	cfg.ExitPolicy.IP = "9.9.9.9"
	if err := s.saveExitPolicyConfig(cfg); err != nil {
		t.Fatal(err)
	}
	fetchProxySource = func(context.Context, *http.Client, string) ([]byte, string, error) {
		return []byte("proxies: [" + anotherNode + ", " + strings.Replace(spareNode, "192.0.2.8", "192.0.2.9", 1) + "]"), "", nil
	}
	runFerryUpdate(t, s, id, true)
	cfg, _ = loadConfig(s.configPath)
	if !s.exitAwaitsBinding(cfg) || cfg.ExitPolicy.IP != "9.9.9.9" {
		t.Fatalf("the second exit: %+v", cfg.ExitPolicy)
	}
	s.exitPlacements.Remember(cage.ExitLocation{IP: "9.9.9.9", CountryCode: "US", Source: "GeoJS"})
	if _, changed, err := s.rebindReplacedExit(t.Context(), cfg, Location{IP: movedIP, CountryCode: "US", Source: "IP.SB"}); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if err := s.changeProxy("select", proxyInput{NodeID: first}, nil); err != nil {
		t.Fatal(err)
	}
	if rule, waits := exitRule(t, s); rule != staticRule || !waits {
		t.Fatalf("the first exit no longer waits: %+v %v", rule, waits)
	}
}

// The check of a running environment, up to the binding. An exit that cannot be
// reached yet is a failed network check, not a failed update of the
// subscription, and the old exit's address is not shown for it. One in the same
// country is bound, and the check goes on under the new rule.
func TestCheckOfAReplacedExit(t *testing.T) {
	probe, locate := probeEnvironmentLocation, locateReplacedExit
	t.Cleanup(func() { probeEnvironmentLocation, locateReplacedExit = probe, locate })
	locateReplacedExit = func(_ context.Context, _ cage.Config, ip string, _ exitpolicy.LookupOptions) (Location, error) {
		return Location{IP: ip, CountryCode: "US", Source: "IP.SB"}, nil
	}
	for name, test := range map[string]struct {
		loc    Location
		failed error
		shown  string // the exit's address afterwards
		reason string
		bound  bool
	}{
		"not reached": {failed: usererror.Because("原因是访问出口检测服务超时", "换一个节点", nil), reason: "访问出口检测服务超时"},
		"elsewhere":   {loc: Location{IP: movedIP, CountryCode: "JP", Source: "IP.SB"}, shown: movedIP, reason: "公司的出口从 US 换到了 JP"},
		"bound":       {loc: Location{IP: movedIP, CountryCode: "US", Source: "IP.SB"}, bound: true},
	} {
		t.Run(name, func(t *testing.T) {
			s, id, _ := movedExitServer(t, staticRule, anotherNode)
			runFerryUpdate(t, s, id, true)
			s.attachGuest = func() error { return nil }
			noGuest := errors.New("no guest")
			s.safetyProbeControl = func(context.Context, string) ([]byte, error) { return nil, noGuest }
			probeEnvironmentLocation = func(context.Context, cage.Config, exitpolicy.LookupOptions) (Location, error) {
				return test.loc, test.failed
			}
			s.mu.Lock()
			s.safety.ExitIP = boundIP
			s.mu.Unlock()
			err := s.runSafetyCheck()
			if err == nil {
				t.Fatal("the check passed without a guest")
			}
			want := staticRule
			if test.bound {
				want.IP = movedIP
			}
			if rule, waits := exitRule(t, s); rule != want || waits == test.bound {
				t.Fatalf("rule %+v, waits %v: %v", rule, waits, err)
			}
			client, clientErr := s.gateClient()
			if clientErr != nil {
				t.Fatal(clientErr)
			}
			cfg, _ := loadConfig(s.configPath)
			state, stateErr := client.Status(t.Context())
			if stateErr != nil || state.Mode == cage.GateOpen || state.Configuration != cfg.Fingerprint() {
				t.Fatalf("gate %+v: %v", state, stateErr)
			}
			if test.bound {
				return
			}
			f, ok := usererror.AsFailure(err)
			if !ok || f.Lead != "联网检查未通过" || !strings.Contains(err.Error(), test.reason) {
				t.Fatalf("%v", err)
			}
			if s.safety.ExitIP != test.shown {
				t.Fatalf("shown exit %q", s.safety.ExitIP)
			}
		})
	}
}

// The binding changes the configuration an automatic recheck was scheduled
// for. A check that binds and then fails for the moment is made again.
func TestRecheckThatBindsTheRuleGoesOn(t *testing.T) {
	s := testServer(t)
	cfg, _ := loadConfig(s.configPath)
	cfg.ProxyRevision, cfg.ExitPolicy = "before", staticRule
	if err := writePrivate(s.configPath, cfg); err != nil {
		t.Fatal(err)
	}
	gate, err := cage.NewEgressGate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(s.instanceDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	stop, err := cage.StartGateControl(s.configPath, s.instanceDir(), gate)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	s.ready = true
	gate.Close("出口检测超时")
	s.publishGate(gate.Status())
	s.scheduleRecheck(gate.Status())
	expected := s.recovery
	failed := errors.New("浏览器检测超时")
	err = s.runNetworkRecovery(expected, func() error {
		if err := gate.BeginCheck(); err != nil {
			return err
		}
		before := gate.Status()
		cfg.ProxyRevision, cfg.ExitPolicy.IP = "after", movedIP
		if err := writePrivate(s.configPath, cfg); err != nil {
			return err
		}
		if err := gate.SyncProxyRevision(cfg); err != nil {
			return err
		}
		if err := gate.BeginCheck(); err != nil {
			return err
		}
		s.recoveryTakesRule(before, gate.Status())
		gate.Close(failed.Error())
		s.publishGate(gate.Status())
		return failed
	})
	if !errors.Is(err, failed) {
		t.Fatal(err)
	}
	if r := s.recovery; r.RunID == "" || r.Attempts != 1 || r.Configuration != cfg.Fingerprint() || r.Epoch != gate.Status().Epoch {
		t.Fatalf("no further recheck: %+v", r)
	}
}
