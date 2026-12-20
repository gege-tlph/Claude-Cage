package cage

import (
	"encoding/json"
	"net/netip"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/udpentrytest"
	"github.com/containers/gvisor-tap-vsock/pkg/types"
)

// watchedGate is an open gate whose UDP entry answers the guest and the
// probes while up is set; silent addresses never answer.
func watchedGate(t *testing.T, silent ...string) (g *EgressGate, up *atomic.Bool, probes *atomic.Int32) {
	t.Helper()
	g = fixtureGate(t)
	g.udpWatchTimes = udpWatchTimes{silence: 60 * time.Millisecond, probe: 120 * time.Millisecond, lost: 700 * time.Millisecond, again: 300 * time.Millisecond, most: 2 * time.Minute}
	up, probes = &atomic.Bool{}, &atomic.Int32{}
	up.Store(true)
	e := udpentrytest.Start(t, 0, "entry", func(d udpentrytest.Datagram) []udpentrytest.Reply {
		stun := udpentrytest.STUN(d, testExit)
		if stun != nil && len(d.Payload) < udpProbeLarge && d.To == udpProbeServers[0] {
			probes.Add(1)
		}
		if !up.Load() {
			return nil
		}
		if stun != nil {
			return stun
		}
		for _, address := range silent {
			if d.To.String() == address {
				return nil
			}
		}
		return udpentrytest.Echo(d)
	})
	profile := t.TempDir()
	data, _ := json.Marshal(entryOf(e))
	if err := managedproxy.Write(filepath.Join(managedproxy.Dir(profile), managedproxy.UDPEntryFile), data); err != nil {
		t.Fatal(err)
	}
	grantWithUDP(t, g, profile, UDPRoute{IP: "8.8.4.4", Port: e.Port, Shared: true})
	return g, up, probes
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never: " + what)
		}
	}
}

func TestGateEndsUDPThatStopsAnswering(t *testing.T) {
	g, up, _ := watchedGate(t)
	c := guestFlow(t, g, "192.168.64.2:5000", testUDP.String())
	if err := exchange(t, c, "hello"); err != nil {
		t.Fatal(err)
	}
	open := g.Status()
	up.Store(false)
	broke := time.Now()
	_, _ = c.Write([]byte("lost"))
	waitFor(t, "new flows refused", func() bool { return g.UDPUnreachable(testUDP) })
	if s := g.Status(); !s.UDP || s.UDPLost || g.Allows("udp", testUDP) {
		t.Fatalf("an interruption ended UDP at once: %+v", s)
	}
	if _, err := g.DialContext(types.WithGuestSource(t.Context(), netip.MustParseAddrPort("192.168.64.2:5001")), "udp", testUDP.String()); err == nil {
		t.Fatal("a new flow opened on an interrupted route")
	}
	waitFor(t, "UDP ended", func() bool { return !g.Status().UDP })
	if took := time.Since(broke); took < g.udpWatchTimes.lost {
		t.Fatalf("the open flow was given %v", took)
	}
	s := g.Status()
	if !s.UDPLost || s.Mode != GateOpen || s.Epoch != open.Epoch || !s.Until.Equal(open.Until) || !g.Allows("tcp", netip.MustParseAddrPort("1.1.1.1:443")) {
		t.Fatalf("%+v", s)
	}
	if _, err := c.Write([]byte("x")); err == nil {
		t.Fatal("the flow outlived UDP")
	}
	if err := g.BeginCheck(); err != nil || g.Status().UDPLost {
		t.Fatal("the next check starts with the old loss")
	}
}

func TestShortInterruptionKeepsOpenFlows(t *testing.T) {
	g, up, _ := watchedGate(t)
	c := guestFlow(t, g, "192.168.64.2:5000", testUDP.String())
	if err := exchange(t, c, "hello"); err != nil {
		t.Fatal(err)
	}
	up.Store(false)
	_, _ = c.Write([]byte("lost"))
	waitFor(t, "new flows refused", func() bool { return g.UDPUnreachable(testUDP) })
	up.Store(true)
	if err := exchange(t, c, "again"); err != nil {
		t.Fatal(err)
	}
	if g.UDPUnreachable(testUDP) || !g.Allows("udp", testUDP) {
		t.Fatal("new flows stay refused after an answer")
	}
	time.Sleep(g.udpWatchTimes.lost)
	if s := g.Status(); !s.UDP || s.UDPLost {
		t.Fatalf("%+v", s)
	}
	if err := exchange(t, c, "still"); err != nil {
		t.Fatal(err)
	}
}

// A program that writes to an address that never answers ends nothing, and
// is not probed for again and again.
func TestUnansweredAddressKeepsUDP(t *testing.T) {
	const dead = "9.9.9.9:9999"
	g, up, probes := watchedGate(t, dead)
	c := guestFlow(t, g, "192.168.64.2:5000", dead)
	for end := time.Now().Add(1500 * time.Millisecond); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if _, err := c.Write([]byte("anyone")); err != nil {
			t.Fatal(err)
		}
	}
	if s := g.Status(); !s.UDP || s.UDPLost || g.UDPUnreachable(testUDP) {
		t.Fatalf("%+v", s)
	}
	// At 60, 360+ and 960+ ms, each with at most three resends.
	if n := probes.Load(); n == 0 || n > 9 {
		t.Fatalf("%d probe datagrams", n)
	}
	// The old silence shortens no interruption: the open flow gets its time.
	up.Store(false)
	for !g.UDPUnreachable(testUDP) {
		_, _ = c.Write([]byte("anyone"))
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(g.udpWatchTimes.lost / 3)
	if !g.Status().UDP {
		t.Fatal("one failed probe ended UDP")
	}
}

func TestUDPUnreachableOnlyOnAnOpenNetwork(t *testing.T) {
	g := fixtureGate(t)
	if g.UDPUnreachable(testUDP) {
		t.Fatal("a closed network answers")
	}
	if err := g.BeginCheck(); err != nil {
		t.Fatal(err)
	}
	if g.UDPUnreachable(testUDP) {
		t.Fatal("a check in progress answers")
	}
	fixtureGrant(t, g)
	denied := g.Status().Counters.UDPDenied
	if !g.UDPUnreachable(testUDP) || g.Status().Counters.UDPDenied != denied+1 {
		t.Fatal("TCP only: no answer, or not counted")
	}
	for _, address := range []string{"8.8.8.8:53", "8.8.8.8:123", "192.168.1.1:3478", "239.255.255.250:1900", "169.254.169.254:80"} {
		if g.UDPUnreachable(netip.MustParseAddrPort(address)) {
			t.Errorf("%s was answered", address)
		}
	}
}
