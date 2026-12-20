package cage

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/udpentrytest"
	"github.com/containers/gvisor-tap-vsock/pkg/types"
)

var (
	testExit = netip.MustParseAddr("8.8.4.4")
	testUDP  = netip.MustParseAddrPort("1.1.1.1:3478")
)

func entryOf(e *udpentrytest.Entry) managedproxy.UDPEntry {
	return managedproxy.UDPEntry{Port: e.Port, Password: e.Password}
}

func TestProbeUDPRoute(t *testing.T) {
	first, second := udpProbeServers[0], udpProbeServers[1]
	named := netip.MustParseAddrPort("9.9.9.9:3478")
	lookup := func(_ context.Context, host string) []netip.Addr {
		if host == udpProbeNames[0].host {
			return []netip.Addr{named.Addr()}
		}
		return nil
	}
	t.Run("both servers answer", func(t *testing.T) {
		e := udpentrytest.Start(t, 0, "p", func(d udpentrytest.Datagram) []udpentrytest.Reply { return udpentrytest.STUN(d, testExit) })
		r, err := probeUDPEntry(t.Context(), entryOf(e), nil)
		if err != nil || r.Route != (UDPRoute{IP: "8.8.4.4", Port: e.Port, Shared: true}) || !slices.Equal(r.IPs, []string{"8.8.4.4"}) {
			t.Fatalf("%+v %v", r, err)
		}
		if r.Elapsed > time.Second {
			t.Fatalf("a working route took %v", r.Elapsed)
		}
		large := false
		for _, d := range e.Take() {
			large = large || len(d.Payload) == udpProbeLarge
		}
		if !large {
			t.Fatal("no 1200-byte datagram was measured")
		}
	})
	t.Run("one socket reaches one destination only", func(t *testing.T) {
		// Plain VMess: the server keeps a socket's first destination.
		var mu sync.Mutex
		kept := map[netip.AddrPort]netip.AddrPort{}
		e := udpentrytest.Start(t, 0, "p", func(d udpentrytest.Datagram) []udpentrytest.Reply {
			mu.Lock()
			defer mu.Unlock()
			if _, ok := kept[d.Client]; !ok {
				kept[d.Client] = d.To
			}
			d.To = kept[d.Client]
			return udpentrytest.STUN(d, testExit)
		})
		r, err := probeUDPEntry(t.Context(), entryOf(e), nil)
		if err != nil || r.Route.Shared || r.Route.IP != "8.8.4.4" {
			t.Fatalf("%+v %v", r, err)
		}
	})
	t.Run("one server unreachable", func(t *testing.T) {
		e := udpentrytest.Start(t, 0, "p", func(d udpentrytest.Datagram) []udpentrytest.Reply {
			if d.To == first {
				return nil
			}
			return udpentrytest.STUN(d, testExit)
		})
		r, err := probeUDPEntry(t.Context(), entryOf(e), nil)
		if err != nil || r.Route.Shared {
			t.Fatalf("%+v %v", r, err)
		}
	})
	t.Run("only a looked-up server answers", func(t *testing.T) {
		e := udpentrytest.Start(t, 0, "p", func(d udpentrytest.Datagram) []udpentrytest.Reply {
			if d.To == first || d.To == second {
				return nil
			}
			return udpentrytest.STUN(d, testExit)
		})
		r, err := probeUDPEntry(t.Context(), entryOf(e), lookup)
		if err != nil || r.Route.IP != "8.8.4.4" {
			t.Fatalf("%+v %v", r, err)
		}
	})
	t.Run("first datagrams lost", func(t *testing.T) {
		var mu sync.Mutex
		n := 0
		e := udpentrytest.Start(t, 0, "p", func(d udpentrytest.Datagram) []udpentrytest.Reply {
			mu.Lock()
			defer mu.Unlock()
			if n++; n <= 4 {
				return nil
			}
			return udpentrytest.STUN(d, testExit)
		})
		if r, err := probeUDPEntry(t.Context(), entryOf(e), nil); err != nil || !r.Route.Shared {
			t.Fatalf("%+v %v", r, err)
		}
	})
	for name, c := range map[string]struct {
		answer func(udpentrytest.Datagram) []udpentrytest.Reply
		want   error
	}{
		"silent": {nil, ErrUDPNoReply},
		"large lost": {func(d udpentrytest.Datagram) []udpentrytest.Reply {
			if len(d.Payload) >= udpProbeLarge {
				return nil
			}
			return udpentrytest.STUN(d, testExit)
		}, ErrUDPLargeLost},
		"forged": {func(d udpentrytest.Datagram) []udpentrytest.Reply {
			d.Payload = slices.Clone(d.Payload)
			d.Payload[10]++ // a transaction nobody sent
			return udpentrytest.STUN(d, testExit)
		}, ErrUDPNoReply},
	} {
		t.Run(name, func(t *testing.T) {
			e := udpentrytest.Start(t, 0, "p", c.answer)
			ctx, cancel := context.WithTimeout(t.Context(), 1200*time.Millisecond)
			defer cancel()
			if r, err := probeUDPEntry(ctx, entryOf(e), nil); !errors.Is(err, c.want) || r.Route != (UDPRoute{}) {
				t.Fatalf("%+v %v", r, err)
			}
		})
	}
	t.Run("other password", func(t *testing.T) {
		e := udpentrytest.Start(t, 0, "p", func(d udpentrytest.Datagram) []udpentrytest.Reply { return udpentrytest.STUN(d, testExit) })
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		if _, err := probeUDPEntry(ctx, managedproxy.UDPEntry{Port: e.Port, Password: "q"}, nil); !errors.Is(err, ErrUDPNoReply) || len(e.Take()) != 0 {
			t.Fatal(err)
		}
	})
	t.Run("core without an entry", func(t *testing.T) {
		if _, err := ProbeUDPRoute(t.Context(), DefaultConfig(), t.TempDir()); !errors.Is(err, managedproxy.ErrNoUDPEntry) {
			t.Fatal(err)
		}
	})
}

// udpGate is a gate whose profile records an echoing UDP entry.
func udpGate(t *testing.T) (*EgressGate, *udpentrytest.Entry, string, UDPRoute) {
	t.Helper()
	g := fixtureGate(t)
	e := udpentrytest.Start(t, 0, "entry", udpentrytest.Echo)
	profile := t.TempDir()
	data, _ := json.Marshal(entryOf(e))
	if err := managedproxy.Write(filepath.Join(managedproxy.Dir(profile), managedproxy.UDPEntryFile), data); err != nil {
		t.Fatal(err)
	}
	return g, e, profile, UDPRoute{IP: "8.8.4.4", Port: e.Port, Shared: true}
}

func grantWithUDP(t *testing.T, g *EgressGate, profile string, route UDPRoute) {
	t.Helper()
	if err := g.BeginCheck(); err != nil {
		t.Fatal(err)
	}
	if err := g.setUDP(profile, g.Status().Epoch, &route); err != nil {
		t.Fatal(err)
	}
	if err := g.Grant(fixtureSafetyReport(g)); err != nil {
		t.Fatal(err)
	}
}

func guestFlow(t *testing.T, g *EgressGate, source, destination string) net.Conn {
	t.Helper()
	c, err := g.DialContext(types.WithGuestSource(t.Context(), netip.MustParseAddrPort(source)), "udp", destination)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func exchange(t *testing.T, c net.Conn, payload string) error {
	t.Helper()
	if _, err := c.Write([]byte(payload)); err != nil {
		return err
	}
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 2048)
	n, err := c.Read(buf)
	if err == nil && string(buf[:n]) != payload {
		t.Fatalf("got %q", buf[:n])
	}
	return err
}

func TestGateOpensUDPOnlyWithAProbedRoute(t *testing.T) {
	g, e, profile, route := udpGate(t)
	refused := func(when string) {
		t.Helper()
		if g.Allows("udp", testUDP) || g.Status().UDP {
			t.Fatal("UDP allowed " + when)
		}
		if c, err := g.DialContext(t.Context(), "udp", testUDP.String()); err == nil {
			_ = c.Close()
			t.Fatal("UDP dialed " + when)
		}
	}
	refused("by a new gate")
	if err := g.setUDP(profile, g.Status().Epoch, &route); !errors.Is(err, ErrObservationSuperseded) {
		t.Fatalf("a closed gate took a route: %v", err)
	}
	fixtureGrant(t, g)
	refused("by a report without a UDP route")
	if err := g.BeginCheck(); err != nil {
		t.Fatal(err)
	}
	stale := g.Status().Epoch
	if err := g.setUDP(profile, stale, &route); err != nil {
		t.Fatal(err)
	}
	refused("during the check")
	// The failure drill replaces the epoch: what came before it is no proof.
	if err := g.SetFault(true); err != nil {
		t.Fatal(err)
	}
	if err := g.setUDP(profile, g.Status().Epoch, &route); !errors.Is(err, ErrObservationSuperseded) {
		t.Fatalf("a drill took a route: %v", err)
	}
	if err := g.SetFault(false); err != nil {
		t.Fatal(err)
	}
	if err := g.setUDP(profile, stale, &route); !errors.Is(err, ErrObservationSuperseded) {
		t.Fatalf("a stale epoch took a route: %v", err)
	}
	if err := g.Grant(fixtureSafetyReport(g)); err != nil {
		t.Fatal(err)
	}
	refused("by a route from before the drill")

	grantWithUDP(t, g, profile, route)
	if s := g.Status(); !s.UDP || !s.SupportsUDP || !s.PolicyVerified || !g.Allows("udp", testUDP) {
		t.Fatalf("not open: %+v", s)
	}
	for _, dst := range []string{"8.8.8.8:53", "8.8.8.8:123", "192.168.1.1:3478", "127.0.0.1:3478", "239.255.255.250:1900", "169.254.169.254:80", "[2606:4700:4700::1111]:3478", "1.1.1.1:0"} {
		if g.Allows("udp", netip.MustParseAddrPort(dst)) {
			t.Fatal("allowed " + dst)
		}
		if _, err := g.DialContext(t.Context(), "udp", dst); err == nil {
			t.Fatal("dialed " + dst)
		}
	}
	if len(e.Take()) != 0 {
		t.Fatal("a refused datagram reached the core")
	}
	flow := guestFlow(t, g, "198.18.0.2:40000", testUDP.String())
	if err := exchange(t, flow, "hello"); err != nil {
		t.Fatal(err)
	}
	for name, end := range map[string]func(){
		"close": func() { g.Close("test") },
		"check": func() { _ = g.BeginCheck() },
	} {
		grantWithUDP(t, g, profile, route)
		flow := guestFlow(t, g, "198.18.0.2:40001", testUDP.String())
		if err := exchange(t, flow, "x"); err != nil {
			t.Fatal(err)
		}
		end()
		refused("after " + name)
		if _, err := flow.Write([]byte("late")); err == nil {
			t.Fatal("a flow outlived " + name)
		}
		if n := g.Status().Connections; n != 0 {
			t.Fatalf("%d connections after %s", n, name)
		}
	}
}

func TestGateWithdrawsUDPWithoutTouchingTCP(t *testing.T) {
	g, e, profile, route := udpGate(t)
	grantWithUDP(t, g, profile, route)
	flow := guestFlow(t, g, "198.18.0.2:40000", testUDP.String())
	if err := exchange(t, flow, "hello"); err != nil {
		t.Fatal(err)
	}
	near, far := net.Pipe()
	defer far.Close()
	tcp, err := g.track(near, g.Status().Epoch)
	if err != nil {
		t.Fatal(err)
	}
	before := g.Status()
	blocked := make(chan error, 1)
	go func() { _, err := flow.Read(make([]byte, 16)); blocked <- err }()
	if err := g.setUDP(profile, before.Epoch, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-blocked:
		if err == nil {
			t.Fatal("read data after UDP ended")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a waiting read was not ended")
	}
	e.Take()
	if _, err := flow.Write([]byte("late")); err == nil || len(e.Take()) != 0 {
		t.Fatal("a datagram left after UDP ended")
	}
	after := g.Status()
	if after.UDP || after.Mode != GateOpen || after.Epoch != before.Epoch || !after.Until.Equal(before.Until) || after.Connections != 1 {
		t.Fatalf("the open network changed: %+v", after)
	}
	go func() { _, _ = io.Copy(io.Discard, far) }()
	if _, err := tcp.Write([]byte("still here")); err != nil {
		t.Fatal(err)
	}
	// The route carries UDP again: the same epoch takes it back.
	if err := g.setUDP(profile, before.Epoch, &route); err != nil {
		t.Fatal(err)
	}
	again := guestFlow(t, g, "198.18.0.2:40000", testUDP.String())
	if err := exchange(t, again, "back"); err != nil {
		t.Fatal(err)
	}
	// Measured again with the same result: open flows go on.
	if err := g.setUDP(profile, before.Epoch, &route); err != nil {
		t.Fatal(err)
	}
	if err := exchange(t, again, "kept"); err != nil {
		t.Fatal(err)
	}
	// A core started with another entry since the probe.
	other := route
	other.Port++
	if err := g.setUDP(profile, before.Epoch, &other); !errors.Is(err, ErrObservationSuperseded) {
		t.Fatalf("took a route of another core: %v", err)
	}
	if err := os.Remove(filepath.Join(managedproxy.Dir(profile), managedproxy.UDPEntryFile)); err != nil {
		t.Fatal(err)
	}
	if err := g.setUDP(profile, before.Epoch, &route); !errors.Is(err, managedproxy.ErrNoUDPEntry) {
		t.Fatalf("took a route without an entry: %v", err)
	}
}

func TestGuestSocketsKeepTheirMapping(t *testing.T) {
	for _, shared := range []bool{true, false} {
		g, e, profile, route := udpGate(t)
		route.Shared = shared
		grantWithUDP(t, g, profile, route)
		a := guestFlow(t, g, "198.18.0.2:40000", "1.1.1.1:3478")
		b := guestFlow(t, g, "198.18.0.2:40000", "8.8.8.8:19302")
		c := guestFlow(t, g, "198.18.0.2:40001", "1.1.1.1:3478")
		clients := map[net.Conn]netip.AddrPort{}
		for _, flow := range []net.Conn{a, b, c} {
			if err := exchange(t, flow, "x"); err != nil {
				t.Fatal(err)
			}
			clients[flow] = e.Take()[0].Client
		}
		if (clients[a] == clients[b]) != shared || clients[a] == clients[c] {
			t.Fatalf("shared=%v: %v", shared, clients)
		}
		_ = a.Close()
		if err := exchange(t, b, "still"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUDPFlowsLeaveRoomForTCP(t *testing.T) {
	g, _, profile, route := udpGate(t)
	grantWithUDP(t, g, profile, route)
	var flows []net.Conn
	for i := range maxUDPFlows {
		flows = append(flows, guestFlow(t, g, "198.18.0.2:40000", netip.AddrPortFrom(testUDP.Addr(), uint16(1000+i)).String()))
	}
	if _, err := g.DialContext(t.Context(), "udp", testUDP.String()); err == nil {
		t.Fatal("no limit")
	}
	if n := g.Status().Connections; n != maxUDPFlows {
		t.Fatal(n)
	}
	_ = flows[0].Close()
	_ = flows[0].Close()
	guestFlow(t, g, "198.18.0.2:40002", testUDP.String())
	if _, err := g.DialContext(t.Context(), "udp", "1.1.1.1:999"); err == nil {
		t.Fatal("one closed flow made room for two")
	}
}

func TestGateClientSetsUDP(t *testing.T) {
	g, _, _, _ := udpGate(t)
	e := udpentrytest.Start(t, 0, "entry", udpentrytest.Echo)
	dir := t.TempDir()
	config := filepath.Join(dir, "config.json")
	data, _ := json.Marshal(entryOf(e))
	if err := managedproxy.Write(filepath.Join(managedproxy.Dir(dir), managedproxy.UDPEntryFile), data); err != nil {
		t.Fatal(err)
	}
	stop, err := StartGateControl(config, dir, g)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	client, err := OpenGateClient(dir)
	if err != nil {
		t.Fatal(err)
	}
	// The watcher closes a gate without a configuration within a second:
	// one attempt right after another check is enough.
	for attempt := range 5 {
		if err := g.BeginCheck(); err != nil {
			t.Fatal(err)
		}
		checking := g.Status()
		state, err := client.SetUDP(t.Context(), checking, &UDPRoute{IP: "8.8.4.4", Port: e.Port, Shared: true})
		if err == nil {
			err = g.Grant(fixtureSafetyReport(g))
		}
		if err == nil {
			if state, err = client.Status(t.Context()); err == nil && state.UDP {
				if state, err = client.SetUDP(t.Context(), state, nil); err == nil && !state.UDP && state.Mode == GateOpen {
					if _, err := client.SetUDP(t.Context(), checking, nil); !errors.Is(err, ErrObservationSuperseded) {
						t.Fatalf("a stale epoch changed UDP: %v", err)
					}
					return
				}
			}
		}
		if attempt == 4 {
			t.Fatalf("%+v %v", state, err)
		}
	}
}
