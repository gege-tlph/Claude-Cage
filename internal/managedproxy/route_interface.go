package managedproxy

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"
)

// serverDNSRoundBudget bounds all node lookups of one binding pass (a network
// monitor round, or a core start): a node not resolved by then keeps its last
// result for this round (review 1203b B1). Tests shorten it.
var serverDNSRoundBudget = 3 * time.Second

const (
	serverDNSLookupTimeout     = 2 * time.Second
	serverDNSCacheTTL          = 60 * time.Second
	serverDNSFailRetryInterval = 10 * time.Second
	serverDNSStaleMaxAge       = 5 * time.Minute
	serverDNSCacheMaxEntries   = 256
	serverDNSMaxConcurrency    = 4
)

var (
	tailscaleIPv4Prefix = netip.MustParsePrefix("100.64.0.0/10")
	tailscaleIPv6Prefix = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
	fakeIPPrefix        = netip.MustParsePrefix("198.18.0.0/15")

	errDNSNotFound = errors.New("dns name not found")
	// errUnconfirmedPrivate: a resolver answered with a private address that
	// no second resolver confirmed, and none answered with a public one. The
	// cache treats it like a timeout, so the node keeps its last result.
	// Internal like errDNSNotFound: it never reaches the interface.
	errUnconfirmedPrivate = errors.New("private node address not confirmed by a second resolver")

	// Non-macOS local container/VM bridges, hypervisor host-only networks, and
	// Windows virtual switches / mobile hotspot adapters (English & Chinese).
	// macOS virtual interfaces reuse macVirtualInterface / isVirtualMACInterface
	// from interface.go instead of duplicating that list here.
	localVirtualInterfacePattern = regexp.MustCompile(
		`(?i)^(?:docker.*|br-[0-9a-f]+|virbr.*|podman.*|cni.*|lxcbr.*|lxdbr.*|incusbr.*|mpqemubr.*|veth.*|flannel.*|cilium.*|cali.*|weave|kube-.*|nodelocaldns|vboxnet.*|vethernet \(.*|local area connection\*.*|本地连接\*.*|區域連線\*.*)$`,
	)
)

type hostInterface struct {
	name         string
	prefixes     []netip.Prefix
	localVirtual bool
}

// nodeDNSConfig mirrors the proxy core's own DNS settings from the runtime
// config (top-level ipv6, dns.proxy-server-nameserver, dns.default-nameserver,
// and dns.proxy-server-nameserver-policy) so host-side interface selection
// resolves node hostnames with the exact same audited DoH endpoints and
// address families as the core, without touching the host system resolver.
type nodeDNSConfig struct {
	ipv6               bool
	defaultResolvers   []string
	bootstrapResolvers []string
	policies           map[string][]string
}

func newNodeDNSConfig(ipv6 bool, proxyServers, defaultServers []string, rawPolicies map[string][]string) nodeDNSConfig {
	local := newLocalServers() // One read of this computer's addresses for all lists.
	cfg := nodeDNSConfig{
		ipv6:             ipv6,
		defaultResolvers: filterNodeDNS(proxyServers, &local),
	}
	if len(cfg.defaultResolvers) == 0 {
		cfg.defaultResolvers = filterNodeDNS(defaultServers, &local)
	}
	for _, s := range filterNodeDNS(defaultServers, &local) {
		if u, err := url.Parse(s); err == nil {
			if _, err := netip.ParseAddr(u.Hostname()); err == nil {
				cfg.bootstrapResolvers = append(cfg.bootstrapResolvers, s)
			}
		}
	}
	if len(cfg.bootstrapResolvers) == 0 {
		cfg.bootstrapResolvers = BootstrapDNSURLs()
	}
	if len(rawPolicies) > 0 {
		policies := make(map[string][]string, len(rawPolicies))
		for rawHost, servers := range rawPolicies {
			host := normalizeLookupHostname(rawHost)
			if host == "" {
				continue
			}
			if filtered := filterNodeDNS(servers, &local); len(filtered) > 0 {
				policies[host] = filtered
			}
		}
		if len(policies) > 0 {
			cfg.policies = policies
		}
	}
	return cfg
}

func extractNodeDNSConfigFromMap(config map[string]any) nodeDNSConfig {
	ipv6, _ := config["ipv6"].(bool)
	dnsMap, _ := config["dns"].(map[string]any)
	if dnsMap == nil {
		return nodeDNSConfig{ipv6: ipv6}
	}
	var policies map[string][]string
	if rawPolicies, ok := dnsMap["proxy-server-nameserver-policy"].(map[string]any); ok {
		policies = make(map[string][]string, len(rawPolicies))
		for k, v := range rawPolicies {
			policies[k] = anyToStringSlice(v)
		}
	}
	return newNodeDNSConfig(
		ipv6,
		anyToStringSlice(dnsMap["proxy-server-nameserver"]),
		anyToStringSlice(dnsMap["default-nameserver"]),
		policies,
	)
}

func anyToStringSlice(raw any) []string {
	switch v := raw.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		if v != "" {
			return []string{v}
		}
	}
	return nil
}

func (c nodeDNSConfig) resolversFor(host string) []string {
	if len(c.policies) > 0 {
		if servers := c.policies[host]; len(servers) > 0 {
			return servers
		}
	}
	return c.defaultResolvers
}

// Package-level hooks for deterministic cross-platform route selection tests.
var (
	listHostInterfaces = systemHostInterfaces
	probeRouteSourceIP = systemRouteSourceIP
	lookupServerIPs    = dohLookupServerIPs
	queryDoHServer     = querySingleDoHServer
	nowFunc            = time.Now
	dohTransport       = &http.Transport{
		Proxy:               nil,
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        16,
		IdleConnTimeout:     60 * time.Second,
		TLSHandshakeTimeout: serverDNSLookupTimeout,
	}
)

type dnsLookupResult struct {
	addrs []netip.Addr
	ok    bool // true when addrs is authoritative (including authoritative empty/NXDOMAIN) or within stale grace window
}

type dnsCacheEntry struct {
	addrs      []netip.Addr
	hasResult  bool
	resolvedAt time.Time
	expiresAt  time.Time
}

type dnsLookupCall struct {
	done chan struct{}
	res  dnsLookupResult
	// cut: the round that started the lookup ended before it had a final
	// answer, so res is that round's last result, not this lookup's.
	cut bool
}

type serverDNSCache struct {
	mu         sync.Mutex
	generation uint64
	entries    map[string]dnsCacheEntry
	inflight   map[string]*dnsLookupCall
}

var serverDNS = newServerDNSCache()

func newServerDNSCache() *serverDNSCache {
	return &serverDNSCache{
		entries:  map[string]dnsCacheEntry{},
		inflight: map[string]*dnsLookupCall{},
	}
}

func (c *serverDNSCache) reset() {
	c.mu.Lock()
	c.generation++
	c.entries = map[string]dnsCacheEntry{}
	c.mu.Unlock()
}

func dnsCacheKey(host string, servers []string, ipv6 bool) string {
	sorted := slices.Clone(servers)
	slices.Sort(sorted)
	v6 := "4"
	if ipv6 {
		v6 = "6"
	}
	return host + "\x00" + v6 + "\x00" + strings.Join(sorted, "\x00")
}

func (c *serverDNSCache) needsLookup(key string, retryFailed bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, pending := c.inflight[key]; pending {
		return false
	}
	entry, exists := c.entries[key]
	if !exists || !nowFunc().Before(entry.expiresAt) {
		return true
	}
	return retryFailed && !entry.hasResult
}

// lastResultLocked is what a node keeps when its lookup gave no usable answer
// this time: its last addresses up to serverDNSStaleMaxAge after they were
// resolved, else no result (inconclusive), never "no address".
func (c *serverDNSCache) lastResultLocked(key string, now time.Time) dnsLookupResult {
	if prev, ok := c.entries[key]; ok && prev.hasResult && len(prev.addrs) > 0 && now.Sub(prev.resolvedAt) < serverDNSStaleMaxAge {
		return dnsLookupResult{addrs: prev.addrs, ok: true}
	}
	return dnsLookupResult{}
}

// lookup resolves host once per cache period. ctx is the binding pass's: once
// it ends (the round's budget is spent, or the monitor stopped), no lookup
// starts or is waited for, and the host keeps its last result. A lookup cut
// short so is not cached; nor is a private answer it had by then, which a
// resolver yet to answer could still have overruled with a public one.
func (c *serverDNSCache) lookup(ctx context.Context, host string, servers, bootstrap []string, ipv6, retryFailed bool) dnsLookupResult {
	if len(servers) == 0 {
		return dnsLookupResult{addrs: nil, ok: true}
	}
	key := dnsCacheKey(host, servers, ipv6)
	c.mu.Lock()
	now := nowFunc()
	if entry, exists := c.entries[key]; exists && now.Before(entry.expiresAt) {
		if entry.hasResult || !retryFailed {
			c.mu.Unlock()
			return dnsLookupResult{addrs: entry.addrs, ok: entry.hasResult}
		}
	}
	if ctx.Err() != nil {
		res := c.lastResultLocked(key, now)
		c.mu.Unlock()
		return res
	}
	if call, pending := c.inflight[key]; pending {
		c.mu.Unlock()
		select {
		case <-call.done:
			if call.cut && !call.res.ok && ctx.Err() == nil {
				// The round that started it ran out with nothing to keep;
				// this one still has time, so it asks itself.
				return c.lookup(ctx, host, servers, bootstrap, ipv6, retryFailed)
			}
			return call.res
		case <-ctx.Done():
			c.mu.Lock()
			defer c.mu.Unlock()
			return c.lastResultLocked(key, nowFunc())
		}
	}
	gen := c.generation
	call := &dnsLookupCall{done: make(chan struct{})}
	c.inflight[key] = call
	c.mu.Unlock()

	rawAddrs, err := lookupServerIPs(ctx, host, servers, bootstrap, ipv6)
	sanitized := sanitizeResolvedIPs(rawAddrs)
	// Cut short by the round's budget or a stop, not a DNS failure. A private
	// answer by then is not final either: a public answer still to come wins.
	cut := ctx.Err() != nil && (err != nil || !slices.ContainsFunc(sanitized, publicNodeAddr))

	c.mu.Lock()
	now = nowFunc()
	if c.generation != gen {
		if cut {
			call.cut = true
		} else if err == nil {
			call.res = dnsLookupResult{addrs: sanitized, ok: true}
		} else if errors.Is(err, errDNSNotFound) {
			call.res = dnsLookupResult{addrs: nil, ok: true}
		}
		if c.inflight[key] == call {
			delete(c.inflight, key)
		}
		close(call.done)
		c.mu.Unlock()
		return call.res
	}
	if cut {
		// Keep the last result and leave the cache as it was, so the next
		// round asks again.
		call.res, call.cut = c.lastResultLocked(key, now), true
		if c.inflight[key] == call {
			delete(c.inflight, key)
		}
		close(call.done)
		c.mu.Unlock()
		return call.res
	}
	prev, hasPrev := c.entries[key]
	switch {
	case err == nil && len(sanitized) > 0:
		if !hasPrev {
			c.evictIfFullLocked(now)
		}
		c.entries[key] = dnsCacheEntry{
			addrs:      sanitized,
			hasResult:  true,
			resolvedAt: now,
			expiresAt:  now.Add(serverDNSCacheTTL),
		}
		call.res = dnsLookupResult{addrs: sanitized, ok: true}
	case errors.Is(err, errDNSNotFound):
		// Authoritative NXDOMAIN or empty NOERROR: do not renew stale IPs.
		if !hasPrev {
			c.evictIfFullLocked(now)
		}
		c.entries[key] = dnsCacheEntry{
			addrs:      nil,
			hasResult:  true,
			resolvedAt: now,
			expiresAt:  now.Add(serverDNSFailRetryInterval),
		}
		call.res = dnsLookupResult{addrs: nil, ok: true}
	case hasPrev && prev.hasResult && len(prev.addrs) > 0 && now.Sub(prev.resolvedAt) < serverDNSStaleMaxAge:
		// Transient DoH failure or timeout: preserve the last known addresses
		// up to serverDNSStaleMaxAge without resetting resolvedAt.
		c.entries[key] = dnsCacheEntry{
			addrs:      prev.addrs,
			hasResult:  true,
			resolvedAt: prev.resolvedAt,
			expiresAt:  now.Add(serverDNSFailRetryInterval),
		}
		call.res = dnsLookupResult{addrs: prev.addrs, ok: true}
	default:
		// Cold failure or stale grace window exhausted.
		if !hasPrev {
			c.evictIfFullLocked(now)
		}
		c.entries[key] = dnsCacheEntry{
			addrs:     nil,
			hasResult: false,
			expiresAt: now.Add(serverDNSFailRetryInterval),
		}
		call.res = dnsLookupResult{addrs: nil, ok: false}
	}
	if c.inflight[key] == call {
		delete(c.inflight, key)
	}
	close(call.done)
	c.mu.Unlock()
	return call.res
}

func (c *serverDNSCache) evictIfFullLocked(now time.Time) {
	if len(c.entries) < serverDNSCacheMaxEntries {
		return
	}
	for k, e := range c.entries {
		if !now.Before(e.expiresAt) {
			delete(c.entries, k)
		}
	}
	if len(c.entries) < serverDNSCacheMaxEntries {
		return
	}
	var oldestKey string
	var oldestTime time.Time
	first := true
	for k, e := range c.entries {
		if first || e.expiresAt.Before(oldestTime) {
			oldestKey, oldestTime, first = k, e.expiresAt, false
		}
	}
	if !first {
		delete(c.entries, oldestKey)
	}
}

func sanitizeResolvedIPs(addrs []netip.Addr) []netip.Addr {
	if len(addrs) == 0 {
		return nil
	}
	out := make([]netip.Addr, 0, len(addrs))
	for _, addr := range addrs {
		addr = addr.WithZone("").Unmap()
		if addr.IsValid() {
			out = append(out, addr)
		}
	}
	return out
}

type nodeInterfaceResolver struct {
	ifaces          []hostInterface
	hasCandidateNIC bool
	dnsConfig       nodeDNSConfig
	sources         map[netip.Addr]netip.Addr
	probed          map[netip.Addr]bool
	callResults     map[string]dnsLookupResult
}

func initNodeInterfaceResolver(physical string, dnsConfig nodeDNSConfig, resolver **nodeInterfaceResolver) *nodeInterfaceResolver {
	if *resolver == nil {
		ifaces, err := listHostInterfaces()
		if err != nil {
			ifaces = nil
		}
		*resolver = &nodeInterfaceResolver{
			ifaces:          ifaces,
			hasCandidateNIC: hasCandidateDNSInterface(ifaces, physical),
			dnsConfig:       dnsConfig,
			sources:         map[netip.Addr]netip.Addr{},
			probed:          map[netip.Addr]bool{},
			callResults:     map[string]dnsLookupResult{},
		}
	}
	return *resolver
}

func (r *nodeInterfaceResolver) routeSource(target netip.Addr) (netip.Addr, bool) {
	if r.probed[target] {
		src := r.sources[target]
		return src, src.IsValid()
	}
	r.probed[target] = true
	src, ok := probeRouteSourceIP(target)
	if ok && src.IsValid() {
		r.sources[target] = src
		return src, true
	}
	return netip.Addr{}, false
}

func (r *nodeInterfaceResolver) hasActiveCandidateInterface(name, physical string) bool {
	if name == "" || name == physical {
		return false
	}
	for _, iface := range r.ifaces {
		if iface.name == name {
			return isCandidateDNSInterface(iface, physical)
		}
	}
	return false
}

func (r *nodeInterfaceResolver) lookupHost(ctx context.Context, host string, retryFailed bool) dnsLookupResult {
	if res, ok := r.callResults[host]; ok {
		return res
	}
	servers := r.dnsConfig.resolversFor(host)
	res := serverDNS.lookup(ctx, host, servers, r.dnsConfig.bootstrapResolvers, r.dnsConfig.ipv6, retryFailed)
	r.callResults[host] = res
	return res
}

// prefetchNodeHosts resolves any uncached direct domain servers with bounded
// concurrency and stores results in resolver.callResults so subsequent per-node
// resolution in the same BindInterface / BindingMatches call never re-queries
// a host (including failed hosts). Once ctx ends, the hosts left keep their
// last results.
func prefetchNodeHosts(ctx context.Context, servers []string, physical string, dnsConfig nodeDNSConfig, resolver **nodeInterfaceResolver, retryFailed bool) {
	var unique []string
	seen := map[string]bool{}
	for _, server := range servers {
		if _, ok := parseLiteralServerIP(server); ok {
			continue
		}
		host := normalizeLookupHostname(server)
		if host == "" || seen[host] || len(dnsConfig.resolversFor(host)) == 0 {
			continue
		}
		seen[host] = true
		unique = append(unique, host)
	}
	if len(unique) == 0 {
		return
	}
	r := initNodeInterfaceResolver(physical, dnsConfig, resolver)
	if !r.hasCandidateNIC {
		return
	}
	var uncached []string
	for _, host := range unique {
		if _, done := r.callResults[host]; done {
			continue
		}
		key := dnsCacheKey(host, dnsConfig.resolversFor(host), dnsConfig.ipv6)
		if serverDNS.needsLookup(key, retryFailed) {
			uncached = append(uncached, host)
		}
	}
	if len(uncached) <= 1 {
		return
	}
	results := make([]dnsLookupResult, len(uncached))
	workers := min(len(uncached), serverDNSMaxConcurrency)
	jobs := make(chan int, len(uncached))
	for i := range uncached {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				host := uncached[idx]
				results[idx] = serverDNS.lookup(ctx, host, dnsConfig.resolversFor(host), dnsConfig.bootstrapResolvers, dnsConfig.ipv6, retryFailed)
			}
		}()
	}
	wg.Wait()
	for i, host := range uncached {
		r.callResults[host] = results[i]
	}
}

func resolveNodeInterface(ctx context.Context, server, dialerProxy, physical string, dnsConfig nodeDNSConfig, resolver **nodeInterfaceResolver, retryFailed bool) (string, bool) {
	// A chained hop dials through its upstream proxy rather than directly from
	// the host network stack, so host interface routing only applies to direct hops.
	if strings.TrimSpace(dialerProxy) != "" {
		return "", false
	}
	if dst, ok := parseLiteralServerIP(server); ok {
		if !needsRouteInterfaceLookup(dst) {
			return "", false
		}
		r := initNodeInterfaceResolver(physical, dnsConfig, resolver)
		if len(r.ifaces) == 0 {
			return "", false
		}
		return selectNodeRouteInterface(dst, physical, r.ifaces, r.routeSource), false
	}
	host := normalizeLookupHostname(server)
	if host == "" || len(dnsConfig.resolversFor(host)) == 0 {
		return "", false
	}
	r := initNodeInterfaceResolver(physical, dnsConfig, resolver)
	if !r.hasCandidateNIC {
		return "", false
	}
	res := r.lookupHost(ctx, host, retryFailed)
	if !res.ok {
		return "", true
	}
	return selectHostRouteInterface(res.addrs, physical, r.ifaces, r.routeSource), false
}

// domainServer: the node's server is a name the host would have to resolve,
// not an address.
func domainServer(server string) bool {
	if _, literal := parseLiteralServerIP(server); literal {
		return false
	}
	return normalizeLookupHostname(server) != ""
}

// NodeScope is what the host resolves direct node domains for, besides the
// environment's route (the CAGE group).
type NodeScope struct {
	// AccountRoutes are the account routes in use (AccountRouteID).
	AccountRoutes []string
	// Tested are the nodes, by ID, a latency test is about to measure: the
	// test names them, so they count for that one check and binding.
	Tested []string
}

// nodesInUse names the proxies of a runtime config that something dials, the
// only ones whose domains the host resolves (review 1203b B2):
//   - the environment's route, from the CAGE group through every hop and
//     前置 group (all of its candidates);
//   - each account route in use (AccountRouteID), from its rule;
//   - each node a latency test measures (scope.Tested), with its hops;
//   - every node reached so, also through its own credential: RelayEndpoint
//     (Ferry's relay fetch, updates) and the exit checks dial a route node
//     that way, which can be a direct copy of it (route-<id>).
//
// Other nodes of the subscriptions are not resolved.
func nodesInUse(proxies, groups []map[string]any, rules []string, scope NodeScope) map[string]bool {
	dialers := map[string]string{}
	for _, proxy := range proxies {
		if name, _ := proxy["name"].(string); name != "" {
			dialer, _ := proxy["dialer-proxy"].(string)
			dialers[name] = strings.TrimSpace(dialer)
		}
	}
	members := map[string][]string{}
	for _, group := range groups {
		if name, _ := group["name"].(string); name != "" {
			members[name] = anyToStringSlice(group["proxies"])
		}
	}
	targets := map[string]string{}
	for _, rule := range rules {
		fields := strings.Split(rule, ",")
		if len(fields) == 3 && strings.TrimSpace(fields[0]) == "IN-USER" {
			targets[strings.TrimSpace(fields[1])] = strings.TrimSpace(fields[2])
		}
	}
	used := map[string]bool{}
	visited := map[string]bool{}
	var visit func(string)
	visit = func(name string) {
		if name == "" || visited[name] {
			return
		}
		visited[name] = true
		if list, group := members[name]; group {
			for _, member := range list {
				visit(member)
			}
			return
		}
		dialer, proxy := dialers[name]
		if !proxy {
			return
		}
		used[name] = true
		visit(dialer)
		visit(targets[nodeUser(name)])
	}
	visit(Group)
	for _, route := range scope.AccountRoutes {
		visit(targets[nodeUser(route)])
	}
	for _, node := range scope.Tested {
		visit(node)
	}
	return used
}

// runtimeNodesInUse is nodesInUse for a runtime config read as a generic map.
func runtimeNodesInUse(config map[string]any, scope NodeScope) map[string]bool {
	asMaps := func(raw any) []map[string]any {
		list, _ := raw.([]any)
		out := make([]map[string]any, 0, len(list))
		for _, item := range list {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	return nodesInUse(asMaps(config["proxies"]), asMaps(config["proxy-groups"]), anyToStringSlice(config["rules"]), scope)
}

// accountRoutesBeside are the account routes in use that the last apply saved
// with the store beside a runtime config (Store.AccountRoutes).
func accountRoutesBeside(configPath string) []string {
	b, err := os.ReadFile(filepath.Join(filepath.Dir(configPath), "sources.json"))
	if err != nil {
		return nil
	}
	var saved struct {
		AccountRoutes []string `json:"account_routes"`
	}
	if json.Unmarshal(b, &saved) != nil {
		return nil
	}
	return saved.AccountRoutes
}

func normalizeLookupHostname(server string) string {
	host := strings.TrimSpace(server)
	if host == "" || strings.HasPrefix(host, "[") || strings.ContainsAny(host, " \t\r\n/:") {
		return ""
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return ""
	}
	// Reject malformed/unusable literal IP strings (e.g. loopback/link-local)
	// that parseLiteralServerIP intentionally excluded.
	if _, err := netip.ParseAddr(host); err == nil || legacyIPv4(host).IsValid() {
		return ""
	}
	return host
}

func hasCandidateDNSInterface(ifaces []hostInterface, physical string) bool {
	for _, iface := range ifaces {
		if isCandidateDNSInterface(iface, physical) {
			return true
		}
	}
	return false
}

// isCandidateDNSInterface gates domain-based node DoH resolution: only when
// another active interface is either a Tailscale interface or a non-virtual,
// non-fake-IP private-subnet interface (such as WireGuard, ZeroTier, or a
// secondary private LAN NIC). Local container/VM bridges and host Fake-IP
// proxy TUNs (198.18.0.0/15) are excluded.
func isCandidateDNSInterface(iface hostInterface, physical string) bool {
	if iface.name == "" || iface.name == physical {
		return false
	}
	if hasFakeIPAddr(iface) {
		return false
	}
	if hasTailscaleAddr(iface) {
		return true
	}
	if isLocalVirtualInterface(iface) {
		return false
	}
	return hasDirectPrivateSubnet(iface)
}

func hasFakeIPAddr(iface hostInterface) bool {
	for _, pf := range iface.prefixes {
		if fakeIPPrefix.Contains(pf.Addr()) {
			return true
		}
	}
	return false
}

func hasTailscaleAddr(iface hostInterface) bool {
	for _, pf := range iface.prefixes {
		if isTailscaleAddr(pf.Addr()) {
			return true
		}
	}
	return false
}

func hasDirectPrivateSubnet(iface hostInterface) bool {
	for _, pf := range iface.prefixes {
		addr := pf.Addr()
		if addr.IsPrivate() && pf.Bits() > 0 && pf.Bits() < addr.BitLen() {
			return true
		}
	}
	return false
}

func isLocalVirtualInterface(iface hostInterface) bool {
	return iface.localVirtual || isLocalVirtualInterfaceName(iface.name)
}

func isLocalVirtualInterfaceName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	// Reuse macVirtualInterface from interface.go (keeping utun* eligible when
	// it carries a non-fake-IP VPN private subnet or Tailscale address).
	if isVirtualMACInterface(lower) && !strings.HasPrefix(lower, "utun") {
		return true
	}
	if localVirtualInterfacePattern.MatchString(lower) {
		return true
	}
	return strings.Contains(lower, "vmware network adapter vmnet") ||
		strings.Contains(lower, "virtualbox host-only")
}

func selectHostRouteInterface(addrs []netip.Addr, physical string, ifaces []hostInterface, routeSource func(netip.Addr) (netip.Addr, bool)) string {
	if len(addrs) == 0 {
		return ""
	}
	chosen := ""
	for _, raw := range addrs {
		dst := raw.WithZone("").Unmap()
		if !dst.IsValid() || dst.IsLoopback() || dst.IsUnspecified() || dst.IsLinkLocalUnicast() || dst.IsMulticast() {
			return ""
		}
		if !needsRouteInterfaceLookup(dst) {
			return ""
		}
		src, ok := routeSource(dst)
		if !ok || !src.IsValid() || src.IsLoopback() || src.IsUnspecified() {
			// Unroutable address family (e.g. AAAA on an IPv4-only host): ignore
			// this record unless no other resolved IP yields a valid route.
			continue
		}
		matched, found := findInterfaceByAddr(ifaces, src)
		if found && matched.name == physical {
			return ""
		}
		if !found || !isCandidateDNSInterface(matched, physical) {
			return ""
		}
		iface := selectNodeRouteInterface(dst, physical, ifaces, routeSource)
		if iface == "" {
			return ""
		}
		if chosen == "" {
			chosen = iface
		} else if chosen != iface {
			return ""
		}
	}
	return chosen
}

// dohLookupServerIPs resolves host using the proxy core's audited HTTPS DoH
// endpoints (never falling back to the host system resolver). When ipv6 is
// false (matching Mihomo's default ipv6: false), only A records are queried;
// when ipv6 is true, both A and AAAA are queried. ctx ends it early.
func dohLookupServerIPs(ctx context.Context, host string, servers, bootstrap []string, ipv6 bool) ([]netip.Addr, error) {
	if len(servers) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, serverDNSLookupTimeout)
	defer cancel()
	qtypes := []uint16{dns.TypeA}
	if ipv6 {
		qtypes = []uint16{dns.TypeA, dns.TypeAAAA}
	}
	type familyResult struct {
		addrs []netip.Addr
		err   error
	}
	results := make([]familyResult, len(qtypes))
	if len(qtypes) == 1 {
		results[0].addrs, results[0].err = queryDoHFamily(ctx, host, qtypes[0], servers, bootstrap)
	} else {
		var wg sync.WaitGroup
		wg.Add(len(qtypes))
		for i, qt := range qtypes {
			go func(idx int, qtype uint16) {
				defer wg.Done()
				results[idx].addrs, results[idx].err = queryDoHFamily(ctx, host, qtype, servers, bootstrap)
			}(i, qt)
		}
		wg.Wait()
	}
	var combined []netip.Addr
	allNotFound := true
	var firstErr error
	for _, r := range results {
		if r.err == nil && len(r.addrs) > 0 {
			combined = append(combined, r.addrs...)
			allNotFound = false
			continue
		}
		if !errors.Is(r.err, errDNSNotFound) {
			allNotFound = false
			if firstErr == nil && r.err != nil {
				firstErr = r.err
			}
		}
	}
	if len(combined) > 0 {
		return combined, nil
	}
	if allNotFound {
		return nil, errDNSNotFound
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return nil, errors.New("节点 DoH 解析失败")
}

// publicNodeAddr: addr is a public unicast address. Everything else counts as
// private for a node's answer: RFC 1918, CGNAT 100.64/10 (Tailscale),
// link-local, ULA, loopback, unspecified, multicast and the fake-IP range.
func publicNodeAddr(addr netip.Addr) bool {
	addr = addr.WithZone("").Unmap()
	return addr.IsValid() && addr.IsGlobalUnicast() && !addr.IsPrivate() &&
		!tailscaleIPv4Prefix.Contains(addr) && !tailscaleIPv6Prefix.Contains(addr) && !fakeIPPrefix.Contains(addr)
}

// familyAnswers gathers one record type's answers from a node domain's
// resolvers. Which resolver answers first must not decide the node's route
// (review 1203b B2):
//   - a public answer from any resolver is used at once: a public address
//     keeps the node on the physical uplink whatever the others say;
//   - a private address is used only when two resolvers gave that same
//     address, and no resolver gave a public one;
//   - a private answer alone, or two that differ, is errUnconfirmedPrivate:
//     the node keeps its last result.
//
// With a single resolver configured, its answer stands: there is no second
// one to ask, and the core uses that same answer.
type familyAnswers struct {
	need   int // resolvers that must give the same private address
	public []netip.Addr
	votes  map[netip.Addr]int
	order  []netip.Addr // private addresses in the order first given
}

func newFamilyAnswers(resolvers int) *familyAnswers {
	return &familyAnswers{need: min(2, max(resolvers, 1)), votes: map[netip.Addr]int{}}
}

// add counts one resolver's answer and says whether it was public.
func (a *familyAnswers) add(addrs []netip.Addr) bool {
	seen := map[netip.Addr]bool{}
	for _, addr := range addrs {
		addr = addr.WithZone("").Unmap()
		if !addr.IsValid() || seen[addr] {
			continue
		}
		seen[addr] = true
		if publicNodeAddr(addr) {
			a.public = append(a.public, addr)
			continue
		}
		if a.votes[addr] == 0 {
			a.order = append(a.order, addr)
		}
		a.votes[addr]++
	}
	return len(a.public) > 0
}

// result decides on the answers given so far.
func (a *familyAnswers) result() ([]netip.Addr, bool) {
	if len(a.public) > 0 {
		return a.public, true
	}
	var confirmed []netip.Addr
	for _, addr := range a.order {
		if a.votes[addr] >= a.need {
			confirmed = append(confirmed, addr)
		}
	}
	return confirmed, len(confirmed) > 0
}

func queryDoHFamily(ctx context.Context, host string, qtype uint16, servers, bootstrap []string) ([]netip.Addr, error) {
	q := new(dns.Msg)
	q.SetQuestion(dns.Fqdn(host), qtype)
	wire, err := q.Pack()
	if err != nil {
		return nil, errDNSNotFound
	}
	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	type serverResult struct {
		addrs []netip.Addr
		err   error
	}
	ch := make(chan serverResult, len(servers))
	// Read once: the queries left running after a public answer end with
	// reqCtx, after this returns.
	query := queryDoHServer
	for _, server := range servers {
		go func(endpoint string) {
			addrs, err := query(reqCtx, endpoint, bootstrap, q, wire)
			ch <- serverResult{addrs: addrs, err: err}
		}(server)
	}
	answers := newFamilyAnswers(len(servers))
	var firstErr error
	sawNotFound := false
	// Every resolver is waited for unless one answers with a public address:
	// a later public answer would change a private result.
	waiting := len(servers)
collect:
	for waiting > 0 {
		select {
		case <-ctx.Done():
			break collect
		case res := <-ch:
			waiting--
			if res.err == nil && len(res.addrs) > 0 {
				if answers.add(res.addrs) {
					break collect
				}
				continue
			}
			if errors.Is(res.err, errDNSNotFound) {
				sawNotFound = true
			} else if firstErr == nil && res.err != nil {
				firstErr = res.err
			}
		}
	}
	cancel()
	if addrs, ok := answers.result(); ok {
		return addrs, nil
	}
	if len(answers.order) > 0 {
		return nil, errUnconfirmedPrivate
	}
	if sawNotFound {
		return nil, errDNSNotFound
	}
	if firstErr != nil {
		return nil, firstErr
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, errors.New("节点 DoH 解析失败")
}

func dohHTTPClient() *http.Client {
	return &http.Client{
		Transport: dohTransport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("DNS redirect refused")
		},
	}
}

func querySingleDoHServer(ctx context.Context, server string, bootstrap []string, q *dns.Msg, wire []byte) ([]netip.Addr, error) {
	u, err := url.Parse(server)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return nil, errors.New("节点 DoH 地址无效")
	}
	client := dohHTTPClient()
	reqURL := server
	reqHost := ""
	if _, err := netip.ParseAddr(u.Hostname()); err != nil {
		// Bootstrap domain-named DoH endpoints via numeric bootstrap DoH so
		// host system DNS is never consulted.
		if len(bootstrap) == 0 {
			bootstrap = BootstrapDNSURLs()
		}
		ip, err := resolveInfrastructureWith(ctx, u.Hostname(), client, bootstrap)
		if err != nil {
			return nil, err
		}
		tr := dohTransport.Clone()
		if tr.TLSClientConfig == nil {
			tr.TLSClientConfig = &tls.Config{}
		} else {
			tr.TLSClientConfig = tr.TLSClientConfig.Clone()
		}
		tr.TLSClientConfig.ServerName = u.Hostname()
		tr.DisableKeepAlives = true
		client = &http.Client{
			Transport: tr,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("DNS redirect refused")
			},
		}
		pinned := *u
		reqHost = u.Host
		if port := u.Port(); port != "" {
			pinned.Host = net.JoinHostPort(ip.String(), port)
		} else {
			pinned.Host = ip.String()
		}
		reqURL = pinned.String()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(wire))
	if err != nil {
		return nil, err
	}
	if reqHost != "" {
		req.Host = reqHost
	}
	req.Header.Set("Content-Type", "application/dns-message")
	req.Header.Set("Accept", "application/dns-message")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 65536))
	if err != nil || resp.StatusCode != http.StatusOK {
		return nil, errors.New("节点 DoH HTTP 响应无效")
	}
	var answer dns.Msg
	if answer.Unpack(body) != nil || answer.Id != q.Id || !answer.Response || answer.Truncated ||
		len(answer.Question) != 1 || !strings.EqualFold(answer.Question[0].Name, q.Question[0].Name) ||
		answer.Question[0].Qtype != q.Question[0].Qtype || answer.Question[0].Qclass != dns.ClassINET {
		return nil, errors.New("节点 DoH 消息格式无效")
	}
	if answer.Rcode == dns.RcodeNameError {
		return nil, errDNSNotFound
	}
	if answer.Rcode != dns.RcodeSuccess {
		return nil, errors.New("节点 DoH 返回错误状态码")
	}
	var out []netip.Addr
	for _, rr := range answer.Answer {
		switch rec := rr.(type) {
		case *dns.A:
			if q.Question[0].Qtype == dns.TypeA {
				if ip, ok := netip.AddrFromSlice(rec.A); ok {
					out = append(out, ip.WithZone("").Unmap())
				}
			}
		case *dns.AAAA:
			if q.Question[0].Qtype == dns.TypeAAAA {
				if ip, ok := netip.AddrFromSlice(rec.AAAA); ok {
					out = append(out, ip.WithZone("").Unmap())
				}
			}
		}
	}
	if len(out) == 0 {
		return nil, errDNSNotFound
	}
	return out, nil
}

func parseLiteralServerIP(server string) (netip.Addr, bool) {
	host := strings.TrimSpace(server)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		addr = legacyIPv4(host)
		if !addr.IsValid() {
			return netip.Addr{}, false
		}
	}
	addr = addr.WithZone("").Unmap()
	if !addr.IsValid() || addr.IsLoopback() || addr.IsUnspecified() || addr.IsLinkLocalUnicast() || addr.IsMulticast() {
		return netip.Addr{}, false
	}
	return addr, true
}

func isTailscaleAddr(addr netip.Addr) bool {
	return tailscaleIPv4Prefix.Contains(addr) || tailscaleIPv6Prefix.Contains(addr)
}

func needsRouteInterfaceLookup(dst netip.Addr) bool {
	return isTailscaleAddr(dst) || dst.IsPrivate()
}

func selectNodeRouteInterface(dst netip.Addr, physical string, ifaces []hostInterface, routeSource func(netip.Addr) (netip.Addr, bool)) string {
	if !needsRouteInterfaceLookup(dst) {
		return ""
	}
	src, ok := routeSource(dst)
	if !ok || !src.IsValid() || src.IsLoopback() || src.IsUnspecified() {
		return ""
	}
	matched, found := findInterfaceByAddr(ifaces, src)
	if !found || matched.name == "" || matched.name == physical {
		return ""
	}
	// Tailscale/CGNAT peers (100.64.0.0/10 and fd7a:115c:a1e0::/48) typically
	// sit on a /32 or /128 tunnel interface, so validate that both destination
	// and chosen source address belong to the same tailnet range. A host VPN or
	// Clash TUN carrying a non-tailnet address (such as 198.18.0.1) is rejected
	// even if it owns the default route.
	if tailscaleIPv4Prefix.Contains(dst) && tailscaleIPv4Prefix.Contains(src) {
		return matched.name
	}
	if tailscaleIPv6Prefix.Contains(dst) && tailscaleIPv6Prefix.Contains(src) {
		return matched.name
	}
	// For RFC 1918 / ULA private addresses, only honor a non-physical interface
	// when the destination falls inside one of that interface's own directly
	// attached subnets (e.g. secondary LAN NIC or WireGuard/ZeroTier subnet),
	// never a 0.0.0.0/0 default-route capture.
	if dst.IsPrivate() {
		for _, pf := range matched.prefixes {
			if pf.Addr().Is4() == dst.Is4() && pf.Bits() > 0 && pf.Bits() < pf.Addr().BitLen() && pf.Contains(dst) {
				return matched.name
			}
		}
	}
	return ""
}

func findInterfaceByAddr(ifaces []hostInterface, addr netip.Addr) (hostInterface, bool) {
	for _, iface := range ifaces {
		for _, pf := range iface.prefixes {
			if pf.Addr() == addr {
				return iface, true
			}
		}
	}
	return hostInterface{}, false
}

func systemHostInterfaces() ([]hostInterface, error) {
	ifaces, addrsOf, err := hostInterfaces()
	if err != nil {
		return nil, err
	}
	out := make([]hostInterface, 0, len(ifaces))
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || iface.Name == "" {
			continue
		}
		addrs, err := addrsOf(iface)
		if err != nil {
			continue
		}
		var prefixes []netip.Prefix
		for _, addr := range addrs {
			switch a := addr.(type) {
			case *net.IPNet:
				ip, ok := netip.AddrFromSlice(a.IP)
				if !ok {
					continue
				}
				ones, bits := a.Mask.Size()
				if bits == 32 {
					ip = ip.Unmap()
				}
				if pf := netip.PrefixFrom(ip.WithZone(""), ones); pf.IsValid() {
					prefixes = append(prefixes, pf)
				}
			case *net.IPAddr:
				ip, ok := netip.AddrFromSlice(a.IP)
				if !ok {
					continue
				}
				ip = ip.WithZone("").Unmap()
				if pf := netip.PrefixFrom(ip, ip.BitLen()); pf.IsValid() {
					prefixes = append(prefixes, pf)
				}
			}
		}
		if len(prefixes) > 0 {
			out = append(out, hostInterface{
				name:         iface.Name,
				prefixes:     prefixes,
				localVirtual: isOSLocalVirtualInterface(iface.Name),
			})
		}
	}
	return out, nil
}

// systemRouteSourceIP queries the OS routing table (including Windows IP Helper
// routes, macOS scoped routes, and Linux policy routing tables such as
// Tailscale's table 52) without sending any packets on the wire.
func systemRouteSourceIP(dst netip.Addr) (netip.Addr, bool) {
	network := "udp4"
	if dst.Is6() {
		network = "udp6"
	}
	conn, err := net.DialUDP(network, nil, &net.UDPAddr{IP: dst.AsSlice(), Port: 9})
	if err != nil {
		return netip.Addr{}, false
	}
	defer conn.Close()
	local, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || local == nil {
		return netip.Addr{}, false
	}
	src, ok := netip.AddrFromSlice(local.IP)
	if !ok {
		return netip.Addr{}, false
	}
	return src.WithZone("").Unmap(), true
}
