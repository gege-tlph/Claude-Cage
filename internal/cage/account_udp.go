package cage

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/containers/gvisor-tap-vsock/pkg/types"
)

// An account with an exit of its own lives in a network namespace whose only
// way out is this route's socket (nodeHandler). Its datagrams come over one
// stream there ("GET /udp") and leave through the core's entry for the route,
// never through the environment's. As for the environment, none leaves before
// a probe showed that the route carries UDP and that it comes from the address
// TCP of the same route has; until then, and on a route without UDP, the
// program is told "port unreachable" and stays on TCP.

const (
	// maxAccountUDPFlows bounds the flows of one route: the gate's
	// connections are shared by all.
	maxAccountUDPFlows = 128
	// accountUDPIdle ends a stream without flows. The relay opens another
	// with the next datagram, and an idle route needs no more checks.
	accountUDPIdle      = 2 * time.Minute
	accountUDPFlowIdle  = 90 * time.Second
	accountUDPRecheck   = 30 * time.Second
	accountUDPRetry     = 15 * time.Second
	accountUDPRetryMost = 10 * time.Minute
	// accountUDPHold is how many datagrams of one stream wait for the probe.
	accountUDPHold = 256
)

// Frames of the stream, both ways: a length of what follows it, the kind, the
// guest socket's port, the other side's IPv4 address and port, the payload. An
// echo request has its identifier and sequence number for the ports and comes
// back as it is when it is to be answered.
const (
	udpFrameHead    = 2 + 1 + 2 + 4 + 2
	udpFrameData    = 0
	udpFrameRefused = 1 // to the guest, without a payload: port unreachable
	udpFrameEcho    = 2
)

func udpFrame(kind byte, source uint16, remote netip.AddrPort, payload []byte) []byte {
	frame := make([]byte, udpFrameHead, udpFrameHead+len(payload))
	binary.BigEndian.PutUint16(frame, uint16(udpFrameHead-2+len(payload)))
	frame[2] = kind
	binary.BigEndian.PutUint16(frame[3:], source)
	ip := remote.Addr().Unmap().As4()
	copy(frame[5:], ip[:])
	binary.BigEndian.PutUint16(frame[9:], remote.Port())
	return append(frame, payload...)
}

func readUDPFrame(r io.Reader, buf []byte) (kind byte, source uint16, remote netip.AddrPort, payload []byte, err error) {
	if _, err = io.ReadFull(r, buf[:2]); err != nil {
		return
	}
	size := int(binary.BigEndian.Uint16(buf))
	if size < udpFrameHead-2 {
		err = errors.New("short UDP frame")
		return
	}
	body := buf[:size]
	if _, err = io.ReadFull(r, body); err != nil {
		return
	}
	remote = netip.AddrPortFrom(netip.AddrFrom4([4]byte(body[3:7])), binary.BigEndian.Uint16(body[7:9]))
	return body[0], binary.BigEndian.Uint16(body[1:3]), remote, body[9:], nil
}

// nodeUDP is the UDP side of a nodeHandler. Without entry the route has none.
type nodeUDP struct {
	// entry is the core's entry for the route, as the core runs now.
	entry func() (managedproxy.AccountUDPEntry, error)
	// wanted is the user's switch.
	wanted func() bool
	// exit measures the address TCP leaves from; probe the UDP route.
	exit    func(context.Context) (string, error)
	probe   func(context.Context, managedproxy.AccountUDPEntry) (UDPProbeResult, error)
	note    func(verdict string)
	watch   udpWatchTimes
	streams atomic.Uint32

	mu       sync.Mutex
	permit   context.Context // the authorization the route was proven under
	route    *accountUDPRoute
	probing  chan struct{}
	checked  time.Time
	next     time.Time // no probe before this, after one that failed
	failures int
	epoch    uint64 // the gate's, for next and failures
}

// accountUDPRoute is a proven route while it is in force.
type accountUDPRoute struct {
	relay *udpRelay
	exit  string // the address it was proven to leave from
	ended atomic.Bool
	mu    sync.Mutex
	flows map[net.Conn]struct{}
}

func (n *nodeHandler) setUpUDP(profile, id, configPath string, store managedproxy.Store) {
	n.udp.entry = func() (managedproxy.AccountUDPEntry, error) { return store.AccountUDPEntry(profile, id) }
	n.udp.wanted = udpSwitch(configPath)
	n.udp.exit = func(ctx context.Context) (string, error) { return probeExitIP(ctx, n.raw, exitProbeReachabilityURL) }
	n.udp.probe = func(ctx context.Context, entry managedproxy.AccountUDPEntry) (UDPProbeResult, error) {
		return probeUDP(ctx, entry.Port, func(shared bool) *udpRelay { return newAccountUDPRelay(entry, shared) }, n.raw.lookupIPv4)
	}
	n.udp.note = func(verdict string) {
		_ = diagnostics.New(profile).Record("info", "account-network", "stage=udp route="+id[:8]+" "+verdict)
	}
	n.udp.watch = defaultUDPWatch
}

// udpSwitch reads the workbench's switch beside configPath. The file is read
// again only after it changed; without one the switch is on.
func udpSwitch(configPath string) func() bool {
	path := filepath.Join(filepath.Dir(configPath), "workbench.json")
	var mu sync.Mutex
	var seen time.Time
	var size int64
	on := true
	return func() bool {
		mu.Lock()
		defer mu.Unlock()
		info, err := os.Stat(path)
		if err != nil {
			return on
		}
		if info.ModTime().Equal(seen) && info.Size() == size {
			return on
		}
		var prefs struct {
			Off bool `json:"udp_off"`
		}
		data, err := os.ReadFile(path)
		if err != nil || len(data) > 1<<20 || json.Unmarshal(data, &prefs) != nil {
			return on
		}
		on, seen, size = !prefs.Off, info.ModTime(), info.Size()
		return on
	}
}

// current is the proven route of permit, or nil.
func (u *nodeUDP) currentLocked(permit context.Context) *accountUDPRoute {
	if u.route == nil || u.route.ended.Load() || u.permit != permit || permit.Err() != nil {
		return nil
	}
	return u.route
}

// udpRoute is the route datagrams may take now, probing one that is not known
// yet. It is nil when the route has no UDP.
func (n *nodeHandler) udpRoute(ctx context.Context, epoch uint64, permit context.Context) *accountUDPRoute {
	u := &n.udp
	for {
		u.mu.Lock()
		if u.epoch != epoch {
			u.epoch, u.next, u.failures = epoch, time.Time{}, 0
		}
		if !u.wanted() {
			ended := u.endLocked()
			u.mu.Unlock()
			ended.close()
			return nil
		}
		if route := u.currentLocked(permit); route != nil {
			u.mu.Unlock()
			return route
		}
		wait := u.probing
		if wait == nil && time.Now().Before(u.next) {
			u.mu.Unlock()
			return nil
		}
		if wait == nil {
			wait = make(chan struct{})
			u.probing = wait
			go n.proveUDP(epoch, permit, wait)
		}
		u.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil
		}
	}
}

// proveUDP measures the route once (twice while it is in use: one lost round
// is no proof) and puts it in force, or ends it.
func (n *nodeHandler) proveUDP(epoch uint64, permit context.Context, done chan struct{}) {
	u := &n.udp
	u.mu.Lock()
	before := u.currentLocked(permit)
	u.mu.Unlock()
	known := ""
	if before != nil {
		known = before.exit
	}
	entry, result, err := n.measureUDP(epoch, permit, known)
	if before != nil && errors.Is(err, ErrUDPNoReply) && !before.ended.Load() {
		entry, result, err = n.measureUDP(epoch, permit, known)
	}
	u.mu.Lock()
	u.probing = nil
	now := time.Now()
	u.checked = now
	var ended *accountUDPRoute
	stale := permit.Err() != nil || !n.gateOpen(epoch) || u.epoch != epoch || !u.wanted()
	switch {
	case err != nil || stale:
		ended = u.endLocked()
		if !stale {
			u.next = now.Add(min(accountUDPRetryMost, accountUDPRetry<<min(u.failures, 6)))
			u.failures++
		}
	case before != nil && before == u.route && !before.ended.Load() && before.relay.shared == result.Route.Shared && *before.relay.account == entry:
		u.failures, before.exit = 0, result.Route.IP
	default:
		ended = u.endLocked()
		route := &accountUDPRoute{relay: newAccountUDPRelay(entry, result.Route.Shared), exit: result.Route.IP, flows: map[net.Conn]struct{}{}}
		route.relay.watch = &udpWatch{
			times: u.watch,
			check: func() bool {
				ctx, cancel := context.WithTimeout(permit, u.watch.probe)
				defer cancel()
				_, err := u.probe(ctx, entry)
				return err == nil || errors.Is(err, ErrUDPLargeLost)
			},
			ended: route.ended.Load,
			lost: func() {
				route.close()
				u.mu.Lock()
				if u.route == route {
					u.next = time.Now().Add(accountUDPRetry)
					u.failures = 1
				}
				u.mu.Unlock()
				u.note("during=use verdict=no_reply")
			},
		}
		u.route, u.permit = route, permit
	}
	u.mu.Unlock()
	close(done)
	ended.close()
	if !stale {
		verdict := "passed"
		if err != nil {
			verdict = "tcp_only error=" + err.Error()
		}
		u.note(fmt.Sprintf("verdict=%s %s", verdict, result))
	}
}

var errUDPOtherExit = errors.New("UDP 的来源地址不是这条线路的出口地址")

// measureUDP probes the route beside the address its TCP leaves from now. For
// a route in use that address may be known already: a lookup service that does
// not answer this time says nothing about UDP.
func (n *nodeHandler) measureUDP(epoch uint64, permit context.Context, known string) (entry managedproxy.AccountUDPEntry, result UDPProbeResult, err error) {
	entry, err = n.udp.entry()
	if err != nil {
		return entry, result, err
	}
	ctx, done, observed, err := n.parent.operation(permit, false)
	if err != nil {
		return entry, result, err
	}
	defer done()
	if observed != epoch {
		return entry, result, ErrGateClosed
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ctx = context.WithValue(ctx, nodeDNSKey{}, nodeDNSAuthorization{epoch: epoch, permit: permit})
	type measured struct {
		ip  string
		err error
	}
	tcp := make(chan measured, 1)
	go func() {
		ip, err := n.udp.exit(ctx)
		tcp <- measured{ip, err}
	}()
	if result, err = n.udp.probe(ctx, entry); err != nil {
		return entry, result, err
	}
	exit := <-tcp
	if exit.err != nil && known == "" {
		return entry, result, exit.err
	}
	if exit.err != nil {
		exit.ip = known
	}
	if len(result.IPs) == 0 {
		return entry, result, ErrUDPNoReply
	}
	for _, ip := range result.IPs {
		if ip != exit.ip {
			return entry, result, errUDPOtherExit
		}
	}
	return entry, result, nil
}

// endLocked takes the route out of force and returns it for closing after mu.
func (u *nodeUDP) endLocked() *accountUDPRoute {
	ended := u.route
	u.route, u.permit = nil, nil
	return ended
}

func (r *accountUDPRoute) close() {
	if r == nil {
		return
	}
	r.ended.Store(true)
	r.mu.Lock()
	flows := r.flows
	r.flows = map[net.Conn]struct{}{}
	r.mu.Unlock()
	for c := range flows {
		_ = c.Close()
	}
}

// refuses: a new flow would not go out now, though the route stands.
func (r *accountUDPRoute) refuses() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ended.Load() || r.relay.watch.suspect.Load() || len(r.flows) >= maxAccountUDPFlows
}

// followUDP runs with the monitor of a route in use: it measures an open UDP
// again, as the environment's monitor does.
func (n *nodeHandler) followUDP(epoch uint64) {
	u := &n.udp
	if u.entry == nil {
		return
	}
	u.mu.Lock()
	permit := u.permit
	if permit == nil || u.currentLocked(permit) == nil || u.probing != nil || time.Since(u.checked) < accountUDPRecheck || u.epoch != epoch {
		u.mu.Unlock()
		return
	}
	done := make(chan struct{})
	u.probing = done
	u.mu.Unlock()
	go n.proveUDP(epoch, permit, done)
}

// openUDPFlow opens the flow of a guest socket on route.
func (n *nodeHandler) openUDPFlow(ctx context.Context, route *accountUDPRoute, epoch uint64, permit context.Context, remote netip.AddrPort) (net.Conn, error) {
	if route.refuses() {
		return nil, ErrGateClosed
	}
	flow, err := route.relay.dial(ctx, remote)
	if err != nil {
		return nil, err
	}
	conn, err := n.track(flow, epoch, permit)
	if err != nil {
		return nil, err
	}
	route.mu.Lock()
	defer route.mu.Unlock()
	if route.ended.Load() {
		go conn.Close()
		return nil, ErrGateClosed
	}
	route.flows[conn] = struct{}{}
	return conn, nil
}

type udpStreamKey struct {
	source uint16
	remote netip.AddrPort
}

// udpStream is one namespace's datagrams.
type udpStream struct {
	node  *nodeHandler
	epoch uint64
	out   chan []byte
	ended <-chan struct{}
	// address stands for the namespace: guest sockets of two must not share
	// one host socket.
	address netip.Addr

	mu    sync.Mutex
	flows map[udpStreamKey]net.Conn
	used  time.Time // when the last flow ended
}

// serveUDP answers "GET /udp" of an account's relay.
func (n *nodeHandler) serveUDP(ctx context.Context, w http.ResponseWriter, epoch uint64) {
	if n.udp.entry == nil {
		http.Error(w, "unavailable", http.StatusBadGateway)
		return
	}
	peer, buf, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	defer peer.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = peer.Close() })
	defer stop()
	_ = peer.SetDeadline(time.Time{})
	if _, err := buf.WriteString("HTTP/1.1 200 OK\r\n\r\n"); err != nil || buf.Flush() != nil {
		return
	}
	number := n.udp.streams.Add(1)
	s := &udpStream{node: n, epoch: epoch, out: make(chan []byte, 1024), ended: ctx.Done(), used: time.Now(), flows: map[udpStreamKey]net.Conn{},
		address: netip.AddrFrom4([4]byte{10, byte(number >> 16), byte(number >> 8), byte(number)})}
	defer s.close()
	go func() {
		defer cancel()
		s.write(peer)
	}()
	go s.follow(cancel)
	// Reading goes on while a probe runs, so that a datagram to an open flow
	// never waits for one; those of new flows are held in order.
	held := make(chan heldDatagram, accountUDPHold)
	defer close(held)
	go func() {
		for d := range held {
			s.start(ctx, d)
		}
	}()
	in := make([]byte, 1<<16)
	for {
		kind, source, remote, payload, err := readUDPFrame(buf.Reader, in)
		if err != nil {
			return
		}
		if kind == udpFrameEcho && n.echo.dial != nil {
			s.mu.Lock()
			s.used = time.Now()
			s.mu.Unlock()
			frame := udpFrame(udpFrameEcho, source, remote, payload)
			n.echo.request(remote.Addr(), func() { s.send(frame) })
			continue
		}
		if kind != udpFrameData || !n.parent.udpPublic(remote) {
			continue
		}
		key := udpStreamKey{source, remote}
		s.mu.Lock()
		flow := s.flows[key]
		s.mu.Unlock()
		if flow != nil {
			_ = flow.SetReadDeadline(time.Now().Add(accountUDPFlowIdle))
			if _, err := flow.Write(payload); err == nil {
				continue
			}
		}
		select {
		case held <- heldDatagram{key, append([]byte(nil), payload...)}:
		default: // lost, as in a full queue of any network
		}
	}
}

type heldDatagram struct {
	key     udpStreamKey
	payload []byte
}

// start opens the flow of a datagram, or has the guest told that none opens.
func (s *udpStream) start(ctx context.Context, d heldDatagram) {
	s.mu.Lock()
	flow := s.flows[d.key]
	s.mu.Unlock()
	if flow == nil {
		n := s.node
		permit, err := n.check(ctx, s.epoch, true)
		if err != nil {
			s.refuse(d.key)
			return
		}
		route := n.udpRoute(ctx, s.epoch, permit)
		if route == nil {
			s.refuse(d.key)
			return
		}
		source := types.WithGuestSource(ctx, netip.AddrPortFrom(s.address, d.key.source))
		if flow, err = n.openUDPFlow(source, route, s.epoch, permit, d.key.remote); err != nil {
			s.refuse(d.key)
			return
		}
		n.use(1)
		s.mu.Lock()
		s.flows[d.key] = flow
		s.mu.Unlock()
		_ = flow.SetReadDeadline(time.Now().Add(accountUDPFlowIdle))
		go s.receive(d.key, flow, route)
	}
	_, _ = flow.Write(d.payload)
}

// receive brings a flow's datagrams back until it ends.
func (s *udpStream) receive(key udpStreamKey, flow net.Conn, route *accountUDPRoute) {
	buf := make([]byte, 1<<16)
	for {
		size, err := flow.Read(buf)
		if err != nil {
			break
		}
		_ = flow.SetReadDeadline(time.Now().Add(accountUDPFlowIdle))
		if size <= udpMaxPayload {
			s.send(udpFrame(udpFrameData, key.source, key.remote, buf[:size]))
		}
	}
	_ = flow.Close()
	route.mu.Lock()
	delete(route.flows, flow)
	route.mu.Unlock()
	s.mu.Lock()
	if s.flows[key] == flow {
		delete(s.flows, key)
	}
	s.used = time.Now()
	s.mu.Unlock()
	s.node.use(-1)
}

func (s *udpStream) refuse(key udpStreamKey) {
	s.send(udpFrame(udpFrameRefused, key.source, key.remote, nil))
}

func (s *udpStream) send(frame []byte) {
	select {
	case s.out <- frame:
	default: // the guest does not keep up
	}
}

func (s *udpStream) write(peer net.Conn) {
	w := bufio.NewWriterSize(peer, 1<<16)
	for {
		var frame []byte
		select {
		case <-s.ended:
			return
		case frame = <-s.out:
		}
		_ = peer.SetWriteDeadline(time.Now().Add(20 * time.Second))
		_, err := w.Write(frame)
		for err == nil && len(s.out) > 0 {
			_, err = w.Write(<-s.out)
		}
		if err != nil || w.Flush() != nil {
			return
		}
	}
}

// follow ends an idle stream, and UDP soon after it is switched off.
func (s *udpStream) follow(cancel context.CancelFunc) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.ended:
			return
		case <-ticker.C:
		}
		s.mu.Lock()
		idle := len(s.flows) == 0 && time.Since(s.used) >= accountUDPIdle
		s.mu.Unlock()
		if idle {
			cancel()
			return
		}
		u := &s.node.udp
		if !u.wanted() {
			u.mu.Lock()
			ended := u.endLocked()
			u.mu.Unlock()
			ended.close()
		}
	}
}

func (s *udpStream) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, flow := range s.flows {
		_ = flow.Close()
	}
}
