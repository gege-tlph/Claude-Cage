package managedproxy

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const wireGuardExamplePreshared = "MzMzMzMzMzMzMzMzMzMzMzMzMzMzMzMzMzMzMzMzMzM="

// importRuntimeNodes imports data as one source and returns, by node name,
// each node's entry in the core configuration written when it is selected.
// With a Mihomo binary at hand (CAGE_TEST_REAL_MIHOMO or the build output)
// the core checks each configuration too.
func importRuntimeNodes(t *testing.T, data string) (map[string]map[string]any, *Store) {
	t.Helper()
	profile := t.TempDir()
	s, err := Load(profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Import("conf", "", []byte(data), "conf", 0, ""); err != nil {
		t.Fatalf("import failed: %v", err)
	}
	core := findTestMihomo(t)
	out := map[string]map[string]any{}
	for _, n := range s.Sources[0].Nodes {
		s.Selected = n.ID
		runtime, err := s.Runtime(profile)
		if err != nil {
			t.Fatalf("Runtime for %s: %v", n.Name, err)
		}
		var generated struct {
			Proxies []map[string]any `yaml:"proxies"`
		}
		if err := yaml.Unmarshal(runtime, &generated); err != nil {
			t.Fatal(err)
		}
		for _, p := range generated.Proxies {
			if p["name"] == n.ID {
				out[n.Name] = p
			}
		}
		if out[n.Name] == nil {
			t.Fatalf("runtime dropped node %s", n.Name)
		}
		if core != "" {
			path := filepath.Join(profile, "runtime.yaml")
			if err := os.WriteFile(path, runtime, 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), core, "-t", "-d", profile, "-f", path)
			cmd.Env = coreEnvironment(profile)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("Mihomo rejected node %s: %v, %s", n.Name, err, output)
			}
		}
	}
	return out, &s
}

// AmneziaVPN's AmneziaWG export with the 1.5 keys (S3/S4, I1–I5, J1–J3,
// Itime): every key reaches the core as amnezia-wg-option, numbers as
// integers; host-side keys and DNS stay out.
func TestWireGuardConfImportsAmneziaWG15(t *testing.T) {
	conf := "\ufeff# exported\r\n[Interface]\r\n" +
		"PrivateKey = " + wireGuardExampleKey + "\r\n" +
		"Address = 10.8.1.2/32, fd00:8::2/128\r\n" +
		"DNS = 1.1.1.1, 1.0.0.1\r\n" +
		"MTU = 1280\r\n" +
		"ListenPort = 51000\r\n" +
		"Table = off\r\n" +
		"PostUp = iptables -A FORWARD -i %i -j ACCEPT\r\n" +
		"Jc = 4\r\nJmin = 40\r\nJmax = 70\r\nS1 = 50\r\nS2 = 60\r\nS3 = 30\r\nS4 = 8\r\n" +
		"H1 = 1234567\r\nH2 = 2345678\r\nH3 = 3456789\r\nH4 = 4567890\r\n" +
		"I1 = <b 0xf6ab3267fa><c><b 0xf6ab><t><r 10>\r\nI2 = <b 0xf6ab3267fa><r 100>\r\nI3 =\r\nI4 =\r\nI5 =\r\n" +
		"J1 = <b 0xffffffff><c><b 0xf6ab><t><r 10>\r\nJ2 = <c><b 0xf6ab><t><wt 1000>\r\nJ3 = <t><b 0xf6ab><c><r 10>\r\n" +
		"Itime = 60\r\n\r\n" +
		"[Peer]\r\n" +
		"PublicKey = " + wireGuardExamplePublic + "\r\n" +
		"PresharedKey = " + wireGuardExamplePreshared + "\r\n" +
		"Endpoint = vpn.example.com:51820 # entry\r\n" +
		"AllowedIPs = 0.0.0.0/0, ::/0\r\n" +
		"PersistentKeepalive = 25\r\n"
	nodes, _ := importRuntimeNodes(t, conf)
	got := nodes["AmneziaWG vpn.example.com:51820"]
	if got == nil {
		t.Fatalf("node not named after its endpoint: %v", reflect.ValueOf(nodes).MapKeys())
	}
	for key, want := range map[string]any{
		"type": "wireguard", "server": "vpn.example.com", "port": 51820,
		"ip": "10.8.1.2", "ipv6": "fd00:8::2", "mtu": 1280, "persistent-keepalive": 25,
		"private-key": wireGuardExampleKey, "public-key": wireGuardExamplePublic,
		"pre-shared-key": wireGuardExamplePreshared, "udp": false,
	} {
		if !reflect.DeepEqual(got[key], want) {
			t.Errorf("%s = %#v, want %#v", key, got[key], want)
		}
	}
	if !reflect.DeepEqual(got["allowed-ips"], []any{"0.0.0.0/0", "::/0"}) {
		t.Errorf("allowed-ips = %#v", got["allowed-ips"])
	}
	for _, key := range []string{"dns", "remote-dns-resolve", "listen-port", "table", "postup", "post-up", "peers"} {
		if _, exists := got[key]; exists {
			t.Errorf("%s reached the core", key)
		}
	}
	want := map[string]any{
		"jc": 4, "jmin": 40, "jmax": 70, "s1": 50, "s2": 60, "s3": 30, "s4": 8,
		"h1": "1234567", "h2": "2345678", "h3": "3456789", "h4": "4567890",
		"i1": "<b 0xf6ab3267fa><c><b 0xf6ab><t><r 10>", "i2": "<b 0xf6ab3267fa><r 100>",
		"j1": "<b 0xffffffff><c><b 0xf6ab><t><r 10>", "j2": "<c><b 0xf6ab><t><wt 1000>", "j3": "<t><b 0xf6ab><c><r 10>",
		"itime": 60,
	}
	if !reflect.DeepEqual(got["amnezia-wg-option"], want) {
		t.Fatalf("amnezia-wg-option = %#v\nwant %#v", got["amnezia-wg-option"], want)
	}
}

// AmneziaWG 2 header ranges and AmneziaWG 3 keys: ranges stay strings, and a
// configuration with 3-only keys runs the core's version 3 device.
func TestWireGuardConfImportsAmneziaWG2And3(t *testing.T) {
	v2 := "[Interface]\nPrivateKey = " + wireGuardExampleKey + "\nAddress = 10.9.0.2/24\n" +
		"Jc = 5\nJmin = 10\nJmax = 50\nS1 = 15\nS2 = 18\nS3 = 20\nS4 = 23\n" +
		"H1 = 100000-200000\nH2 = 300000-400000\nH3 = 500000-600000\nH4 = 700000-800000\n" +
		"I1 = <r 32>\n\n[Peer]\nPublicKey = " + wireGuardExamplePublic + "\nEndpoint = 203.0.113.30:443\nAllowedIPs = 0.0.0.0/0\n"
	v3 := "[Interface]\nPrivateKey = " + wireGuardExampleKey + "\nAddress = 10.10.0.2\n" +
		"Jc = 3\nJmin = 64\nJmax = 128\nS1 = 0\nS2 = 0\nH1 = 1-100\nH2 = 101-200\nH3 = 201-300\nH4 = 301-400\n" +
		"HeaderProtectionKey = MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=\n" +
		"ContentPaddingAddition = 0-32\nRekeyAfterTime = 120\nRekeyTimeout = 5\nRejectAfterTime = 180\n" +
		"KeepaliveTimeout = 10\nMaxHandshakeAttempts = 18\nRandomTrailers = true\nDisableCookies = false\n" +
		"\n[Peer]\nPublicKey = " + wireGuardExamplePublic + "\nEndpoint = [2001:db8::30]:51820\nAllowedIPs = 0.0.0.0/0, ::/0\n"
	nodes, _ := importRuntimeNodes(t, v2+"\n"+v3)
	if len(nodes) != 2 {
		t.Fatalf("want 2 nodes from two [Interface] sections, got %v", reflect.ValueOf(nodes).MapKeys())
	}
	two := nodes["AmneziaWG 203.0.113.30:443"]
	if two == nil || two["ip"] != "10.9.0.2" {
		t.Fatalf("AmneziaWG 2 node: %#v", two)
	}
	wantTwo := map[string]any{"jc": 5, "jmin": 10, "jmax": 50, "s1": 15, "s2": 18, "s3": 20, "s4": 23,
		"h1": "100000-200000", "h2": "300000-400000", "h3": "500000-600000", "h4": "700000-800000", "i1": "<r 32>"}
	if !reflect.DeepEqual(two["amnezia-wg-option"], wantTwo) {
		t.Fatalf("AmneziaWG 2 option = %#v", two["amnezia-wg-option"])
	}
	three := nodes["AmneziaWG [2001:db8::30]:51820"]
	if three == nil || three["server"] != "2001:db8::30" {
		t.Fatalf("AmneziaWG 3 node: %v", reflect.ValueOf(nodes).MapKeys())
	}
	wantThree := map[string]any{"version": 3, "jc": 3, "jmin": 64, "jmax": 128, "s1": 0, "s2": 0,
		"h1": "1-100", "h2": "101-200", "h3": "201-300", "h4": "301-400",
		"header-protection-key": "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=", "content-padding-addition": "0-32",
		"rekey-after-time": "120", "rekey-timeout": "5", "reject-after-time": "180", "keepalive-timeout": "10",
		"max-handshake-attempts": "18", "random-trailers": true}
	if !reflect.DeepEqual(three["amnezia-wg-option"], wantThree) {
		t.Fatalf("AmneziaWG 3 option = %#v\nwant %#v", three["amnezia-wg-option"], wantThree)
	}
}

// Plain WireGuard with two peers: the core's peers list, each with its
// AllowedIPs; no AmneziaWG option. A second [Interface] with the same
// endpoint gets a numbered name.
func TestWireGuardConfImportsPeersAndNumbersSameEndpoint(t *testing.T) {
	iface := "[Interface]\nPrivateKey = " + wireGuardExampleKey + "\nAddress = 10.0.0.2/32\n"
	conf := iface +
		"[Peer]\nPublicKey = " + wireGuardExamplePublic + "\nEndpoint = 203.0.113.20:51820\nAllowedIPs = 0.0.0.0/1\nAllowedIPs = 128.0.0.0/1\n" +
		"[Peer]\nPublicKey = IiIiIiIiIiIiIiIiIiIiIiIiIiIiIiIiIiIiIiIiIiI=\nEndpoint = 203.0.113.21:51820\nAllowedIPs = 10.99.0.0/16\n" +
		iface + "[Peer]\nPublicKey = " + wireGuardExamplePublic + "\nEndpoint = 203.0.113.20:51820\nAllowedIPs = 0.0.0.0/0\n"
	nodes, _ := importRuntimeNodes(t, conf)
	first := nodes["WireGuard 203.0.113.20:51820"]
	if first == nil || nodes["WireGuard 203.0.113.20:51820 (2)"] == nil {
		t.Fatalf("names: %v", reflect.ValueOf(nodes).MapKeys())
	}
	if _, exists := first["amnezia-wg-option"]; exists {
		t.Fatal("plain WireGuard got an AmneziaWG option")
	}
	peers, _ := first["peers"].([]any)
	if len(peers) != 2 {
		t.Fatalf("peers = %#v", first["peers"])
	}
	one, _ := peers[0].(map[string]any)
	if !reflect.DeepEqual(one["allowed-ips"], []any{"0.0.0.0/1", "128.0.0.0/1"}) || one["server"] != "203.0.113.20" || one["port"] != 51820 {
		t.Fatalf("first peer = %#v", one)
	}
}

// A configuration that cannot become a node is skipped with a reason that
// names the key, never a value; the other nodes of the paste stay.
func TestWireGuardConfSkipsWithNamedReasons(t *testing.T) {
	good := "[Interface]\nPrivateKey = " + wireGuardExampleKey + "\nAddress = 10.0.0.2\n[Peer]\nPublicKey = " + wireGuardExamplePublic + "\nEndpoint = 203.0.113.40:51820\nAllowedIPs = 0.0.0.0/0\n"
	cases := []struct{ conf, reason string }{
		{"[Interface]\nPrivateKey = " + wireGuardExampleKey + "\nAddress = 10.0.0.3\nJc = four\n[Peer]\nEndpoint = 203.0.113.41:1\n", "AmneziaWG 参数 Jc 不是非负整数"},
		{"[Interface]\nPrivateKey = " + wireGuardExampleKey + "\nAddress = 10.0.0.3\nDisableCookies = maybe\n[Peer]\nEndpoint = 203.0.113.41:2\n", "AmneziaWG 参数 DisableCookies 不是 true 或 false"},
		{"[Interface]\nPrivateKey = " + wireGuardExampleKey + "\n[Peer]\nEndpoint = 203.0.113.41:3\n", "WireGuard 配置的 [Interface] 缺少 Address"},
		{"[Interface]\nPrivateKey = " + wireGuardExampleKey + "\nAddress = vpn\n[Peer]\nEndpoint = 203.0.113.41:4\n", "WireGuard 配置的 Address 不是 IP 地址"},
		{"[Interface]\nPrivateKey = " + wireGuardExampleKey + "\nAddress = 10.0.0.3\nMTU = 70000\n[Peer]\nEndpoint = 203.0.113.41:5\n", "WireGuard 配置的 MTU 不在 576–65535 之间"},
		{"[Interface]\nPrivateKey = " + wireGuardExampleKey + "\nAddress = 10.0.0.3\n", "WireGuard 配置缺少 [Peer]"},
		{"[Interface]\nPrivateKey = " + wireGuardExampleKey + "\nAddress = 10.0.0.3\n[Peer]\nPublicKey = " + wireGuardExamplePublic + "\n", "WireGuard 配置第 1 个 [Peer] 缺少 Endpoint"},
		{"[Interface]\nPrivateKey = " + wireGuardExampleKey + "\nAddress = 10.0.0.3\n[Peer]\nEndpoint = 203.0.113.41\n", "WireGuard 配置第 1 个 [Peer] 的 Endpoint 不是“主机:端口”"},
		{"[Interface]\nPrivateKey = " + wireGuardExampleKey + "\nAddress = 10.0.0.3\n[Peer]\nEndpoint = 203.0.113.41:0\n", "WireGuard 配置第 1 个 [Peer] 的 Endpoint 端口不在 1–65535 之间"},
		{"[Interface]\nPrivateKey = " + wireGuardExampleKey + "\nAddress = 10.0.0.3\n[Peer]\nEndpoint = 203.0.113.41:6\nPersistentKeepalive = soon\n", "WireGuard 配置第 1 个 [Peer] 的 PersistentKeepalive 不在 0–65535 之间"},
		{"[Interface]\nPrivateKey = " + wireGuardExampleKey + "\nAddress = 10.0.0.3\n[Peer]\nEndpoint = 203.0.113.41:7\nAllowedIPs = 0.0.0.0/0\n[Peer]\nEndpoint = 203.0.113.42:7\n", "WireGuard 配置第 2 个 [Peer] 缺少 AllowedIPs"},
		{"[Interface]\nPrivateKey = /etc/wireguard/private.key\nAddress = 10.0.0.3\n[Peer]\nEndpoint = 203.0.113.41:8\n", "WireGuard 节点的 private-key 必须直接填写 32 字节的 Base64 私钥，不能引用本机文件"},
	}
	for _, c := range cases {
		s, err := Load(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Import("conf", "", []byte(good+c.conf), "conf", 0, ""); err != nil {
			t.Fatalf("%s: import failed: %v", c.reason, err)
		}
		if s.Count() != 1 || len(s.Sources[0].Skipped) != 1 {
			t.Fatalf("%s: nodes %d, skipped %+v", c.reason, s.Count(), s.Sources[0].Skipped)
		}
		skipped := s.Sources[0].Skipped[0]
		if skipped.Reason != c.reason || skipped.Index != 2 || skipped.Type != "wireguard" {
			t.Errorf("skipped = %+v, want reason %q", skipped, c.reason)
		}
		if strings.Contains(skipped.Reason+skipped.Name, wireGuardExampleKey) || strings.Contains(skipped.Reason, "/etc/") {
			t.Errorf("reason quotes a value: %+v", skipped)
		}
	}
}

// Text that only mentions [Interface] inside a comment is not a
// configuration; YAML and share links keep their own paths.
func TestWireGuardConfDetection(t *testing.T) {
	if _, ok := wireGuardConfText([]byte("# [Interface]\nproxies: []\n")); ok {
		t.Fatal("a commented [Interface] was read as a configuration")
	}
	if _, ok := wireGuardConfText([]byte("  [interface]  \nAddress = 10.0.0.2\n")); !ok {
		t.Fatal("a lower-case [Interface] was not read")
	}
	s, err := Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	err = s.Import("bad", "", []byte("[Peer]\nEndpoint = 203.0.113.1:1\n"), "bad", 0, "")
	if err == nil || !strings.Contains(err.Error(), "WireGuard/AmneziaWG 配置") {
		t.Fatalf("a [Peer] without [Interface] gave %v", err)
	}
}

// AmneziaWG 1.5 and 3 options in Clash YAML pass through to the core as
// written (the 1.0 keys are covered by
// TestWireGuardImportPreservesInlineKeyUDPAndAmneziaOptions).
func TestWireGuardYAMLPassesAmneziaWG15And3Options(t *testing.T) {
	const data = `proxies:
 - name: awg15
   type: wireguard
   server: 203.0.113.50
   port: 51820
   ip: 10.0.0.5
   private-key: "` + wireGuardExampleKey + `"
   public-key: "` + wireGuardExamplePublic + `"
   amnezia-wg-option:
     jc: 4
     jmin: 40
     jmax: 70
     s1: 50
     s2: 60
     s3: 30
     s4: 8
     h1: 1234567
     h2: 2345678
     h3: 3456789
     h4: 4567890
     i1: <b 0xf6ab3267fa><r 10>
     i2: <r 100>
     j1: <b 0xffffffff><c><t>
     j2: <c><t><wt 1000>
     j3: <t><c><r 10>
     itime: 60
 - name: awg3
   type: wireguard
   server: 203.0.113.51
   port: 51820
   ip: 10.0.0.6
   private-key: "` + wireGuardExampleKey + `"
   public-key: "` + wireGuardExamplePublic + `"
   amnezia-wg-option:
     version: 3
     jc: 3
     jmin: 64
     jmax: 128
     h1: 1-100
     h2: 101-200
     h3: 201-300
     h4: 301-400
     header-protection-key: MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=
     content-padding-addition: 0-32
     rekey-after-time: 120
     rekey-timeout: 5
     reject-after-time: 180
     keepalive-timeout: 10
     max-handshake-attempts: 18
     random-trailers: true
     disable-cookies: true
`
	var input struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal([]byte(data), &input); err != nil {
		t.Fatal(err)
	}
	nodes, _ := importRuntimeNodes(t, data)
	for _, p := range input.Proxies {
		name := p["name"].(string)
		if !reflect.DeepEqual(nodes[name]["amnezia-wg-option"], p["amnezia-wg-option"]) {
			t.Errorf("%s: amnezia-wg-option = %#v\nwant %#v", name, nodes[name]["amnezia-wg-option"], p["amnezia-wg-option"])
		}
	}
}
