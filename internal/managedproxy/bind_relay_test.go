package managedproxy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// testBindRelay serves a relay whose dials go straight to loopback.
func testBindRelay(t *testing.T, allow []string, lookup func(string) []netip.Addr) (string, *bindRelay) {
	t.Helper()
	r, err := newBindRelay(BindRelayConfig{Protocol: bindRelayProtocol, Username: "u", Password: "secret", Interface: "test0", Allow: allow})
	if err != nil {
		t.Fatal(err)
	}
	r.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, address)
	}
	r.listenUDP = func(context.Context) (net.PacketConn, error) { return net.ListenPacket("udp4", "127.0.0.1:0") }
	r.lookup = func(_ context.Context, host string) ([]netip.Addr, error) { return lookup(host), nil }
	failures := make(chan string, 16)
	r.failure = func(line string) { failures <- line }
	relayFailures.Store(r, failures)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = r.Serve(ctx, l) }()
	return l.Addr().String(), r
}

// relayFailures: each test relay's failed-dial lines.
var relayFailures sync.Map

func nextRelayFailure(t *testing.T, r *bindRelay) string {
	t.Helper()
	ch, _ := relayFailures.Load(r)
	select {
	case line := <-ch.(chan string):
		return line
	case <-time.After(5 * time.Second):
		t.Fatal("no failed dial reported")
		return ""
	}
}

// closedWithoutReply: the relay answered a failed CONNECT with a reply
// header and no valid address type, then closed (M777-1c).
func closedWithoutReply(c net.Conn) bool {
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	got, err := io.ReadAll(c)
	return err == nil && len(got) == 4 && got[0] == socksVersion && got[1] != socksReplyOK && got[2] == 0 && got[3] == socksAddrInvalid
}

func socksGreet(t *testing.T, relay, user, pass string) (net.Conn, bool) {
	t.Helper()
	c, err := net.Dial("tcp4", relay)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	c.Write([]byte{5, 1, 2})
	reply := make([]byte, 2)
	if _, err := io.ReadFull(c, reply); err != nil || reply[1] != 2 {
		t.Fatalf("method reply %v %v", reply, err)
	}
	c.Write(append(append(append([]byte{1, byte(len(user))}, user...), byte(len(pass))), pass...))
	if _, err := io.ReadFull(c, reply); err != nil {
		return c, false
	}
	return c, reply[1] == 0
}

func socksRequest(cmd byte, host string, port uint16) []byte {
	b := []byte{5, cmd, 0}
	if addr, err := netip.ParseAddr(host); err == nil {
		b = appendSocksAddr(b, netip.AddrPortFrom(addr, port))
	} else {
		b = append(append(append(b, socksAtypDomain, byte(len(host))), host...), byte(port>>8), byte(port))
	}
	return b
}

func readSocksReply(t *testing.T, c net.Conn) (byte, netip.AddrPort) {
	t.Helper()
	head := make([]byte, 3)
	if _, err := io.ReadFull(c, head); err != nil {
		t.Fatal(err)
	}
	host, port, err := readSocksAddr(c)
	if err != nil {
		t.Fatal(err)
	}
	addr, _ := netip.ParseAddr(host)
	return head[1], netip.AddrPortFrom(addr, port)
}

func echoServer(t *testing.T) (uint16, *atomic.Int32) {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var accepted atomic.Int32
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	return uint16(l.Addr().(*net.TCPAddr).Port), &accepted
}

func TestBindRelayConnectsOnlyAllowedTargetsWithCredentials(t *testing.T) {
	port, accepted := echoServer(t)
	allowed := "127.0.0.1:" + strconv.Itoa(int(port))
	relay, r := testBindRelay(t, []string{allowed, "node.example:" + strconv.Itoa(int(port))}, func(host string) []netip.Addr {
		if host == "node.example" {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}
		}
		return nil
	})
	if c, ok := socksGreet(t, relay, "u", "wrong"); ok {
		t.Fatal("wrong password accepted")
	} else {
		c.Close()
	}
	for _, host := range []string{"127.0.0.1", "node.example", "NODE.example."} {
		c, ok := socksGreet(t, relay, "u", "secret")
		if !ok {
			t.Fatal("credentials refused")
		}
		c.Write(socksRequest(socksCmdConnect, host, port))
		if code, _ := readSocksReply(t, c); code != socksReplyOK {
			t.Fatalf("%s: reply %d", host, code)
		}
		c.Write([]byte("ping"))
		got := make([]byte, 4)
		if _, err := io.ReadFull(c, got); err != nil || string(got) != "ping" {
			t.Fatalf("%s: echo %q %v", host, got, err)
		}
		c.Close()
	}
	before := accepted.Load()
	for _, target := range []struct {
		host string
		port uint16
	}{{"127.0.0.1", port + 1}, {"other.example", port}, {"127.0.0.2", port}} {
		c, _ := socksGreet(t, relay, "u", "secret")
		c.Write(socksRequest(socksCmdConnect, target.host, target.port))
		if !closedWithoutReply(c) {
			t.Fatalf("%v: not closed, want refused", target)
		}
		if line := nextRelayFailure(t, r); !strings.Contains(line, "refused the target") {
			t.Fatalf("%v: %q", target, line)
		}
		c.Close()
	}
	if accepted.Load() != before {
		t.Fatal("a refused target was dialed")
	}
}

// The core resolves a node itself for UDP and sends its address: an address
// a listed name answered with lately is allowed, any other is not (review
// B4), and a changed answer is asked again.
func TestBindRelayAllowsAnsweredAddressesOnListedPorts(t *testing.T) {
	answer := netip.MustParseAddr("192.0.2.10")
	_, r := testBindRelay(t, []string{"node.example:443"}, func(string) []netip.Addr { return []netip.Addr{answer} })
	ctx := context.Background()
	if !r.allowed(ctx, "192.0.2.10", 443) {
		t.Fatal("answered address refused")
	}
	if r.allowed(ctx, "192.0.2.10", 444) || r.allowed(ctx, "192.0.2.11", 443) {
		t.Fatal("unlisted port or address allowed")
	}
	answer = netip.MustParseAddr("192.0.2.11")
	r.mu.Lock()
	r.lastLookup = map[string]time.Time{}
	r.mu.Unlock()
	if !r.allowed(ctx, "192.0.2.11", 443) {
		t.Fatal("new answer not asked again")
	}
}

func TestBindRelayUDPAssociationKeepsItsFirstSender(t *testing.T) {
	echo, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	var received atomic.Int32
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := echo.ReadFrom(buf)
			if err != nil {
				return
			}
			received.Add(1)
			echo.WriteTo(buf[:n], from)
		}
	}()
	port := uint16(echo.LocalAddr().(*net.UDPAddr).Port)
	relay, _ := testBindRelay(t, []string{"127.0.0.1:" + strconv.Itoa(int(port))}, func(string) []netip.Addr { return nil })
	c, ok := socksGreet(t, relay, "u", "secret")
	if !ok {
		t.Fatal("credentials refused")
	}
	defer c.Close()
	c.Write(socksRequest(socksCmdAssociate, "0.0.0.0", 0))
	code, bound := readSocksReply(t, c)
	if code != socksReplyOK {
		t.Fatalf("associate reply %d", code)
	}
	client, _ := net.ListenPacket("udp4", "127.0.0.1:0")
	defer client.Close()
	packet := appendSocksAddr([]byte{0, 0, 0}, netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), port))
	client.WriteTo(append(packet, "hello"...), net.UDPAddrFromAddrPort(bound))
	_ = client.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 2048)
	n, _, err := client.ReadFrom(buf)
	if err != nil || !bytes.HasSuffix(buf[:n], []byte("hello")) {
		t.Fatalf("reply %q %v", buf[:n], err)
	}
	// Another local socket is not the association's client.
	other, _ := net.ListenPacket("udp4", "127.0.0.1:0")
	defer other.Close()
	other.WriteTo(append(packet, "intruder"...), net.UDPAddrFromAddrPort(bound))
	// A target off the list is dropped.
	off := appendSocksAddr([]byte{0, 0, 0}, netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), port+1))
	client.WriteTo(append(off, "x"...), net.UDPAddrFromAddrPort(bound))
	time.Sleep(300 * time.Millisecond)
	if received.Load() != 1 {
		t.Fatalf("echo got %d datagrams, want 1", received.Load())
	}
}

func TestBindRelayRefusesWithoutInterfaceAddress(t *testing.T) {
	if _, err := dialBound(context.Background(), "no-such-interface-777", "tcp4", "127.0.0.1:1"); err != errRelayNoAddress {
		t.Fatalf("dial without the interface: %v", err)
	}
	if _, err := listenBoundUDP(context.Background(), "no-such-interface-777"); err != errRelayNoAddress {
		t.Fatalf("UDP without the interface: %v", err)
	}
}

// M777-1b: a target the relay cannot reach is closed without a reply, which
// the core logs at the relay's endpoint, and the relay reports the cause as
// the core words a failed dial at the target, the route's first hop.
func TestBindRelayReportsWhyItCouldNotReachTheTarget(t *testing.T) {
	relay, r := testBindRelay(t, []string{"203.0.113.5:8388", "node.example:443", "down.example:443"}, func(host string) []netip.Addr { return nil })
	refused := &net.OpError{Op: "dial", Net: "tcp4", Err: errors.New("connectex: No connection could be made because the target machine actively refused it.")}
	r.dial = func(context.Context, string, string) (net.Conn, error) { return nil, refused }
	r.lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "down.example" {
			return nil, errors.New("all DoH endpoints failed")
		}
		return nil, errRelayNoSuchHost
	}
	for _, tc := range []struct {
		host  string
		port  uint16
		stage string
		cause string
	}{
		{"203.0.113.5", 8388, DialStageConnect, "refused"},
		{"node.example", 443, DialStageResolve, "not-found"},
		{"down.example", 443, DialStageResolve, "unavailable"},
	} {
		c, ok := socksGreet(t, relay, "u", "secret")
		if !ok {
			t.Fatal("credentials refused")
		}
		c.Write(socksRequest(socksCmdConnect, tc.host, tc.port))
		if !closedWithoutReply(c) {
			t.Fatalf("%s: replied", tc.host)
		}
		c.Close()
		line := nextRelayFailure(t, r)
		failure, ok := ClassifyDialFailure(line)
		if !ok || failure.Stage != tc.stage || failure.Cause != tc.cause {
			t.Fatalf("%s: %q classified %+v %v", tc.host, line, failure, ok)
		}
		if got := dialFailureEndpoint.FindAllStringSubmatch(line, -1); got[len(got)-1][1] != net.JoinHostPort(tc.host, strconv.Itoa(int(tc.port))) {
			t.Fatalf("%s: endpoint %v", tc.host, got)
		}
	}
	r.dial = func(context.Context, string, string) (net.Conn, error) { return nil, errRelayNoAddress }
	c, _ := socksGreet(t, relay, "u", "secret")
	c.Write(socksRequest(socksCmdConnect, "203.0.113.5", 8388))
	closedWithoutReply(c)
	c.Close()
	if failure, _ := ClassifyDialFailure(nextRelayFailure(t, r)); failure.Stage != DialStageBind {
		t.Fatalf("no interface address: %+v", failure)
	}
}

// M777-1: in relay mode the relay is no hop. A single node stays single, a
// chain keeps its relay and exit, a failure at the relay's own endpoint
// names no hop, and the core's line after a relay refusal is not counted.
func TestRelayModeRouteHopsSkipTheBindRelay(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	relayNode := "  - {name: " + BindRelayName + ", type: socks5, server: 127.0.0.1, port: 41234, username: cage-0123456789ab, password: p}\n"
	write := func(config string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	line := func(endpoints ...string) string {
		l := "[TCP] dial CAGE (match Match/) 127.0.0.1:5000 --> example.com:443 error: "
		for _, e := range endpoints {
			l += e + " connect error: "
		}
		return l + "connectex: actively refused"
	}
	write("proxies:\n" + relayNode +
		"  - {name: n1, type: ss, server: 203.0.113.5, port: 8388, dialer-proxy: " + BindRelayName + "}\n" +
		"proxy-groups:\n  - {name: CAGE, type: select, proxies: [n1]}\n")
	if hop := failedHop(line("203.0.113.5:8388"), path, nil); hop != RouteHopSingle {
		t.Fatalf("single node in relay mode: %q", hop)
	}
	if hop := failedHop(line("127.0.0.1:41234"), path, nil); hop != "" {
		t.Fatalf("relay endpoint: %q", hop)
	}
	// What the core writes when the relay refuses: the first hop wraps the
	// SOCKS error (shadowsocks.go), which no rule classifies (M777-1c).
	coreLine := "[TCP] dial CAGE (match Match/) 127.0.0.1:5000 --> example.com:443 error: 203.0.113.5:8388 connect error: SOCKS error: 8"
	if failure, ok := ClassifyDialFailure(coreLine); ok {
		t.Fatalf("the core's line after a relay refusal counted: %+v", failure)
	}
	write("proxies:\n" + relayNode +
		"  - {name: mid, type: ss, server: 198.51.100.1, port: 443, dialer-proxy: " + BindRelayName + "}\n" +
		"  - {name: exit, type: ss, server: 203.0.113.9, port: 443, dialer-proxy: mid}\n" +
		"proxy-groups:\n  - {name: CAGE, type: select, proxies: [exit]}\n")
	if hop := failedHop(line("198.51.100.1:443"), path, nil); hop != RouteHopRelay {
		t.Fatalf("chain relay: %q", hop)
	}
	if hop := failedHop(line("203.0.113.9:443"), path, nil); hop != RouteHopExit {
		t.Fatalf("chain exit: %q", hop)
	}
	// An auto relay group's candidates (upstream d9a84111) dial through the
	// bind relay too, or one is bound to another adapter (Tailscale) and does
	// not: either way the route ends at the group.
	for _, second := range []string{", dialer-proxy: " + BindRelayName, ", interface-name: tailscale0"} {
		write("proxies:\n" + relayNode +
			"  - {name: r1, type: ss, server: 198.51.100.1, port: 443, dialer-proxy: " + BindRelayName + "}\n" +
			"  - {name: r2, type: ss, server: 198.51.100.2, port: 443" + second + "}\n" +
			"  - {name: exit, type: ss, server: 203.0.113.9, port: 443, dialer-proxy: CAGE-RELAY-0}\n" +
			"proxy-groups:\n  - {name: CAGE, type: select, proxies: [exit]}\n  - {name: CAGE-RELAY-0, type: fallback, proxies: [r1, r2]}\n")
		if hops := runtimeRouteHops(path); len(hops) != 2 || len(hops[0]) != 2 || hops[1][0] != "203.0.113.9:443" {
			t.Fatalf("relay group route (%s): %q", second, hops)
		}
		if hop := failedHop(line("203.0.113.9:443", "198.51.100.2:443"), path, nil); hop != RouteHopRelay {
			t.Fatalf("relay group candidate (%s): %q", second, hop)
		}
		// The bind relay's own line (bind_relay.go) names the candidate it
		// could not reach.
		relayLine := "[TCP] dial " + BindRelayName + " --> 198.51.100.1:443 error: 198.51.100.1:443 connect error: dial tcp4 198.51.100.1:443: i/o timeout"
		if failure, ok := ClassifyDialFailure(relayLine); !ok || failure.Stage != DialStageConnect || failure.Cause != "timeout" {
			t.Fatalf("bind relay line (%s): %+v %v", second, failure, ok)
		}
		// The relay also dials every candidate for the group's health checks
		// and logs their failures the same way (cage-13 M-S1): its line counts
		// only for the candidate the group uses now, and not without an answer.
		for now, want := range map[string]string{"r1": RouteHopRelay, "r2": "", "": ""} {
			groupNow := func(group string) string {
				if group != "CAGE-RELAY-0" {
					t.Fatalf("asked about group %q", group)
				}
				return now
			}
			if hop := failedHop(relayLine, path, groupNow); hop != want {
				t.Fatalf("bind relay line for r1 while the group uses %q (%s): %q, want %q", now, second, hop, want)
			}
		}
		if hop := failedHop(relayLine, path, nil); hop != "" {
			t.Fatalf("bind relay line for a candidate with no answer from the core (%s): %q", second, hop)
		}
		// A connection through the route shows the exit around the candidate:
		// that candidate was used, whatever the group uses by now.
		if hop := failedHop(line("203.0.113.9:443", "198.51.100.1:443"), path, func(string) string { return "r2" }); hop != RouteHopRelay {
			t.Fatalf("connection through relay group candidate r1 (%s): %q", second, hop)
		}
		if hop := failedHop(line("203.0.113.9:443"), path, nil); hop != RouteHopExit {
			t.Fatalf("exit behind relay group (%s): %q", second, hop)
		}
		if hop := failedHop(line("203.0.113.9:443", "198.51.100.1:443", "127.0.0.1:41234"), path, nil); hop != "" {
			t.Fatalf("relay endpoint behind relay group (%s): %q", second, hop)
		}
	}
}
