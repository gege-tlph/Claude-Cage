package managedproxy

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// ErrSourceNodeDNS marks a source rejected for its node resolver list alone:
// its nodes parsed, so "no importable nodes" would misstate the cause.
var ErrSourceNodeDNS = errors.New("unsupported source node DNS")

type sourceNodeDNSError struct{ error }

func (sourceNodeDNSError) Is(target error) bool { return target == ErrSourceNodeDNS }

// subscriptionNodeDNS adopts only safe remote HTTPS DoH entries from the
// subscription's node resolver list (up to 4 unique entries) and its node
// domain rules. Unsupported, local, non-HTTPS, credentialed, or fragmented
// Clash/Mihomo resolvers (such as plain IPs, system, dhcp://, udp://, tcp://,
// tls://, quic://, h3://, http://, or DoH URLs carrying
// #skip-cert-verify=true, #h3=true, etc.) are ignored rather than blocking
// node import or subscription refresh, so Cage falls back to its own verified
// node DNS when none can be safely adopted.
func subscriptionNodeDNS(data []byte) NodeDNS {
	var input struct {
		DNS yaml.Node `yaml:"dns"`
	}
	if UnmarshalClashConfig(data, &input) != nil {
		return NodeDNS{}
	}
	return ReadNodeDNS(&input.DNS)
}

// FilterNodeDNS returns up to 4 unique, safe remote HTTPS DoH resolver URLs
// from servers, ignoring non-HTTPS, local/private, credentialed, fragmented
// (e.g. #skip-cert-verify=true, #h3=true), malformed, or excess entries so
// real-world Clash/Mihomo profiles never block proxy import. A bare #DIRECT
// suffix is stripped and the URL kept: the core already dials node resolvers
// directly over the bound physical interface, which is what DIRECT selects.
func FilterNodeDNS(servers []string) []string {
	local := newLocalServers()
	return filterNodeDNS(servers, &local)
}

func filterNodeDNS(servers []string, local *localServers) []string {
	var out []string
	for _, raw := range servers {
		raw = strings.TrimSpace(raw)
		if base, fragment, ok := strings.Cut(raw, "#"); ok && fragment == "DIRECT" {
			raw = base
		}
		if !isSafeSourceDNS(raw, local) {
			continue
		}
		if !slices.Contains(out, raw) {
			out = append(out, raw)
			if len(out) == 4 {
				break
			}
		}
	}
	return out
}

// privateDNSHost reports a literal address inside a private, link-local or
// carrier-grade NAT range. A subscription must not point node lookups at the
// user's own network.
func privateDNSHost(host string) bool {
	addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	return addr.IsPrivate() || addr.IsLinkLocalUnicast() || netip.MustParsePrefix("100.64.0.0/10").Contains(addr)
}

func isSafeSourceDNS(raw string, local *localServers) bool {
	if raw == "" || len(raw) > 2048 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || local.contains(u.Hostname()) || privateDNSHost(u.Hostname()) {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	return true
}

func validateSourceDNS(servers []string) ([]string, error) {
	if len(servers) > 4 {
		return nil, sourceNodeDNSError{errors.New("订阅的节点 DNS 最多支持 4 个 HTTPS DoH 地址")}
	}
	var out []string
	local := newLocalServers()
	for i, raw := range servers {
		raw = strings.TrimSpace(raw)
		u, err := url.Parse(raw)
		if err == nil && privateDNSHost(u.Hostname()) {
			// Saved before such addresses were refused at import. Leaving it
			// out keeps the other nodes working.
			continue
		}
		if err != nil || len(raw) > 2048 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || local.contains(u.Hostname()) {
			return nil, sourceNodeDNSError{fmt.Errorf("订阅的第 %d 个节点 DNS 需要远程 HTTPS DoH 地址，不支持用户名、密码或 # 路由参数", i+1)}
		}
		if port := u.Port(); port != "" {
			n, err := strconv.Atoi(port)
			if err != nil || n < 1 || n > 65535 {
				return nil, sourceNodeDNSError{fmt.Errorf("订阅的第 %d 个节点 DNS 端口无效", i+1)}
			}
		}
		if !slices.Contains(out, raw) {
			out = append(out, raw)
		}
	}
	return out, nil
}

// RelaySourceName is the name the Ferry steps import the relay subscription
// as (ferry-setup.jsx RELAY_SOURCE).
const RelaySourceName = "前置订阅"

// IsRelaySubscription: src is Ferry's relay subscription, or what the Ferry
// steps imported in its place (Relay). A file the user imported under that
// name has no link and is not one.
func (src Source) IsRelaySubscription() bool {
	return src.Relay || src.Name == RelaySourceName && src.URL != ""
}

// resolverHost is a server a node dials (nodeServers: its server, or each
// WireGuard peer's) as the resolver sees it; numeric when it is an address,
// which nothing resolves.
func resolverHost(server string) (host string, numeric bool) {
	host = strings.ToLower(strings.TrimSuffix(server, "."))
	_, err := netip.ParseAddr(strings.Trim(host, "[]"))
	return host, err == nil
}

// relayDomains are the node domains of Ferry's relay subscription, which
// MainlandDNSURLs resolve (2026-12-01). The subscription's own list and rules
// are not used for them. A name that is no exact domain gets no rule.
func (s Store) relayDomains(blocked map[string]string) map[string]bool {
	domains := map[string]bool{}
	for _, src := range s.Sources {
		if !src.IsRelaySubscription() {
			continue
		}
		for _, node := range src.Nodes {
			if blocked[node.ID] != "" {
				continue
			}
			for _, server := range nodeServers(node.Config) {
				if host, numeric := resolverHost(server); !numeric && exactDNSHost(host) {
					domains[host] = true
				}
			}
		}
	}
	return domains
}

// The bundled core has a separate resolver/cache for proxy server domains.
// Exact policies there cannot alter business DNS or resolver bootstrapping.
// It keys policies by domain, not node/source; reject conflicting ownership
// rather than silently sending another source's queries to this resolver.
// The same resolvers in another order are the same ownership.
// The relay subscription's domains are the exception: they go to
// MainlandDNSURLs wherever else they appear, and are never a conflict.
// After them come the rules of the subscriptions (sourceNodePolicies), then
// their lists.
func (s Store) sourceDNSPolicies(blocked map[string]string) (map[string][]string, error) {
	policies := map[string][]string{}
	owners := map[string][]string{}
	relay := s.relayDomains(blocked)
	for host := range relay {
		policies[host] = MainlandDNSURLs()
	}
	rules := s.sourceNodePolicies(blocked, relay)
	for _, src := range s.Sources {
		var servers []string
		if !src.IsRelaySubscription() {
			var err error
			if servers, err = validateSourceDNS(src.NodeDNS); err != nil {
				return nil, err
			}
		}
		custom := len(servers) > 0
		if !custom {
			servers = s.NodeResolvers()
		}
		for _, node := range src.Nodes {
			if blocked[node.ID] != "" {
				continue
			}
			// Only the servers the core dials: a WireGuard node with peers
			// never resolves its top-level server.
			for _, server := range nodeServers(node.Config) {
				host, numeric := resolverHost(server)
				if numeric || relay[host] {
					continue
				}
				if ruled := rules[host]; ruled != nil {
					policies[host] = ruled
					continue
				}
				if previous, ok := owners[host]; ok && !sameResolvers(previous, servers) {
					return nil, errors.New("多个来源对同一节点域名指定了不同 DNS，无法隔离解析；请统一这些来源的节点 DNS 或移除冲突来源，原配置已保留")
				}
				owners[host] = servers
				if custom {
					if !exactDNSHost(host) {
						return nil, errors.New("使用订阅节点 DNS 时，节点服务器必须是具体域名或 IP，不能包含通配符或匹配规则")
					}
					policies[host] = servers
				}
			}
		}
	}
	return policies, nil
}

func exactDNSHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				return false
			}
		}
	}
	return true
}
