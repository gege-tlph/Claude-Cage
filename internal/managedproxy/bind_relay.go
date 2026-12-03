package managedproxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"
)

// The bind relay (#777, #1106, #1163; notes/design-777-bind-relay.md): on
// hosts where the core's interface binding cannot connect (Windows sets
// IP_UNICAST_IF without a source address and gets WSAEADDRNOTAVAIL), the
// core dials its first hops and its node DNS through this SOCKS5 relay
// instead, which binds both the interface and that interface's current IPv4
// address. It runs only when the program found that plain binding fails and
// bound-source dialing works on the same interface.
//
// The relay listens on 127.0.0.1 only, wants the per-start user name and
// password, and connects only to the targets the runtime config dials
// directly. It never falls back to an unbound dial: without an IPv4 address
// on the interface, it refuses the connection.

// BindRelayName is the core config's name for the relay. Imported nodes may
// not use it (ErrReservedNodeName).
const BindRelayName = "cage-bind-relay"

// bindRelayProtocol versions the relay's config and record. A record of
// another version is a relay this build did not start: stop it, never use it.
const bindRelayProtocol = 1

// BindRelayConfig is what a relay process reads once, at start
// (bind-relay.conf beside the core's config).
type BindRelayConfig struct {
	Protocol  int    `json:"protocol"`
	Username  string `json:"username"`
	Password  string `json:"password"`
	Interface string `json:"interface"`
	// Allow lists the host:port targets the core may reach through the
	// relay: its directly dialed nodes and its node DNS servers.
	Allow []string `json:"allow"`
	// DNS are the DoH endpoints that resolve the allowed host names, with
	// numeric bootstrap endpoints for named ones.
	DNS       []string `json:"dns"`
	Bootstrap []string `json:"bootstrap"`
	// DNSPolicy: names resolved by their own DoH endpoints, as the core's
	// proxy-server-nameserver-policy has them (2cf8e05e: relay subscription
	// nodes resolve only through mainland DNS).
	DNSPolicy map[string][]string `json:"dns_policy,omitempty"`
}

var errRelayNoAddress = errors.New("bind relay: the interface has no IPv4 address")

// bindRelay serves one BindRelayConfig.
type bindRelay struct {
	cfg BindRelayConfig
	// dial connects bound to the interface; tests replace it.
	dial func(ctx context.Context, network, address string) (net.Conn, error)
	// listenUDP opens a bound UDP socket; tests replace it.
	listenUDP func(ctx context.Context) (net.PacketConn, error)
	// lookup resolves an allowed host name; tests replace it.
	lookup func(ctx context.Context, host string) ([]netip.Addr, error)

	allowHosts map[string]map[uint16]bool // lower-case host -> ports
	mu         sync.Mutex
	answers    map[netip.Addr]map[string]time.Time // address -> host -> seen
	lastLookup map[string]time.Time
	logf       func(format string, args ...any)
	// failure receives a failed dial worded as the core's log words one;
	// RunBindRelay writes it to the core's log stream.
	failure func(line string)
}

func newBindRelay(cfg BindRelayConfig) (*bindRelay, error) {
	if cfg.Protocol != bindRelayProtocol || cfg.Username == "" || cfg.Password == "" || cfg.Interface == "" {
		return nil, errors.New("bind relay: config incomplete")
	}
	r := &bindRelay{cfg: cfg, allowHosts: map[string]map[uint16]bool{},
		answers: map[netip.Addr]map[string]time.Time{}, lastLookup: map[string]time.Time{},
		logf: func(string, ...any) {}}
	for _, target := range cfg.Allow {
		host, port, err := splitRelayTarget(target)
		if err != nil {
			return nil, fmt.Errorf("bind relay: allow %q: %w", target, err)
		}
		if r.allowHosts[host] == nil {
			r.allowHosts[host] = map[uint16]bool{}
		}
		r.allowHosts[host][port] = true
	}
	r.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		return dialBound(ctx, cfg.Interface, network, address)
	}
	r.listenUDP = func(ctx context.Context) (net.PacketConn, error) { return listenBoundUDP(ctx, cfg.Interface) }
	r.lookup = r.lookupDoH
	return r, nil
}

func splitRelayTarget(target string) (string, uint16, error) {
	host, portText, err := net.SplitHostPort(target)
	if err != nil {
		return "", 0, err
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port == 0 || host == "" {
		return "", 0, errors.New("invalid target")
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap().String(), uint16(port), nil
	}
	return strings.ToLower(strings.TrimSuffix(host, ".")), uint16(port), nil
}

// interfaceIPv4 is the interface's current IPv4 address, read for every dial
// so a DHCP change is followed.
func interfaceIPv4(name string) (*net.Interface, netip.Addr, error) {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return nil, netip.Addr{}, errRelayNoAddress
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return nil, netip.Addr{}, errRelayNoAddress
	}
	for _, a := range addrs {
		prefix, err := netip.ParsePrefix(a.String())
		if err != nil {
			continue
		}
		if addr := prefix.Addr().Unmap(); addr.Is4() && !addr.IsLoopback() && !addr.IsLinkLocalUnicast() && !addr.IsUnspecified() {
			return iface, addr, nil
		}
	}
	return nil, netip.Addr{}, errRelayNoAddress
}

func dialBound(ctx context.Context, name, network, address string) (net.Conn, error) {
	iface, source, err := interfaceIPv4(name)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: 15 * time.Second, LocalAddr: &net.TCPAddr{IP: source.AsSlice()},
		Control: bindControl(iface)}
	if network == "udp4" {
		dialer.LocalAddr = &net.UDPAddr{IP: source.AsSlice()}
	}
	return dialer.DialContext(ctx, network, address)
}

func listenBoundUDP(ctx context.Context, name string) (net.PacketConn, error) {
	iface, source, err := interfaceIPv4(name)
	if err != nil {
		return nil, err
	}
	config := net.ListenConfig{Control: bindControl(iface)}
	return config.ListenPacket(ctx, "udp4", netip.AddrPortFrom(source, 0).String())
}

// allowed says whether the relay may connect to host:port. A host name must
// be listed; an address must be listed, or have been an answer for a listed
// host on that port lately (the core resolves a node itself for UDP).
func (r *bindRelay) allowed(ctx context.Context, host string, port uint16) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return r.allowHosts[host][port]
	}
	addr = addr.Unmap()
	if r.allowHosts[addr.String()][port] {
		return true
	}
	if r.answeredFor(addr, port) {
		return true
	}
	// Not seen lately: the answer may have changed (round-robin DNS). Ask
	// again for the listed names on that port, at most once a few seconds.
	for name, ports := range r.allowHosts {
		if !ports[port] || !domainServer(name) {
			continue
		}
		r.mu.Lock()
		recent := time.Since(r.lastLookup[name]) < 5*time.Second
		if !recent {
			r.lastLookup[name] = time.Now()
		}
		r.mu.Unlock()
		if !recent {
			_, _ = r.resolve(ctx, name)
		}
	}
	return r.answeredFor(addr, port)
}

const relayAnswerTTL = 30 * time.Minute

func (r *bindRelay) answeredFor(addr netip.Addr, port uint16) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for host, seen := range r.answers[addr] {
		if time.Since(seen) < relayAnswerTTL && r.allowHosts[host][port] {
			return true
		}
	}
	return false
}

// resolve looks up an allowed host name and remembers the answers.
func (r *bindRelay) resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	addrs, err := r.lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	r.mu.Lock()
	for _, addr := range addrs {
		addr = addr.Unmap()
		if r.answers[addr] == nil {
			r.answers[addr] = map[string]time.Time{}
		}
		r.answers[addr][host] = now
	}
	r.mu.Unlock()
	return addrs, nil
}

// lookupDoH resolves host over the configured DoH endpoints, connecting
// through the bound interface: never the system resolver.
func (r *bindRelay) lookupDoH(ctx context.Context, host string) ([]netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	q := new(dns.Msg)
	q.SetQuestion(dns.Fqdn(host), dns.TypeA)
	wire, err := q.Pack()
	if err != nil {
		return nil, err
	}
	servers := r.cfg.DNS
	if policy, ok := r.cfg.DNSPolicy[host]; ok {
		servers = policy
	}
	var firstErr error
	answered := false
	for _, endpoint := range servers {
		addrs, err := r.queryDoH(ctx, endpoint, wire)
		if err == nil && len(addrs) > 0 {
			return addrs, nil
		}
		answered = answered || err == nil
		if firstErr == nil {
			firstErr = err
		}
	}
	if answered {
		// A server answered, with no IPv4 address for the name.
		return nil, errRelayNoSuchHost
	}
	if firstErr == nil {
		firstErr = errors.New("bind relay: no DoH endpoint for " + host)
	}
	return nil, firstErr
}

// errRelayNoSuchHost: the node's name has no IPv4 address.
var errRelayNoSuchHost = errors.New("bind relay: no such host")

func (r *bindRelay) queryDoH(ctx context.Context, endpoint string, wire []byte) ([]netip.Addr, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return nil, errors.New("bind relay: invalid DoH endpoint")
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = "443"
	}
	address := host
	if _, err := netip.ParseAddr(host); err != nil {
		// A named endpoint is reached by an address from a numeric one.
		var resolved []netip.Addr
		for _, boot := range r.cfg.Bootstrap {
			q := new(dns.Msg)
			q.SetQuestion(dns.Fqdn(host), dns.TypeA)
			bootWire, _ := q.Pack()
			if bu, err := url.Parse(boot); err == nil {
				if _, err := netip.ParseAddr(bu.Hostname()); err == nil {
					if resolved, err = r.queryDoH(ctx, boot, bootWire); err == nil && len(resolved) > 0 {
						break
					}
				}
			}
		}
		if len(resolved) == 0 {
			return nil, errors.New("bind relay: DoH endpoint unresolved")
		}
		address = resolved[0].String()
	}
	transport := &http.Transport{
		Proxy:             nil,
		ForceAttemptHTTP2: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return r.dial(ctx, "tcp4", net.JoinHostPort(address, port))
		},
		TLSHandshakeTimeout: 10 * time.Second,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return errors.New("DNS redirect refused")
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(wire))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/dns-message")
	req.Header.Set("Accept", "application/dns-message")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("bind relay: DoH status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 65535))
	if err != nil {
		return nil, err
	}
	var answer dns.Msg
	if err := answer.Unpack(body); err != nil {
		return nil, err
	}
	var addrs []netip.Addr
	for _, rr := range answer.Answer {
		if a, ok := rr.(*dns.A); ok {
			if addr, ok := netip.AddrFromSlice(a.A); ok {
				addrs = append(addrs, addr.Unmap())
			}
		}
	}
	return addrs, nil
}

// Serve accepts SOCKS5 clients on l until ctx ends.
func (r *bindRelay) Serve(ctx context.Context, l net.Listener) error {
	go func() {
		<-ctx.Done()
		_ = l.Close()
	}()
	for {
		conn, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		go r.handle(ctx, conn)
	}
}

const (
	socksVersion      = 5
	socksAuthPassword = 2
	socksNoAcceptable = 0xff
	socksCmdConnect   = 1
	socksCmdAssociate = 3
	socksAtypIPv4     = 1
	socksAtypDomain   = 3
	socksAtypIPv6     = 4
	// socksAddrInvalid is no address type: see connect.
	socksAddrInvalid   = 0
	socksReplyOK       = 0
	socksReplyFailure  = 1
	socksReplyNotAllow = 2
	socksReplyRefused  = 5
	socksReplyCommand  = 7
)

func (r *bindRelay) handle(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	if tcp, ok := conn.RemoteAddr().(*net.TCPAddr); !ok || !tcp.IP.IsLoopback() {
		return
	}
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	reader := bufio.NewReader(conn)
	if !r.authenticate(reader, conn) {
		return
	}
	head := make([]byte, 3)
	if _, err := io.ReadFull(reader, head); err != nil || head[0] != socksVersion {
		return
	}
	host, port, err := readSocksAddr(reader)
	if err != nil {
		return
	}
	switch head[1] {
	case socksCmdConnect:
		r.connect(ctx, conn, reader, host, port)
	case socksCmdAssociate:
		r.associate(ctx, conn, reader)
	default:
		writeSocksReply(conn, socksReplyCommand, netip.AddrPort{})
	}
}

func (r *bindRelay) authenticate(reader *bufio.Reader, conn net.Conn) bool {
	head := make([]byte, 2)
	if _, err := io.ReadFull(reader, head); err != nil || head[0] != socksVersion || head[1] == 0 {
		return false
	}
	methods := make([]byte, head[1])
	if _, err := io.ReadFull(reader, methods); err != nil || !bytes.Contains(methods, []byte{socksAuthPassword}) {
		_, _ = conn.Write([]byte{socksVersion, socksNoAcceptable})
		return false
	}
	if _, err := conn.Write([]byte{socksVersion, socksAuthPassword}); err != nil {
		return false
	}
	ver, err := reader.ReadByte()
	if err != nil || ver != 1 {
		return false
	}
	user, err := readSocksString(reader)
	if err != nil {
		return false
	}
	pass, err := readSocksString(reader)
	if err != nil {
		return false
	}
	ok := subtle.ConstantTimeCompare([]byte(user), []byte(r.cfg.Username)) == 1 &&
		subtle.ConstantTimeCompare([]byte(pass), []byte(r.cfg.Password)) == 1
	status := byte(1)
	if ok {
		status = 0
	}
	_, _ = conn.Write([]byte{1, status})
	return ok
}

func readSocksString(reader *bufio.Reader) (string, error) {
	n, err := reader.ReadByte()
	if err != nil {
		return "", err
	}
	b := make([]byte, n)
	_, err = io.ReadFull(reader, b)
	return string(b), err
}

func readSocksAddr(reader io.Reader) (string, uint16, error) {
	atyp := make([]byte, 1)
	if _, err := io.ReadFull(reader, atyp); err != nil {
		return "", 0, err
	}
	var host string
	switch atyp[0] {
	case socksAtypIPv4:
		b := make([]byte, 4)
		if _, err := io.ReadFull(reader, b); err != nil {
			return "", 0, err
		}
		host = netip.AddrFrom4([4]byte(b)).String()
	case socksAtypIPv6:
		b := make([]byte, 16)
		if _, err := io.ReadFull(reader, b); err != nil {
			return "", 0, err
		}
		host = netip.AddrFrom16([16]byte(b)).Unmap().String()
	case socksAtypDomain:
		n := make([]byte, 1)
		if _, err := io.ReadFull(reader, n); err != nil {
			return "", 0, err
		}
		b := make([]byte, n[0])
		if _, err := io.ReadFull(reader, b); err != nil {
			return "", 0, err
		}
		host = string(b)
	default:
		return "", 0, errors.New("address type")
	}
	p := make([]byte, 2)
	if _, err := io.ReadFull(reader, p); err != nil {
		return "", 0, err
	}
	return host, binary.BigEndian.Uint16(p), nil
}

func appendSocksAddr(b []byte, addr netip.AddrPort) []byte {
	ip := addr.Addr().Unmap()
	if ip.Is6() {
		b = append(b, socksAtypIPv6)
		a := ip.As16()
		b = append(b, a[:]...)
	} else {
		b = append(b, socksAtypIPv4)
		var a [4]byte
		if ip.Is4() {
			a = ip.As4()
		}
		b = append(b, a[:]...)
	}
	return binary.BigEndian.AppendUint16(b, addr.Port())
}

func writeSocksReply(conn net.Conn, code byte, bound netip.AddrPort) {
	_, _ = conn.Write(appendSocksAddr([]byte{socksVersion, code, 0}, bound))
}

// target resolves host to the addresses to connect to: a name through the
// relay's own DoH, an address as given.
func (r *bindRelay) target(ctx context.Context, host string) ([]netip.Addr, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{addr.Unmap()}, nil
	}
	return r.resolve(ctx, strings.ToLower(strings.TrimSuffix(host, ".")))
}

// dialFailed reports a target the relay could not reach, and ends the
// request as connect describes.
func (r *bindRelay) dialFailed(conn net.Conn, code byte, host string, port uint16, cause string) {
	_, _ = conn.Write([]byte{socksVersion, code, 0, socksAddrInvalid})
	if r.failure == nil {
		return
	}
	target := net.JoinHostPort(host, strconv.Itoa(int(port)))
	r.failure("[TCP] dial " + BindRelayName + " --> " + target + " error: " + target + " connect error: " + cause)
}

// connect serves a CONNECT. When it cannot reach the target it answers with
// a reply header and an address type that does not exist, then closes
// (M777-1b, M777-1c). The bundled core reads the header without looking at
// its code, then fails on the address type with "SOCKS error: 8", which no
// dial failure rule matches: the relay's own record of the cause
// (dialFailed) is the only one counted, at the route's first hop.
func (r *bindRelay) connect(ctx context.Context, conn net.Conn, reader *bufio.Reader, host string, port uint16) {
	if !r.allowed(ctx, host, port) {
		r.logf("refused target")
		r.dialFailed(conn, socksReplyNotAllow, host, port, "bind relay refused the target")
		return
	}
	addrs, err := r.target(ctx, host)
	if err != nil && !errors.Is(err, errRelayNoSuchHost) {
		r.dialFailed(conn, socksReplyFailure, host, port, "dns resolve failed")
		return
	}
	if len(addrs) == 0 {
		r.dialFailed(conn, socksReplyFailure, host, port, "no such host")
		return
	}
	var upstream net.Conn
	for _, addr := range addrs {
		if !addr.Is4() {
			continue
		}
		upstream, err = r.dial(ctx, "tcp4", netip.AddrPortFrom(addr, port).String())
		if err == nil {
			break
		}
	}
	if upstream == nil {
		cause := "dial failed"
		switch {
		case errors.Is(err, errRelayNoAddress):
			cause = "addr not found" // the interface has no IPv4 address
		case err != nil:
			cause = err.Error()
		}
		r.dialFailed(conn, socksReplyRefused, host, port, cause)
		return
	}
	defer upstream.Close()
	local, _ := netip.ParseAddrPort(upstream.LocalAddr().String())
	writeSocksReply(conn, socksReplyOK, local)
	_ = conn.SetDeadline(time.Time{})
	done := make(chan struct{}, 2)
	go func() {
		if n := reader.Buffered(); n > 0 {
			b, _ := reader.Peek(n)
			_, _ = upstream.Write(b)
			_, _ = reader.Discard(n)
		}
		_, _ = io.Copy(upstream, conn)
		closeWrite(upstream)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(conn, upstream)
		closeWrite(conn)
		done <- struct{}{}
	}()
	select {
	case <-done:
		<-done
	case <-ctx.Done():
	}
}

func closeWrite(conn net.Conn) {
	if c, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = c.CloseWrite()
	} else {
		_ = conn.Close()
	}
}

// associate serves one UDP association. Only the first datagram's sender
// is the client (review D1); the association ends with its TCP connection.
func (r *bindRelay) associate(ctx context.Context, conn net.Conn, reader *bufio.Reader) {
	client, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		writeSocksReply(conn, socksReplyFailure, netip.AddrPort{})
		return
	}
	defer client.Close()
	upstream, err := r.listenUDP(ctx)
	if err != nil {
		writeSocksReply(conn, socksReplyFailure, netip.AddrPort{})
		return
	}
	defer upstream.Close()
	bound, _ := netip.ParseAddrPort(client.LocalAddr().String())
	writeSocksReply(conn, socksReplyOK, bound)
	_ = conn.SetDeadline(time.Time{})
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		_, _ = io.Copy(io.Discard, reader)
		cancel()
	}()
	go func() {
		<-ctx.Done()
		_ = client.Close()
		_ = upstream.Close()
	}()
	var sender netip.AddrPort
	var senderMu sync.Mutex
	// Replies from the remote side go back to the client, wrapped.
	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, err := upstream.ReadFrom(buf)
			if err != nil {
				return
			}
			fromAddr, err := netip.ParseAddrPort(from.String())
			if err != nil {
				continue
			}
			senderMu.Lock()
			to := sender
			senderMu.Unlock()
			if !to.IsValid() {
				continue
			}
			packet := appendSocksAddr([]byte{0, 0, 0}, netip.AddrPortFrom(fromAddr.Addr().Unmap(), fromAddr.Port()))
			packet = append(packet, buf[:n]...)
			_, _ = client.WriteTo(packet, net.UDPAddrFromAddrPort(to))
		}
	}()
	buf := make([]byte, 65535)
	resolved := map[string]netip.Addr{}
	for {
		n, from, err := client.ReadFrom(buf)
		if err != nil {
			return
		}
		fromAddr, err := netip.ParseAddrPort(from.String())
		if err != nil || !fromAddr.Addr().IsLoopback() {
			continue
		}
		senderMu.Lock()
		if !sender.IsValid() {
			sender = fromAddr
		}
		mine := sender == fromAddr
		senderMu.Unlock()
		if !mine || n < 4 || buf[2] != 0 { // fragments are not supported
			continue
		}
		packet := bytes.NewReader(buf[3:n])
		host, port, err := readSocksAddr(packet)
		if err != nil || !r.allowed(ctx, host, port) {
			continue
		}
		addr, ok := resolved[host]
		if !ok {
			addrs, err := r.target(ctx, host)
			if err != nil || len(addrs) == 0 || !addrs[0].Is4() {
				continue
			}
			addr = addrs[0]
			resolved[host] = addr
		}
		payload := buf[n-packet.Len() : n]
		_, _ = upstream.WriteTo(payload, net.UDPAddrFromAddrPort(netip.AddrPortFrom(addr, port)))
	}
}
