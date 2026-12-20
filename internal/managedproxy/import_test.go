package managedproxy

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"go.yaml.in/yaml/v3"
)

// Upstream 79bd410d: each imported node's address and port are checked on
// their own; usable nodes of the same batch still import.
func TestImportSeparatesUnusableAddressesFromValidNodes(t *testing.T) {
	// #1553: a syntactically valid YAML entry may still contain an opaque
	// client-specific value instead of a dialable host.
	data := `proxies:
 - {name: valid, type: socks5, server: "Edge-1.Example.org.", port: "443"}
 - {name: encoded, type: vmess, server: "dGVzdC1ob3N0Cg==", port: 443}
 - {name: url, type: http, server: "https://user:private@host.test/", port: 443}
 - {name: space, type: http, server: "not a host", port: 80}
 - {name: ip, type: socks5, server: 999.999.1.1, port: 1080}
 - {name: zero, type: socks5, server: example.com, port: 0}
 - {name: overflow, type: http, server: example.com, port: 65536}
 - {name: text, type: http, server: example.com, port: abc}
 - {name: hop, type: hysteria2, server: example.com, mport: "443/500-510", password: example}
 - {name: v6, type: socks5, server: "2001:db8::1", PORT: 65535}
 - {name: range, type: mieru, server: example.com, port-range: "1000-1010"}
 - {name: dependent, type: socks5, server: other.test, port: 1, dialer-proxy: zero}
`
	nodes, issues, err := parseNodes([]byte(data), "sample")
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, node := range nodes {
		kept = append(kept, node.Name)
	}
	if strings.Join(kept, ",") != "valid,hop,v6,range" || len(issues) != 8 {
		t.Fatalf("kept %v, skipped %v", kept, issues)
	}
	for i, issue := range issues {
		if issue.Reason == "" || strings.Contains(issue.Reason, "private") || strings.Contains(issue.Reason, "dGVzdC") {
			t.Fatalf("unsafe or missing reason: %v", issue)
		}
		if i < 7 && issue.Index != i+2 {
			t.Fatalf("lost source position: %v", issue)
		}
	}
}

func TestImportChecksNormalizedHostsAndEveryPeer(t *testing.T) {
	nodes, skipped, err := parseNodes([]byte(`proxies:
 - {name: intl, type: socks5, server: "例子.测试", port: 1080}
 - {name: local, type: socks5, server: "ｌｏｃａｌｈｏｓｔ", port: 8080}
 - {name: wg, type: wireguard, private-key: "`+wireGuardKey(1)+`", peers: [{server: one.example, port: 51820}, {server: two.example, port: 70000}]}
`), "sample")
	if err != nil || len(nodes) != 1 || nodes[0].Config["server"] != "xn--fsqu00a.xn--0zwm56d" ||
		len(skipped) != 2 || skipped[0].Reason != ErrLocalProxyNode.Error() || skipped[1].Reason != errNodePort.Error() {
		t.Fatalf("imported %d nodes, skipped %v: %v", len(nodes), skipped, err)
	}
}

// An allowed local relay (#595) passes the address check and keeps its
// exemption, with a port written as text read as the number; another local
// port is still refused.
func TestImportAddressCheckKeepsAllowedRelays(t *testing.T) {
	nodes, skipped, err := parseNodesWith([]byte(`proxies:
 - {name: relay, type: socks5, server: 127.0.0.1, port: "7890"}
 - {name: other, type: socks5, server: 127.0.0.1, port: 7891}
 - {name: exit, type: socks5, server: 203.0.113.9, port: 1080}
`), "sample", localRelays{ports: []int{7890}, own: 17896})
	if err != nil || len(nodes) != 2 || nodes[0].Name != "relay" || nodes[0].Config["port"] != 7890 ||
		len(skipped) != 1 || skipped[0].Name != "other" || skipped[0].Reason != ErrLocalProxyNode.Error() {
		t.Fatalf("imported %v, skipped %v: %v", nodes, skipped, err)
	}
}

// A subscription refresh (a Ferry exit list too) skips a node whose address
// went bad and keeps the others; normalizing an address never changes a
// node's ID, which comes from its name.
func TestRefreshSkipsABadAddressAndKeepsNodeIDs(t *testing.T) {
	s, _ := Load(t.TempDir())
	if err := s.Import("ferry", "https://ferry.example/sub", []byte(`proxies:
 - {name: JP, type: socks5, server: jp.example, port: 1080}
 - {name: US, type: socks5, server: us.example, port: 1080}
`), "ferry", 12, ""); err != nil {
		t.Fatal(err)
	}
	before := s.Sources[0].Nodes
	if err := s.Import("ferry", "https://ferry.example/sub", []byte(`proxies:
 - {name: JP, type: socks5, server: "例子.测试", port: "1080"}
 - {name: US, type: socks5, server: "us.example:1080", port: 1080}
`), "ferry", 12, ""); err != nil {
		t.Fatal(err)
	}
	after := s.Sources[0]
	if len(after.Nodes) != 1 || after.Nodes[0].ID != before[0].ID || after.Nodes[0].Config["server"] != "xn--fsqu00a.xn--0zwm56d" ||
		len(after.Skipped) != 1 || after.Skipped[0].Name != "US" || after.Skipped[0].Reason != errNodeHost.Error() {
		t.Fatalf("nodes %v, skipped %v", after.Nodes, after.Skipped)
	}
}

func TestHysteria2SubscriptionAliasesPreserveTransportAndPin(t *testing.T) {
	profile := t.TempDir()
	s, _ := Load(profile)
	pin := strings.Repeat("ab", 32)
	data := `proxies:
 - {name: ordinary, type: socks5, server: 203.0.113.10, port: 1080}
 - {name: hopping, type: hysteria2, server: example.com, port: 35000, password: test-password, mport: 35000-39000, pinSHA256: "` + pin + `"}
`
	if err := s.Import("feedback", "", []byte(data), "feedback", 0, ""); err != nil {
		t.Fatal(err)
	}
	if s.Count() != 2 {
		t.Fatalf("imported %d nodes, want 2", s.Count())
	}
	s.Selected = s.Sources[0].Nodes[1].ID
	runtime, err := s.Runtime(profile)
	if err != nil {
		t.Fatal(err)
	}
	var config struct{ Proxies []map[string]any }
	if err := yaml.Unmarshal(runtime, &config); err != nil {
		t.Fatal(err)
	}
	hy2 := config.Proxies[1]
	if hy2["ports"] != "35000-39000" || hy2["fingerprint"] != pin || hy2["mport"] != nil || hy2["pinSHA256"] != nil {
		t.Fatalf("aliases did not preserve transport and certificate pin: %v", hy2)
	}
	if os.Getenv("CAGE_PROXY_INTEGRATION") == "1" {
		if err := Validate(context.Background(), profile, s); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPartialSubscriptionImportReportsSkippedNodesAndDependencies(t *testing.T) {
	profile := t.TempDir()
	s, _ := Load(profile)
	data := `proxies:
 - {name: good, type: socks5, server: 203.0.113.10, port: 1080}
 - {name: unsupported, type: hysteria2, server: example.com, port: 443, password: secret-password, mport: secret-value}
 - {name: dependent, type: socks5, server: example.com, port: 1080, dialer-proxy: unsupported}
 - {name: unsafe, type: http, server: example.com, port: 80, ws-opts: {private-key: /private/secret-key}}
 - {name: cycle-a, type: http, server: example.com, port: 80, dialer-proxy: cycle-b}
 - {name: cycle-b, type: http, server: example.com, port: 80, dialer-proxy: cycle-a}
`
	if err := s.Import("partial", "", []byte(data), "partial", 0, ""); err != nil {
		t.Fatal(err)
	}
	if s.Count() != 1 || s.Sources[0].Nodes[0].Name != "good" {
		t.Fatal("failed nodes or broken chains survived the import")
	}
	if err := s.Save(profile); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(profile)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(loaded.Sources[0])
	var report struct {
		Skipped []struct{ Name, Reason string }
	}
	if err := json.Unmarshal(b, &report); err != nil || len(report.Skipped) != 5 {
		t.Fatalf("missing durable import report: %s, %v", b, err)
	}
	issues, _ := json.Marshal(report.Skipped)
	if !strings.Contains(string(issues), "mport") || !strings.Contains(string(issues), "dependent") {
		t.Fatal("skipped nodes have no useful diagnosis", string(issues))
	}
	for _, secret := range []string{"secret-password", "secret-value", "/private/secret-key"} {
		if strings.Contains(string(issues), secret) {
			t.Fatal("import diagnosis leaked a field value")
		}
	}
}

func TestHysteria2InvalidOrConflictingAliasesSkipOnlyThatNode(t *testing.T) {
	pin := strings.Repeat("ab", 32)
	for _, fields := range []string{
		`mport: 35000-39000, ports: 45000-49000`,
		`MPORT: 35000-39000, PORTS: 45000-49000`,
		`mport: 35000-39000, MPORT: 35000-39000`,
		`pinSHA256: "` + pin + `", fingerprint: "` + strings.Repeat("cd", 32) + `"`,
		`PINSHA256: "` + pin + `", FINGERPRINT: "` + strings.Repeat("cd", 32) + `"`,
		`pinSHA256: invalid-private-pin`,
		`pinSHA256: ""`,
		`mport: ""`,
		`mport: 0-65536`,
		`mport: {nested: secret}`,
	} {
		s, _ := Load(t.TempDir())
		data := `proxies:
 - {name: good, type: http, server: 203.0.113.10, port: 8080}
 - {name: bad, type: hysteria2, server: example.com, port: 443, password: secret, ` + fields + `}
`
		if err := s.Import("test", "", []byte(data), "test", 0, ""); err != nil || s.Count() != 1 {
			t.Fatalf("fields %s: count=%d err=%v", fields, s.Count(), err)
		}
	}
}

func TestHysteria2EquivalentAliasesAndExplicitHopInterval(t *testing.T) {
	s, _ := Load(t.TempDir())
	upper := strings.TrimSuffix(strings.Repeat("AB:", 32), ":")
	data := `payload:
 - {name: hopping, type: hysteria2, server: example.com, password: secret, mport: "443/5000-6000", ports: "443,5000-6000", hop-interval: 45, pinSHA256: "` + upper + `", fingerprint: "` + strings.Repeat("ab", 32) + `"}
 - {name: single, type: hysteria2, server: example.com, password: secret, MPORT: 35000, PINSHA256: "` + upper + `"}
`
	if err := s.Import("equivalent", "", []byte(data), "test", 0, ""); err != nil || s.Count() != 2 {
		t.Fatalf("equivalent aliases were rejected: count=%d err=%v", s.Count(), err)
	}
	first, second := s.Sources[0].Nodes[0].Config, s.Sources[0].Nodes[1].Config
	if first["ports"] != "443,5000-6000" || first["hop-interval"] != 45 || second["ports"] != "35000" || second["fingerprint"] != strings.Repeat("ab", 32) {
		t.Fatal("normalization changed port hopping semantics")
	}
}

func TestAllSkippedImportPreservesLastGoodSourceAndReportsWithoutValues(t *testing.T) {
	s, _ := Load(t.TempDir())
	if err := s.Import("test", "", []byte(testNodes), "test", 0, ""); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(s)
	data := `proxies:
 - {name: first, type: hysteria2, server: example.com, password: private-password, pinSHA256: private-pin}
 - {name: second, type: http, server: example.com, port: 80, INTERFACE_NAME: private-field}
`
	err := s.Import("test", "", []byte(data), "test", 0, "")
	if err == nil || !strings.Contains(err.Error(), "2 个") || !strings.Contains(err.Error(), "first") || !strings.Contains(err.Error(), "pinSHA256") || !strings.Contains(err.Error(), "网络接口") {
		t.Fatal("all-skipped import did not identify the failed nodes", err)
	}
	if strings.Contains(err.Error(), "private-") {
		t.Fatal("all-skipped error leaked credentials or field values")
	}
	after, _ := json.Marshal(s)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("all-skipped import replaced the last good source")
	}
}

func TestRefreshRetainsSelectedExitAndTransitWhenSkipped(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		for _, bad := range []string{"entry", "exit"} {
			s, _ := Load(t.TempDir())
			data := `proxies:
 - {name: entry, type: http, server: 203.0.113.10, port: 8080}
 - {name: exit, type: http, server: 203.0.113.10, port: 8081, dialer-proxy: entry}
 - {name: spare, type: http, server: 203.0.113.10, port: 8082}
`
			if err := s.Import("test", "https://example.com/sub", []byte(data), "test", 24, ""); err != nil {
				t.Fatal(err)
			}
			s.Selected = s.Sources[0].Nodes[1].ID
			if explicit {
				s.Chain = []string{s.Sources[0].Nodes[0].ID, s.Selected}
			}
			before, _ := json.Marshal(s)
			broken := strings.Replace(data, "name: "+bad+",", "name: "+bad+", INTERFACE_NAME: secret,", 1)
			if err := s.Import("test", "https://example.com/sub", []byte(broken), "test", 24, ""); err == nil {
				t.Fatal("refresh accepted a missing active exit or transit")
			}
			after, _ := json.Marshal(s)
			if !reflect.DeepEqual(before, after) {
				t.Fatal("failed refresh changed saved nodes, metadata or route")
			}
		}
	}
}

func TestDialerProxyResolvesSingleNodeGroup(t *testing.T) {
	data := `proxies:
  - {name: hop, type: socks5, server: 203.0.113.10, port: 1080}
  - {name: hop2, type: socks5, server: 203.0.113.11, port: 1080}
  - {name: residential, type: socks5, server: 203.0.113.20, port: 1080, dialer-proxy: SG-Hop}
  - {name: nested, type: socks5, server: 203.0.113.21, port: 1080, dialer-proxy: Outer}
  - {name: multi, type: socks5, server: 203.0.113.22, port: 1080, dialer-proxy: Pool}
  - {name: dynamic, type: socks5, server: 203.0.113.23, port: 1080, dialer-proxy: Filtered}
  - {name: direct, type: socks5, server: 203.0.113.24, port: 1080, dialer-proxy: Direct-Only}
  - {name: loop, type: socks5, server: 203.0.113.25, port: 1080, dialer-proxy: Loop-A}
proxy-groups:
  - {name: SG-Hop, type: url-test, proxies: [hop]}
  - {name: Outer, type: select, proxies: [SG-Hop]}
  - {name: Pool, type: url-test, proxies: [hop, hop2]}
  - {name: Filtered, type: select, proxies: [hop], filter: "HK"}
  - {name: Direct-Only, type: select, proxies: [DIRECT]}
  - {name: Loop-A, type: select, proxies: [Loop-B]}
  - {name: Loop-B, type: select, proxies: [Loop-A]}
`
	nodes, skipped, err := parseNodes([]byte(data), "groups")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, n := range nodes {
		ids[n.Name] = n.ID
	}
	for _, name := range []string{"residential", "nested"} {
		var config map[string]any
		for _, n := range nodes {
			if n.Name == name {
				config = n.Config
			}
		}
		if config == nil || config["dialer-proxy"] != ids["hop"] {
			t.Fatalf("%s did not keep its single-node group hop: %+v", name, config)
		}
	}
	reasons := map[string]string{}
	for _, issue := range skipped {
		reasons[issue.Name] = issue.Reason
	}
	for _, name := range []string{"multi", "dynamic", "direct", "loop"} {
		if !strings.Contains(reasons[name], "不能引用 DIRECT 或选择分组") {
			t.Errorf("%s: ambiguous group reference was accepted: %q", name, reasons[name])
		}
	}
	if len(nodes) != 4 {
		t.Fatalf("unexpected imported nodes: %v", ids)
	}
}

func TestInlineProvidersImportWithTopLevelNodes(t *testing.T) {
	data := `proxies:
  - {name: top-level, type: socks5, server: 203.0.113.10, port: 1080}
proxy-providers:
  remote:
    type: http
    url: https://example.invalid/sub
  inline-example:
    type: inline
    payload:
      - {name: inline-only, type: socks5, server: 203.0.113.11, port: 1080, dialer-proxy: top-level}
  inline-override:
    type: inline
    override: {dialer-proxy: top-level}
    payload:
      - {name: overridden, type: socks5, server: 203.0.113.12, port: 1080}
`
	nodes, skipped, err := parseNodes([]byte(data), "inline")
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 2 || nodes[0].Name != "top-level" || nodes[1].Name != "inline-only" || nodes[1].Config["dialer-proxy"] != nodes[0].ID {
		t.Fatalf("inline provider nodes were not imported in order: %+v", nodes)
	}
	if len(skipped) != 1 || skipped[0].Name != "overridden" || !strings.Contains(skipped[0].Reason, "override") {
		t.Fatalf("inline provider with override was not reported: %+v", skipped)
	}
	only := "proxy-providers:\n  p:\n    type: inline\n    payload:\n      - {name: a, type: socks5, server: 203.0.113.13, port: 1080}\n"
	if nodes, _, err := parseNodes([]byte(only), "only"); err != nil || len(nodes) != 1 {
		t.Fatalf("inline-only config did not import: %v %v", nodes, err)
	}
}

// #837, #790: Clash Verge Ninja's and Clash Neo's own node types are named,
// with the migration path, instead of a generic unsupported protocol; their
// fields never appear.
func TestImportNamesClientOnlyNinjaNodes(t *testing.T) {
	s, _ := Load(t.TempDir())
	data := `proxies:
 - {name: good, type: socks5, server: 203.0.113.10, port: 1080}
 - {name: hk-ninja, type: ninja, server: example.com, port: 443, password: secret-password, ninja-obf: secret-obf}
 - {name: upper, type: NINJA, server: example.com, port: 443}
 - {name: neo, type: nexo, server: example.com, port: 443}
 - {name: other, type: unknown-proto, server: example.com, port: 443}
`
	if err := s.Import("ninja", "", []byte(data), "ninja", 0, ""); err != nil || s.Count() != 1 {
		t.Fatalf("count=%d err=%v", s.Count(), err)
	}
	reasons, types := map[string]string{}, map[string]string{}
	for _, issue := range s.Sources[0].Skipped {
		reasons[issue.Name], types[issue.Name] = issue.Reason, issue.Type
	}
	ninja := clientOnlyTypes["ninja"]
	if reasons["hk-ninja"] != ninja || reasons["upper"] != ninja || reasons["neo"] != clientOnlyTypes["nexo"] || reasons["other"] != "节点协议暂不支持" {
		t.Fatalf("reasons = %v", reasons)
	}
	// #790: only the fixed client-only names are reported as the type.
	if types["hk-ninja"] != "ninja" || types["upper"] != "ninja" || types["neo"] != "nexo" || types["other"] != "" {
		t.Fatalf("types = %v", types)
	}
	report, _ := json.Marshal(s.Sources[0].Skipped)
	for _, secret := range []string{"secret-password", "secret-obf"} {
		if strings.Contains(string(report), secret) {
			t.Fatal("import diagnosis leaked a field value")
		}
	}
	only, _ := Load(t.TempDir())
	err := only.Import("ninja", "", []byte("proxies:\n - {name: a, type: ninja, server: example.com, port: 443}\n"), "ninja", 0, "")
	if err == nil || !strings.Contains(err.Error(), "Clash Verge Ninja") {
		t.Fatalf("all-ninja import: %v", err)
	}
}

// #974: MASQUE share links and YAML masque nodes name the protocol and why it
// cannot be imported instead of a generic unsupported protocol.
func TestImportExplainsMASQUENodes(t *testing.T) {
	link := "masque://secret-user@proxy.example.test:443?user=secret-user&sni=proxy.example.test&insecure=0&mode=flow&network=h3&ech"
	_, _, err := parseNodes([]byte(link), "link")
	if err == nil || !strings.Contains(err.Error(), "MASQUE 分享链接缺少 ECDSA 密钥") || !strings.Contains(err.Error(), "ECDSA") {
		t.Fatalf("masque link: %v", err)
	}
	if strings.Contains(err.Error(), "secret-user") || strings.Contains(err.Error(), "proxy.example.test") {
		t.Fatal("masque link error leaked link text")
	}

	data := `proxies:
 - {name: good, type: socks5, server: 203.0.113.10, port: 1080}
 - {name: warp, type: masque, server: 203.0.113.20, port: 443, private-key: secret-private, public-key: secret-public, ip: 172.16.0.2}
 - {name: upper, type: MASQUE, server: 203.0.113.21, port: 443}
`
	_, skipped, err := parseNodes([]byte(data), "yaml")
	if err != nil {
		t.Fatal(err)
	}
	want := unsupportedCoreTypes["masque"]
	if len(skipped) != 2 {
		t.Fatalf("skipped = %+v", skipped)
	}
	for _, issue := range skipped {
		if issue.Reason != want || issue.Type != "masque" {
			t.Fatalf("issue = %+v", issue)
		}
	}
	report, _ := json.Marshal(skipped)
	for _, secret := range []string{"secret-private", "secret-public"} {
		if strings.Contains(string(report), secret) {
			t.Fatal("import diagnosis leaked a field value")
		}
	}
}

func TestRealityNodesDefaultToChromeFingerprint(t *testing.T) {
	nodes, err := Parse([]byte(`proxies:
  - {name: bare, type: vless, server: r.example, port: 443, uuid: 0b1e2a3c-0000-4000-8000-000000000003, tls: true, reality-opts: {public-key: PUBKEY}}
  - {name: chosen, type: vless, server: r.example, port: 443, uuid: 0b1e2a3c-0000-4000-8000-000000000003, tls: true, client-fingerprint: firefox, reality-opts: {public-key: PUBKEY}}
  - {name: plain-tls, type: vless, server: t.example, port: 443, uuid: 0b1e2a3c-0000-4000-8000-000000000003, tls: true}
`), "src")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"bare": "chrome", "chosen": "firefox", "plain-tls": nil}
	for _, n := range nodes {
		if got := n.Config["client-fingerprint"]; got != want[n.Name] {
			t.Errorf("%s client-fingerprint = %v, want %v", n.Name, got, want[n.Name])
		}
	}
}

func TestImportSubscriptionNotices(t *testing.T) {
	const data = `proxies:
 - {name: '剩余流量：10 GB', type: http, server: 8.8.8.8, port: 8}
 - {name: '距离下次重置剩余: 3 天', type: http, server: 8.8.8.8, port: '8'}
 - {name: '套餐到期：2027-01-01', type: http, server: 8.8.8.8, port: 8}
 - {name: '强烈推荐使用官方客户端！', type: http, server: 8.8.8.8, port: 8}
 - {name: '官网：https://example.invalid/private-token', type: http, server: 8.8.8.8, port: 8}
 - {name: 'dependent', type: http, server: 192.0.2.1, port: 8080, dialer-proxy: '剩余流量：10 GB'}
 - {name: '普通节点', type: http, server: 8.8.8.8, port: 8}
 - {name: '官网：备用线路', type: http, server: 192.0.2.1, port: 8}
 - {name: '剩余流量：测试线路', type: http, server: 8.8.8.8, port: 8080}
`
	s, err := Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"initial import", "refresh"} {
		if err := s.Import("fixture", "", []byte(data), "fixture", 0, ""); err != nil {
			t.Fatal(err)
		}
		src := s.Sources[0]
		if len(src.Nodes) != 3 || len(src.Skipped) != 6 {
			t.Fatalf("%s: got %d selectable, %d skipped; want 3 and 6", name, len(src.Nodes), len(src.Skipped))
		}
		for i, n := range src.Nodes {
			if n.Name != []string{"普通节点", "官网：备用线路", "剩余流量：测试线路"}[i] {
				t.Fatalf("unexpected selectable node %q", n.Name)
			}
		}
		for _, issue := range src.Skipped[:5] {
			if !strings.Contains(issue.Reason, "订阅信息") || strings.Contains(issue.Name, "private-token") {
				t.Fatalf("unexpected notice report: %+v", issue)
			}
		}
		if !strings.Contains(src.Skipped[5].Reason, "代理链") {
			t.Fatalf("missing dependent-chain rejection: %+v", src.Skipped[5])
		}
	}
	// An all-notice refresh must leave the last usable subscription intact.
	onlyNotice := []byte(`proxies: [{name: '官网：https://example.invalid/private-token', type: http, server: 8.8.8.8, PORT: 8}]`)
	err = s.Import("fixture", "", onlyNotice, "fixture", 0, "")
	if err == nil || !strings.Contains(err.Error(), "订阅信息") || strings.Contains(err.Error(), "private-token") {
		t.Fatalf("unexpected all-notice diagnostic: %v", err)
	}
	if len(s.Sources) != 1 || len(s.Sources[0].Nodes) != 3 {
		t.Fatal("failed refresh replaced the last usable source")
	}

}

func TestClashJSONSurrogatePairsPreserveImportSemantics(t *testing.T) {
	const raw = `{"proxies":[{"name":"🧪 relay","type":"http","server":"proxy.example","port":8080,"secret":"\\ud83e\\uddea","number":18446744073709551615}],
	"proxy-providers":{"test":{"type":"inline","payload":[{"name":"🇸🇬","type":"http","server":"exit.example","port":443,"dialer-proxy":"🧪 relay"}]}},
	"dns":{"proxy-server-nameserver":["https://9.9.9.9/dns-query"]}}`
	escaped := strings.NewReplacer("🧪", `\ud83e\uddea`, "🇸🇬", `\uD83C\uDDF8\ud83c\uDDEC`).Replace(raw)
	var original, decoded Store
	for data, store := range map[string]*Store{raw: &original, escaped: &decoded} {
		if err := store.Import("test", "", []byte(data), "test", 0, ""); err != nil {
			t.Fatal(err)
		}
	}
	a, b := original.Sources[0], decoded.Sources[0]
	if len(b.Nodes) != 2 || !reflect.DeepEqual(a.Nodes, b.Nodes) || !reflect.DeepEqual(a.NodeDNS, b.NodeDNS) || len(b.NodeDNS) != 1 {
		t.Fatalf("unexpected decoded nodes or DNS: %+v", b)
	}
	for _, bad := range []string{
		strings.Replace(escaped, `\ud83e\uddea`, `\ud83e`, 1),
		strings.Replace(escaped, `"secret":`, `"🧪":0,"\ud83e\uddea":1,"secret":`, 1),
	} {
		if _, err := Parse([]byte(bad), "test"); err == nil {
			t.Fatal("accepted lone surrogate or duplicate key")
		}
	}
}

func TestInlineProviderNameOnlyOverrides(t *testing.T) {
	data := `proxies:
  - {name: final, type: http, server: exit.example, port: 443, dialer-proxy: "CNIX || 🇸🇬 1"}
proxy-providers:
  renamed:
    type: inline
    override: {additional-prefix: "CNIX || ", additional-suffix: " 1"}
    payload:
      - {name: "🇸🇬", type: anytls, server: sg.example, port: 20000, password: secret}
      - {name: "官网：https://token.example", type: http, server: 8.8.8.8, port: 8}
      - {name: loop, type: http, server: 127.0.0.1, port: 80}
  filtered:
    type: inline
    override: {additional-prefix: "X"}
    filter: foo
    payload: [{name: filtered, type: http, server: test.example, port: 80}]
  invalid:
    type: inline
    override: {additional-prefix: false}
    payload: [{name: invalid, type: http, server: test.example, port: 80}]
`
	nodes, skipped, err := parseNodes([]byte(data), "provider")
	if err != nil || len(nodes) != 2 || nodes[1].Name != "CNIX || 🇸🇬 1" || nodes[0].Config["dialer-proxy"] != nodes[1].ID || nodes[1].Config["password"] != "secret" {
		t.Fatalf("bad nodes %v, %v", nodes, err)
	}
	if len(skipped) != 4 || skipped[0].Name != "官网" || !strings.Contains(skipped[2].Reason, "override") || !strings.Contains(skipped[3].Reason, "override") {
		t.Fatalf("unexpected skips %v", skipped)
	}
}

func TestImportCloudflareSubscriptionNotices(t *testing.T) {
	const data = `proxies:
 - {name: '当前入口：示例', type: vless, server: 1.1.1.1, port: 443, tls: false, network: tcp}
 - {name: '官网:example.invalid/private-token', type: vless, server: 1.1.1.1, port: '443', tls: false}
 - {name: '当前入口：旧版', type: http, server: 8.8.8.8, port: 8}
 - {name: '当前入口：CDN', type: vless, server: 1.1.1.1, port: 443, tls: true}
 - {name: '普通节点', type: vless, server: 1.1.1.1, port: 443, tls: false}
 - {name: '官网：备用', type: vless, server: 1.1.1.1, port: 443}
 - {name: '套餐到期：备用', type: http, server: 1.1.1.1, port: 443, tls: false}
`
	var store Store
	for _, stage := range []string{"import", "refresh"} {
		if err := store.Import("fixture", "", []byte(data), "fixture", 0, ""); err != nil {
			t.Fatal(err)
		}
		src := store.Sources[0]
		if len(src.Nodes) != 4 || len(src.Skipped) != 3 {
			t.Fatalf("%s: %d selectable, %d skipped", stage, len(src.Nodes), len(src.Skipped))
		}
		for i, label := range []string{"当前入口", "官网", "当前入口"} {
			if issue := src.Skipped[i]; issue.Name != label || issue.Reason != "订阅信息占位节点" {
				t.Fatalf("%s: incorrect notice %d", stage, i)
			}
		}
	}
}

func TestNativeOutboundImportGuidance(t *testing.T) {
	const out = `"outbounds":[{"protocol":"hysteria","settings":{"auth":"private-value"}}]`
	var s Store
	err := s.Import("sample", "", []byte("{"+out+"}"), "", 0, "")
	f, ok := usererror.AsFailure(err)
	if !ok || f.Lead != "" || !strings.Contains(f.Reason, "outbounds") || !strings.Contains(f.Next, "分享链接") || strings.Contains(err.Error(), "private-value") {
		t.Fatalf("missing safe migration advice: %v", err)
	}
	// Existing Clash JSON is still importable even with unrelated metadata.
	if err := s.Import("sample", "", []byte(`{"proxies":[{"name":"ok","type":"http","server":"edge.example","port":80}],`+out+"}"), "", 0, ""); err != nil {
		t.Fatal(err)
	}
}
