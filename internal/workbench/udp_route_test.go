package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

const (
	udpTestExit  = "198.51.100.7"
	udpTestOther = "198.51.100.8"
	udpTestRelay = "198.51.100.9"
	udpTestPort  = 41234
)

type udpFixture struct {
	*Server
	t      *testing.T
	gate   *cage.EgressGate
	client *cage.GateClient
	cfg    cage.Config

	mu       sync.Mutex
	result   cage.UDPProbeResult
	err      error
	delay    time.Duration
	probes   int
	policies []string
}

// newUDPFixture is a window on an environment whose gate is checking, on a
// route of a 前置 and an exit.
func newUDPFixture(t *testing.T) *udpFixture {
	t.Helper()
	s, gate := appliedProxyHealthServer(t)
	store, err := managedproxy.Load(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	store.Sources[0].Nodes = append(store.Sources[0].Nodes, managedproxy.Node{ID: "relay-1", Name: "Relay", Type: "socks5",
		Config: map[string]any{"name": "relay-1", "type": "socks5", "server": "203.0.113.11", "port": 1080}})
	store.Chain = []string{"relay-1", "node-1"}
	if err := store.Save(s.profile); err != nil {
		t.Fatal(err)
	}
	entry, _ := json.Marshal(managedproxy.UDPEntry{Port: udpTestPort, Password: "entry"})
	if err := managedproxy.Write(filepath.Join(managedproxy.Dir(s.profile), managedproxy.UDPEntryFile), entry); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	client, err := s.gateClient()
	if err != nil {
		t.Fatal(err)
	}
	f := &udpFixture{Server: s, t: t, gate: gate, client: client, cfg: cfg}
	f.carries(udpTestExit)
	s.probeUDPRoute = func(ctx context.Context, _ cage.Config, _ string) (cage.UDPProbeResult, error) {
		f.mu.Lock()
		f.probes++
		result, err, delay := f.result, f.err, f.delay
		f.mu.Unlock()
		select {
		case <-ctx.Done():
			return cage.UDPProbeResult{}, cage.ErrUDPNoReply
		case <-time.After(delay):
			return result, err
		}
	}
	s.writeBrowserWebRTC = func(_ context.Context, handling string) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.policies = append(f.policies, handling)
		return nil
	}
	s.mu.Lock()
	s.safety.ExitIP = udpTestExit
	s.mu.Unlock()
	t.Cleanup(func() { s.beginClose(); s.activities.Wait() })
	return f
}

// carries makes the route's probe see datagrams leave from ip.
func (f *udpFixture) carries(ip string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.result, f.err = cage.UDPProbeResult{Route: cage.UDPRoute{IP: ip, Port: udpTestPort, Shared: true}, IPs: []string{ip}}, nil
}

func (f *udpFixture) fails(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.result, f.err = cage.UDPProbeResult{}, err
}

func (f *udpFixture) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.probes
}

// check runs the UDP part of a safety check and opens the network.
func (f *udpFixture) check(exits ...string) (late bool, open cage.GateStatus) {
	f.t.Helper()
	if err := f.gate.BeginCheck(); err != nil {
		f.t.Fatal(err)
	}
	checking := f.gate.Status()
	run := f.startUDPProbe(f.lifetimeContext(), f.cfg, checking)
	late = f.checkUDPRoute(f.t.Context(), f.client, f.cfg, checking, run, exits)
	if f.gate.Status().UDP {
		f.t.Fatal("UDP before the network opened")
	}
	grantTestGate(f.t, f.gate)
	open = f.gate.Status()
	f.publishGate(open)
	if late {
		f.openLateUDP(f.client, f.cfg, open, run, exits)
	}
	f.syncBrowserUDP()
	return late, open
}

func (f *udpFixture) view() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Server.mu.Lock()
	defer f.Server.mu.Unlock()
	v := f.udpViewLocked()
	if v == nil {
		return ""
	}
	return v.State + ":" + v.Reason
}

func (f *udpFixture) waitUDP(want bool) {
	f.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); f.gate.Status().UDP != want; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			f.t.Fatalf("UDP stayed %v: %s", !want, f.view())
		}
	}
}

func (f *udpFixture) waitPolicy(want string) {
	f.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		f.mu.Lock()
		last := ""
		if n := len(f.policies); n > 0 {
			last = f.policies[n-1]
		}
		f.mu.Unlock()
		if last == want {
			return
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("browser policy %q, want %q", last, want)
		}
	}
}

func (f *udpFixture) monitor(exit string) {
	f.t.Helper()
	before := f.gate.Status()
	f.followUDPRoute(f.t.Context(), f.client, f.cfg, exit, false)
	if after := f.gate.Status(); after.Mode != cage.GateOpen || after.Epoch != before.Epoch {
		f.t.Fatalf("UDP changed the open network: %+v", after)
	}
}

func TestCheckOpensUDPTogetherWithTCP(t *testing.T) {
	f := newUDPFixture(t)
	if late, open := f.check(udpTestExit, udpTestExit, udpTestExit); late || !open.UDP || open.Mode != cage.GateOpen {
		t.Fatalf("late=%v %+v", late, open)
	}
	if got := f.view(); got != "open:" {
		t.Fatal(got)
	}
	f.waitPolicy(webRTCUDP)
	// The next check proves it again: nothing is carried over.
	f.fails(cage.ErrUDPNoReply)
	if late, open := f.check(udpTestExit); late || open.UDP || open.Mode != cage.GateOpen {
		t.Fatalf("late=%v %+v", late, open)
	}
	if got := f.view(); got != "tcp_only:"+udpNoReply {
		t.Fatal(got)
	}
	f.waitPolicy(webRTCNoUDP)
}

func TestRouteWithoutUDPKeepsTCP(t *testing.T) {
	for err, reason := range map[error]string{
		cage.ErrUDPNoReply: udpNoReply, cage.ErrUDPLargeLost: udpLargeLost, managedproxy.ErrNoUDPEntry: udpNoEntry, errors.New("other"): udpNoReply,
	} {
		f := newUDPFixture(t)
		f.fails(err)
		if late, open := f.check(udpTestExit); late || open.UDP || open.Mode != cage.GateOpen || f.view() != "tcp_only:"+reason {
			t.Fatalf("%v: late=%v %s %+v", err, late, f.view(), open)
		}
		f.Server.mu.Lock()
		shown := f.currentNetworkErrorLocked()
		f.Server.mu.Unlock()
		if shown != "" {
			t.Fatalf("a route without UDP shows a fault: %s", shown)
		}
	}
	// The core was started again between the probe and the grant.
	f := newUDPFixture(t)
	f.result.Route.Port++
	if late, open := f.check(udpTestExit); late || open.UDP || f.view() != "tcp_only:"+udpRefused {
		t.Fatalf("late=%v %s", late, f.view())
	}
}

func TestSlowUDPProbeDoesNotHoldTheNetwork(t *testing.T) {
	old := udpCheckWait
	udpCheckWait = 50 * time.Millisecond
	t.Cleanup(func() { udpCheckWait = old })
	f := newUDPFixture(t)
	f.delay = 400 * time.Millisecond
	started := time.Now()
	late, open := f.check(udpTestExit)
	if !late || open.UDP || open.Mode != cage.GateOpen || time.Since(started) > 350*time.Millisecond {
		t.Fatalf("late=%v after %v %+v", late, time.Since(started), open)
	}
	if got := f.view(); got != "checking:" {
		t.Fatal(got)
	}
	f.waitUDP(true)
	if f.gate.Status().Epoch != open.Epoch {
		t.Fatal("UDP replaced the open network")
	}
}

func TestUDPLeavesFromTheExitNodeOnly(t *testing.T) {
	hop := func(t *testing.T, ip string, err error) {
		old := probeHopExitIP
		probeHopExitIP = func(context.Context, cage.Config, string) (string, error) { return ip, err }
		t.Cleanup(func() { probeHopExitIP = old })
	}
	dynamic := cage.ExitPolicy{Mode: "dynamic", Scope: "country", CountryCode: "US"}
	for _, c := range []struct {
		name    string
		policy  cage.ExitPolicy
		seen    string
		country string
		hop     string
		hopErr  error
		want    bool
	}{
		{"the exit's other address", dynamic, udpTestOther, "US", udpTestRelay, nil, true},
		{"the 前置", dynamic, udpTestRelay, "US", udpTestRelay, nil, false},
		{"a 前置 that cannot be measured", dynamic, udpTestOther, "US", "", errors.New("timeout"), false},
		{"outside the saved region", dynamic, udpTestOther, "JP", udpTestRelay, nil, false},
		{"another address under a static rule", cage.ExitPolicy{Mode: "static", IP: udpTestExit, CountryCode: "US"}, udpTestOther, "US", udpTestRelay, nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newUDPFixture(t)
			hop(t, c.hop, c.hopErr)
			f.cfg.ExitPolicy = c.policy
			f.Server.mu.Lock()
			f.locations = map[string]Location{c.seen: {IP: c.seen, CountryCode: c.country, CheckedAt: time.Now()}}
			f.Server.mu.Unlock()
			f.carries(c.seen)
			late, open := f.check(udpTestExit)
			if open.UDP {
				t.Fatal("UDP opened before its exit was proven")
			}
			if late != (c.policy.Mode != "static") {
				t.Fatalf("late=%v", late)
			}
			if c.want {
				f.waitUDP(true)
				// Rotated again: the hop is not measured twice.
				hop(t, "", errors.New("measured again"))
				f.monitor(udpTestExit)
			}
			f.activities.Wait()
			if got := f.gate.Status().UDP; got != c.want {
				t.Fatalf("UDP=%v %s", got, f.view())
			}
			if want := "tcp_only:" + udpOtherExit; !c.want && f.view() != want {
				t.Fatal(f.view())
			}
		})
	}
	// Several addresses, one of them not TCP's.
	run := &udpProbeRun{result: cage.UDPProbeResult{Route: cage.UDPRoute{IP: udpTestExit}, IPs: []string{udpTestExit, udpTestOther}}}
	if route, reason := udpVerdict(run, []string{udpTestExit}); route != nil || reason != udpOtherExit {
		t.Fatal(route, reason)
	}
	if route, _ := udpVerdict(run, []string{udpTestExit, udpTestOther}); route == nil {
		t.Fatal("addresses TCP left from are the exit's")
	}
	if route, _ := udpVerdict(&udpProbeRun{}, []string{""}); route != nil {
		t.Fatal("an empty probe proved a route")
	}
}

func TestMonitorFollowsTheRoutesUDP(t *testing.T) {
	f := newUDPFixture(t)
	f.check(udpTestExit)
	f.fails(cage.ErrUDPNoReply)
	before := f.count()
	f.monitor(udpTestExit)
	if f.gate.Status().UDP || f.count() != before+2 || f.view() != "tcp_only:"+udpNoReply {
		t.Fatalf("UDP=%v after %d probes, %s", f.gate.Status().UDP, f.count()-before, f.view())
	}
	f.waitPolicy(webRTCNoUDP)
	// Without UDP the route is probed less and less often.
	f.monitor(udpTestExit)
	if f.count() != before+2 {
		t.Fatal("probed again before it was due")
	}
	f.Server.mu.Lock()
	wait := time.Until(f.udpRoute.next)
	f.udpRoute.next = time.Now()
	f.Server.mu.Unlock()
	if wait <= 0 || wait > udpRetryFirst {
		t.Fatal(wait)
	}
	f.monitor(udpTestExit)
	f.Server.mu.Lock()
	wait = time.Until(f.udpRoute.next)
	f.udpRoute.next = time.Now()
	f.Server.mu.Unlock()
	if wait <= udpRetryFirst || wait > 2*udpRetryFirst {
		t.Fatal(wait)
	}
	f.carries(udpTestExit)
	f.monitor(udpTestExit)
	if !f.gate.Status().UDP || f.view() != "open:" {
		t.Fatal(f.view())
	}
	f.waitPolicy(webRTCUDP)
	// TCP now leaves from elsewhere: one round is enough, with no address
	// rule that allows it.
	f.cfg.ExitPolicy = cage.ExitPolicy{Mode: "static", IP: udpTestOther, CountryCode: "US"}
	before = f.count()
	f.monitor(udpTestOther)
	if f.gate.Status().UDP || f.count() != before+1 || f.view() != "tcp_only:"+udpOtherExit {
		t.Fatalf("%d probes, %s", f.count()-before, f.view())
	}
}

// The gate ended UDP between two rounds of the exit monitor: the window takes
// it over, and opens UDP again soon after the route carries it.
func TestLostUDPComesBack(t *testing.T) {
	f := newUDPFixture(t)
	f.check(udpTestExit)
	f.fails(cage.ErrUDPNoReply)
	set := func(change func(u *udpRouteState)) {
		f.Server.mu.Lock()
		defer f.Server.mu.Unlock()
		change(&f.udpRoute)
	}
	wait := func() (left time.Duration) {
		set(func(u *udpRouteState) { left = time.Until(u.next).Round(time.Second) })
		return left
	}
	lose := func() {
		t.Helper()
		state, err := f.client.SetUDP(t.Context(), f.gate.Status(), nil)
		if err != nil {
			t.Fatal(err)
		}
		before := f.count()
		f.watchLostUDP()
		if f.count() != before {
			t.Fatal("probed at once")
		}
		state.UDPLost = true
		f.publishGate(state)
		if f.view() != "tcp_only:"+udpNoReply {
			t.Fatal(f.view())
		}
		f.waitPolicy(webRTCNoUDP)
	}
	lose()
	if got := wait(); got != udpRetryFirst {
		t.Fatal(got)
	}
	f.watchLostUDP() // not due
	for _, want := range []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute} {
		set(func(u *udpRouteState) { u.next = time.Now() })
		f.watchLostUDP()
		if got := wait(); got != want || f.gate.Status().UDP {
			t.Fatalf("%v, want %v", got, want)
		}
	}
	back := func() {
		t.Helper()
		f.carries(udpTestExit)
		set(func(u *udpRouteState) { u.next = time.Now() })
		epoch := f.gate.Status().Epoch
		f.watchLostUDP()
		if s := f.gate.Status(); !s.UDP || s.Mode != cage.GateOpen || s.Epoch != epoch || f.view() != "open:" {
			t.Fatalf("%s %+v", f.view(), s)
		}
		f.waitPolicy(webRTCUDP)
	}
	back()
	// Lost again soon: the delays go on from where they were.
	lose()
	if got := wait(); got != 4*time.Minute {
		t.Fatal(got)
	}
	back()
	set(func(u *udpRouteState) { u.openedAt = time.Now().Add(-udpStable) })
	lose()
	if got := wait(); got != udpRetryFirst {
		t.Fatalf("after a stable time: %v", got)
	}
}

func TestUDPSwitch(t *testing.T) {
	f := newUDPFixture(t)
	f.check(udpTestExit)
	set := func(off bool) {
		f.Server.mu.Lock()
		old := f.preferences
		f.preferences.UDPOff = off
		next := f.preferences
		f.Server.mu.Unlock()
		f.udpSwitched(old, next)
	}
	epoch := f.gate.Status().Epoch
	set(true)
	if s := f.gate.Status(); s.UDP || s.Mode != cage.GateOpen || s.Epoch != epoch || f.view() != "off:" {
		t.Fatalf("%s %+v", f.view(), s)
	}
	f.waitPolicy(webRTCNoUDP)
	before := f.count()
	f.monitor(udpTestExit)
	if _, open := f.check(udpTestExit); open.UDP || f.count() != before {
		t.Fatal("probed with the switch off")
	}
	set(false)
	f.waitUDP(true)
	// Turned off while a probe is running: its result opens nothing.
	f.delay = 200 * time.Millisecond
	done := make(chan struct{})
	go func() { defer close(done); f.monitor(udpTestExit) }()
	for f.count() == before+1 {
		time.Sleep(time.Millisecond)
	}
	set(true)
	<-done
	if f.gate.Status().UDP {
		t.Fatal("a running probe opened UDP after the switch")
	}
}

func TestUDPNeedsAGateThatHasIt(t *testing.T) {
	f := newUDPFixture(t)
	old := f.gate.Status()
	old.SupportsUDP = false
	if run := f.startUDPProbe(t.Context(), f.cfg, old); run != nil {
		t.Fatal("probed for a gate of an earlier version")
	}
	if f.checkUDPRoute(t.Context(), f.client, f.cfg, old, nil, nil) {
		t.Fatal("waited for nothing")
	}
	f.Server.mu.Lock()
	f.safety.Gate = &old
	f.Server.mu.Unlock()
	if f.view() != "restart:" {
		t.Fatal(f.view())
	}
}
