package managedproxy

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/netip"
	"strconv"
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
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = r.Serve(ctx, l) }()
	return l.Addr().String(), r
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
	relay, _ := testBindRelay(t, []string{allowed, "node.example:" + strconv.Itoa(int(port))}, func(host string) []netip.Addr {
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
		if code, _ := readSocksReply(t, c); code != socksReplyNotAllow {
			t.Fatalf("%v: reply %d, want refused", target, code)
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
