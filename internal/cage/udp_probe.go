package cage

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/containers/gvisor-tap-vsock/pkg/types"
	"github.com/miekg/dns"
)

// UDPProbeBudget ends a probe. A safety check runs it beside its other
// checks, which take about as long.
const UDPProbeBudget = 5 * time.Second

// udpProbeServers answer STUN binding requests (RFC 8489) with the address
// the datagram came from: stun.cloudflare.com and stun.l.google.com, by
// address, so the first datagrams need no name lookup.
var udpProbeServers = []netip.AddrPort{
	netip.MustParseAddrPort("162.159.207.0:3478"),
	netip.MustParseAddrPort("74.125.250.129:19302"),
}

// udpProbeNames are looked up through the route when those do not answer.
var udpProbeNames = []struct {
	host string
	port uint16
}{{"global.stun.twilio.com", 3478}, {"stun.cloudflare.com", 3478}, {"stun.l.google.com", 19302}}

// udpProbeSends are when a destination without both replies is written to
// again, from the start of its phase.
var udpProbeSends = []time.Duration{0, 400 * time.Millisecond, 1000 * time.Millisecond, 1900 * time.Millisecond, 3000 * time.Millisecond}

const (
	// udpProbeSeparateAfter starts the second phase: one socket for each
	// destination, and the servers looked up by name.
	udpProbeSeparateAfter = 800 * time.Millisecond
	// udpProbeSharedGrace is how long a route that already passed waits for
	// the second destination's answer, which decides UDPRoute.Shared.
	udpProbeSharedGrace = 300 * time.Millisecond
	// udpProbeLarge is the size QUIC and calls need a path to carry.
	udpProbeLarge = 1200
)

// UDP probe outcomes besides a route.
var (
	ErrUDPNoReply   = errors.New("UDP 检测包没有收到有效回复")
	ErrUDPLargeLost = errors.New("1200 字节的 UDP 检测包没有收到有效回复")
)

// UDPProbeResult is a probe's evidence.
type UDPProbeResult struct {
	Route UDPRoute
	// IPs are the distinct source addresses the servers saw.
	IPs           []string
	Sent, Replies int
	Elapsed       time.Duration
}

func (r UDPProbeResult) String() string {
	return fmt.Sprintf("sent=%d replies=%d shared=%t elapsed_ms=%d", r.Sent, r.Replies, r.Route.Shared, r.Elapsed.Milliseconds())
}

type stunID [12]byte

type udpProbeFlow struct {
	server       netip.AddrPort
	flow         *udpFlow
	shared       bool
	small, large bool
	ip           netip.Addr
}

func (f *udpProbeFlow) passed() bool { return f.small && f.large }

type udpProbeReply struct {
	over *udpProbeFlow // the flow it arrived on
	id   stunID
	ip   netip.Addr
}

// ProbeUDPRoute sends datagrams through the running core's UDP entry, the
// way guest datagrams would go, and returns the route once a server answered
// both a small and a 1200-byte one. It opens nothing for the guest: the
// caller compares the addresses with the verified exit and tells the gate.
func ProbeUDPRoute(ctx context.Context, cfg Config, profile string) (UDPProbeResult, error) {
	entry, err := managedproxy.LoadUDPEntry(profile)
	if err != nil {
		return UDPProbeResult{}, err
	}
	var lookup func(context.Context, string) []netip.Addr
	if egress, err := NewEgress(cfg); err == nil {
		defer egress.client.CloseIdleConnections()
		lookup = egress.lookupIPv4
	}
	return probeUDPEntry(ctx, entry, lookup)
}

// lookupIPv4 resolves host through the proxy's encrypted DNS.
func (e *Egress) lookupIPv4(ctx context.Context, host string) []netip.Addr {
	reply, err := e.ExchangeDNS(ctx, new(dns.Msg).SetQuestion(dns.Fqdn(host), dns.TypeA))
	if err != nil {
		return nil
	}
	var found []netip.Addr
	for _, rr := range reply.Answer {
		if a, ok := rr.(*dns.A); ok {
			if ip, ok := netip.AddrFromSlice(a.A.To4()); ok && ip.IsGlobalUnicast() && !ip.IsPrivate() {
				found = append(found, ip)
			}
		}
	}
	return found
}

func probeUDPEntry(ctx context.Context, entry managedproxy.UDPEntry, lookup func(context.Context, string) []netip.Addr) (UDPProbeResult, error) {
	return probeUDP(ctx, entry.Port, func(shared bool) *udpRelay { return newUDPRelay(entry, shared) }, lookup)
}

// probeUDP probes the entry at port, which newRelay sends to.
func probeUDP(ctx context.Context, port int, newRelay func(shared bool) *udpRelay, lookup func(context.Context, string) []netip.Addr) (result UDPProbeResult, err error) {
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, UDPProbeBudget)
	var readers sync.WaitGroup
	var flows []*udpProbeFlow
	defer func() {
		cancel()
		for _, f := range flows {
			_ = f.flow.Close()
		}
		readers.Wait()
		result.Elapsed = time.Since(started)
	}()
	replies := make(chan udpProbeReply, 64)
	sent := map[stunID]struct {
		to    *udpProbeFlow
		large bool
	}{}
	// Any source serves: it only groups the shared phase on one host socket.
	source := types.WithGuestSource(ctx, netip.MustParseAddrPort("192.0.2.1:1"))
	open := func(relay *udpRelay, server netip.AddrPort) {
		flow, err := relay.dial(source, server)
		if err != nil {
			return
		}
		f := &udpProbeFlow{server: server, flow: flow, shared: relay.shared}
		flows = append(flows, f)
		readers.Add(1)
		go func() {
			defer readers.Done()
			buf := make([]byte, 2048)
			for {
				n, err := flow.Read(buf)
				if err != nil {
					return
				}
				if id, ip, ok := parseSTUNReply(buf[:n]); ok {
					select {
					case replies <- udpProbeReply{over: f, id: id, ip: ip}:
					case <-ctx.Done():
						return
					}
				}
			}
		}()
	}
	send := func(shared bool) {
		for _, f := range flows {
			if f.shared != shared || f.passed() {
				continue
			}
			for _, size := range []int{0, udpProbeLarge} {
				if size == 0 && f.small || size != 0 && f.large {
					continue
				}
				id, packet := stunRequest(size)
				sent[id] = struct {
					to    *udpProbeFlow
					large bool
				}{f, size != 0}
				if _, err := f.flow.Write(packet); err == nil {
					result.Sent++
				}
			}
		}
	}

	shared := newRelay(true)
	for _, server := range udpProbeServers {
		open(shared, server)
	}
	if len(flows) == 0 {
		return result, ErrUDPNoReply
	}
	send(true)
	sharedSends, separateSends := udpProbeSends[1:], udpProbeSends
	var separate *udpRelay
	names := make(chan netip.AddrPort, 8)
	// misdelivered: a datagram to one server was answered by another, so the
	// route does not keep the destinations of one socket apart.
	misdelivered := false
	var passedAt time.Time
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return result, udpProbeFailure(flows)
		case server := <-names:
			if separate != nil && !slices.ContainsFunc(flows, func(f *udpProbeFlow) bool { return !f.shared && f.server == server }) {
				open(separate, server)
				send(false)
			}
		case reply := <-replies:
			request, known := sent[reply.id]
			if !known {
				continue
			}
			delete(sent, reply.id) // a repeated reply is no second proof
			if request.to != reply.over {
				misdelivered = true
				// The server it reached still proves the route for it.
			}
			result.Replies++
			if request.large {
				reply.over.large = true
			} else {
				reply.over.small = true
			}
			reply.over.ip = reply.ip
			if ip := reply.ip.String(); !slices.Contains(result.IPs, ip) {
				result.IPs = append(result.IPs, ip)
			}
		case <-ticker.C:
			elapsed := time.Since(started)
			if len(sharedSends) > 0 && elapsed >= sharedSends[0] {
				sharedSends = sharedSends[1:]
				send(true)
			}
			if separate == nil && passedAt.IsZero() && elapsed >= udpProbeSeparateAfter {
				separate = newRelay(false)
				for _, server := range udpProbeServers {
					open(separate, server)
				}
				if lookup != nil {
					for _, name := range udpProbeNames {
						readers.Add(1)
						go func() {
							defer readers.Done()
							if ips := lookup(ctx, name.host); len(ips) > 0 {
								select {
								case names <- netip.AddrPortFrom(ips[0], name.port):
								default:
								}
							}
						}()
					}
				}
			}
			if separate != nil && len(separateSends) > 0 && elapsed-udpProbeSeparateAfter >= separateSends[0] {
				separateSends = separateSends[1:]
				send(false)
			}
		}
		var passed *udpProbeFlow
		keptApart := 0
		for _, f := range flows {
			if f.passed() && passed == nil {
				passed = f
			}
			if f.shared && f.small {
				keptApart++
			}
		}
		if passed == nil {
			continue
		}
		if passedAt.IsZero() {
			passedAt = time.Now()
		}
		kept := keptApart >= 2 && !misdelivered
		if !kept && !misdelivered && passed.shared && time.Since(passedAt) < udpProbeSharedGrace {
			continue
		}
		result.Route = UDPRoute{IP: passed.ip.String(), Port: port, Shared: kept}
		return result, nil
	}
}

func udpProbeFailure(flows []*udpProbeFlow) error {
	if slices.ContainsFunc(flows, func(f *udpProbeFlow) bool { return f.small }) {
		return ErrUDPLargeLost
	}
	return ErrUDPNoReply
}

const stunCookie = 0x2112A442

// stunRequest is a binding request, padded to size with an optional
// attribute when size is larger.
func stunRequest(size int) (stunID, []byte) {
	var id stunID
	if _, err := rand.Read(id[:]); err != nil {
		panic(err)
	}
	padding := 0
	if size > 24 {
		padding = (size - 24) &^ 3
	}
	packet := make([]byte, 0, 24+padding)
	packet = binary.BigEndian.AppendUint16(packet, 0x0001)
	length := 0
	if padding > 0 {
		length = 4 + padding
	}
	packet = binary.BigEndian.AppendUint16(packet, uint16(length))
	packet = binary.BigEndian.AppendUint32(packet, stunCookie)
	packet = append(packet, id[:]...)
	if padding > 0 {
		packet = binary.BigEndian.AppendUint16(packet, 0x8022) // SOFTWARE
		packet = binary.BigEndian.AppendUint16(packet, uint16(padding))
		packet = append(packet, make([]byte, padding)...)
	}
	return id, packet
}

// parseSTUNReply returns the request a binding success answers and the IPv4
// address the server saw.
func parseSTUNReply(packet []byte) (id stunID, ip netip.Addr, ok bool) {
	if len(packet) < 20 || binary.BigEndian.Uint16(packet) != 0x0101 || binary.BigEndian.Uint32(packet[4:]) != stunCookie {
		return id, ip, false
	}
	copy(id[:], packet[8:20])
	attributes := packet[20:]
	if length := int(binary.BigEndian.Uint16(packet[2:])); length > len(attributes) {
		return id, ip, false
	} else {
		attributes = attributes[:length]
	}
	for len(attributes) >= 4 {
		kind, length := binary.BigEndian.Uint16(attributes), int(binary.BigEndian.Uint16(attributes[2:]))
		if 4+length > len(attributes) {
			return id, ip, false
		}
		value := attributes[4 : 4+length]
		if (kind == 0x0020 || kind == 0x0001) && length >= 8 && value[1] == 1 {
			address := [4]byte(value[4:8])
			if kind == 0x0020 {
				cookie := binary.BigEndian.AppendUint32(nil, stunCookie)
				for i := range address {
					address[i] ^= cookie[i]
				}
				return id, netip.AddrFrom4(address), true
			}
			ip, ok = netip.AddrFrom4(address), true
		}
		attributes = attributes[min(len(attributes), 4+(length+3)&^3):]
	}
	return id, ip, ok
}
