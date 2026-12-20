package cage

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// echoNetwork stands in for a proxy: it accepts every connection at once and
// then reaches the address, or does not.
type echoNetwork struct {
	mu    sync.Mutex
	dials map[string]int
	hosts map[string]string // address to local server; "" never answers, none is closed
	delay time.Duration     // of everything the proxy carries, one way
}

func (n *echoNetwork) dial(_ context.Context, _, addr string) (net.Conn, error) {
	n.mu.Lock()
	n.dials[addr]++
	to, known := n.hosts[addr]
	n.mu.Unlock()
	near, far := net.Pipe()
	go func() {
		defer far.Close()
		if !known || to == "" {
			if known {
				_, _ = io.Copy(io.Discard, far)
			}
			return
		}
		time.Sleep(2 * n.delay) // the exit connects before it carries data
		server, err := net.Dial("tcp", to)
		if err != nil {
			return
		}
		defer server.Close()
		carry := func(dst io.Writer, src io.Reader) {
			buf := make([]byte, 1<<16)
			for {
				size, err := src.Read(buf)
				time.Sleep(n.delay)
				if size > 0 {
					if _, err := dst.Write(buf[:size]); err != nil {
						return
					}
				}
				if err != nil {
					return
				}
			}
		}
		go carry(server, far)
		carry(far, server)
	}()
	return near, nil
}

func (n *echoNetwork) dialed(addr string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.dials[addr]
}

func echoFixture(t *testing.T) (*echoNetwork, *echoProber, *atomic.Int32) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	quiet := func(minimum uint16) *httptest.Server {
		s := httptest.NewUnstartedServer(handler)
		s.TLS = &tls.Config{MinVersion: minimum}
		s.Config.ErrorLog = log.New(io.Discard, "", 0)
		s.StartTLS()
		t.Cleanup(s.Close)
		return s
	}
	secure, newest := quiet(tls.VersionTLS12), quiet(tls.VersionTLS13)
	plain := httptest.NewServer(handler)
	t.Cleanup(plain.Close)
	n := &echoNetwork{dials: map[string]int{}, delay: 20 * time.Millisecond, hosts: map[string]string{
		"1.1.1.1:443": secure.Listener.Addr().String(), "1.1.1.1:80": plain.Listener.Addr().String(),
		"1.0.0.1:443": newest.Listener.Addr().String(), "1.0.0.2:443": newest.Listener.Addr().String(), "1.0.0.2:80": plain.Listener.Addr().String(),
		"8.8.8.8:80":  plain.Listener.Addr().String(),
		"9.9.9.9:443": "", "9.9.9.9:80": plain.Listener.Addr().String(),
		"203.0.113.1:443": "", "203.0.113.1:80": "",
	}}
	authorization := &atomic.Int32{}
	authorization.Store(1)
	return n, &echoProber{dial: n.dial, authorized: func() any {
		if a := authorization.Load(); a != 0 {
			return a
		}
		return nil
	}}, authorization
}

// after is how long an echo request waits for its answer, 0 without one.
func (p *echoProber) after(dst string, wait time.Duration) time.Duration {
	answered := make(chan struct{})
	began := time.Now()
	p.request(netip.MustParseAddr(dst), func() { close(answered) })
	select {
	case <-answered:
		return time.Since(began)
	case <-time.After(wait):
		return 0
	}
}

func TestEchoOnlyForAddressesThatAnswer(t *testing.T) {
	n, p, _ := echoFixture(t)
	for _, dst := range []string{"1.1.1.1", "1.0.0.1", "8.8.8.8", "9.9.9.9"} {
		if p.after(dst, 3*time.Second) == 0 {
			t.Errorf("%s answers TCP but not the echo request", dst)
		}
	}
	if n.dialed("1.1.1.1:80") != 0 {
		t.Error("another port was tried beside one that answers")
	}
	// The proxy accepted these connections, which says nothing about them.
	for _, dst := range []string{"203.0.113.1", "203.0.113.2"} {
		if took := p.after(dst, echoProbeTimeout+500*time.Millisecond); took != 0 {
			t.Errorf("%s answered after %v", dst, took)
		}
	}
}

func TestEchoTakesOneRoundTrip(t *testing.T) {
	n, p, _ := echoFixture(t)
	trip := 2 * n.delay
	// 1.0.0.2 ends the handshake after one exchange.
	for _, dst := range []string{"1.1.1.1", "8.8.8.8", "1.0.0.2"} {
		p.after(dst, 3*time.Second)
		// A measured address answers after the round trip, not after the
		// connection that measured it.
		if took := p.after(dst, time.Second); took < trip || took > 2*trip {
			t.Errorf("%s: %v for a round trip of %v", dst, took, trip)
		}
	}
	if count := n.dialed("1.1.1.1:443"); count != 1 {
		t.Errorf("%d connections for two requests in a row", count)
	}
	// The port that answered is the first one next time.
	p.mu.Lock()
	p.hosts[netip.MustParseAddr("8.8.8.8")].measured = time.Now().Add(-echoRemeasure)
	p.mu.Unlock()
	before := n.dialed("8.8.8.8:443")
	if p.after("8.8.8.8", time.Second) == 0 {
		t.Fatal("no answer while measuring again")
	}
	waitFor(t, "another measurement", func() bool { return n.dialed("8.8.8.8:80") == 2 })
	if n.dialed("8.8.8.8:443") != before {
		t.Error("began with the port that does not answer")
	}
}

func TestEchoFollowsItsAuthorization(t *testing.T) {
	n, p, authorization := echoFixture(t)
	if p.after("1.1.1.1", 3*time.Second) == 0 {
		t.Fatal("no answer")
	}
	authorization.Store(0)
	if p.after("1.1.1.1", 200*time.Millisecond) != 0 || n.dialed("1.1.1.1:443") != 1 {
		t.Fatal("a closed network answered or measured")
	}
	// What was measured over another route does not count on this one.
	n.mu.Lock()
	n.hosts["1.1.1.1:443"], n.hosts["1.1.1.1:80"] = "", ""
	n.mu.Unlock()
	authorization.Store(2)
	if p.after("1.1.1.1", 200*time.Millisecond) != 0 {
		t.Fatal("answered for the route before")
	}
	// One that ends during the measurement takes the answer with it.
	time.AfterFunc(20*time.Millisecond, func() { authorization.Store(3) })
	if p.after("8.8.8.8", time.Second) != 0 {
		t.Fatal("answered after the route changed")
	}
}

func TestEchoIsBounded(t *testing.T) {
	var open, most atomic.Int32
	p := &echoProber{authorized: func() any { return 1 }, dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		for now := open.Add(1); now > most.Load(); now = open.Load() {
			most.Store(now)
		}
		defer open.Add(-1)
		<-ctx.Done()
		return nil, errors.New("closed")
	}}
	addr := netip.MustParseAddr("11.0.0.0")
	for range 2000 {
		addr = addr.Next()
		for range 3 {
			p.request(addr, func() {})
		}
	}
	p.mu.Lock()
	hosts, probes := len(p.hosts), p.probes
	p.mu.Unlock()
	if hosts > maxEchoHosts || probes > maxEchoProbes {
		t.Fatalf("%d addresses, %d measurements", hosts, probes)
	}
	waitFor(t, "the measurements to end", func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.probes == 0
	})
	if most.Load() > maxEchoProbes*int32(len(echoPorts)) {
		t.Fatalf("%d connections at once", most.Load())
	}
}

func TestAccountEchoUsesTheAccountRoute(t *testing.T) {
	f := accountUDP(t)
	n, _, _ := echoFixture(t)
	var main atomic.Int32
	f.gate.echo.dial = func(context.Context, string, string) (net.Conn, error) {
		main.Add(1)
		return nil, ErrGateClosed
	}
	f.node.setUpEcho()
	f.node.echo.dial = n.dial
	f.off.Store(true) // pings do not depend on UDP
	s := f.stream()
	_, _ = s.c.Write(udpFrame(udpFrameEcho, 77, netip.MustParseAddrPort("203.0.113.1:1"), []byte("no")))
	_, _ = s.c.Write(udpFrame(udpFrameEcho, 78, netip.MustParseAddrPort("1.1.1.1:2"), []byte("ping")))
	_ = s.c.SetReadDeadline(time.Now().Add(3 * time.Second))
	kind, identifier, remote, payload, err := readUDPFrame(s.r, make([]byte, 1<<16))
	if err != nil || kind != udpFrameEcho || identifier != 78 || remote.String() != "1.1.1.1:2" || string(payload) != "ping" {
		t.Fatalf("%d %d %v %q %v", kind, identifier, remote, payload, err)
	}
	if main.Load() != 0 || n.dialed("1.1.1.1:443") != 1 {
		t.Fatal("the environment's route measured for the account")
	}
}
