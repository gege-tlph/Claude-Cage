package cage

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

// No proxy protocol carries ICMP, and an echo request sent past the proxy
// would show this machine's own address. The gateway answers one itself, but
// only after the address has answered TCP through the same exit, and after
// the round trip measured there. What does not answer TCP on echoPorts gets
// no reply, as behind a firewall that drops pings.

const (
	echoProbeTimeout = 5 * time.Second
	// echoNextPort is when the next port is tried beside silent ones.
	echoNextPort = 500 * time.Millisecond
	// echoExact is how long an address that answered on one port has for a
	// more exact measurement on another.
	echoExact = time.Second
	// A measured address answers at once for echoFresh; a request
	// echoRemeasure after the last measurement starts another beside it.
	echoFresh     = 10 * time.Second
	echoRemeasure = 3 * time.Second
	// Beyond these a request is lost, as in a full queue of any network.
	maxEchoProbes  = 32
	maxEchoWaiting = 64
	maxEchoAnswers = 1024
	maxEchoHosts   = 256
)

// Port 53 is left out: many networks answer every DNS question themselves,
// whatever address it went to.
var echoPorts = [...]uint16{443, 80}

type echoProber struct {
	dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// authorized names the authorization in force, nil without one. An
	// answer belongs to the one its measurement was made under.
	authorized func() any

	mu      sync.Mutex
	hosts   map[netip.Addr]*echoHost
	probes  int
	answers int
}

type echoHost struct {
	authorization any // of the last answer; nil: did not answer
	port          uint16
	roundTrip     time.Duration
	measured      time.Time
	probing       bool
	waiting       []func()
}

// request calls answer once dst has shown that it is there, or never.
func (p *echoProber) request(dst netip.Addr, answer func()) {
	authorization := p.authorized()
	if authorization == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	host := p.hosts[dst]
	if host == nil {
		for addr, old := range p.hosts {
			if len(p.hosts) >= maxEchoHosts/2 && !old.probing && now.Sub(old.measured) > echoFresh {
				delete(p.hosts, addr)
			}
		}
		if len(p.hosts) >= maxEchoHosts {
			return
		}
		if p.hosts == nil {
			p.hosts = map[netip.Addr]*echoHost{}
		}
		host = &echoHost{}
		p.hosts[dst] = host
	}
	known := host.authorization == authorization && now.Sub(host.measured) < echoFresh
	if known && p.answers < maxEchoAnswers {
		p.answers++
		time.AfterFunc(host.roundTrip, func() {
			p.mu.Lock()
			p.answers--
			p.mu.Unlock()
			if p.authorized() == authorization {
				answer()
			}
		})
	}
	if !known && len(host.waiting) < maxEchoWaiting {
		host.waiting = append(host.waiting, answer)
	}
	if host.probing || known && now.Sub(host.measured) < echoRemeasure {
		return
	}
	if p.probes >= maxEchoProbes {
		host.waiting = nil
		return
	}
	host.probing = true
	p.probes++
	go p.probe(dst, host, host.port, authorization)
}

func (p *echoProber) probe(dst netip.Addr, host *echoHost, first uint16, authorization any) {
	port, roundTrip := p.measure(dst, first)
	answered := port != 0 && p.authorized() == authorization
	p.mu.Lock()
	p.probes--
	waiting := host.waiting
	host.probing, host.waiting, host.measured = false, nil, time.Now()
	host.authorization = nil
	if answered {
		host.authorization, host.port, host.roundTrip = authorization, port, roundTrip
	}
	p.mu.Unlock()
	if answered {
		for _, answer := range waiting {
			answer()
		}
	}
}

// measure returns the port dst answered on and the round trip to it, or 0.
func (p *echoProber) measure(dst netip.Addr, first uint16) (uint16, time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), echoProbeTimeout)
	defer cancel()
	ports := make([]uint16, 0, len(echoPorts))
	if first != 0 {
		ports = append(ports, first)
	}
	for _, port := range echoPorts {
		if port != first {
			ports = append(ports, port)
		}
	}
	results := make(chan echoResult, len(ports))
	next := time.NewTicker(echoNextPort)
	defer next.Stop()
	var found echoResult
	var enough <-chan time.Time
	for started, ended := 0, 0; ended < len(ports); {
		if started < len(ports) {
			port := ports[started]
			started++
			go func() { results <- p.measurePort(ctx, netip.AddrPortFrom(dst, port)) }()
		}
		for waiting := true; waiting; {
			select {
			case <-next.C:
				waiting = started == len(ports)
			case <-enough:
				return found.port, found.roundTrip
			case r := <-results:
				if r.exact {
					return r.port, r.roundTrip
				}
				if r.roundTrip > 0 && found.roundTrip == 0 {
					found, enough = r, time.After(echoExact)
				}
				ended++
				waiting = false
			}
		}
	}
	return found.port, found.roundTrip
}

type echoResult struct {
	port      uint16
	roundTrip time.Duration // 0: did not answer
	exact     bool          // without the time the connection took
}

// measurePort has dst answer on one port. The proxy accepts a connection
// before its exit has reached dst, so only what dst sends back counts. Its
// first answer includes the time the connection took to be made; the second
// exchange on the connection is one round trip.
func (p *echoProber) measurePort(ctx context.Context, dst netip.AddrPort) echoResult {
	conn, err := p.dial(ctx, "tcp", dst.String())
	if err != nil {
		return echoResult{}
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	timed := &roundTripConn{Conn: conn}
	switch dst.Port() {
	case 443:
		// Nothing is exchanged with dst, so its certificate says nothing.
		// Up to TLS 1.2 a handshake is two exchanges. A server without it,
		// or one that needs a name, answers the first with an alert.
		_ = tls.Client(timed, &tls.Config{InsecureSkipVerify: true, MaxVersion: tls.VersionTLS12}).HandshakeContext(ctx) //nolint:gosec // see above
	default:
		replies := bufio.NewReader(timed)
		for range 2 {
			if _, err := io.WriteString(timed, "HEAD / HTTP/1.1\r\nHost: "+dst.Addr().String()+"\r\n\r\n"); err != nil {
				break
			}
			reply, err := http.ReadResponse(replies, &http.Request{Method: http.MethodHead})
			if err != nil || reply.Close {
				break
			}
		}
	}
	return echoResult{port: dst.Port(), roundTrip: timed.shortest, exact: timed.exchanges > 1}
}

// roundTripConn measures from a write to the first bytes that come after it.
type roundTripConn struct {
	net.Conn
	wrote     time.Time
	shortest  time.Duration
	exchanges int
}

func (c *roundTripConn) Write(b []byte) (int, error) {
	c.wrote = time.Now()
	return c.Conn.Write(b)
}

func (c *roundTripConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 && !c.wrote.IsZero() {
		if took := max(time.Since(c.wrote), time.Microsecond); c.shortest == 0 || took < c.shortest {
			c.shortest = took
		}
		c.wrote = time.Time{}
		c.exchanges++
	}
	return n, err
}

// Echo decides a guest's ICMP echo request to dst: answer is called if and
// when it is to be answered.
func (g *EgressGate) Echo(dst netip.Addr, answer func()) {
	g.echo.request(dst, answer)
}

// openEpoch names the current opening of the network, nil while it is closed.
func (g *EgressGate) openEpoch() any {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.state.Mode != GateOpen || !g.validLocked(g.epoch) {
		return nil
	}
	return g.epoch
}

// setUpEcho has an account's echo requests measured on its own route.
func (n *nodeHandler) setUpEcho() {
	n.echo.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		dst, err := netip.ParseAddrPort(addr)
		if err != nil || !n.raw.Allows("tcp", dst) {
			return nil, ErrGateClosed
		}
		ctx, done, epoch, err := n.parent.operation(ctx, false)
		if err != nil {
			return nil, err
		}
		defer done()
		permit, err := n.check(ctx, epoch, true)
		if err != nil {
			return nil, err
		}
		stop := context.AfterFunc(permit, done)
		defer stop()
		conn, err := n.raw.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return n.track(conn, epoch, permit)
	}
	n.echo.authorized = func() any {
		n.mu.Lock()
		defer n.mu.Unlock()
		if permit := n.currentLocked(time.Now()); permit != nil {
			return permit
		}
		return nil
	}
}
