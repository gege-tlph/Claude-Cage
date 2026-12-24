package managedproxy

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

// importedSource imports a subscription, or updates the source of that ID.
func importedSource(t *testing.T, s *Store, name, link, input string) {
	t.Helper()
	if err := s.Import(name, link, []byte(input), name, 0, ""); err != nil {
		t.Fatal(err)
	}
}

// nodeResolvers are the resolvers the core gets for single node domains.
func nodeResolvers(t *testing.T, s Store) map[string][]string {
	t.Helper()
	s.Selected = s.Sources[0].Nodes[0].ID
	wire, err := s.Runtime(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		DNS struct {
			Policy   map[string][]string `yaml:"proxy-server-nameserver-policy"`
			Business any                 `yaml:"nameserver-policy"`
			Node     []string            `yaml:"proxy-server-nameserver"`
		} `yaml:"dns"`
	}
	if err := yaml.Unmarshal(wire, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.DNS.Business != nil || !reflect.DeepEqual(cfg.DNS.Node, s.NodeResolvers()) {
		t.Fatalf("a subscription's rule changed other lookups: %+v", cfg.DNS)
	}
	return cfg.DNS.Policy
}

const policyNodes = `proxies:
  - {name: a, type: http, server: A.node.example.test., port: 8080}
  - {name: b, type: http, server: b.node.example.test, port: 8080}
  - {name: c, type: http, server: other.example.net, port: 8080}
  - {name: d, type: http, server: 203.0.113.5, port: 8080}
`

// The order of the fields is Mihomo's (NodeDNS).
func TestSubscriptionNodePolicyFollowsTheCore(t *testing.T) {
	const x, y, z = "https://x.example.org/dns-query", "https://y.example.org/dns-query", "https://z.example.org/dns-query"
	const a, b, c = "a.node.example.test", "b.node.example.test", "other.example.net"
	for _, tc := range []struct {
		name, dns string
		want      map[string][]string
	}{
		{"exact", "nameserver-policy: {a.node.example.test: " + x + "}", map[string][]string{a: {x}}},
		{"suffix", "nameserver-policy: {+.Node.Example.Test: [" + x + ", " + y + "]}", map[string][]string{a: {x, y}, b: {x, y}}},
		{"suffix of the domain itself", "nameserver-policy: {+.other.example.net: " + x + "}", map[string][]string{c: {x}}},
		{"no node", "nameserver-policy: {+.elsewhere.example.test: " + x + ", node.example.test: " + x + "}", nil},
		{"list of domains", "nameserver-policy: {'www.example.net,b.node.example.test,+.example.net': " + x + "}", map[string][]string{b: {x}, c: {x}}},
		{"switched on", "enable: true\n  nameserver-policy: {" + a + ": " + x + "}", map[string][]string{a: {x}}},
		{"switched off", "enable: false\n  nameserver-policy: {" + a + ": " + x + "}", nil},
		{"alias", "nameserver: &dns [" + x + "]\n  nameserver-policy: {" + a + ": *dns}", map[string][]string{a: {x}}},

		// proxy-server-nameserver gives nodes a resolver of their own, which
		// never asks nameserver-policy.
		{"node list", "proxy-server-nameserver: [" + z + "]\n  nameserver-policy: {" + a + ": " + x + "}", map[string][]string{a: {z}, b: {z}, c: {z}}},
		{"node list Cage cannot use", "proxy-server-nameserver: [223.5.5.5]\n  nameserver-policy: {" + a + ": " + x + "}", nil},
		{"node policy", "proxy-server-nameserver: [" + z + "]\n  proxy-server-nameserver-policy: {" + a + ": " + y + "}\n  nameserver-policy: {+.example.test: " + x + "}", map[string][]string{a: {y}, b: {z}, c: {z}}},
		{"node policy beside a list Cage cannot use", "proxy-server-nameserver: [223.5.5.5]\n  proxy-server-nameserver-policy: {" + a + ": " + y + "}", map[string][]string{a: {y}}},
		{"node policy alone", "proxy-server-nameserver-policy: {" + a + ": " + y + "}\n  nameserver-policy: {" + b + ": " + x + "}", map[string][]string{b: {x}}},

		// The most specific rule decides, whatever the order.
		{"exact before suffix", "nameserver-policy: {+.node.example.test: " + x + ", " + a + ": " + y + "}", map[string][]string{a: {y}, b: {x}}},
		{"longer suffix", "nameserver-policy: {+.node.example.test: " + x + ", +.example.test: " + y + "}", map[string][]string{a: {x}, b: {x}}},
		{"written twice", "nameserver-policy: {+.node.example.test: " + x + ", '+.node.example.test,www.example.net': " + y + "}", map[string][]string{a: {y}, b: {y}}},
		// But a rule set ends a group, and an earlier group comes first.
		{"before a rule set", "nameserver-policy: {+.node.example.test: " + x + ", 'rule-set:cn': " + z + ", " + a + ": " + y + "}", map[string][]string{a: {x}, b: {x}}},
		{"after a rule set", "nameserver-policy: {'geosite:cn,private': " + z + ", " + a + ": " + y + "}", map[string][]string{a: {y}}},

		// Not a rule for this provider's domains.
		{"public suffix", "nameserver-policy: {+.test: " + x + ", +.net: " + x + ", +.co.uk: " + x + "}", nil},
		{"wildcards", "nameserver-policy: {'+.*': " + x + ", '*.example.net': " + x + ", '.node.example.test': " + x + ", '*': " + x + "}", nil},
		{"a wildcard decides", "nameserver-policy: {'*.node.example.test': " + x + ", +.example.test: " + y + "}", nil},
		{"a suffix below a wildcard", "nameserver-policy: {'*.node.example.test': " + x + ", +.a.node.example.test: " + y + "}", map[string][]string{a: {y}}},

		// The addresses are filtered as the list is.
		{"unusable addresses", "nameserver-policy: {" + a + ": [223.5.5.5, 'tls://dns.example.org', system, 'https://127.0.0.1/dns-query', 'https://192.168.1.1/dns-query', 'https://u:p@dns.example.org/dns-query', '" + x + "#h3=true']}", nil},
		{"some usable", "nameserver-policy: {" + a + ": [203.0.113.53, 'tls://dns.example.org', '" + x + "#DIRECT', '" + y + "#Proxy']}", map[string][]string{a: {x}}},
		// A public resolver beside it: the domain needs no resolver of its own,
		// and the part Cage can use may be the one out of reach.
		{"public DNS beside DoH", "nameserver-policy: {" + a + ": [223.5.5.5, " + x + "], " + b + ": ['tls://1.1.1.1:853', " + x + "], " + c + ": [system, " + x + "]}", nil},
		{"public DNS decides", "nameserver-policy: {" + a + ": ['https://dns.google/dns-query#h3=true', " + x + "], +.example.test: " + y + "}", map[string][]string{b: {y}}},
		{"public DoH Cage can use", "nameserver-policy: {" + a + ": ['https://1.1.1.1/dns-query', " + x + "]}", map[string][]string{a: {"https://1.1.1.1/dns-query", x}}},
		{"unusable beside the list", "proxy-server-nameserver: [" + z + "]\n  proxy-server-nameserver-policy: {" + a + ": 223.5.5.5}", map[string][]string{a: {z}, b: {z}, c: {z}}},
		{"not a policy", "nameserver-policy: [" + x + "]", nil},
		{"not an address", "nameserver-policy: {" + a + ": {url: " + x + "}, " + b + ": " + y + "}", map[string][]string{b: {y}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := Load(t.TempDir())
			importedSource(t, &s, "source", "", policyNodes+"dns:\n  "+tc.dns+"\n")
			if got := nodeResolvers(t, s); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// The rule is for the name the node dials: the target of the subscription's
// hosts alias, and a WireGuard node's peers.
func TestSubscriptionNodePolicyIsForTheDialedName(t *testing.T) {
	s, _ := Load(t.TempDir())
	importedSource(t, &s, "source", "", `proxies:
  - {name: a, type: http, server: alias.example.test, port: 8080}
  - {name: b, type: wireguard, server: unused.example.test, port: 51820, ip: 10.0.0.2, private-key: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", peers: [{server: peer.example.test, port: 51820, public-key: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}]}
hosts: {alias.example.test: target.example.test}
dns:
  nameserver-policy:
    alias.example.test: https://alias.example.org/dns-query
    target.example.test: https://target.example.org/dns-query
    unused.example.test: https://unused.example.org/dns-query
    peer.example.test: https://peer.example.org/dns-query
`)
	want := map[string][]string{"target.example.test": {"https://target.example.org/dns-query"}, "peer.example.test": {"https://peer.example.org/dns-query"}}
	if got := nodeResolvers(t, s); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// Sources that share a node domain without agreeing on its resolvers lose the
// rule, not the configuration.
func TestSubscriptionNodePolicyConflictDropsTheRule(t *testing.T) {
	const x, y = "https://x.example.org/dns-query", "https://y.example.org/dns-query"
	section := func(node, policy string) string {
		out := "proxies: [{name: node, type: http, server: shared.example.test, port: 8080}, {name: own, type: http, server: own-%d.example.test, port: 8080}]\ndns:\n"
		if node != "" {
			out += "  proxy-server-nameserver: [" + node + "]\n"
		}
		key := "nameserver-policy"
		if node != "" {
			key = "proxy-server-nameserver-policy"
		}
		if policy != "" {
			out += "  " + key + ": {shared.example.test: [" + policy + "], +.example.test: [" + policy + "]}\n"
		}
		return out
	}
	for _, tc := range []struct {
		name   string
		a, b   string
		shared []string
	}{
		{"one has no rule", section("", x), section("", ""), nil},
		{"another rule", section("", x), section("", y), nil},
		{"same rule", section("", x), section("", x), []string{x}},
		{"same rule in another order", section("", x+", "+y), section("", y+", "+x), nil}, // either order, checked below
		{"same list, one rule", section(y, x), section(y, ""), []string{y}},
		{"the other's list", section("", x), section(x, ""), []string{x}},
	} {
		for _, reverse := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/%v", tc.name, reverse), func(t *testing.T) {
				inputs := []string{fmt.Sprintf(tc.a, 0), fmt.Sprintf(tc.b, 1)}
				if reverse {
					inputs[0], inputs[1] = inputs[1], inputs[0]
				}
				s, _ := Load(t.TempDir())
				for i, input := range inputs {
					importedSource(t, &s, fmt.Sprint("source-", i), "", input)
				}
				got := nodeResolvers(t, s)
				if strings.HasSuffix(tc.name, "another order") {
					if len(got["shared.example.test"]) != 2 {
						t.Fatalf("got %v", got)
					}
				} else if !reflect.DeepEqual(got["shared.example.test"], tc.shared) {
					t.Fatalf("shared domain: got %v, want %v", got["shared.example.test"], tc.shared)
				}
				// The domain only one source has keeps its rule.
				if strings.Contains(tc.a, "policy") && len(got["own-0.example.test"]) == 0 {
					t.Fatalf("a rule without a conflict was dropped: %v", got)
				}
			})
		}
	}

	// The lists of two sources still conflict where no rule settles it.
	s, _ := Load(t.TempDir())
	importedSource(t, &s, "a", "", fmt.Sprintf(section(y, x), 0))
	importedSource(t, &s, "b", "", fmt.Sprintf(section("", ""), 1))
	s.Selected = s.Sources[0].Nodes[0].ID
	if _, err := s.Runtime(t.TempDir()); err == nil || !strings.Contains(err.Error(), "不同 DNS") {
		t.Fatal("conflicting node lists were accepted", err)
	}
}

// The relay subscription's domains keep the mainland resolvers, over its own
// rules and over those of a source that shares a domain with it.
func TestRelaySubscriptionIgnoresNodePolicies(t *testing.T) {
	const link = "https://airport.example.test/sub"
	rules := func(host, server string) string {
		return sourceDNSInput(host) + "dns: {nameserver-policy: {+.example.test: " + server + "}}\n"
	}
	for _, reverse := range []bool{false, true} {
		s, _ := Load(t.TempDir())
		add := []func(){
			func() {
				importedSource(t, &s, RelaySourceName, link, rules("relay.example.test", "https://relay.example.org/dns-query"))
			},
			func() {
				importedSource(t, &s, "机场", link, strings.Replace(rules("relay.example.test", "https://other.example.org/dns-query"), "proxies: [", "proxies: [{name: own, type: http, server: own.example.test, port: 8080}, ", 1))
			},
		}
		if reverse {
			add[0], add[1] = add[1], add[0]
		}
		for _, run := range add {
			run()
		}
		want := map[string][]string{"relay.example.test": MainlandDNSURLs(), "own.example.test": {"https://other.example.org/dns-query"}}
		if got := nodeResolvers(t, s); !reflect.DeepEqual(got, want) {
			t.Fatalf("reverse %v: got %v, want %v", reverse, got, want)
		}
	}
}

// A source saved without rules takes them at its next update, and gives them
// up when the subscription drops them.
func TestSubscriptionNodePolicyPersistsAndRefreshes(t *testing.T) {
	const x, y = "https://x.example.org/dns-query?token=private-dns-id", "https://y.example.org/dns-query"
	profile := t.TempDir()
	s, _ := Load(profile)
	reload := func() string {
		t.Helper()
		s.Selected = s.Sources[0].Nodes[0].ID
		if err := s.Save(profile); err != nil {
			t.Fatal(err)
		}
		saved, err := os.ReadFile(filepath.Join(Dir(profile), "sources.json"))
		if err != nil {
			t.Fatal(err)
		}
		loaded, err := Load(profile)
		if err != nil {
			t.Fatal(err)
		}
		if before, after := nodeResolvers(t, s), nodeResolvers(t, loaded); !reflect.DeepEqual(before, after) {
			t.Fatalf("saved %v, loaded %v", before, after)
		}
		s = loaded
		return string(saved)
	}
	update := func(policy string) {
		t.Helper()
		importedSource(t, &s, "source", "", sourceDNSInput("node.example.test")+policy)
	}
	update("")
	if saved := reload(); strings.Contains(saved, "policy") {
		t.Fatal("a source without rules is saved differently:", saved)
	}
	update("dns: {nameserver-policy: {+.example.test: '" + x + "'}}\n")
	reload()
	if got := nodeResolvers(t, s); !reflect.DeepEqual(got, map[string][]string{"node.example.test": {x}}) {
		t.Fatal(got)
	}
	if os.Getenv("CAGE_PROXY_INTEGRATION") == "1" {
		if err := Validate(context.Background(), profile, s); err != nil {
			t.Fatal(err)
		}
	}
	update("dns: {nameserver-policy: {+.example.test: '" + y + "'}}\n")
	reload()
	if got := nodeResolvers(t, s); !reflect.DeepEqual(got, map[string][]string{"node.example.test": {y}}) {
		t.Fatal("the update kept the old rule", got)
	}
	update("")
	if saved := reload(); strings.Contains(saved, "policy") || len(nodeResolvers(t, s)) != 0 {
		t.Fatal("the update kept a rule the subscription dropped:", saved)
	}
}

// Without rules in any source, the core gets the DNS section it always got,
// byte for byte.
func TestRuntimeDNSWithoutNodePolicies(t *testing.T) {
	const want = `dns:
    default-nameserver:
        - https://1.1.1.1/dns-query
    enable: true
    ipv6: false
    nameserver:
        - https://9.9.9.9/dns-query#CAGE
    proxy-server-nameserver:
        - https://1.1.1.1/dns-query
    proxy-server-nameserver-policy:
        listed.example.test:
            - https://list.example.org/dns-query?a=1&b=2
            - https://second.example.org/dns-query
        relay.example.test:
            - https://223.5.5.5/dns-query
            - https://223.6.6.6/dns-query
            - https://1.12.12.12/dns-query
    use-hosts: false
    use-system-hosts: false
`
	s, _ := Load(t.TempDir())
	s.GuestDNS, s.BootstrapDNS = []string{"https://9.9.9.9/dns-query"}, []string{"https://1.1.1.1/dns-query"}
	importedSource(t, &s, "plain", "", sourceDNSInput("plain.example.test")+"dns: {enable: true, nameserver: [https://unused.example.org/dns-query]}\n")
	importedSource(t, &s, "listed", "", sourceDNSInput("listed.example.test", "https://list.example.org/dns-query?a=1&b=2", "223.5.5.5", "https://second.example.org/dns-query#DIRECT"))
	importedSource(t, &s, RelaySourceName, "https://airport.example.test/sub", sourceDNSInput("relay.example.test", "https://relay.example.org/dns-query"))
	render := func() string {
		t.Helper()
		s.Selected = s.Sources[0].Nodes[0].ID
		wire, err := s.Runtime(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		_, rest, _ := strings.Cut(string(wire), "\ndns:\n")
		var section strings.Builder
		section.WriteString("dns:\n")
		for line := range strings.Lines(rest) {
			if !strings.HasPrefix(line, " ") {
				break
			}
			section.WriteString(line)
		}
		return section.String()
	}
	if got := render(); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	// Nor does a policy that names none of the nodes change anything.
	importedSource(t, &s, "plain", "", sourceDNSInput("plain.example.test")+"dns: {nameserver-policy: {'geosite:cn': https://cn.example.org/dns-query, +.com: https://com.example.org/dns-query, www.example.org: https://www.example.org/dns-query}}\n")
	if got := render(); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	if b, err := json.Marshal(s); err != nil || strings.Contains(string(b), "policy") {
		t.Fatal("rules for other domains were saved", string(b), err)
	}
}

// A subscription is somebody else's file: its rules must not hold up the
// import or fill the core's configuration.
func TestSubscriptionNodePolicyIsLimited(t *testing.T) {
	const x = "https://x.example.org/dns-query"
	read := func(t *testing.T, dns string) NodeDNS {
		t.Helper()
		started := time.Now()
		out := subscriptionNodeDNS([]byte(dns))
		if spent := time.Since(started); spent > 5*time.Second {
			t.Fatalf("reading %d bytes took %v", len(dns), spent)
		}
		return out
	}
	node := func(host string) map[string]any {
		return map[string]any{"name": host, "type": "http", "server": host, "port": 8080}
	}

	// Each node domain with a resolver of its own: only so many are taken, and
	// a domain is taken with its whole rule or not at all.
	var nodes []map[string]any
	var many strings.Builder
	many.WriteString("dns:\n  nameserver-policy:\n")
	for i := range 200 {
		nodes = append(nodes, node(fmt.Sprintf("n%d.example.test", i)))
		fmt.Fprintf(&many, "    n%d.example.test: ['https://d%d.example.org/a', 'https://d%d.example.org/b', 'https://d%d.example.org/c']\n", i, i, i, i)
	}
	policy := read(t, many.String()).Policy(nodes, nil)
	asked := map[string]bool{}
	for host, servers := range policy {
		if len(servers) != 3 {
			t.Fatalf("%s got a part of its rule: %v", host, servers)
		}
		for _, server := range servers {
			asked[server] = true
		}
	}
	if len(policy) != 10 || len(asked) != 30 || policy["n0.example.test"] == nil {
		t.Fatalf("adopted %d domains with %d addresses", len(policy), len(asked))
	}
	// Sharing resolvers costs nothing: every domain keeps its rule.
	shared := read(t, "dns: {nameserver-policy: {+.example.test: "+x+"}}")
	if got := shared.Policy(nodes, nil); len(got) != len(nodes) {
		t.Fatalf("%d of %d domains kept a shared rule", len(got), len(nodes))
	}

	// One long list behind an alias, used by many rules.
	var alias strings.Builder
	alias.WriteString("dns:\n  nameserver: &all [" + strings.Repeat("'https://a.example.org/q', ", 900) + x + "]\n  nameserver-policy:\n")
	for i := range 20_000 {
		fmt.Fprintf(&alias, "    n%d.example.test: *all\n", i)
	}
	if got := read(t, alias.String()).Policy(nodes[:1], nil); !reflect.DeepEqual(got, map[string][]string{"n0.example.test": {"https://a.example.org/q"}}) {
		t.Fatalf("a shared list gave %v", got)
	}

	// Names no domain can have, and more rules than any provider needs.
	// Written as explicit keys: YAML limits the others to 1024 characters.
	long := "dns:\n  nameserver-policy:\n    n0.example.test: " + x + "\n    ? '" + strings.Repeat("a.", 500_000) + "test'\n    : " + x + "\n"
	if got := read(t, long).Policy(nodes[:1], nil); len(got) != 1 {
		t.Fatalf("a rule beside an overlong name was lost: %v", got)
	}
	rules := func(count int) string {
		var out strings.Builder
		out.WriteString("dns:\n  nameserver-policy:\n    n0.example.test: " + x + "\n    ? '")
		for i := range count {
			fmt.Fprintf(&out, "r%d.example.test,", i)
		}
		out.WriteString("end.example.test'\n    : " + x + "\n")
		return out.String()
	}
	if got := read(t, rules(maxRuleLabels/3-2)).Policy(nodes[:1], nil); len(got) != 1 {
		t.Fatalf("a large policy within the limit was dropped: %v", got)
	}
	if got := read(t, rules(maxRuleLabels/3+1)).Policy(nodes[:1], nil); got != nil {
		t.Fatalf("an oversized policy was read in part: %v", got)
	}
}
