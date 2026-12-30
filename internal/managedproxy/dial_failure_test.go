package managedproxy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

func TestClassifyDialFailure(t *testing.T) {
	const dial = `time="2026-11-29T12:00:00Z" level=warning msg="[TCP] dial CAGE (match InUser/cage) 127.0.0.1:50000 --> ipv4.icanhazip.com:443 error: `
	for _, tc := range []struct {
		name, line, stage, cause string
	}{
		// Written by the bundled core v1.19.33 on Linux.
		{"interface gone", dial + `203.0.113.5:443 connect error: dial tcp 203.0.113.5:443: no such device"`, DialStageBind, "interface-missing"},
		{"name not found", dial + `node.example.com:443 connect error: dns resolve failed: couldn't find ip"`, DialStageResolve, "not-found"},
		{"AnyTLS closed session", dial + "failed to create session: use of closed network connection", DialStageHandshake, "session-closed"},
		{"session EOF", dial + "failed to create session: EOF", DialStageHandshake, "session-closed"},
		{"session broken pipe", dial + "failed to create session: write tcp 192.0.2.7:8888->192.0.2.1:443: write: broken pipe", DialStageHandshake, "session-closed"},
		{"HTTP redirect", dial + "203.0.113.5:443 connect error: unexpected status: 302 Moved temporarily", DialStageHandshake, "http-302"},
		{"HTTP CONNECT redirect", dial + "can not connect remote err code: 302", DialStageHandshake, "http-302"},
		// An HTTP or SOCKS5 node's answers, as v1.19.33 words them.
		{"HTTP password", dial + `HTTP need auth"`, DialStageHandshake, "proxy-auth"},
		{"SOCKS5 without a common method", dial + `SOCKS need auth"`, DialStageHandshake, "proxy-auth"},
		{"SOCKS5 password", dial + `rejected username/password"`, DialStageHandshake, "proxy-auth"},
		{"HTTP limit", dial + `can not connect remote err code: 429"`, DialStageHandshake, "proxy-limit"},
		{"HTTP forbidden", dial + `can not connect remote err code: 403"`, DialStageHandshake, "proxy-denied"},
		{"HTTP relay password", dial + `203.0.113.5:443 connect error: HTTP need auth"`, DialStageHandshake, "proxy-auth"},
		{"SSH host key algorithms", dial + "ssh: handshake failed: ssh: no common algorithm for host key", DialStageHandshake, "host-key"},
		{"SSH verification", dial + "ssh: handshake failed: host key verification failed", DialStageHandshake, "host-key"},
		{"peer domain timed out", dial + "resolve endpoint domain: context deadline exceeded", DialStageResolve, "unavailable"},
		{"multiple peers", dial + "resolve endpoint domain for peer 3: dns resolve failed: couldn't find ip", DialStageResolve, "not-found"},
		{"relayed domain", dial + "198.51.100.7:443 connect error: relay.example.com:443 connect error: no such host", DialStageResolve, "not-found"},
		{"resolvers unreachable", dial + `node.example.com:443 connect error: dns resolve failed: all DNS requests failed, first error: read udp 192.0.2.4:36705->192.0.2.53:53: read: connection refused"`, DialStageResolve, "unavailable"},
		{"port closed", dial + `203.0.113.5:443 connect error: dial tcp 203.0.113.5:443: connect: connection refused"`, DialStageConnect, "refused"},
		{"no answer", dial + `203.0.113.5:443 connect error: dial tcp 203.0.113.5:443: i/o timeout"`, DialStageConnect, "timeout"},
		{"no route", dial + `203.0.113.5:443 connect error: dial tcp 203.0.113.5:443: connect: network is unreachable"`, DialStageConnect, "unreachable"},
		{"relay refused", dial + `198.51.100.7:8443 connect error: 203.0.113.5:443 connect error: dial tcp 203.0.113.5:443: connect: connection refused"`, DialStageConnect, "refused"},
		{"closed behind a relay", dial + `198.51.100.7:8443 connect error: EOF"`, DialStageHandshake, "closed"},
		{"REALITY key", dial + `203.0.113.5:443 connect error: x509: certificate signed by unknown authority"`, DialStageHandshake, "certificate"},
		{"certificate name", dial + `203.0.113.5:443 connect error: x509: certificate is valid for a.example.com, not b.example.com"`, DialStageHandshake, "certificate"},
		{"certificate chain", dial + `203.0.113.5:443 connect error: tls: failed to verify certificate: x509: certificate signed by unknown authority"`, DialStageHandshake, "certificate"},
		{"not a TLS port", dial + `203.0.113.5:80 connect error: tls: first record does not look like a TLS handshake"`, DialStageHandshake, "not-tls"},
		{"Hysteria2 password", dial + `authentication failed, status code: 404"`, DialStageHandshake, "rejected"},
		{"UDP without answer", dial + `context deadline exceeded"`, DialStageHandshake, "timeout"},
		// Issue 770: the port answers and the handshake never completes.
		{"handshake without answer", dial + `203.0.113.5:610 connect error: context deadline exceeded"`, DialStageHandshake, "timeout"},
		// Issue 1106, Windows 10 with IP_UNICAST_IF set and no usable source address.
		{"Windows 10049", dial + `203.0.113.5:443 connect error: dial tcp 203.0.113.5:443: connectex: The requested address is not valid in its context."`, DialStageBind, "address-unavailable"},
		// From Go's error tables for the other systems; not captured from a core running there.
		{"Windows 10049 in Chinese", dial + `203.0.113.5:443 connect error: dial tcp 203.0.113.5:443: connectex: 在其上下文中，该请求的地址无效。"`, DialStageBind, "address-unavailable"},
		{"Windows refused", dial + `203.0.113.5:443 connect error: dial tcp 203.0.113.5:443: connectex: No connection could be made because the target machine actively refused it."`, DialStageConnect, "refused"},
		{"Windows refused in Chinese", dial + `203.0.113.5:443 connect error: dial tcp 203.0.113.5:443: connectex: 由于目标计算机积极拒绝，无法连接。"`, DialStageConnect, "refused"},
		{"Windows timeout", dial + `203.0.113.5:443 connect error: dial tcp 203.0.113.5:443: connectex: A connection attempt failed because the connected party did not properly respond after a period of time, or established connection failed because connected host has failed to respond."`, DialStageConnect, "timeout"},
		{"Windows unreachable", dial + `203.0.113.5:443 connect error: dial tcp 203.0.113.5:443: connectex: A socket operation was attempted to an unreachable network."`, DialStageConnect, "unreachable"},
		{"Windows bind", dial + `203.0.113.5:443 connect error: dial tcp 203.0.113.5:443: bind: An attempt was made to access a socket in a way forbidden by its access permissions."`, DialStageBind, "refused"},
		{"macOS source address", dial + `203.0.113.5:443 connect error: dial tcp 203.0.113.5:443: connect: can't assign requested address"`, DialStageBind, "address-unavailable"},
		{"Linux source address", dial + `203.0.113.5:443 connect error: dial tcp 203.0.113.5:443: bind: cannot assign requested address"`, DialStageBind, "address-unavailable"},
		{"macOS timeout", dial + `203.0.113.5:443 connect error: dial tcp 203.0.113.5:443: connect: operation timed out"`, DialStageConnect, "timeout"},
		{"macOS no route", dial + `203.0.113.5:443 connect error: dial tcp 203.0.113.5:443: connect: no route to host"`, DialStageConnect, "unreachable"},
		{"reset", dial + `203.0.113.5:443 connect error: read tcp 192.0.2.4:50000->203.0.113.5:443: read: connection reset by peer"`, DialStageConnect, "reset"},
		{"REALITY", dial + `203.0.113.5:443 connect error: REALITY authentication failed"`, DialStageHandshake, "reality"},
		// Issue 1184, as Go's TLS words it.
		{"ECH without usable config", dial + `example.com:443 connect error: tls: EncryptedClientHelloConfigList contains no valid configs"`, DialStageHandshake, "ech"},
		{"ECH rejected", dial + `example.com:443 connect error: tls: server rejected ECH"`, DialStageHandshake, "ech"},
		// Older cores and records that were already redacted.
		{"REALITY redacted", "[ip] connect error: reality authentication failed", DialStageHandshake, "reality"},
		{"REALITY short", "REALITY: auth failed", DialStageHandshake, "reality"},
		{"REALITY verification", "reality verification failed", DialStageHandshake, "reality"},
	} {
		failure, ok := ClassifyDialFailure(tc.line)
		if !ok || failure.Stage != tc.stage || failure.Cause != tc.cause || failure.Hop != "" {
			t.Errorf("%s: got %+v (%v), want %s/%s", tc.name, failure, ok, tc.stage, tc.cause)
		}
	}
	for _, line := range []string{
		`level=info msg="[TCP] 127.0.0.1:50000 --> ipv4.icanhazip.com:443 match Match using CAGE"`,
		`level=warning msg="Mihomo shutting down"`,
		"connect error: context deadline exceeded",
		dial + "use of closed network connection",
		"REALITY Authentication: true",
		"unreality authentication failed",
		dial + "dns resolve failed: context deadline exceeded",
		dial + "dns resolve failed: couldn't find ip",
		dial + "198.51.100.1:443 connect error: dns resolve failed: all DNS requests failed",
		dial + "outer.example.com:443 connect error: [2001:db8::1]:443 connect error: dns resolve failed",
		dial + "target site.example.com:443 connect error: dns resolve failed",
		dial + "can not connect remote err code: 404",
		dial + `203.0.113.5:443 connect error: something this table has never seen"`,
	} {
		if failure, ok := ClassifyDialFailure(line); ok {
			t.Errorf("classified as %+v: %s", failure, line)
		}
	}
}

func TestDialFailureRecordSurvivesRedaction(t *testing.T) {
	for _, rule := range dialFailureRules {
		for _, hop := range []string{"", RouteHopSingle, RouteHopRelay, RouteHopExit} {
			for _, domain := range []bool{false, true} {
				want := DialFailure{Stage: rule.stage, Cause: rule.cause, Hop: hop, DomainServer: domain}
				if rule.stage == DialStageResolve && !domain {
					if _, ok := ParseDialFailure(want.marker()); ok {
						t.Errorf("accepted an unconfirmed DNS failure: %s", want.marker())
					}
					continue
				}
				if got, ok := ParseDialFailure(diagnostics.Redact(want.marker())); !ok || got != want {
					t.Errorf("%+v was stored as %q", want, diagnostics.Redact(want.marker()))
				}
			}
		}
	}
	if _, ok := ParseDialFailure("REALITY authentication failed"); ok {
		t.Error("a core log line was read as a record")
	}
}

func TestDialRouteDistinguishesPeerAndWebsiteLookups(t *testing.T) {
	const config = `proxies:
  - {name: direct, type: hysteria2, server: direct.example.com, port: 443}
  - {name: relayed, type: hysteria2, server: relayed.example.com, port: 443, dialer-proxy: direct}
  - {name: address, type: hysteria2, server: 192.0.2.5, port: 443}
  - {name: tunnel, type: wireguard, server: vpn.example.com, port: 443}
proxy-groups: [{name: CAGE, type: select, proxies: [direct]}]
`
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	directPeer := func(protocol, proxy string) string { return directNodePeer(configPath, protocol, proxy) }
	for _, tc := range []struct {
		dial string
		peer bool
	}{
		{"[TCP] dial CAGE", true},
		{"[TCP] dial direct", true},
		{"[UDP] dial CAGE", false},
		{"[TCP] dial relayed", false},
		{"[TCP] dial address", false},
		{"[TCP] dial tunnel", false},
	} {
		failure, endpoints, ok := classifyDial(tc.dial+" --> site.example.com:443 error: dns resolve failed: context deadline exceeded", directPeer)
		failure.Hop = endpointsHop(endpoints, configPath, nil)
		if ok != tc.peer || ok && failure != (DialFailure{DialStageResolve, "unavailable", RouteHopSingle, true}) {
			t.Errorf("%s: %v %+v", tc.dial, ok, failure)
		}
	}
}

func TestCoreLogStreamNamesOnlyTheConfirmedHop(t *testing.T) {
	const relay, relay2, exit = "0123456789abcdef01234567", "fedcba9876543210fedcba98", "89abcdef0123456789abcdef"
	chain := "proxies: [{name: " + relay + ", type: vless, server: 198.51.100.1, port: 443}, {name: " + exit + ", type: vless, server: exit.example.com, port: 8443, dialer-proxy: " + relay + "}]\nproxy-groups: [{name: CAGE, type: select, proxies: [" + exit + "]}]\n"
	relayGroupChain := "proxies: [{name: " + relay + ", type: anytls, server: 198.51.100.1, port: 443}, {name: " + relay2 + ", type: anytls, server: 198.51.100.2, port: 443}, {name: " + exit + ", type: vless, server: exit.example.com, port: 8443, dialer-proxy: CAGE-RELAY-0}]\nproxy-groups: [{name: CAGE, type: select, proxies: [" + exit + "]}, {name: CAGE-RELAY-0, type: fallback, proxies: [" + relay + ", " + relay2 + "]}]\n"
	single := func(server string) string {
		return "proxies: [{name: " + exit + ", type: vless, server: " + server + ", port: 443}]\nproxy-groups: [{name: CAGE, type: select, proxies: [" + exit + "]}]\n"
	}
	for _, tc := range []struct {
		name, config, line string
		want               DialFailure
	}{
		{"relay", chain, "[TCP] dial CAGE --> ipv4.icanhazip.com:443 error: exit.example.com:8443 connect error: 198.51.100.1:443 connect error: REALITY authentication failed",
			DialFailure{DialStageHandshake, "reality", RouteHopRelay, false}},
		{"exit", chain, "[TCP] dial CAGE --> ipv4.icanhazip.com:443 error: EXIT.example.com:8443 connect error: REALITY authentication failed",
			DialFailure{DialStageHandshake, "reality", RouteHopExit, true}},
		{"relay refused", chain, "[TCP] dial CAGE --> ipv4.icanhazip.com:443 error: exit.example.com:8443 connect error: 198.51.100.1:443 connect error: dial tcp 198.51.100.1:443: connect: connection refused",
			DialFailure{DialStageConnect, "refused", RouteHopRelay, false}},
		{"exit closed behind the relay", chain, "[TCP] dial CAGE --> ipv4.icanhazip.com:443 error: exit.example.com:8443 connect error: EOF",
			DialFailure{DialStageHandshake, "closed", RouteHopExit, true}},
		{"exit behind relay group", relayGroupChain, "[TCP] dial CAGE --> ipv4.icanhazip.com:443 error: exit.example.com:8443 connect error: REALITY authentication failed",
			DialFailure{DialStageHandshake, "reality", RouteHopExit, true}},
		{"relay group candidate failed", relayGroupChain, "[TCP] dial CAGE --> ipv4.icanhazip.com:443 error: exit.example.com:8443 connect error: 198.51.100.2:443 connect error: dial tcp 198.51.100.2:443: connect: connection refused",
			DialFailure{DialStageConnect, "refused", RouteHopRelay, false}},
		{"shared endpoint with relay group", "proxies: [{name: " + relay + ", type: anytls, server: 198.51.100.1, port: 443}, {name: " + relay2 + ", type: anytls, server: exit.example.com, port: 8443}, {name: " + exit + ", type: vless, server: exit.example.com, port: 8443, dialer-proxy: CAGE-RELAY-0}]\nproxy-groups: [{name: CAGE, type: select, proxies: [" + exit + "]}, {name: CAGE-RELAY-0, type: fallback, proxies: [" + relay + ", " + relay2 + "]}]\n",
			"[TCP] dial CAGE --> ipv4.icanhazip.com:443 error: exit.example.com:8443 connect error: REALITY authentication failed",
			DialFailure{DialStageHandshake, "reality", "", true}},
		{"single", single(`"2001:db8::1"`), "[TCP] dial CAGE --> ipv4.icanhazip.com:443 error: [2001:db8::1]:443 connect error: REALITY authentication failed",
			DialFailure{DialStageHandshake, "reality", RouteHopSingle, false}},
		{"single unbound", single("198.51.100.1"), "[TCP] dial CAGE --> ipv4.icanhazip.com:443 error: 198.51.100.1:443 connect error: dial tcp 198.51.100.1:443: connectex: The requested address is not valid in its context.",
			DialFailure{DialStageBind, "address-unavailable", RouteHopSingle, false}},
		{"shared endpoint", "proxies: [{name: " + relay + ", type: vless, server: 198.51.100.1, port: 443}, {name: " + exit + ", type: vless, server: 198.51.100.1, port: 443, dialer-proxy: " + relay + "}]\nproxy-groups: [{name: CAGE, type: select, proxies: [" + exit + "]}]\n",
			"[TCP] dial CAGE --> ipv4.icanhazip.com:443 error: 198.51.100.1:443 connect error: 198.51.100.1:443 connect error: REALITY authentication failed",
			DialFailure{DialStageHandshake, "reality", "", false}},
		// An auto 前置 (CAGE-RELAY-*) is one hop whose candidates the core
		// picks per connection (upstream d9a84111): the exit behind it is
		// named, and so is the candidate a connection used (above).
		{"exit behind auto relay", "proxies: [{name: " + relay + ", type: vless, server: 198.51.100.1, port: 443}, {name: " + exit + ", type: vless, server: exit.example.com, port: 8443, dialer-proxy: CAGE-RELAY-0}]\nproxy-groups: [{name: CAGE, type: select, proxies: [" + exit + "]}, {name: CAGE-RELAY-0, type: fallback, proxies: [" + relay + "]}]\n",
			"[TCP] dial CAGE --> ipv4.icanhazip.com:443 error: exit.example.com:8443 connect error: REALITY authentication failed",
			DialFailure{DialStageHandshake, "reality", RouteHopExit, true}},
		{"endpoint outside route", single("198.51.100.1"), "[TCP] dial CAGE --> ipv4.icanhazip.com:443 error: 192.0.2.9:443 connect error: REALITY authentication failed",
			DialFailure{DialStageHandshake, "reality", "", false}},
		{"single domain timed out", single("node.example.com"), "[TCP] dial CAGE --> ipv4.icanhazip.com:443 error: node.example.com:443 connect error: dial tcp 203.0.113.5:443: i/o timeout",
			DialFailure{DialStageConnect, "timeout", RouteHopSingle, true}},
		{"direct AnyTLS peer reset", strings.Replace(single("node.example.com"), "type: vless", "type: anytls", 1),
			"[TCP] dial CAGE --> site.example.test:443 error: failed to create session: read tcp 192.0.2.2:5020->192.0.2.1:443: read: connection reset by peer",
			DialFailure{DialStageConnect, "reset", RouteHopSingle, true}},
		{"direct AnyTLS IP reset", strings.Replace(single("192.0.2.1"), "type: vless", "type: anytls", 1),
			"[TCP] dial CAGE --> site.example.test:443 error: failed to create session: read tcp 192.0.2.2:5020->192.0.2.1:443: read: connection reset by peer",
			DialFailure{DialStageConnect, "reset", RouteHopSingle, false}},
		{"AnyTLS other connection", strings.Replace(single("node.example.com"), "type: vless", "type: anytls", 1),
			"[TCP] dial CAGE --> site.example.test:443 error: read tcp 192.0.2.2:5020->192.0.2.1:443: read: connection reset by peer",
			DialFailure{DialStageConnect, "reset", "", false}},
		// An HTTP or SOCKS5 node's answer never names the node: a wrapper in
		// front of it is the next hop.
		{"single answered", single("198.51.100.1"), "[TCP] dial CAGE (match InUser/cage) 127.0.0.1:5000 --> ipv4.icanhazip.com:443 error: HTTP need auth",
			DialFailure{DialStageHandshake, "proxy-auth", RouteHopSingle, false}},
		{"exit answered", chain, "[TCP] dial CAGE (match InUser/cage) 127.0.0.1:5000 --> ipv4.icanhazip.com:443 error: rejected username/password",
			DialFailure{DialStageHandshake, "proxy-auth", RouteHopExit, false}},
		{"exit answered behind relay group", relayGroupChain, "[TCP] dial CAGE --> ipv4.icanhazip.com:443 error: can not connect remote err code: 403",
			DialFailure{DialStageHandshake, "proxy-denied", RouteHopExit, false}},
		{"relay answered", chain, "[TCP] dial CAGE --> ipv4.icanhazip.com:443 error: exit.example.com:8443 connect error: can not connect remote err code: 429",
			DialFailure{DialStageHandshake, "proxy-limit", RouteHopRelay, false}},
		{"relay group answered", relayGroupChain, "[TCP] dial CAGE --> ipv4.icanhazip.com:443 error: exit.example.com:8443 connect error: HTTP need auth",
			DialFailure{DialStageHandshake, "proxy-auth", RouteHopRelay, false}},
		{"another node answered", single("198.51.100.1"), "[TCP] dial " + relay + " --> ipv4.icanhazip.com:443 error: HTTP need auth",
			DialFailure{DialStageHandshake, "proxy-auth", "", false}},
		{"another chain's relay answered", chain, "[TCP] dial CAGE --> ipv4.icanhazip.com:443 error: 192.0.2.9:443 connect error: HTTP need auth",
			DialFailure{DialStageHandshake, "proxy-auth", "", false}},
		{"no hop before the first node", single("198.51.100.1"), "[TCP] dial CAGE --> ipv4.icanhazip.com:443 error: 198.51.100.1:443 connect error: rejected username/password",
			DialFailure{DialStageHandshake, "proxy-auth", "", false}},
		{"no endpoint", single("198.51.100.1"), "REALITY authentication failed",
			DialFailure{DialStageHandshake, "reality", "", false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := t.TempDir()
			if err := os.MkdirAll(Dir(profile), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(Dir(profile), "config.yaml"), []byte(tc.config), 0600); err != nil {
				t.Fatal(err)
			}
			store := diagnostics.New(profile)
			stream := CoreLogStream(store, profile, "warn")
			_, _ = stream.Write([]byte(tc.line + "\n"))
			_, _ = stream.Write([]byte("level=info msg=\"[TCP] 127.0.0.1:50000 --> ipv4.icanhazip.com:443 match Match using CAGE\"\n"))
			_ = stream.Close()
			events, err := store.EventsSince(time.Now().Add(-time.Minute), "proxy")
			if err != nil {
				t.Fatal(err)
			}
			var failures []DialFailure
			for _, event := range events {
				for _, private := range []string{"198.51.100.1", "198.51.100.2", "exit.example.com", "node.example.com", "203.0.113.5", "2001:db8::1", "192.0.2.9", relay, relay2, exit} {
					if strings.Contains(strings.ToLower(event.Message), private) {
						t.Fatalf("stored core log kept %q: %s", private, event.Message)
					}
				}
				if failure, ok := ParseDialFailure(event.Message); ok {
					failures = append(failures, failure)
				}
			}
			if len(failures) != 1 || failures[0] != tc.want {
				t.Fatalf("records = %+v, want %+v", failures, tc.want)
			}
		})
	}
}

// In #777 relay mode the bind relay dials every candidate of an auto relay
// group for the core's health checks, and logs a failed one like any dial. A
// broken candidate the group does not use is no hop of this probe's route
// (cage-13 M-S1): the one in use is, and the core is asked once for both.
func TestRelayGroupHealthCheckOfAnUnusedCandidateNamesNoHop(t *testing.T) {
	const config = "proxies:\n" +
		"  - {name: " + BindRelayName + ", type: socks5, server: 127.0.0.1, port: 41234}\n" +
		"  - {name: a, type: ss, server: 198.51.100.1, port: 443, dialer-proxy: " + BindRelayName + "}\n" +
		"  - {name: b, type: ss, server: 198.51.100.2, port: 443, dialer-proxy: " + BindRelayName + "}\n" +
		"  - {name: exit, type: ss, server: 203.0.113.9, port: 443, dialer-proxy: CAGE-RELAY-0}\n" +
		"proxy-groups:\n  - {name: CAGE, type: select, proxies: [exit]}\n  - {name: CAGE-RELAY-0, type: fallback, proxies: [a, b]}\n"
	profile := t.TempDir()
	if err := os.MkdirAll(Dir(profile), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(Dir(profile), "config.yaml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	asked := 0
	previous := relayGroupNow
	relayGroupNow = func(_ context.Context, gotProfile, group string) string {
		asked++
		if gotProfile != profile || group != "CAGE-RELAY-0" {
			t.Fatalf("asked %q about %q", gotProfile, group)
		}
		return "b"
	}
	t.Cleanup(func() { relayGroupNow = previous })

	store := diagnostics.New(profile)
	stream := CoreLogStream(store, profile, "warn")
	for _, candidate := range []string{"198.51.100.1:443", "198.51.100.2:443"} {
		_, _ = stream.Write([]byte("[TCP] dial " + BindRelayName + " --> " + candidate + " error: " + candidate + " connect error: dial tcp4 " + candidate + ": i/o timeout\n"))
	}
	_ = stream.Close()
	events, err := store.EventsSince(time.Now().Add(-time.Minute), "proxy")
	if err != nil {
		t.Fatal(err)
	}
	var hops []string
	for _, event := range events {
		if failure, ok := ParseDialFailure(event.Message); ok {
			hops = append(hops, failure.Hop)
		}
	}
	if len(hops) != 2 || hops[0] != "" || hops[1] != RouteHopRelay {
		t.Fatalf("hops = %q, want the unused candidate unnamed and the used one as the relay", hops)
	}
	if asked != 1 {
		t.Fatalf("the core was asked %d times, want once for both lines", asked)
	}
}

// A direct AnyTLS session is opened before the website is looked up, so its
// lookup failure is the node's. A relayed node, another protocol or another
// group names no node.
func TestAnyTLSSessionLookupNamesTheNode(t *testing.T) {
	const dial = "[TCP] dial CAGE (match InUser/cage) 127.0.0.1:50000 --> example.test:443 error: "
	const missing = "failed to create session: dns resolve failed: couldn't find ip"
	const direct = "proxies: [{name: exit, type: anytls, server: node.example.invalid, port: 443}]\nproxy-groups: [{name: CAGE, type: select, proxies: [exit]}]\n"
	for _, tc := range []struct{ name, config, line, cause string }{
		{"not found", direct, dial + missing, "not-found"},
		{"timeout", direct, dial + "failed to create session: dns resolve failed: all DNS requests failed", "unavailable"},
		{"website", direct, dial + "dns resolve failed: couldn't find ip", ""},
		{"other group", direct, strings.Replace(dial, "CAGE", "other", 1) + missing, ""},
		{"udp", direct, strings.Replace(dial, "TCP", "UDP", 1) + missing, ""},
		{"address", strings.Replace(direct, "node.example.invalid", "192.0.2.7", 1), dial + missing, ""},
		{"relayed", strings.Replace(direct, "port: 443", "port: 443, dialer-proxy: relay", 1), dial + missing, ""},
		{"other protocol", strings.Replace(direct, "anytls", "vless", 1), dial + missing, ""},
	} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(tc.config), 0600); err != nil {
			t.Fatal(err)
		}
		failure, endpoints, ok := classifyDial(tc.line, func(protocol, proxy string) string { return directNodePeer(path, protocol, proxy) })
		failure.Hop = endpointsHop(endpoints, path, nil)
		if ok != (tc.cause != "") || ok && failure != (DialFailure{DialStageResolve, tc.cause, RouteHopSingle, true}) {
			t.Errorf("%s: %v %+v", tc.name, ok, failure)
		}
	}
}
