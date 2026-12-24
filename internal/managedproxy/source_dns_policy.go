package managedproxy

import (
	"net"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
	"golang.org/x/net/publicsuffix"
)

// NodeDNS is what a Clash dns section sets for looking up the servers of its
// nodes. Which field decides is Mihomo's order (v1.19.35: updateDNS in
// hub/executor, NewResolver in dns, parseDNS in config):
//   - with proxy-server-nameserver, nodes have a resolver of their own. It
//     asks proxy-server-nameserver-policy, then that list, and never
//     nameserver-policy. That holds for a list Cage can use nothing of;
//   - without it, nodes use the general resolver, which asks
//     nameserver-policy first. proxy-server-nameserver-policy is nothing
//     then: the core refuses a configuration with it alone;
//   - with dns.enable: false the core asks neither.
type NodeDNS struct {
	Servers []string // proxy-server-nameserver, filtered (FilterNodeDNS)
	rules   []*dnsRules
}

// ReadNodeDNS reads the dns section of a subscription. What is missing or
// malformed there is left out, so it never fails the import of the nodes.
func ReadNodeDNS(section *yaml.Node) NodeDNS {
	var out NodeDNS
	if section.Kind != yaml.MappingNode {
		return out // Share-link lists have no DNS configuration.
	}
	var node struct {
		Servers []string `yaml:"proxy-server-nameserver"`
	}
	if section.Decode(&node) != nil {
		return out
	}
	out.Servers = FilterNodeDNS(node.Servers)
	var policy struct {
		Enable  any       `yaml:"enable"`
		Node    yaml.Node `yaml:"proxy-server-nameserver-policy"`
		General yaml.Node `yaml:"nameserver-policy"`
	}
	if section.Decode(&policy) != nil || policy.Enable == false {
		return out
	}
	if len(node.Servers) > 0 {
		out.rules = readDNSRules(&policy.Node)
	} else {
		out.rules = readDNSRules(&policy.General)
	}
	return out
}

// Policy is, by domain, what the rules set for the servers nodes dial. hosts
// are the aliases the import has yet to write into the nodes. A rule is kept
// only under the node domain it decides for, and only one that names its
// domain: the exact name, or "+." and a domain above it. A wider one
// (wildcards, "+.com") is about lookups in general.
func (d NodeDNS) Policy(nodes []map[string]any, hosts NodeHosts) map[string][]string {
	if len(d.rules) == 0 {
		return nil
	}
	policy := map[string][]string{}
	seen, asked := map[string]bool{}, map[string]bool{}
	for _, node := range nodes {
		for _, server := range nodeServers(node) {
			server, err := normalizeNodeHost(server)
			if err == nil && len(hosts) > 0 && !viaTransit(node) {
				server, err = hosts.resolve(server, nil)
			}
			if err != nil {
				continue // The import skips this node.
			}
			host, numeric := resolverHost(server)
			if numeric || seen[host] || !exactDNSHost(host) {
				continue
			}
			seen[host] = true
			servers := d.decide(host)
			fresh := 0
			for _, server := range servers {
				if !asked[server] {
					fresh++
				}
			}
			if len(servers) == 0 || len(asked)+fresh > maxPolicyServers {
				continue
			}
			for _, server := range servers {
				asked[server] = true
			}
			policy[host] = servers
		}
	}
	if len(policy) == 0 {
		return nil
	}
	return policy
}

// Section writes d with policy as the dns section ReadNodeDNS reads the same
// from, nil when there is nothing to write. A policy whose list was dropped
// goes under the field that counts without one.
func (d NodeDNS) Section(policy map[string][]string) map[string]any {
	if len(d.Servers) == 0 && len(policy) == 0 {
		return nil
	}
	section, field := map[string]any{}, "nameserver-policy"
	if len(d.Servers) > 0 {
		section["proxy-server-nameserver"] = d.Servers
		field = "proxy-server-nameserver-policy"
	}
	if len(policy) > 0 {
		section[field] = policy
	}
	return section
}

func (d NodeDNS) decide(host string) []string {
	labels := strings.Split(host, ".")
	for _, rules := range d.rules {
		if rule := rules.find(labels); rule != nil {
			return rule.servers
		}
	}
	return nil
}

// A provider needs a few resolvers and rules. The core compares every resolver
// address with every other when it starts, and a subscription is somebody
// else's file: without limits one could hold up the import, or the core and
// with it the nodes of every other source.
const (
	maxPolicyServers = 32      // different addresses of one source
	maxRuleServers   = 32      // addresses read of one rule
	maxRuleLabels    = 100_000 // domain labels of one policy
)

// dnsRules are domain rules by label, last label first, matched as Mihomo's
// trie does (component/trie): at every label the name itself goes before
// "*", and both before a suffix rule, so the most specific rule decides.
type dnsRules struct {
	next map[string]*dnsRules // "" holds what covers every name below
	rule *dnsRule
}

// dnsRule keeps no servers when it is not one to adopt. It still decides, so
// that no less specific rule does in its place.
type dnsRule struct{ servers []string }

// readDNSRules reads a policy in its written order. Mihomo asks the rules
// group by group: a geosite: or rule-set: entry ends a group of domain
// rules, and the first group with a match decides. What is in those sets is
// unknown here, so they count as no match. A policy over maxRuleLabels gives
// no rules: a part of it could let the wrong one decide.
func readDNSRules(policy *yaml.Node) []*dnsRules {
	if policy.Kind == yaml.AliasNode {
		policy = policy.Alias
	}
	if policy.Kind != yaml.MappingNode {
		return nil
	}
	var groups []*dnsRules
	open := false
	labels := 0
	local := newLocalServers()
	for i := 0; i+1 < len(policy.Content); i += 2 {
		var key string
		if policy.Content[i].Decode(&key) != nil {
			continue
		}
		servers := ruleServers(policy.Content[i+1])
		if slices.ContainsFunc(servers, publicResolver) {
			// The domain has a public address: Cage's own resolvers find it
			// too, and what is left of the rule could be out of reach here.
			servers = nil
		}
		servers = filterNodeDNS(servers, &local)
		key = strings.ToLower(key)
		patterns := strings.Split(key, ",")
		if strings.HasPrefix(key, "geosite:") || strings.HasPrefix(key, "rule-set:") {
			patterns = []string{key}
		}
		for _, pattern := range patterns {
			if strings.HasPrefix(pattern, "geosite:") || strings.HasPrefix(pattern, "rule-set:") {
				open = false
				continue
			}
			if pattern == "" || strings.HasSuffix(pattern, ".") || len(pattern) > len("+.")+253 {
				continue // The core refuses it, or no domain is that long.
			}
			if labels += strings.Count(pattern, ".") + 1; labels > maxRuleLabels {
				return nil
			}
			if !open {
				groups, open = append(groups, &dnsRules{}), true
			}
			rule := &dnsRule{}
			if namesDomain(pattern) {
				rule.servers = servers
			}
			groups[len(groups)-1].add(pattern, rule)
		}
	}
	return groups
}

// ruleServers are the addresses of a rule: one, or a list. Read by hand, as an
// alias lets any number of rules share one long list.
func ruleServers(value *yaml.Node) []string {
	plain := func(node *yaml.Node) (string, bool) {
		if node.Kind == yaml.AliasNode {
			node = node.Alias
		}
		return node.Value, node.Kind == yaml.ScalarNode
	}
	if one, ok := plain(value); ok {
		return []string{one}
	}
	if value.Kind == yaml.AliasNode {
		value = value.Alias
	}
	if value.Kind != yaml.SequenceNode {
		return nil
	}
	var servers []string
	for _, item := range value.Content[:min(len(value.Content), maxRuleServers)] {
		server, ok := plain(item)
		if !ok {
			return nil
		}
		servers = append(servers, server)
	}
	return servers
}

// publicResolver: server is the system's DNS or a well-known public one that
// Cage does not take over as it is written (plain, DoT, with parameters).
func publicResolver(server string) bool {
	server = strings.ToLower(strings.TrimSpace(server))
	scheme, rest, ok := strings.Cut(server, "://")
	if !ok {
		scheme, rest = "udp", server
	}
	if server == "system" || scheme == "system" || scheme == "dhcp" {
		return true
	}
	if scheme == "https" && !strings.Contains(rest, "#") {
		return false // A DoH address Cage can use.
	}
	rest, _, _ = strings.Cut(rest, "#")
	rest, _, _ = strings.Cut(rest, "/")
	host, _, err := net.SplitHostPort(rest)
	if err != nil {
		host = strings.Trim(rest, "[]")
	}
	return publicResolvers[host]
}

var publicResolvers = func() map[string]bool {
	known := map[string]bool{}
	for _, host := range strings.Fields(`
		223.5.5.5 223.6.6.6 2400:3200::1 2400:3200:baba::1 dns.alidns.com
		119.29.29.29 119.28.28.28 1.12.12.12 120.53.53.53 2402:4e00:: doh.pub dot.pub
		114.114.114.114 114.114.115.115 180.76.76.76 180.184.1.1 180.184.2.2
		101.226.4.6 218.30.118.6 dns.360.cn doh.360.cn dot.360.cn
		1.1.1.1 1.0.0.1 2606:4700:4700::1111 2606:4700:4700::1001 cloudflare-dns.com one.one.one.one
		8.8.8.8 8.8.4.4 2001:4860:4860::8888 2001:4860:4860::8844 dns.google
		9.9.9.9 149.112.112.112 2620:fe::fe dns.quad9.net 208.67.222.222 208.67.220.220 dns.opendns.com`) {
		known[host] = true
	}
	return known
}()

// namesDomain: pattern is a domain, or "+." and a domain somebody can own.
// "+.com", "+.co.uk" and a dynamic DNS service's own domain are shared.
func namesDomain(pattern string) bool {
	domain, suffix := strings.CutPrefix(pattern, "+.")
	if !exactDNSHost(domain) {
		return false
	}
	if !suffix {
		return true
	}
	shared, _ := publicsuffix.PublicSuffix(domain)
	return shared != domain
}

func (r *dnsRules) add(pattern string, rule *dnsRule) {
	put := func(labels []string) {
		at := r
		for _, label := range slices.Backward(labels) {
			if at.next[label] == nil {
				if at.next == nil {
					at.next = map[string]*dnsRules{}
				}
				at.next[label] = &dnsRules{}
			}
			at = at.next[label]
		}
		at.rule = rule // Written twice, the last one counts.
	}
	labels := strings.Split(pattern, ".")
	if labels[0] == "+" && len(labels) > 1 {
		put(labels[1:]) // "+.example" is example and every name below it.
		labels[0] = ""
	}
	put(labels)
}

func (r *dnsRules) find(labels []string) *dnsRule {
	if len(labels) == 0 {
		return r.rule
	}
	rest, label := labels[:len(labels)-1], labels[len(labels)-1]
	for _, key := range []string{label, "*"} {
		if next := r.next[key]; next != nil {
			if rule := next.find(rest); rule != nil {
				return rule
			}
		}
	}
	if below := r.next[""]; below != nil {
		return below.rule
	}
	return nil
}

// sourceNodePolicies are the subscription rules in force: by node domain, the
// resolvers every source with a node there asks, by its rule or else its
// list, where at least one has a rule. Where they differ the rules are left
// out and the lists decide, as without rules: a rule never makes a
// configuration unusable. relay domains have their own resolvers.
func (s Store) sourceNodePolicies(blocked map[string]string, relay map[string]bool) map[string][]string {
	if !slices.ContainsFunc(s.Sources, func(src Source) bool { return len(src.NodeDNSPolicy) > 0 }) {
		return nil
	}
	asked := map[string][]string{}
	ruled, differ := map[string]bool{}, map[string]bool{}
	local := newLocalServers()
	for _, src := range s.Sources {
		if src.IsRelaySubscription() {
			continue
		}
		list := filterNodeDNS(src.NodeDNS, &local)
		if len(list) == 0 {
			list = s.NodeResolvers()
		}
		for _, node := range src.Nodes {
			if blocked[node.ID] != "" {
				continue
			}
			for _, server := range nodeServers(node.Config) {
				host, numeric := resolverHost(server)
				if numeric || relay[host] || !exactDNSHost(host) {
					continue
				}
				servers := list
				// Checked again: a saved address can be this computer's by now.
				if rule := filterNodeDNS(src.NodeDNSPolicy[host], &local); len(rule) > 0 {
					servers, ruled[host] = rule, true
				}
				if previous, ok := asked[host]; !ok {
					asked[host] = servers
				} else if !sameResolvers(previous, servers) {
					differ[host] = true
				}
			}
		}
	}
	for host := range asked {
		if !ruled[host] || differ[host] {
			delete(asked, host)
		}
	}
	return asked
}

// sameResolvers: the same resolvers in another order are the same.
func sameResolvers(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}
