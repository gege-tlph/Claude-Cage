package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// The binding check resolves node domains only for the environment's route
// and the account routes in use now (review 1203b B2, user 2026-12-03): an
// account's new exit is checked at the next round without an apply, the
// apply saves the routes for core starts, and an unreadable account list
// falls back to those.
func TestBindingCheckResolvesForTheAccountRoutesInUse(t *testing.T) {
	running := true
	s, ids := routeApplyServer(t, &running)
	hk, jp, au := ids["hk"], ids["jp"], ids["🇦🇺 AU"]
	if err := s.saveClaudeAccounts(claudeAccountList{
		Accounts: []claudeAccount{
			{ID: routeAccountA, Source: "managed", Email: "a@example.test", Status: "ready", Enabled: true, ProxyNodeID: jp},
			{ID: routeAccountB, Source: "managed", Email: "b@example.test", Status: "ready", Enabled: true, ProxyNodeID: jp, ProxyViaID: hk},
			{ID: "dddddddddddddddddddddddd", Source: "managed", Email: "d@example.test", Status: "ready", Enabled: true},
		},
		PendingLogin:     routePending,
		PendingProxyNode: au,
	}); err != nil {
		t.Fatal(err)
	}
	var got []string
	var gotCtx context.Context
	old := proxyBindingMatches
	t.Cleanup(func() { proxyBindingMatches = old })
	proxyBindingMatches = func(ctx context.Context, _, _ string, scope managedproxy.NodeScope) bool {
		gotCtx, got = ctx, scope.AccountRoutes
		return true
	}
	want := []string{jp, managedproxy.AccountRouteID(jp, hk), au}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.bindingMatches(ctx, filepath.Join(managedproxy.Dir(s.profile), "config.yaml"), "en0", nil)
	if !slices.Equal(got, want) || gotCtx != ctx {
		t.Fatalf("routes %v, want %v; the caller's context passed: %v", got, want, gotCtx == ctx)
	}

	// The apply saves them with the store.
	if err := s.changeProxy("restart", proxyInput{}, nil); err != nil {
		t.Fatal(err)
	}
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.AccountRoutes, want) {
		t.Fatalf("saved routes %v, want %v", p.AccountRoutes, want)
	}

	// An account list that cannot be read now: the routes of the last apply.
	if err := os.WriteFile(filepath.Join(s.profile, "claude-accounts.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	got = nil
	s.bindingMatches(ctx, filepath.Join(managedproxy.Dir(s.profile), "config.yaml"), "en0", nil)
	if !slices.Equal(got, want) {
		t.Fatalf("unreadable list: routes %v, want the saved %v", got, want)
	}
	if err := s.changeProxy("restart", proxyInput{}, nil); err != nil {
		t.Fatal(err)
	}
	if p, _ := managedproxy.Load(s.profile); !slices.Equal(p.AccountRoutes, want) {
		t.Fatalf("an apply with the list unreadable dropped the routes: %v", p.AccountRoutes)
	}
}

// A latency test is the user's own request (cage-7d, 2026-12-03): the check
// and the rebind before it also resolve and bind the nodes it measures, still
// within one round's budget. The network monitor keeps to the nodes in use,
// and a running environment's core is not restarted for a test.
func TestDelayTestBindsTheTestedNodes(t *testing.T) {
	s, _ := interfaceMonitorServer(t)
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	node := p.Selected
	prevPhysical, prevAvailable, prevRunning, prevStart, prevMatches, prevMeasure :=
		physicalProxyInterface, proxyInterfaceAvailable, proxyInterfaceCoreRunning, startProxyCore, proxyBindingMatches, measureProxyDelay
	t.Cleanup(func() {
		physicalProxyInterface, proxyInterfaceAvailable, proxyInterfaceCoreRunning, startProxyCore, proxyBindingMatches, measureProxyDelay =
			prevPhysical, prevAvailable, prevRunning, prevStart, prevMatches, prevMeasure
	})
	physicalProxyInterface = func(context.Context) (string, error) { return "en0", nil }
	proxyInterfaceAvailable = func(name string) bool { return name == "en0" }
	proxyInterfaceCoreRunning = func(context.Context, string, managedproxy.Store) bool { return true }
	measureProxyDelay = func(context.Context, string, string) (int, string, error) { return 40, proxyDelayPrimaryURL, nil }

	// The tested node resolves to a private address the core is not bound
	// for yet; once a rebind has bound it for a test, the binding matches.
	var mu sync.Mutex
	var checks []managedproxy.NodeScope
	routeStale, testedBound := false, false
	proxyBindingMatches = func(_ context.Context, _, _ string, scope managedproxy.NodeScope) bool {
		mu.Lock()
		defer mu.Unlock()
		checks = append(checks, scope)
		return !routeStale && (testedBound || !slices.Contains(scope.Tested, node))
	}
	var started [][]string
	startProxyCore = func(_ context.Context, profile string, p managedproxy.Store) error {
		mu.Lock()
		started = append(started, p.TestedNodes)
		testedBound = slices.Contains(p.TestedNodes, node)
		mu.Unlock()
		return os.WriteFile(filepath.Join(profile, "proxy", "config.yaml"), []byte("interface-name: en0\n# rebound\n"), 0600)
	}
	lastCheck := func() managedproxy.NodeScope {
		mu.Lock()
		defer mu.Unlock()
		return checks[len(checks)-1]
	}
	delay := func(in proxyInput) int {
		body, _ := json.Marshal(in)
		return request(s, "POST", "/api/proxy/delay", s.origin, string(body), true).Code
	}

	// Environment running: the check covers the tested node, but only a
	// stale route stops the test; the core is not restarted.
	if code := delay(proxyInput{NodeID: node}); code != http.StatusOK || len(started) != 0 {
		t.Fatalf("running environment: %d, restarts %v", code, started)
	}
	mu.Lock()
	sawTested := slices.ContainsFunc(checks, func(scope managedproxy.NodeScope) bool { return slices.Equal(scope.Tested, []string{node}) })
	mu.Unlock()
	if !sawTested {
		t.Fatalf("checks %v did not cover the tested node", checks)
	}
	routeStale = true
	s.invalidateProxyBindingCheck()
	var stale *managedproxy.StaleInterfaceError
	if err := s.ensureProxyInterfaceBeforeUse(context.Background(), node); !errors.As(err, &stale) || len(started) != 0 {
		t.Fatalf("stale route under a running environment: %v, restarts %v", err, started)
	}
	routeStale = false

	// The network monitor's round does not count tested nodes.
	s.observeProxyInterface(context.Background())
	if scope := lastCheck(); len(scope.Tested) != 0 {
		t.Fatalf("monitor round checked tested nodes %v", scope.Tested)
	}

	// Environment stopped: the rebind before the test binds the tested node.
	if err := os.Remove(filepath.Join(s.instanceDir(), "cage-running.json")); err != nil {
		t.Fatal(err)
	}
	s.invalidateProxyBindingCheck()
	if code := delay(proxyInput{NodeIDs: []string{node}}); code != http.StatusOK {
		t.Fatalf("batch test: %d", code)
	}
	if len(started) != 1 || !slices.Equal(started[0], []string{node}) || !testedBound {
		t.Fatalf("rebind before the test bound %v, want [%s]", started, node)
	}
	if saved, _ := managedproxy.Load(s.profile); len(saved.TestedNodes) != 0 {
		t.Fatalf("tested nodes saved: %v", saved.TestedNodes)
	}
	// The next test finds the binding in place and keeps the pass; a check
	// with no tested node reuses it, one for another node checks again.
	if err := s.ensureProxyInterfaceBeforeUse(context.Background(), node); err != nil || len(started) != 1 {
		t.Fatalf("second test: %v, restarts %v", err, started)
	}
	mu.Lock()
	before := len(checks)
	mu.Unlock()
	if err := s.ensureProxyInterfaceBeforeUse(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	reused := len(checks) == before
	mu.Unlock()
	if !reused {
		t.Fatal("a check covered by the pass ran again")
	}
	if err := s.ensureProxyInterfaceBeforeUse(context.Background(), "other-node"); err != nil {
		t.Fatal(err)
	}
	if scope := lastCheck(); !slices.Equal(scope.Tested, []string{"other-node"}) {
		t.Fatalf("check for another node covered %v", scope.Tested)
	}
}

// Concurrent tests share a check only when it covers their nodes: a test of
// other nodes waits for the running check, then checks for its own.
func TestBindingCheckIsSharedOnlyForCoveredTestedNodes(t *testing.T) {
	s, _ := interfaceMonitorServer(t)
	calls, release := stubCountedPhysicalInterface(t, "en0")
	prevMatches := proxyBindingMatches
	t.Cleanup(func() { proxyBindingMatches = prevMatches })
	var mu sync.Mutex
	var tested [][]string
	proxyBindingMatches = func(_ context.Context, _, _ string, scope managedproxy.NodeScope) bool {
		mu.Lock()
		defer mu.Unlock()
		tested = append(tested, scope.Tested)
		return true
	}
	errs := make(chan error, 3)
	go func() { errs <- s.ensureProxyInterfaceBeforeUse(context.Background(), "a") }()
	for deadline := time.Now().Add(5 * time.Second); calls.Load() == 0; {
		if time.Now().After(deadline) {
			t.Fatal("first check did not start")
		}
		time.Sleep(time.Millisecond)
	}
	go func() { errs <- s.ensureProxyInterfaceBeforeUse(context.Background(), "a") }()
	go func() { errs <- s.ensureProxyInterfaceBeforeUse(context.Background(), "b") }()
	time.Sleep(50 * time.Millisecond)
	if n := calls.Load(); n != 1 {
		t.Fatalf("%d checks ran while the first was still running, want 1", n)
	}
	close(release)
	for range 3 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if calls.Load() != 2 || !slices.EqualFunc(tested, [][]string{{"a"}, {"b"}}, slices.Equal) {
		t.Fatalf("%d checks for %v, want one for [a] and one for [b]", calls.Load(), tested)
	}
}
