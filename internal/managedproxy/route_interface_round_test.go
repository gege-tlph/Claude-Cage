package managedproxy

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Review 1203b B1 (user 2026-12-03): node domains are resolved within one
// round's budget and can be cancelled. Everything here runs on fake
// interfaces and fake resolvers; nothing touches this computer's network.

var (
	roundTestIfaces = []hostInterface{
		{name: "en0", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.20/24")}},
		{name: "eth1", prefixes: []netip.Prefix{netip.MustParsePrefix("10.8.0.2/24")}},
		{name: "utun4", prefixes: []netip.Prefix{netip.MustParsePrefix("100.64.9.10/32")}},
	}
	tailnetNode = netip.MustParseAddr("100.78.102.7")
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

	input := []byte(testDoHConfig + `proxies:
  - {name: n1, type: http, server: h1.internal.example.cn, port: 8080}
  - {name: n2, type: http, server: h2.internal.example.cn, port: 8080}
  - {name: n3, type: http, server: h3.internal.example.cn, port: 8080}
  - {name: n4, type: http, server: h4.internal.example.cn, port: 8080}
  - {name: n5, type: http, server: h5.internal.example.cn, port: 8080}
  - {name: n6, type: http, server: h6.internal.example.cn, port: 8080}
`)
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
	input := []byte("interface-name: en0\n" + testDoHConfig + `proxies:
  - {name: n1, type: http, server: h1.internal.example.cn, port: 8080}
  - {name: n2, type: http, server: h2.internal.example.cn, port: 8080}
  - {name: n3, type: http, server: h3.internal.example.cn, port: 8080}
`)
	path := writeRuntime(t, input)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan bool, 1)
	go func() { done <- BindingMatchesFor(ctx, path, "en0") }()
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
		_, err := BindInterfaceFor(ctx, input, "en0")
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
