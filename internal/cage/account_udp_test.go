package cage

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/udpentrytest"
)

const accountExit = "203.0.113.7"

type accountUDPFixture struct {
	t      *testing.T
	gate   *EgressGate
	node   *nodeHandler
	entry  *udpentrytest.Accounts
	server *httptest.Server
	probes atomic.Int32
	// seenFrom is the address the probe's servers see, "" for no reply.
	seenFrom atomic.Value
	off      atomic.Bool
}

func accountUDP(t *testing.T) *accountUDPFixture {
	t.Helper()
	f := &accountUDPFixture{t: t, gate: fixtureGate(t)}
	f.seenFrom.Store(accountExit)
	key := [16]byte{9}
	f.entry = udpentrytest.StartAccounts(t, map[[16]byte]string{key: "account"}, func(_ string, d udpentrytest.Datagram) []udpentrytest.Reply {
		return udpentrytest.Echo(d)
	})
	f.node = &nodeHandler{parent: f.gate, life: t.Context(), fingerprint: f.gate.Status().Configuration, verify: func(context.Context) error { return nil }}
	u := &f.node.udp
	u.entry = func() (managedproxy.AccountUDPEntry, error) {
		return managedproxy.AccountUDPEntry{Port: f.entry.Port, Server: f.entry.Server, Key: key}, nil
	}
	u.wanted = func() bool { return !f.off.Load() }
	u.exit = func(context.Context) (string, error) { return accountExit, nil }
	u.probe = func(_ context.Context, entry managedproxy.AccountUDPEntry) (UDPProbeResult, error) {
		f.probes.Add(1)
		time.Sleep(20 * time.Millisecond)
		from := f.seenFrom.Load().(string)
		if from == "" {
			return UDPProbeResult{}, ErrUDPNoReply
		}
		return UDPProbeResult{Route: UDPRoute{IP: from, Port: entry.Port, Shared: true}, IPs: []string{from}}, nil
	}
	u.note = func(string) {}
	u.watch = udpWatchTimes{silence: 60 * time.Millisecond, probe: 50 * time.Millisecond, lost: 300 * time.Millisecond, again: time.Second, most: time.Second}
	fixtureGrant(t, f.gate)
	f.server = httptest.NewServer(f.node)
	t.Cleanup(f.server.Close)
	return f
}

type guestStream struct {
	t *testing.T
	c net.Conn
	r *bufio.Reader
}

func (f *accountUDPFixture) stream() *guestStream {
	f.t.Helper()
	c, err := net.Dial("tcp", f.server.Listener.Addr().String())
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { c.Close() })
	_, _ = io.WriteString(c, "GET /udp HTTP/1.1\r\nHost: datagrams\r\n\r\n")
	r := bufio.NewReader(c)
	status, err := r.ReadString('\n')
	if err != nil || status != "HTTP/1.1 200 OK\r\n" {
		f.t.Fatalf("%q %v", status, err)
	}
	if _, err := r.ReadString('\n'); err != nil {
		f.t.Fatal(err)
	}
	return &guestStream{f.t, c, r}
}

func (g *guestStream) send(source uint16, to, payload string) {
	_, _ = g.c.Write(udpFrame(udpFrameData, source, netip.MustParseAddrPort(to), []byte(payload)))
}

// next describes the next frame, "" when none came.
func (g *guestStream) next(wait time.Duration) string {
	_ = g.c.SetReadDeadline(time.Now().Add(wait))
	kind, _, remote, payload, err := readUDPFrame(g.r, make([]byte, 1<<16))
	if err != nil {
		return ""
	}
	if kind == udpFrameRefused {
		return "refused " + remote.String()
	}
	return string(payload) + " from " + remote.String()
}

func (g *guestStream) expect(want string) {
	g.t.Helper()
	if got := g.next(3 * time.Second); got != want {
		g.t.Fatalf("got %q, want %q", got, want)
	}
}

func TestAccountDatagramsLeaveThroughTheirOwnEntry(t *testing.T) {
	f := accountUDP(t)
	a, b := f.stream(), f.stream()
	a.send(5000, "8.8.8.8:443", "one")
	a.expect("one from 8.8.8.8:443")
	a.send(5000, "8.8.4.4:443", "two")
	a.expect("two from 8.8.4.4:443")
	if seen := f.entry.Take(); len(seen) != 2 || udpentrytest.Sockets(seen) != 1 {
		t.Fatalf("one guest socket became %d: %+v", udpentrytest.Sockets(seen), seen)
	}
	// Another namespace on the same route, with the same port.
	b.send(5000, "8.8.8.8:443", "three")
	b.expect("three from 8.8.8.8:443")
	a.send(5000, "8.8.8.8:443", "four")
	a.expect("four from 8.8.8.8:443")
	if seen := f.entry.Take(); udpentrytest.Sockets(seen) != 2 {
		t.Fatal("two namespaces share a socket")
	}
	if f.probes.Load() != 1 {
		t.Fatalf("%d probes", f.probes.Load())
	}
	for _, to := range []string{"10.0.0.1:443", "127.0.0.1:443", "8.8.8.8:53", "8.8.8.8:123", "224.0.0.251:5353", "255.255.255.255:67"} {
		a.send(5001, to, "no")
		if got := a.next(150 * time.Millisecond); got != "" {
			t.Fatalf("%s: %q", to, got)
		}
	}
	if len(f.entry.Take()) != 0 {
		t.Fatal("a datagram left for an address that is not public")
	}
}

func TestAccountRouteWithoutUDPRefuses(t *testing.T) {
	for name, from := range map[string]string{"no reply": "", "another exit": "198.51.100.1"} {
		t.Run(name, func(t *testing.T) {
			f := accountUDP(t)
			f.seenFrom.Store(from)
			g := f.stream()
			for i := range uint16(3) {
				g.send(6000+i, "8.8.8.8:443", "x")
				g.expect("refused 8.8.8.8:443")
			}
			if n := f.probes.Load(); n != 1 {
				t.Fatalf("%d probes for one refusal", n)
			}
			if len(f.entry.Take()) != 0 {
				t.Fatal("a datagram left without a proven route")
			}
		})
	}
}

func TestAccountUDPEndsWithItsAuthorization(t *testing.T) {
	f := accountUDP(t)
	g := f.stream()
	g.send(7000, "8.8.8.8:443", "before")
	g.expect("before from 8.8.8.8:443")
	f.node.mu.Lock()
	f.node.revokeLocked()
	f.node.mu.Unlock()
	f.entry.Take()
	// The stream ends with the authorization. Another one needs a new
	// authorization, and the route is proven again.
	if got := g.next(2 * time.Second); got != "" {
		t.Fatalf("after the authorization ended: %q", got)
	}
	g = f.stream()
	g.send(7000, "8.8.8.8:443", "after")
	g.expect("after from 8.8.8.8:443")
	if f.probes.Load() != 2 {
		t.Fatalf("%d probes", f.probes.Load())
	}
	f.entry.Take()
	f.gate.Close("test")
	g.send(7000, "8.8.8.8:443", "closed")
	if got := g.next(2 * time.Second); got != "" {
		t.Fatalf("after the gate closed: %q", got)
	}
	if len(f.entry.Take()) != 0 {
		t.Fatal("a datagram left after the gate closed")
	}
}

func TestAccountUDPFollowsTheSwitch(t *testing.T) {
	f := accountUDP(t)
	g := f.stream()
	g.send(8000, "8.8.8.8:443", "on")
	g.expect("on from 8.8.8.8:443")
	f.off.Store(true)
	waitFor(t, "the flows to end", func() bool {
		f.node.udp.mu.Lock()
		defer f.node.udp.mu.Unlock()
		return f.node.udp.route == nil
	})
	f.entry.Take()
	g.send(8001, "8.8.8.8:443", "off")
	g.expect("refused 8.8.8.8:443")
	if len(f.entry.Take()) != 0 {
		t.Fatal("sent while switched off")
	}
	f.off.Store(false)
	g.send(8002, "8.8.8.8:443", "on again")
	g.expect("on again from 8.8.8.8:443")
}

func TestAccountUDPEndsWhenTheRouteStopsAnswering(t *testing.T) {
	f := accountUDP(t)
	g := f.stream()
	g.send(9000, "8.8.8.8:443", "up")
	g.expect("up from 8.8.8.8:443")
	f.entry.Mute(true)
	f.seenFrom.Store("")
	g.send(9000, "8.8.8.8:443", "lost")
	waitFor(t, "UDP to end", func() bool {
		f.node.udp.mu.Lock()
		defer f.node.udp.mu.Unlock()
		return f.node.udp.route == nil || f.node.udp.route.ended.Load()
	})
	g.send(9001, "8.8.8.8:443", "new")
	g.expect("refused 8.8.8.8:443")
}

func TestAccountUDPIsMeasuredAgainInUse(t *testing.T) {
	f := accountUDP(t)
	var exit atomic.Value
	exit.Store(accountExit)
	f.node.udp.exit = func(context.Context) (string, error) {
		if ip := exit.Load().(string); ip != "" {
			return ip, nil
		}
		return "", ErrExitProbeTimeout
	}
	g := f.stream()
	g.send(9100, "8.8.8.8:443", "up")
	g.expect("up from 8.8.8.8:443")
	again := func() (open bool) {
		t.Helper()
		u := &f.node.udp
		u.mu.Lock()
		u.checked = time.Time{}
		u.mu.Unlock()
		before := f.probes.Load()
		f.node.followUDP(f.gate.Status().Epoch)
		waitFor(t, "the measurement", func() bool {
			u.mu.Lock()
			defer u.mu.Unlock()
			return f.probes.Load() > before && u.probing == nil
		})
		u.mu.Lock()
		defer u.mu.Unlock()
		return u.route != nil
	}
	if !again() {
		t.Fatal("a route that passed again ended")
	}
	exit.Store("") // the lookup services do not answer
	if !again() {
		t.Fatal("ended without evidence against UDP")
	}
	g.send(9100, "8.8.8.8:443", "still")
	g.expect("still from 8.8.8.8:443")
	// The exit moved for TCP, and UDP stayed behind.
	exit.Store("198.51.100.9")
	if again() {
		t.Fatal("UDP goes on from an address that is not the exit's")
	}
	g.send(9100, "8.8.8.8:443", "moved")
	g.expect("refused 8.8.8.8:443")
}

func TestUDPSwitchFollowsTheSettingsFile(t *testing.T) {
	dir := t.TempDir()
	wanted := udpSwitch(filepath.Join(dir, "config.json"))
	if !wanted() {
		t.Fatal("off without settings")
	}
	file := filepath.Join(dir, "workbench.json")
	for i, c := range []struct {
		data string
		want bool
	}{{`{"udp_off":true}`, false}, {`{"udp_off": false}`, true}, {`{"udp_off":true, "x":1}`, false}, {`{`, false}, {`{}`, true}} {
		if err := os.WriteFile(file, []byte(c.data), 0600); err != nil {
			t.Fatal(err)
		}
		if wanted() != c.want {
			t.Errorf("%d: %s: %v", i, c.data, !c.want)
		}
	}
}

func TestAccountRouteWithoutEntryHasNoStream(t *testing.T) {
	g := fixtureGate(t)
	h := &nodeHandler{parent: g, life: t.Context(), fingerprint: g.Status().Configuration, verify: func(context.Context) error { return nil }}
	fixtureGrant(t, g)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/udp", nil))
	if w.Code != http.StatusBadGateway {
		t.Fatal(w.Code)
	}
}
