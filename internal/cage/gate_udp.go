package cage

import (
	"context"
	"net"
	"net/netip"
	"sync/atomic"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// maxUDPFlows bounds guest UDP flows well below the gate's connection limit:
// a program that writes to many addresses must not take TCP's places.
const maxUDPFlows = 256

// UDPRoute is what a UDP probe of the applied route established: datagrams
// sent through the core's entry at Port came back from the exit IP.
type UDPRoute struct {
	IP   string `json:"ip"`
	Port int    `json:"port"`
	// Shared: one socket reached two destinations and each answered as
	// itself, so a guest socket may keep one mapped port for all of them.
	Shared bool `json:"shared,omitempty"`
}

// udpPermit lets guest datagrams out through one probed route. Without one
// the gate refuses UDP, whatever its mode: the egress policy (Egress.Allows)
// never allows it by itself.
type udpPermit struct {
	route   UDPRoute
	relay   *udpRelay
	revoked atomic.Bool
}

// udpPublic says dst is a public IPv4 address guest datagrams may go to.
// Port 53 stays with the gateway's resolver, which uses encrypted DNS. Port
// 123 (NTP) stays closed: the host sets the guest's clock every 10 seconds,
// and a guest that also follows time servers is set back and forth whenever
// the host's clock differs from theirs.
func (g *EgressGate) udpPublic(dst netip.AddrPort) bool {
	addr := dst.Addr().Unmap()
	switch dst.Port() {
	case 0, 53, 123:
		return false
	}
	return addr.Is4() && !addr.IsMulticast() && g.raw.public.Allows("udp", dst)
}

// setUDP registers a probed route, or withdraws UDP when route is nil. While
// the gate is checking, the route waits for the report: Grant opens TCP and
// UDP together, and any other transition forgets it. While the gate is open
// it applies at once; TCP connections and the lease are not touched.
func (g *EgressGate) setUDP(profile string, epoch uint64, route *UDPRoute) error {
	var next *udpPermit
	if route != nil {
		entry, err := managedproxy.LoadUDPEntry(profile)
		if err != nil {
			return err
		}
		if entry.Port != route.Port {
			return ErrObservationSuperseded // the core was started again since
		}
		next = &udpPermit{route: *route, relay: newUDPRelay(entry, route.Shared)}
		g.watchUDP(next, entry)
	}
	g.mu.Lock()
	if !g.validLocked(epoch) || g.state.Fault {
		g.mu.Unlock()
		return ErrObservationSuperseded
	}
	g.udpLost = false
	if g.state.Mode == GateChecking {
		g.udpNext = next
		g.mu.Unlock()
		return nil
	}
	if now := g.udp; now != nil && next != nil && now.route.Shared == next.route.Shared && now.relay.entry == next.relay.entry && string(now.relay.key) == string(next.relay.key) {
		now.route = next.route
		g.mu.Unlock()
		return nil
	}
	ended := g.replaceUDPLocked(next)
	g.mu.Unlock()
	closeGateConnections(ended)
	return nil
}

// replaceUDPLocked puts permit in force (nil: UDP off) and returns the flows
// of the one before, for closing after mu. Caller holds mu.
func (g *EgressGate) replaceUDPLocked(permit *udpPermit) []*gateConn {
	var ended []*gateConn
	if g.udp != nil {
		g.udp.revoked.Store(true)
		for c := range g.connections {
			if c.udp == g.udp {
				ended = append(ended, c)
			}
		}
	}
	g.udp, g.udpFlows = permit, 0
	return ended
}

func (g *EgressGate) dialUDP(ctx context.Context, dst netip.AddrPort) (net.Conn, error) {
	if !g.udpPublic(dst) {
		return nil, ErrGateClosed
	}
	g.mu.Lock()
	permit := g.udp
	if !g.udpTakesFlowsLocked() || !g.validLocked(g.epoch) || g.state.Mode != GateOpen || len(g.connections) >= maxGateConnections {
		g.mu.Unlock()
		return nil, ErrGateClosed
	}
	epoch := g.epoch
	g.udpFlows++
	g.mu.Unlock()
	flow, err := permit.relay.dial(ctx, dst)
	g.mu.Lock()
	defer g.mu.Unlock()
	if err != nil || g.udp != permit || !g.validLocked(epoch) {
		if g.udp == permit {
			g.udpFlows--
		}
		if err == nil {
			_ = flow.Close()
			err = ErrGateClosed
		}
		return nil, err
	}
	wrapped := &gateConn{Conn: flow, gate: g, epoch: epoch, udp: permit}
	g.connections[wrapped] = struct{}{}
	return wrapped, nil
}

// SetUDP tells the gate of observed the route a UDP probe established, or
// nil to withdraw UDP. A gate of an earlier version has no UDP: see
// GateStatus.SupportsUDP.
func (c *GateClient) SetUDP(ctx context.Context, observed GateStatus, route *UDPRoute) (GateStatus, error) {
	if observed.RunID != c.record.RunID || observed.Mode == GateClosed {
		return GateStatus{}, ErrObservationSuperseded
	}
	return c.request(ctx, &gateCommand{Action: "udp", ExpectedEpoch: observed.Epoch, UDP: route})
}
