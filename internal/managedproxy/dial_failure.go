package managedproxy

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"go.yaml.in/yaml/v3"
)

// The core accepts a local connection before it dials the node, so whatever
// stops it from reaching the node looks the same to the caller: a connection
// that closes or stays silent. The reason is only in the core's log. Each
// failed dial is classified by the step it stopped at, in the order the core
// takes them.
const (
	// Leaving this machine through the network interface the core is bound to.
	DialStageBind = "bind"
	// Finding the node's address.
	DialStageResolve = "resolve"
	// Reaching the node's port.
	DialStageConnect = "connect"
	// Being accepted by the node: TLS, REALITY or the protocol's own sign-in.
	DialStageHandshake = "handshake"
)

// The answers of an HTTP or SOCKS5 node that opens no tunnel. Some proxies
// answer that way for a single website, and the log is shared with the
// environment's own requests: such a record can say why a request was cut off
// in its handshake, but nothing about one that timed out.
const (
	DialCauseProxyAuth   = "proxy-auth"   // the user name or password
	DialCauseProxyLimit  = "proxy-limit"  // HTTP 429
	DialCauseProxyDenied = "proxy-denied" // HTTP 403
)

// ProxyAnswered: Cause is one of the DialCauseProxy words.
func (f DialFailure) ProxyAnswered() bool { return strings.HasPrefix(f.Cause, "proxy-") }

// The hop of the applied route a failure belongs to.
const (
	RouteHopSingle = "single"
	RouteHopRelay  = "relay"
	RouteHopExit   = "exit"
)

// DialFailure is why the core could not reach a node. Stage and Cause are
// fixed words, never text from the log; Hop is empty when the log does not
// name exactly one hop of the applied route. DomainServer means the core
// identified a domain as the node endpoint, including a failed peer lookup.
type DialFailure struct {
	Stage        string
	Cause        string
	Hop          string
	DomainServer bool
}

// DialFailureMarker prefixes the proxy log record that carries a classified
// failure. Only fixed words follow it, so it survives diagnostic redaction
// while node names and addresses do not.
const DialFailureMarker = "cage-dial-failure="

func (f DialFailure) marker() string {
	marker := DialFailureMarker + f.Stage + "/" + f.Cause
	if f.Hop != "" {
		marker += " hop=" + f.Hop
	}
	if f.DomainServer {
		marker += " server=domain"
	}
	return marker
}

// ParseDialFailure reads a record written by CoreLogStream.
func ParseDialFailure(message string) (DialFailure, bool) {
	rest, ok := strings.CutPrefix(message, DialFailureMarker)
	if !ok {
		return DialFailure{}, false
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return DialFailure{}, false
	}
	stage, cause, ok := strings.Cut(fields[0], "/")
	failure := DialFailure{Stage: stage, Cause: cause}
	for _, field := range fields[1:] {
		if hop, found := strings.CutPrefix(field, "hop="); found {
			failure.Hop = hop
		}
		failure.DomainServer = failure.DomainServer || field == "server=domain"
	}
	// Old streams also tagged DNS lookups for websites reached through the
	// tunnel. Only records with node-domain evidence can identify a failed peer.
	if stage == DialStageResolve && !failure.DomainServer {
		return DialFailure{}, false
	}
	return failure, ok
}

const realityFailure = `reality\b[\s:]*(?:authentication|auth|verification)\s+failed`

var (
	// "[TCP] dial <group> (match <rule>) <source> --> <target> error: <cause>".
	dialFailureLine = regexp.MustCompile(`\[(TCP|UDP)\] dial (\S+).*? error: (.*)$`)
	// Mihomo's outbounds wrap dial failures as "<server:port> connect error:
	// <cause>"; through dialer-proxy the relay's endpoint is the innermost one.
	dialFailureEndpoint = regexp.MustCompile(`^(\S+) connect error:\s*`)
	peerLookup          = regexp.MustCompile(`(?i)^resolve endpoint domain(?: for peer [0-9]+)?:`)
	realityFailureLine  = regexp.MustCompile(`(?i)\b` + realityFailure)
)

// The first rule that matches the cause decides. The operating system's own
// words differ between platforms, and Windows gives them in the system's
// language when it has no English ones, so the frequent failures are listed
// in both and the system call that failed ("bind:") decides where it can.
var dialFailureRules = []struct {
	pattern      *regexp.Regexp
	stage, cause string
}{
	// HTTP CONNECT and wrapped outbounds report redirects differently.
	{regexp.MustCompile(`(?i)^(?:can not connect remote err code|unexpected status): 302\b`), DialStageHandshake, "http-302"},
	{regexp.MustCompile(`(?i)^(?:HTTP need auth|SOCKS need auth|rejected username/password)\b`), DialStageHandshake, DialCauseProxyAuth},
	{regexp.MustCompile(`(?i)^can not connect remote err code: 429\b`), DialStageHandshake, DialCauseProxyLimit},
	{regexp.MustCompile(`(?i)^can not connect remote err code: 403\b`), DialStageHandshake, DialCauseProxyDenied},
	// A returned host key can contain ECH or EOF as part of its Base64.
	{regexp.MustCompile(`(?i)\b(?:host key mismatch|host key verification failed|no common algorithm for host key)\b`), DialStageHandshake, "host-key"},
	{realityFailureLine, DialStageHandshake, "reality"},
	// Go's TLS: "EncryptedClientHelloConfigList contains no valid configs",
	// "server rejected ECH" and other ECH failures.
	{regexp.MustCompile(`EncryptedClientHello|\bECH\b`), DialStageHandshake, "ech"},

	{regexp.MustCompile(`(?i)couldn't find ip|no such host`), DialStageResolve, "not-found"},
	{regexp.MustCompile(`(?i)dns resolve failed|all DNS requests failed`), DialStageResolve, "unavailable"},
	{peerLookup, DialStageResolve, "unavailable"},

	{regexp.MustCompile(`(?i)no such device|interface not found|no such network interface|addr not found`), DialStageBind, "interface-missing"},
	// With the interface chosen but no source address the system can use,
	// Windows answers 10049 to connect rather than to bind (issue 1106).
	{regexp.MustCompile(`(?i)can(?:no|')t assign requested address|requested address is not valid in its context|在其上下文中，该请求的地址无效`), DialStageBind, "address-unavailable"},
	{regexp.MustCompile(`\bbind: `), DialStageBind, "refused"},

	{regexp.MustCompile(`(?i)connection refused|actively refused|积极拒绝`), DialStageConnect, "refused"},
	{regexp.MustCompile(`(?i)network is unreachable|no route to host|unreachable network|unreachable host|无法连接的网络|无法连接的主机`), DialStageConnect, "unreachable"},
	{regexp.MustCompile(`(?i)i/o timeout|operation timed out|did not properly respond|没有正确答复`), DialStageConnect, "timeout"},
	{regexp.MustCompile(`(?i)connection reset|forcibly closed|强迫关闭`), DialStageConnect, "reset"},

	{regexp.MustCompile(`(?i)x509: |failed to verify certificate|bad certificate`), DialStageHandshake, "certificate"},
	{regexp.MustCompile(`(?i)first record does not look like a TLS handshake`), DialStageHandshake, "not-tls"},
	{regexp.MustCompile(`(?i)authentication failed|auth failed|unauthorized`), DialStageHandshake, "rejected"},
	{regexp.MustCompile(`(?i)\btls: |remote error: `), DialStageHandshake, "tls"},
	// The port answered, or the protocol has no connection to open first, and
	// the handshake then got no reply in time.
	{regexp.MustCompile(`(?i)context deadline exceeded`), DialStageHandshake, "timeout"},
	// The core may report a session failure without naming a hop. This
	// alone cannot distinguish authentication from a broken relay path.
	{regexp.MustCompile(`(?i)failed to create session: (?:use of closed network connection|EOF|write tcp .*: broken pipe)\b`), DialStageHandshake, "session-closed"},
	{regexp.MustCompile(`\bEOF\b`), DialStageHandshake, "closed"},
}

// ClassifyDialFailure reads one line of the core's log. It reports false for
// lines that are not a failed dial and for causes it does not know.
func ClassifyDialFailure(line string) (DialFailure, bool) {
	failure, _, ok := classifyDial(line, nil)
	return failure, ok
}

// classifyDial also returns the endpoints that wrap the cause, outermost
// first. Some protocols log a failed peer operation without its endpoint:
// directPeer, when given, names the server of the proxy when it is a node of
// that protocol that dials no other node (directHysteriaPeer).
func classifyDial(line string, directPeer func(protocol, proxy string) string) (DialFailure, []string, bool) {
	cause, tcpProxy := line, ""
	readingSession := false
	var endpoints []string
	if match := dialFailureLine.FindStringSubmatch(line); match != nil {
		cause = match[3]
		endpoints, cause = dialWrappers(cause)
		// Hysteria2 TCP resolves the peer itself and passes the target
		// name to the server. A UDP lookup can also be for the target.
		if match[1] == "TCP" {
			tcpProxy = match[2]
			// A TCP read while creating an AnyTLS session is from the
			// peer, before the target request. With a relay we cannot
			// attribute it to a particular hop.
			readingSession = len(endpoints) == 0 && match[2] == Group && strings.HasPrefix(cause, "failed to create session: read tcp ")
		}
	} else if !realityFailureLine.MatchString(line) {
		// A REALITY failure is also recognized on its own, as older cores and
		// redacted records write it.
		return DialFailure{}, nil, false
	}
	for _, rule := range dialFailureRules {
		if !rule.pattern.MatchString(cause) {
			continue
		}
		failure := DialFailure{Stage: rule.stage, Cause: rule.cause}
		if rule.stage == DialStageResolve && len(endpoints) == 0 && tcpProxy != "" && directPeer != nil {
			protocol := "hysteria2"
			// A direct AnyTLS session is opened before the target is asked
			// for, so the lookup that fails here can only be the node's.
			if tcpProxy == Group && strings.HasPrefix(cause, "failed to create session: dns resolve failed:") {
				protocol = "anytls"
			}
			if peer := directPeer(protocol, tcpProxy); peer != "" {
				endpoints = []string{peer}
			}
		}
		if readingSession && rule.stage == DialStageConnect && rule.cause == "reset" && directPeer != nil {
			if peer := directPeer("anytls", Group); peer != "" {
				endpoints = []string{peer}
			}
		}
		if len(endpoints) > 0 && !failure.ProxyAnswered() {
			failure.DomainServer = domainEndpoint(endpoints[len(endpoints)-1])
		}
		if rule.stage == DialStageResolve && peerLookup.MatchString(cause) {
			// WireGuard names the peer lookup explicitly. An outer
			// connect wrapper can describe a different hop.
			failure.DomainServer = true
			return failure, nil, true
		}
		if rule.stage == DialStageResolve && !failure.DomainServer {
			// A tunnel can resolve a website on behalf of the caller.
			// Do not reinterpret its timeout as a failed node handshake.
			return DialFailure{}, nil, false
		}
		return failure, endpoints, true
	}
	return DialFailure{}, nil, false
}

// dialWrappers strips the "<server:port> connect error: " wrappers from the
// front of a cause and returns their endpoints, outermost first.
func dialWrappers(cause string) ([]string, string) {
	var endpoints []string
	for {
		wrapper := dialFailureEndpoint.FindStringSubmatch(cause)
		if wrapper == nil {
			return endpoints, cause
		}
		endpoints = append(endpoints, wrapper[1])
		cause = cause[len(wrapper[0]):]
	}
}

// CoreLogStream records the core's output under the "proxy" source. Before
// redaction it classifies each failed dial and maps the failed endpoint to
// its role in the applied route, so a later probe can name the step and the
// hop without the address.
func CoreLogStream(store *diagnostics.Store, profile, level string) *diagnostics.Stream {
	runtimePath := filepath.Join(Dir(profile), "config.yaml")
	groupNow := recentGroupNow(profile)
	directPeer := func(protocol, proxy string) string { return directNodePeer(runtimePath, protocol, proxy) }
	return diagnostics.NewStreamWithConsumer(store, "proxy", level, nil, func(line string) bool {
		if failure, endpoints, ok := classifyDial(line, directPeer); ok {
			if failure.ProxyAnswered() {
				failure.Hop = answeringHop(line, runtimePath)
			} else {
				failure.Hop = endpointsHop(endpoints, runtimePath, groupNow)
			}
			_ = store.Record("warn", "proxy", failure.marker())
		}
		return false
	})
}

func domainEndpoint(endpoint string) bool {
	host, _, err := net.SplitHostPort(endpoint)
	if err != nil || host == "" {
		return false
	}
	_, err = netip.ParseAddr(host)
	return err != nil
}

// failedHop returns "" unless the failed endpoint belongs to exactly one hop
// of the selected route.
func failedHop(line, runtimePath string, groupNow func(group string) string) string {
	match := dialFailureLine.FindStringSubmatch(line)
	if match == nil {
		return ""
	}
	endpoints, _ := dialWrappers(match[3])
	return endpointsHop(endpoints, runtimePath, groupNow)
}

// endpointsHop is failedHop for the endpoints that wrap the cause, outermost
// first.
//
// A candidate of an auto relay group counts only when a connection of the
// route used it. The line shows that when the hop after it wraps the failure
// ("<exit> connect error: <candidate> connect error: …"). Otherwise it may be
// the group's health check of a candidate the route does not use: in #777
// relay mode every candidate is dialed through the bind relay, which logs a
// failed health check like any other dial. It may also be another account's
// own exit. Such a candidate counts only while groupNow names it as the one
// the group uses now (cage-13 M-S1); with no answer it names no hop, as
// before upstream d9a84111.
func endpointsHop(endpoints []string, runtimePath string, groupNow func(group string) string) string {
	if len(endpoints) == 0 {
		return ""
	}
	endpoint := endpoints[len(endpoints)-1]
	hops := appliedRouteHops(runtimePath)
	failed, found, member := -1, 0, ""
	for i, hop := range hops {
		for j, candidate := range hop.endpoints {
			if strings.EqualFold(candidate, endpoint) {
				failed, found = i, found+1
				if hop.group != "" {
					member = hop.members[j]
				}
				break
			}
		}
	}
	if found == 1 && hops[failed].group != "" && hops[failed].candidates() > 1 {
		wrapped := len(endpoints) > 1 && failed+1 < len(hops) && hops[failed+1].has(endpoints[len(endpoints)-2])
		if !wrapped && (groupNow == nil || groupNow(hops[failed].group) != member) {
			return ""
		}
	}
	if found != 1 {
		return ""
	}
	return hopRole(failed, len(hops))
}

// hopRole names the hop at index of a route of count hops, from the entry.
func hopRole(index, count int) string {
	switch {
	case index < 0 || index >= count:
		return ""
	case count == 1:
		return RouteHopSingle
	case index == count-1:
		return RouteHopExit
	default:
		return RouteHopRelay
	}
}

// answeringHop is the hop whose HTTP or SOCKS5 answer the line carries. The
// core leaves that node's own address out: without a wrapper it is the last
// hop of the route, and the wrapper of a hop dialed through the node names the
// one after it.
func answeringHop(line, runtimePath string) string {
	match := dialFailureLine.FindStringSubmatch(line)
	if match == nil {
		return ""
	}
	hops := appliedRouteHops(runtimePath)
	endpoints, _ := dialWrappers(match[3])
	if len(endpoints) == 0 {
		if match[2] != Group {
			return "" // another node's own route
		}
		return hopRole(len(hops)-1, len(hops))
	}
	next, found := -1, 0
	for i, hop := range hops {
		if hop.has(endpoints[len(endpoints)-1]) {
			next, found = i, found+1
		}
	}
	if found != 1 {
		return ""
	}
	return hopRole(next-1, len(hops))
}

// recentGroupNow asks the running core which member a relay group uses now,
// for failedHop. The answer is kept for a moment, and a core that does not
// answer in time counts as no answer: the log stream must not wait on it.
func recentGroupNow(profile string) func(group string) string {
	type answer struct {
		member string
		at     time.Time
	}
	var mu sync.Mutex
	answers := map[string]answer{}
	return func(group string) string {
		mu.Lock()
		defer mu.Unlock()
		if a, ok := answers[group]; ok && time.Since(a.at) < groupNowReuse {
			return a.member
		}
		ctx, cancel := context.WithTimeout(context.Background(), groupNowTimeout)
		member := relayGroupNow(ctx, profile, group)
		cancel()
		answers[group] = answer{member, time.Now()}
		return member
	}
}

// relayGroupNow is ActiveMember, replaced in tests.
var relayGroupNow = ActiveMember

const (
	groupNowTimeout = 300 * time.Millisecond
	groupNowReuse   = 2 * time.Second
)

// routeHop is one hop of the applied route: the server endpoints it may
// dial and, for an auto relay group, the group and the member behind each.
// A WireGuard node dials all of its peers (upstream #1745): each is an
// endpoint, and a member has one entry in members per endpoint.
type routeHop struct {
	endpoints []string
	members   []string
	group     string
}

// candidates counts the members of an auto relay group hop.
func (h routeHop) candidates() int {
	n := 0
	for i, member := range h.members {
		if i == 0 || member != h.members[i-1] {
			n++
		}
	}
	return n
}

func (h routeHop) has(endpoint string) bool {
	for _, candidate := range h.endpoints {
		if strings.EqualFold(candidate, endpoint) {
			return true
		}
	}
	return false
}

// runtimeRouteHops lists the endpoints of each hop of appliedRouteHops.
func runtimeRouteHops(path string) [][]string {
	hops := appliedRouteHops(path)
	endpoints := make([][]string, len(hops))
	for i, hop := range hops {
		endpoints[i] = hop.endpoints
	}
	return endpoints
}

// appliedRouteHops lists, from entry to exit, the hops of the group's
// selected node, following dialer-proxy as the core does (upstream
// d9a84111). An auto relay group (CAGE-RELAY-*) is one hop whose candidates
// are its members: the core picks one per connection. The route goes on
// through the dialer the candidates share.
func appliedRouteHops(path string) []routeHop {
	config, ok := readRouteConfig(path)
	if !ok {
		return nil
	}
	proxies := make(map[string]routeProxy, len(config.Proxies))
	for _, p := range config.Proxies {
		proxies[p.Name] = p
	}
	groups := make(map[string][]string, len(config.Groups))
	selected := ""
	for _, group := range config.Groups {
		groups[group.Name] = group.Proxies
		if group.Name == Group && len(group.Proxies) == 1 {
			selected = group.Proxies[0]
		}
	}
	var reversed []routeHop
	seen := map[string]bool{}
	// The bind relay (#777) is no hop of the route: the core dials the first
	// hop through it, and the relay logs its failed dials as that hop's
	// (M777-1). This holds for a relay group's candidates too.
	for name := selected; name != "" && name != BindRelayName && !seen[name]; {
		seen[name] = true
		if p, ok := proxies[name]; ok {
			reversed = append(reversed, routeHop{endpoints: p.Endpoints})
			name = p.Dialer
			continue
		}
		members, ok := groups[name]
		if !ok {
			break
		}
		hop := routeHop{group: name}
		next := ""
		haveNext, sameNext := false, true
		for _, member := range members {
			p, ok := proxies[member]
			if !ok {
				continue
			}
			for _, endpoint := range p.Endpoints {
				hop.endpoints = append(hop.endpoints, endpoint)
				hop.members = append(hop.members, member)
			}
			if !haveNext {
				next, haveNext = p.Dialer, true
			} else if p.Dialer != next {
				sameNext = false
			}
		}
		if len(hop.endpoints) == 0 {
			break
		}
		reversed = append(reversed, hop)
		if sameNext {
			name = next
		} else {
			name = ""
		}
	}
	hops := make([]routeHop, len(reversed))
	for i, hop := range reversed {
		hops[len(reversed)-1-i] = hop
	}
	return hops
}

// routeConfig is the part of the runtime config that names the route.
type routeConfig struct {
	Proxies []routeProxy `yaml:"proxies"`
	Groups  []struct {
		Name    string   `yaml:"name"`
		Proxies []string `yaml:"proxies"`
	} `yaml:"proxy-groups"`
}

// routeProxy is a proxy of the runtime config as the route reads it. Its
// Endpoints are the host:port it dials (dialEndpoints): its server, or each
// peer of a WireGuard node, whose top-level server is then not dialed.
type routeProxy struct {
	Name, Type, Dialer string
	Endpoints          []string
}

func (p *routeProxy) UnmarshalYAML(node *yaml.Node) error {
	var config map[string]any
	if err := node.Decode(&config); err != nil {
		return err
	}
	p.Name, _ = config["name"].(string)
	p.Type, _ = config["type"].(string)
	p.Dialer, _ = config["dialer-proxy"].(string)
	for _, endpoint := range dialEndpoints(config) {
		host, _ := endpointOption(endpoint, "server").(string)
		if host = strings.TrimSpace(host); host != "" {
			p.Endpoints = append(p.Endpoints, net.JoinHostPort(strings.Trim(host, "[]"), fmt.Sprint(endpointOption(endpoint, "port"))))
		}
	}
	return nil
}

func readRouteConfig(path string) (routeConfig, bool) {
	var config routeConfig
	data, err := os.ReadFile(path)
	if err != nil || yaml.Unmarshal(data, &config) != nil {
		return routeConfig{}, false
	}
	return config, true
}

// directNodePeer returns the server endpoint of proxy when it is a node of
// the protocol that dials no other node; the group stands for its selected
// node. A Hysteria2 node resolves its server itself, and an AnyTLS node reads
// its session from the server, and the core's line for either names only the
// target. The bind relay (#777) is no hop of the route.
func directNodePeer(path, protocol, proxy string) string {
	config, ok := readRouteConfig(path)
	if !ok {
		return ""
	}
	if proxy == Group {
		proxy = ""
		for _, group := range config.Groups {
			if group.Name == Group && len(group.Proxies) == 1 {
				proxy = group.Proxies[0]
			}
		}
	}
	for _, p := range config.Proxies {
		if p.Name == proxy && p.Type == protocol && (p.Dialer == "" || p.Dialer == BindRelayName) && len(p.Endpoints) > 0 {
			return p.Endpoints[0]
		}
	}
	return ""
}
