package managedproxy

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const bindRelayTestConfig = `interface-name: WLAN
dns:
  default-nameserver: [223.5.5.5]
  nameserver: ["https://1.1.1.1/dns-query#CAGE"]
  proxy-server-nameserver: ["https://1.1.1.1/dns-query", "https://dns.example/dns-query"]
  proxy-server-nameserver-policy: {"relay.example": ["https://223.5.5.5/dns-query"]}
proxies:
  - {name: direct, type: ss, server: 203.0.113.5, port: 8388}
  - {name: pinned, type: ss, server: node.example, port: 443, interface-name: WLAN}
  - {name: hopping, type: hysteria2, server: 203.0.113.6, port: 443, ports: "20000-20002"}
  - {name: tailnet, type: ss, server: 100.64.0.9, port: 8388, interface-name: tailscale0}
  - {name: local, type: socks5, server: 127.0.0.1, port: 7890, interface-name: lo}
  - {name: exit, type: ss, server: 198.51.100.7, port: 443, dialer-proxy: direct}
`

func TestBindRelayRuntimeRoutesUplinkNodesAndDNSThroughTheRelay(t *testing.T) {
	out, cfg, err := bindRelayRuntime([]byte(bindRelayTestConfig), "WLAN", 41234, "u1", "p1")
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := yaml.Unmarshal(out, &config); err != nil {
		t.Fatal(err)
	}
	if _, ok := config["interface-name"]; ok {
		t.Fatal("global interface-name kept")
	}
	nodes := map[string]map[string]any{}
	for _, item := range config["proxies"].([]any) {
		node := item.(map[string]any)
		nodes[node["name"].(string)] = node
	}
	relay := nodes[BindRelayName]
	if relay["server"] != "127.0.0.1" || relay["port"] != 41234 || relay["username"] != "u1" || relay["udp"] != true {
		t.Fatalf("relay node %v", relay)
	}
	for _, name := range []string{"direct", "pinned", "hopping"} {
		if nodes[name]["dialer-proxy"] != BindRelayName || nodes[name]["interface-name"] != nil {
			t.Fatalf("%s: %v", name, nodes[name])
		}
	}
	if nodes["tailnet"]["interface-name"] != "tailscale0" || nodes["tailnet"]["dialer-proxy"] != nil {
		t.Fatalf("routed node changed: %v", nodes["tailnet"])
	}
	if nodes["local"]["interface-name"] != "lo" || nodes["exit"]["dialer-proxy"] != "direct" {
		t.Fatal("local relay or later hop changed")
	}
	dns := config["dns"].(map[string]any)
	for _, key := range []string{"default-nameserver", "proxy-server-nameserver"} {
		for _, raw := range anyToStringSlice(dns[key]) {
			if !strings.HasSuffix(raw, "#"+BindRelayName) {
				t.Fatalf("%s entry %q not through the relay", key, raw)
			}
		}
	}
	if got := anyToStringSlice(dns["nameserver"]); got[0] != "https://1.1.1.1/dns-query#CAGE" {
		t.Fatalf("nameserver changed: %v", got)
	}
	policy := dns["proxy-server-nameserver-policy"].(map[string]any)
	if got := anyToStringSlice(policy["relay.example"]); got[0] != "https://223.5.5.5/dns-query#"+BindRelayName {
		t.Fatalf("policy %v", got)
	}
	want := []string{"1.1.1.1:443", "203.0.113.5:8388", "203.0.113.6:20000", "203.0.113.6:20001", "203.0.113.6:20002", "203.0.113.6:443",
		"223.5.5.5:443", "223.5.5.5:53", "dns.example:443", "node.example:443"}
	if !slices.Equal(cfg.Allow, want) {
		t.Fatalf("allow %v\nwant  %v", cfg.Allow, want)
	}
	if cfg.DNSPolicy["relay.example"][0] != "https://223.5.5.5/dns-query" || !slices.Contains(cfg.Bootstrap, "https://1.1.1.1/dns-query") {
		t.Fatalf("relay DNS %+v", cfg)
	}
	// An imported node may not take the relay's name.
	taken := strings.Replace(bindRelayTestConfig, "name: direct", "name: "+BindRelayName, 1)
	if _, _, err := bindRelayRuntime([]byte(taken), "WLAN", 1, "u", "p"); err == nil {
		t.Fatal("reserved name accepted")
	}
}

// BindingMatches follows the verdict: a relay-mode config matches only while
// the verdict asks for it on that interface, and a default config only
// without one, so turning the mode on or off restarts the core.
func TestBindingMatchesFollowsTheBindRelayVerdict(t *testing.T) {
	if !bindRelaySupported {
		t.Skip("no relay mode on this platform")
	}
	profile := t.TempDir()
	path := filepath.Join(Dir(profile), "config.yaml")
	plain := "interface-name: test-nic0\nproxies:\n  - {name: direct, type: ss, server: 203.0.113.5, port: 8388}\n"
	relayed, _, err := bindRelayRuntime([]byte(plain), "test-nic0", 41234, "cage-0123456789ab", "p1")
	if err != nil {
		t.Fatal(err)
	}
	record, _ := json.Marshal(bindRelayRecord{Protocol: bindRelayProtocol, Port: 41234, Username: "cage-0123456789ab", Interface: "test-nic0", Process: []byte(`{}`)})
	if err := Write(bindRelayRecordPath(profile), record); err != nil {
		t.Fatal(err)
	}
	check := func(config string, verdict bool, want bool) {
		t.Helper()
		if err := Write(path, []byte(config)); err != nil {
			t.Fatal(err)
		}
		if verdict {
			_ = SaveBindRelayVerdict(profile, BindRelayVerdict{Interface: "test-nic0"})
		} else {
			_ = ClearBindRelayVerdict(profile)
		}
		if got := BindingMatches(path, "test-nic0"); got != want {
			t.Fatalf("verdict=%v relay=%v: matches=%v", verdict, strings.Contains(config, BindRelayName), got)
		}
	}
	check(plain, false, true)
	check(plain, true, false)
	check(string(relayed), true, true)
	check(string(relayed), false, false)
	if BindingMatches(path, "Ethernet") {
		t.Fatal("relay bound to another interface matched")
	}
}
