package managedproxy

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
)

// Review 1203b B1/B2: node domains are resolved within one
// round's budget, can be cancelled, only for the nodes in use, and a private
// answer counts only when two resolvers agree. Everything here runs on fake
// interfaces and fake resolvers; nothing touches this computer's network.

var (
	roundTestIfaces = []hostInterface{
		{name: "en0", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.20/24")}},
		{name: "eth1", prefixes: []netip.Prefix{netip.MustParsePrefix("10.8.0.2/24")}},
		{name: "utun4", prefixes: []netip.Prefix{netip.MustParsePrefix("100.64.9.10/32")}},
	}
	tailnetNode = netip.MustParseAddr("100.78.102.7")
	lanNode     = netip.MustParseAddr("10.8.0.5")
	publicNode  = netip.MustParseAddr("203.0.113.9")
)

func roundTestRoute(dst netip.Addr) (netip.Addr, bool) {
	switch {
	case tailscaleIPv4Prefix.Contains(dst):
		return netip.MustParseAddr("100.64.9.10"), true
	case netip.MustParsePrefix("10.8.0.0/24").Contains(dst):
		return netip.MustParseAddr("10.8.0.2"), true
	default:
		return netip.MustParseAddr("192.168.1.20"), true
	}
}

func shortRoundBudget(t *testing.T, budget time.Duration) {
	t.Helper()
	old := serverDNSRoundBudget
	serverDNSRoundBudget = budget
	t.Cleanup(func() { serverDNSRoundBudget = old })
}

func writeRuntime(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestNodeDNSRoundBudgetIsThreeSeconds(t *testing.T) {
	if serverDNSRoundBudget != 3*time.Second {
		t.Fatalf("round budget = %v, want 3s", serverDNSRoundBudget)
	}
}

// Once the round's budget is spent the pass stops: lookups still waiting
// end, nodes not started are not looked up, and every one of them keeps its
// last addresses instead of counting as "no address".
func TestBindingRoundBudgetStopsAndKeepsLastResults(t *testing.T) {
	var mu sync.Mutex
	started := map[string]int{}
	var blocked atomic.Bool
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	mockHostNetworkWithDNSContext(t, roundTestIfaces, roundTestRoute, func(ctx context.Context, host string, _, _ []string, _ bool) ([]netip.Addr, error) {
		mu.Lock()
		started[host]++
		mu.Unlock()
		if blocked.Load() && host != "h1.internal.example.cn" {
			// DoH blocked: the lookup hangs past the round.
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return []netip.Addr{tailnetNode}, nil
	})
	nowFunc = func() time.Time { return now }
	shortRoundBudget(t, 300*time.Millisecond)

	input := routeAll(t, []byte(testDoHConfig+`proxies:
  - {name: n1, type: http, server: h1.internal.example.cn, port: 8080}
  - {name: n2, type: http, server: h2.internal.example.cn, port: 8080}
  - {name: n3, type: http, server: h3.internal.example.cn, port: 8080}
  - {name: n4, type: http, server: h4.internal.example.cn, port: 8080}
  - {name: n5, type: http, server: h5.internal.example.cn, port: 8080}
  - {name: n6, type: http, server: h6.internal.example.cn, port: 8080}
`))
	bound, err := BindInterface(input, "en0")
	if err != nil {
		t.Fatal(err)
	}
	_, nodes := proxyMapByName(t, bound)
	for _, name := range []string{"n1", "n2", "n3", "n4", "n5", "n6"} {
		if nodes[name]["interface-name"] != "utun4" {
			t.Fatalf("%s = %v, want utun4", name, nodes[name]["interface-name"])
		}
	}
	path := writeRuntime(t, bound)

	key := func(host string) string {
		return dnsCacheKey(host, []string{"https://1.1.1.1/dns-query", "https://223.5.5.5/dns-query"}, false)
	}
	serverDNS.mu.Lock()
	before := serverDNS.entries[key("h2.internal.example.cn")]
	serverDNS.mu.Unlock()

	blocked.Store(true)
	mu.Lock()
	clear(started)
	mu.Unlock()
	now = now.Add(serverDNSCacheTTL + time.Second)
	begin := time.Now()
	matches := BindingMatches(path, "en0")
	elapsed := time.Since(begin)
	if !matches {
		t.Fatal("nodes cut by the budget lost their last result")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("round took %v with a %v budget", elapsed, serverDNSRoundBudget)
	}
	mu.Lock()
	// Four workers: h1 answers, h2–h5 hang until the budget ends; h6 waits
	// for a worker and is never asked.
	got := map[string]int{}
	for host, n := range started {
		got[host] = n
	}
	mu.Unlock()
	for _, host := range []string{"h1", "h2", "h3", "h4", "h5"} {
		if got[host+".internal.example.cn"] != 1 {
			t.Fatalf("lookups started %v, want h1–h5 once each", got)
		}
	}
	if got["h6.internal.example.cn"] != 0 {
		t.Fatalf("h6 was looked up after the budget ran out: %v", got)
	}

	// A lookup the budget cut short is no DNS failure: the cache keeps the
	// entry it had, so the next round asks again.
	serverDNS.mu.Lock()
	after := serverDNS.entries[key("h2.internal.example.cn")]
	serverDNS.mu.Unlock()
	if !after.hasResult || !after.resolvedAt.Equal(before.resolvedAt) || !slices.Equal(after.addrs, before.addrs) {
		t.Fatalf("cut lookup rewrote the cache: before %+v after %+v", before, after)
	}

	// A core start while DoH hangs binds with the last addresses, not the
	// physical uplink.
	rebound, err := BindInterface(input, "en0")
	if err != nil {
		t.Fatal(err)
	}
	_, nodes = proxyMapByName(t, rebound)
	for _, name := range []string{"n2", "n6"} {
		if nodes[name]["interface-name"] != "utun4" {
			t.Fatalf("%s = %v after a cut round, want its last result utun4", name, nodes[name]["interface-name"])
		}
	}
}

// Stopping the monitor ends the pass at once, well before the budget, and
// leaves no failure behind in the cache.
func TestBindingResolutionEndsWhenCancelled(t *testing.T) {
	started := make(chan string, 8)
	var cancelled atomic.Int32
	mockHostNetworkWithDNSContext(t, roundTestIfaces, roundTestRoute, func(ctx context.Context, host string, _, _ []string, _ bool) ([]netip.Addr, error) {
		started <- host
		<-ctx.Done()
		if errors.Is(ctx.Err(), context.Canceled) {
			cancelled.Add(1)
		}
		return nil, ctx.Err()
	})
	input := routeAll(t, []byte("interface-name: en0\n"+testDoHConfig+`proxies:
  - {name: n1, type: http, server: h1.internal.example.cn, port: 8080}
  - {name: n2, type: http, server: h2.internal.example.cn, port: 8080}
  - {name: n3, type: http, server: h3.internal.example.cn, port: 8080}
`))
	path := writeRuntime(t, input)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan bool, 1)
	go func() { done <- BindingMatchesFor(ctx, path, "en0", NodeScope{}) }()
	<-started
	begin := time.Now()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("binding check went on after it was cancelled")
	}
	if elapsed := time.Since(begin); elapsed > 500*time.Millisecond {
		t.Fatalf("cancelled check took %v to end", elapsed)
	}
	if cancelled.Load() == 0 {
		t.Fatal("the lookups never saw the cancellation")
	}
	serverDNS.mu.Lock()
	entries, inflight := len(serverDNS.entries), len(serverDNS.inflight)
	serverDNS.mu.Unlock()
	if entries != 0 || inflight != 0 {
		t.Fatalf("cancelled lookups left %d cache entries and %d in flight", entries, inflight)
	}

	// The same goes for a core start that is cancelled.
	for len(started) > 0 {
		<-started
	}
	ctx, cancel = context.WithCancel(context.Background())
	bindDone := make(chan error, 1)
	go func() {
		_, err := BindInterfaceFor(ctx, input, "en0", NodeScope{})
		bindDone <- err
	}()
	<-started
	cancel()
	select {
	case err := <-bindDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("binding went on after it was cancelled")
	}
}

// scopeFixture is a store whose route has a 前置 group (r1, r2) and an exit,
// beside exits accounts use (acct; accx through via) and unused ones. Every
// domain is answered by a fake resolver that counts the lookups.
type scopeFixture struct {
	mu     sync.Mutex
	looked map[string]int
	s      Store
	id     map[string]string
	raw    []byte
}

func newScopeFixture(t *testing.T) *scopeFixture {
	t.Helper()
	f := &scopeFixture{looked: map[string]int{}, id: map[string]string{}}
	addrs := map[string]netip.Addr{}
	for i, name := range []string{"r1", "r2", "exit", "acct", "accx", "via", "unused1"} {
		addrs[name+".example.test"] = netip.AddrFrom4([4]byte{100, 78, 102, byte(10 + i)})
	}
	// unused2 is on the second interface's private subnet.
	addrs["unused2.example.test"] = netip.MustParseAddr("10.8.0.7")
	mockHostNetworkWithDNS(t, roundTestIfaces, roundTestRoute, func(host string, _, _ []string, _ bool) ([]netip.Addr, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.looked[host]++
		return []netip.Addr{addrs[host]}, nil
	})

	profile := t.TempDir()
	s, err := Load(profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Import("relay", "", []byte(`proxies:
  - {name: r1, type: socks5, server: r1.example.test, port: 1080}
  - {name: r2, type: socks5, server: r2.example.test, port: 1080}
`), "relay", 0, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Import("exits", "", []byte(`proxies:
  - {name: exit, type: socks5, server: exit.example.test, port: 1080}
  - {name: acct, type: socks5, server: acct.example.test, port: 1080}
  - {name: accx, type: socks5, server: accx.example.test, port: 1080}
  - {name: via, type: socks5, server: via.example.test, port: 1080}
  - {name: unused1, type: socks5, server: unused1.example.test, port: 1080}
  - {name: unused2, type: socks5, server: unused2.example.test, port: 1080}
  - {name: tail-ip, type: socks5, server: 100.88.2.4, port: 1080}
`), "exits", 0, ""); err != nil {
		t.Fatal(err)
	}
	for _, src := range s.Sources {
		for _, n := range src.Nodes {
			f.id[n.Name] = n.ID
		}
	}
	if err := s.SetRouteHops([]RouteHop{
		{Relay: &RelayGroup{Strategy: RelayStrategyFallback, SourceID: "relay"}},
		{NodeID: f.id["exit"]},
	}); err != nil {
		t.Fatal(err)
	}
	s.AccountVias = []AccountVia{{Exit: f.id["accx"], Via: f.id["via"]}}
	s.AccountRoutes = []string{f.id["acct"], AccountRouteID(f.id["accx"], f.id["via"])}
	if f.raw, err = s.Runtime(profile); err != nil {
		t.Fatal(err)
	}
	f.s = s
	return f
}

func (f *scopeFixture) lookups(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.looked[name+".example.test"]
}

// Only the route (its hops and 前置 group), the account routes in use and
// their 前置 get their domains resolved; the rest of the subscription does not.
func TestOnlyNodesInUseAreResolved(t *testing.T) {
	f := newScopeFixture(t)
	id := f.id
	bound, err := BindInterfaceFor(context.Background(), f.raw, "en0", f.s.NodeScope())
	if err != nil {
		t.Fatal(err)
	}

	// exit is dialed through the 前置 group, but its own credential (a
	// direct copy, route-<id>) is part of the route too. accx goes out
	// through its 前置 via, so only via is dialed directly.
	for _, host := range []string{"r1", "r2", "exit", "acct", "via"} {
		if n := f.lookups(host); n != 1 {
			t.Fatalf("%s looked up %d times, want once", host, n)
		}
	}
	for _, host := range []string{"accx", "unused1", "unused2"} {
		if n := f.lookups(host); n != 0 {
			t.Fatalf("%s is not in use and was looked up %d times", host, n)
		}
	}
	_, nodes := proxyMapByName(t, bound)
	for _, name := range []string{"r1", "r2", "acct", "via"} {
		if nodes[id[name]]["interface-name"] != "utun4" {
			t.Fatalf("%s = %v, want utun4", name, nodes[id[name]]["interface-name"])
		}
	}
	if nodes["route-"+id["exit"]]["interface-name"] != "utun4" {
		t.Fatalf("direct copy of the exit = %v, want utun4", nodes["route-"+id["exit"]]["interface-name"])
	}
	for _, name := range []string{"unused1", "unused2"} {
		if got, has := nodes[id[name]]["interface-name"]; has {
			t.Fatalf("unused %s bound to %v", name, got)
		}
	}
	// A literal address needs no DNS and is still routed.
	if nodes[id["tail-ip"]]["interface-name"] != "utun4" {
		t.Fatalf("literal Tailscale node = %v, want utun4", nodes[id["tail-ip"]]["interface-name"])
	}

	// The monitor checks with the same routes: nothing new is resolved, and
	// the unused nodes do not count against the binding.
	path := writeRuntime(t, bound)
	if !BindingMatchesFor(context.Background(), path, "en0", f.s.NodeScope()) {
		t.Fatal("fresh binding did not match")
	}
	if n := f.lookups("unused1") + f.lookups("unused2") + f.lookups("accx"); n != 0 {
		t.Fatalf("binding check resolved %d unused domains", n)
	}
	// An account picks unused1 as its exit without an apply: the next check
	// resolves it and finds it needs rebinding.
	moved := NodeScope{AccountRoutes: append(slices.Clone(f.s.AccountRoutes), id["unused1"])}
	if BindingMatchesFor(context.Background(), path, "en0", moved) {
		t.Fatal("a new account exit routed by Tailscale was not detected")
	}
	if f.lookups("unused1") != 1 || f.lookups("unused2") != 0 {
		t.Fatalf("unused1 looked up %d times, unused2 %d; want 1 and 0", f.lookups("unused1"), f.lookups("unused2"))
	}

	// Without a route group or rules nothing is in use.
	if used := nodesInUse(nil, nil, nil, NodeScope{AccountRoutes: []string{"x"}, Tested: []string{"y"}}); len(used) != 0 {
		t.Fatalf("empty config in use: %v", used)
	}
}

// An edit of a node something dials now (a hop, a 前置 candidate, an
// account's exit or its 前置) changes the core; an edit of a node nothing
// dials does not, address or REALITY key exchange alike.
func TestChangesNodesInUseOnlyForNodesDialedNow(t *testing.T) {
	f := newScopeFixture(t)
	const reality = "vless://0b1e2a3c-0000-4000-8000-000000000003@r.example.com:443?security=reality&pbk=private-test-key#R"
	if err := f.s.Import("remote", "https://sub.example/x", []byte(reality), "remote", 0, ""); err != nil {
		t.Fatal(err)
	}
	f.id["R"] = f.s.Sources[len(f.s.Sources)-1].Nodes[0].ID
	clone := func() Store {
		t.Helper()
		data, err := json.Marshal(f.s)
		if err != nil {
			t.Fatal(err)
		}
		var copied Store
		if err := json.Unmarshal(data, &copied); err != nil {
			t.Fatal(err)
		}
		return copied
	}
	edited := func(name string) Store {
		t.Helper()
		next := clone()
		for i := range next.Sources {
			for j := range next.Sources[i].Nodes {
				n := &next.Sources[i].Nodes[j]
				if n.ID != f.id[name] {
					continue
				}
				if n.SupportsRealityMLKEM() {
					off := false
					n.RealityMLKEM = &off
				} else if err := next.SetNodeAddress(*n, "192.0.2.99", 1081); err != nil {
					t.Fatal(err)
				}
				return next
			}
		}
		t.Fatalf("no node %s", name)
		return next
	}
	scope := f.s.NodeScope()
	for name, want := range map[string]bool{"r1": true, "r2": true, "exit": true, "acct": true, "accx": true, "via": true, "unused1": false, "unused2": false, "R": false} {
		changed, err := clone().ChangesNodesInUse(edited(name), scope)
		if err != nil || changed != want {
			t.Errorf("editing %s: changes the core %v (%v), want %v", name, changed, err, want)
		}
	}
	// Without a node: the same, also when its server has resolvers of its own.
	removed := func(name string) Store {
		t.Helper()
		next := clone()
		for i := range next.Sources {
			next.Sources[i].Nodes = slices.DeleteFunc(next.Sources[i].Nodes, func(n Node) bool { return n.ID == f.id[name] })
		}
		return next
	}
	for name, want := range map[string]bool{"accx": true, "via": true, "acct": true, "unused1": false, "unused2": false, "R": false} {
		if changed, err := clone().ChangesNodesInUse(removed(name), scope); err != nil || changed != want {
			t.Errorf("removing %s: changes the core %v (%v), want %v", name, changed, err, want)
		}
	}
	// The same node once an account goes out through it.
	scope.AccountRoutes = append(slices.Clone(scope.AccountRoutes), f.id["R"])
	if changed, err := clone().ChangesNodesInUse(removed("R"), scope); err != nil || !changed {
		t.Fatalf("an account's exit was removed without changing the core: %v %v", changed, err)
	}
	if changed, err := clone().ChangesNodesInUse(edited("R"), scope); err != nil || !changed {
		t.Fatalf("an account's exit was edited without changing the core: %v %v", changed, err)
	}
}

// A node saved without a restart of the core is pending until the core
// starts again with it; an account route that dials it, its exit or its
// 前置, dials a pending node. Without a record of the start, none is.
func TestPendingNodesAgainstTheLastStart(t *testing.T) {
	f := newScopeFixture(t)
	profile := t.TempDir()
	edited := func(names ...string) Store {
		t.Helper()
		data, err := json.Marshal(f.s)
		if err != nil {
			t.Fatal(err)
		}
		var next Store
		if err := json.Unmarshal(data, &next); err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			n, _ := next.Find(f.id[name])
			if err := next.SetNodeAddress(n, "192.0.2.99", 1081); err != nil {
				t.Fatal(err)
			}
		}
		return next
	}
	if pending, err := edited("unused1").Pending(profile); err != nil || pending.Node(f.id["unused1"]) {
		t.Fatalf("pending without a record of a start: %v", err)
	}
	if err := f.s.RecordStart(profile); err != nil {
		t.Fatal(err)
	}
	if pending, err := f.s.Pending(profile); err != nil || pending.Dialed(f.s.NodeScope()) {
		t.Fatalf("the store the core started with is pending: %v", err)
	}
	next := edited("unused1", "via")
	pending, err := next.Pending(profile)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"unused1": true, "via": true, "unused2": false, "exit": false, "acct": false, "accx": false} {
		if pending.Node(f.id[name]) != want {
			t.Errorf("%s pending %v, want %v", name, !want, want)
		}
	}
	for route, want := range map[string]bool{
		f.id["unused1"]: true,
		AccountRouteID(f.id["accx"], f.id["via"]): true,
		f.id["acct"]:    false,
		f.id["accx"]:    false,
		f.id["unused2"]: false,
	} {
		if pending.Dialed(NodeScope{AccountRoutes: []string{route}}) != want {
			t.Errorf("route %s dials a pending node: %v, want %v", route, !want, want)
		}
	}
	if err := next.RecordStart(profile); err != nil {
		t.Fatal(err)
	}
	if pending, err := next.Pending(profile); err != nil || pending.Node(f.id["unused1"]) || pending.Node(f.id["via"]) {
		t.Fatalf("still pending after the core started with it: %v", err)
	}
}

// A latency test is the user's own request: the nodes it measures count for
// the check and the binding before it, so a node whose domain resolves to a
// private address is measured through the interface it is routed by.
func TestTestedNodeIsResolvedAndBound(t *testing.T) {
	f := newScopeFixture(t)
	id := f.id
	bound, err := BindInterfaceFor(context.Background(), f.raw, "en0", f.s.NodeScope())
	if err != nil {
		t.Fatal(err)
	}
	path := writeRuntime(t, bound)

	// The test of unused2 checks it: its domain is resolved, and the binding
	// is found not to route it yet.
	tested := f.s
	tested.TestedNodes = []string{id["unused2"]}
	if BindingMatchesFor(context.Background(), path, "en0", tested.NodeScope()) {
		t.Fatal("check before the test did not see the tested node needs eth1")
	}
	if n := f.lookups("unused2"); n != 1 {
		t.Fatalf("tested node looked up %d times, want once", n)
	}
	// The rebind before the test routes it by the second interface.
	rebound, err := BindInterfaceFor(context.Background(), f.raw, "en0", tested.NodeScope())
	if err != nil {
		t.Fatal(err)
	}
	_, nodes := proxyMapByName(t, rebound)
	if nodes[id["unused2"]]["interface-name"] != "eth1" {
		t.Fatalf("tested node = %v, want eth1", nodes[id["unused2"]]["interface-name"])
	}
	for _, name := range []string{"r1", "acct", "via"} {
		if nodes[id[name]]["interface-name"] != "utun4" {
			t.Fatalf("%s = %v, want utun4 as before", name, nodes[id[name]]["interface-name"])
		}
	}
	if got, has := nodes[id["unused1"]]["interface-name"]; has || f.lookups("unused1") != 0 {
		t.Fatalf("untested unused1 bound to %v after %d lookups", got, f.lookups("unused1"))
	}
	path = writeRuntime(t, rebound)
	if !BindingMatchesFor(context.Background(), path, "en0", tested.NodeScope()) {
		t.Fatal("binding for the test did not match itself")
	}
	// The monitor's rounds keep to the nodes in use: the tested node's
	// binding is left as it is, neither checked nor undone.
	if !BindingMatchesFor(context.Background(), path, "en0", f.s.NodeScope()) {
		t.Fatal("monitor round counted the tested node against the binding")
	}
	if n := f.lookups("unused2"); n != 1 {
		t.Fatalf("tested node looked up %d times in all, want once (cached)", n)
	}
	// Tested nodes are never saved with the store.
	b, err := json.Marshal(tested)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(b)), "tested") {
		t.Fatalf("tested nodes saved: %s", b)
	}
}

// fakeResolvers answers each DoH endpoint with its own function.
func fakeResolvers(t *testing.T, answers map[string]func(ctx context.Context) ([]netip.Addr, error)) {
	t.Helper()
	old := queryDoHServer
	queryDoHServer = func(ctx context.Context, server string, _ []string, _ *dns.Msg, _ []byte) ([]netip.Addr, error) {
		answer, ok := answers[server]
		if !ok {
			return nil, errors.New("unexpected resolver " + server)
		}
		return answer(ctx)
	}
	t.Cleanup(func() { queryDoHServer = old })
}

func answer(addrs ...netip.Addr) func(context.Context) ([]netip.Addr, error) {
	return func(context.Context) ([]netip.Addr, error) { return addrs, nil }
}

func failing(context.Context) ([]netip.Addr, error) { return nil, errors.New("connection refused") }

func hanging(ctx context.Context) ([]netip.Addr, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestPrivateNodeAnswerNeedsTwoResolvers(t *testing.T) {
	const a, b, c = "https://a.test/dns-query", "https://b.test/dns-query", "https://c.test/dns-query"
	link := netip.MustParseAddr("169.254.10.1")
	fake := netip.MustParseAddr("198.18.0.5")
	ula := netip.MustParseAddr("fd12:3456::7")
	for _, tc := range []struct {
		name    string
		answers map[string]func(context.Context) ([]netip.Addr, error)
		want    []netip.Addr
		wantErr error
	}{
		{"two give the same private address", map[string]func(context.Context) ([]netip.Addr, error){a: answer(tailnetNode), b: answer(tailnetNode)}, []netip.Addr{tailnetNode}, nil},
		{"two give different private addresses", map[string]func(context.Context) ([]netip.Addr, error){a: answer(tailnetNode), b: answer(lanNode)}, nil, errUnconfirmedPrivate},
		{"only one answers, the other fails", map[string]func(context.Context) ([]netip.Addr, error){a: answer(tailnetNode), b: failing}, nil, errUnconfirmedPrivate},
		{"only one answers, the other times out", map[string]func(context.Context) ([]netip.Addr, error){a: answer(lanNode), b: hanging}, nil, errUnconfirmedPrivate},
		{"only one answers, the other says no such name", map[string]func(context.Context) ([]netip.Addr, error){a: answer(tailnetNode), b: func(context.Context) ([]netip.Addr, error) { return nil, errDNSNotFound }}, nil, errUnconfirmedPrivate},
		{"a ULA address alone is not used", map[string]func(context.Context) ([]netip.Addr, error){a: answer(ula), b: failing}, nil, errUnconfirmedPrivate},
		{"a ULA address two resolvers agree on is used", map[string]func(context.Context) ([]netip.Addr, error){a: answer(ula), b: answer(ula)}, []netip.Addr{ula}, nil},
		{"a public answer wins over a lone private one", map[string]func(context.Context) ([]netip.Addr, error){a: answer(lanNode), b: answer(publicNode)}, []netip.Addr{publicNode}, nil},
		{"link-local and fake-IP count as private", map[string]func(context.Context) ([]netip.Addr, error){a: answer(link, fake), b: answer(publicNode)}, []netip.Addr{publicNode}, nil},
		{"a public answer keeps the node public even against two private ones", map[string]func(context.Context) ([]netip.Addr, error){a: answer(lanNode), b: answer(lanNode), c: answer(publicNode)}, []netip.Addr{publicNode}, nil},
		{"two of three agree; the third's private address is dropped", map[string]func(context.Context) ([]netip.Addr, error){a: answer(tailnetNode), b: answer(lanNode), c: answer(tailnetNode)}, []netip.Addr{tailnetNode}, nil},
		{"one resolver configured: its answer stands", map[string]func(context.Context) ([]netip.Addr, error){a: answer(tailnetNode)}, []netip.Addr{tailnetNode}, nil},
		{"both say no such name", map[string]func(context.Context) ([]netip.Addr, error){a: func(context.Context) ([]netip.Addr, error) { return nil, errDNSNotFound }, b: func(context.Context) ([]netip.Addr, error) { return nil, errDNSNotFound }}, nil, errDNSNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeResolvers(t, tc.answers)
			var servers []string
			for _, server := range []string{a, b, c} {
				if _, ok := tc.answers[server]; ok {
					servers = append(servers, server)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			got, err := dohLookupServerIPs(ctx, "node.example.test", servers, nil, false)
			if !errors.Is(err, tc.wantErr) || !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, %v; want %v, %v", got, err, tc.want, tc.wantErr)
			}
		})
	}

	// A public answer does not wait for a resolver that hangs.
	fakeResolvers(t, map[string]func(context.Context) ([]netip.Addr, error){a: answer(publicNode), b: hanging})
	begin := time.Now()
	got, err := dohLookupServerIPs(context.Background(), "node.example.test", []string{a, b}, nil, false)
	if err != nil || !slices.Equal(got, []netip.Addr{publicNode}) {
		t.Fatalf("got %v, %v", got, err)
	}
	if elapsed := time.Since(begin); elapsed > time.Second {
		t.Fatalf("public answer waited %v for the hanging resolver", elapsed)
	}
}

// Which resolver answers first no longer moves a node between interfaces,
// and an unconfirmed private answer keeps the node's last result.
func TestPrivateNodeAnswerDoesNotFlapBetweenInterfaces(t *testing.T) {
	const cloudflare, mainland = "https://1.1.1.1/dns-query", "https://223.5.5.5/dns-query"
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	mockHostNetworkWithDNSContext(t, roundTestIfaces, roundTestRoute, dohLookupServerIPs)
	nowFunc = func() time.Time { return now }
	input := routeAll(t, []byte(testDoHConfig+"proxies:\n  - {name: n, type: http, server: node.example.test, port: 443}\n"))
	bindTo := func() any {
		t.Helper()
		bound, err := BindInterface(input, "en0")
		if err != nil {
			t.Fatal(err)
		}
		_, nodes := proxyMapByName(t, bound)
		return nodes["n"]["interface-name"]
	}
	jitter := func(addrs ...netip.Addr) func(context.Context) ([]netip.Addr, error) {
		return func(context.Context) ([]netip.Addr, error) {
			time.Sleep(time.Duration(rand.IntN(3)) * time.Millisecond)
			return addrs, nil
		}
	}

	// 1.1.1.1 says the node is on the second NIC's subnet, the mainland
	// resolver gives its public address: whoever answers first, it stays on
	// the physical uplink.
	fakeResolvers(t, map[string]func(context.Context) ([]netip.Addr, error){cloudflare: jitter(lanNode), mainland: jitter(publicNode)})
	for range 20 {
		serverDNS.reset()
		if got := bindTo(); got != nil {
			t.Fatalf("node bound to %v on a race between resolvers", got)
		}
	}

	// Both agree on the private address: it is used.
	serverDNS.reset()
	fakeResolvers(t, map[string]func(context.Context) ([]netip.Addr, error){cloudflare: jitter(lanNode), mainland: jitter(lanNode)})
	if got := bindTo(); got != "eth1" {
		t.Fatalf("confirmed private node = %v, want eth1", got)
	}
	bound, err := BindInterface(input, "en0")
	if err != nil {
		t.Fatal(err)
	}
	path := writeRuntime(t, bound)

	// Later they disagree, or only one answers: the node keeps eth1.
	for _, answers := range []map[string]func(context.Context) ([]netip.Addr, error){
		{cloudflare: answer(tailnetNode), mainland: answer(lanNode)},
		{cloudflare: answer(lanNode), mainland: failing},
	} {
		now = now.Add(serverDNSCacheTTL + time.Second)
		fakeResolvers(t, answers)
		if !BindingMatches(path, "en0") {
			t.Fatal("an unconfirmed private answer moved the node")
		}
		if got := bindTo(); got != "eth1" {
			t.Fatalf("rebinding on an unconfirmed answer = %v, want the last result eth1", got)
		}
	}

	// A public answer moves it back to the physical uplink.
	now = now.Add(serverDNSCacheTTL + time.Second)
	fakeResolvers(t, map[string]func(context.Context) ([]netip.Addr, error){cloudflare: answer(lanNode), mainland: answer(publicNode)})
	if BindingMatches(path, "en0") {
		t.Fatal("a public answer did not move the node back to the physical uplink")
	}
}

// Review D1 (cage-13, 2026-12-03): when the round's budget cuts a lookup
// short, two agreeing private answers are not final yet: a resolver still to
// answer could give a public address, which wins. The host keeps its last
// result and nothing is cached, so the next round asks again.
func TestCutPrivateAnswerIsNotCached(t *testing.T) {
	const a, b, c = "https://a.test/dns-query", "https://b.test/dns-query", "https://c.test/dns-query"
	servers := []string{a, b, c}
	oldNow := nowFunc
	now := time.Now()
	nowFunc = func() time.Time { return now }
	serverDNS.reset()
	t.Cleanup(func() { nowFunc = oldNow; serverDNS.reset() })
	slowPublic := func(ctx context.Context) ([]netip.Addr, error) {
		select {
		case <-time.After(400 * time.Millisecond):
			return []netip.Addr{publicNode}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	fakeResolvers(t, map[string]func(context.Context) ([]netip.Addr, error){a: answer(tailnetNode), b: answer(tailnetNode), c: slowPublic})
	key := dnsCacheKey("node.example.test", servers, false)
	lookup := func(budget time.Duration) dnsLookupResult {
		ctx, cancel := context.WithTimeout(context.Background(), budget)
		defer cancel()
		return serverDNS.lookup(ctx, "node.example.test", servers, nil, false, true)
	}

	// Cold: cut short with two private answers, nothing to keep.
	if res := lookup(100 * time.Millisecond); res.ok || len(res.addrs) != 0 {
		t.Fatalf("cut lookup gave %+v, want no result", res)
	}
	if _, cached := serverDNS.entries[key]; cached {
		t.Fatal("cut private answer was cached")
	}
	// With time for every resolver, the public answer wins and is cached.
	if res := lookup(2 * time.Second); !res.ok || !slices.Equal(res.addrs, []netip.Addr{publicNode}) {
		t.Fatalf("full lookup gave %+v, want the public address", res)
	}
	// After the cache period, a cut lookup keeps that public result and
	// leaves the cache as it was; it does not flip to the private address.
	now = now.Add(serverDNSCacheTTL + time.Second)
	before := serverDNS.entries[key]
	if res := lookup(100 * time.Millisecond); !res.ok || !slices.Equal(res.addrs, []netip.Addr{publicNode}) {
		t.Fatalf("cut lookup gave %+v, want the last public address", res)
	}
	if after := serverDNS.entries[key]; !slices.Equal(after.addrs, before.addrs) || after.expiresAt != before.expiresAt {
		t.Fatalf("cut lookup rewrote the cache: %+v, was %+v", after, before)
	}

	// A public answer by the time the round ends is final, and cached.
	serverDNS.reset()
	fakeResolvers(t, map[string]func(context.Context) ([]netip.Addr, error){a: answer(publicNode), b: hanging, c: hanging})
	if res := lookup(100 * time.Millisecond); !res.ok || !slices.Equal(res.addrs, []netip.Addr{publicNode}) {
		t.Fatalf("public answer gave %+v", res)
	}
	if entry, cached := serverDNS.entries[key]; !cached || !entry.hasResult {
		t.Fatal("public answer was not cached")
	}
	// Private answers every resolver gave within the round are cached too.
	serverDNS.reset()
	fakeResolvers(t, map[string]func(context.Context) ([]netip.Addr, error){a: answer(tailnetNode), b: answer(tailnetNode), c: answer(tailnetNode)})
	if res := lookup(time.Second); !res.ok || !slices.Equal(res.addrs, []netip.Addr{tailnetNode}) {
		t.Fatalf("agreed private answer gave %+v", res)
	}
	if entry, cached := serverDNS.entries[key]; !cached || !slices.Equal(entry.addrs, []netip.Addr{tailnetNode}) {
		t.Fatal("agreed private answer was not cached")
	}
}

// Review D2 (cage-13, 2026-12-03): a check that joins another round's lookup
// is not bound by that round's budget. When the other round runs out with
// nothing to keep, the joiner, with time left, asks itself; a lookup that
// really failed is not asked again.
func TestJoinedLookupOutlivesTheStartersBudget(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{}, 1)
	release := make(chan error, 1)
	mockHostNetworkWithDNSContext(t, roundTestIfaces, roundTestRoute, func(ctx context.Context, host string, _, _ []string, _ bool) ([]netip.Addr, error) {
		if calls.Add(1) > 1 {
			return []netip.Addr{tailnetNode}, nil
		}
		started <- struct{}{}
		select {
		case err := <-release:
			return nil, err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	servers := []string{"https://1.1.1.1/dns-query"}
	join := func(ctx context.Context) <-chan dnsLookupResult {
		out := make(chan dnsLookupResult, 1)
		go func() { out <- serverDNS.lookup(ctx, "join.example.test", servers, nil, false, true) }()
		return out
	}

	// The starter's round ends while the joiner, with 2 seconds, waits on it.
	starterCtx, cutStarter := context.WithCancel(context.Background())
	starter := join(starterCtx)
	<-started
	joinerCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	joiner := join(joinerCtx)
	time.Sleep(50 * time.Millisecond)
	cutStarter()
	if res := <-starter; res.ok {
		t.Fatalf("cut starter gave %+v, want no result", res)
	}
	res := <-joiner
	if !res.ok || !slices.Equal(res.addrs, []netip.Addr{tailnetNode}) || calls.Load() != 2 {
		t.Fatalf("joiner gave %+v after %d lookups, want its own answer", res, calls.Load())
	}

	// A lookup that failed, not cut short, is shared as it is.
	serverDNS.reset()
	calls.Store(0)
	starter = join(context.Background())
	<-started
	joiner = join(joinerCtx)
	time.Sleep(50 * time.Millisecond)
	release <- errors.New("connection refused")
	<-starter
	if res := <-joiner; res.ok || calls.Load() != 1 {
		t.Fatalf("joiner of a failed lookup gave %+v after %d lookups, want the failure and 1", res, calls.Load())
	}
}
