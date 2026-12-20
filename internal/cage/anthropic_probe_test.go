package cage

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
)

const anthropicTestAddress = "203.0.113.5"

// anthropicLine is a line whose encrypted DNS works. behind decides what
// becomes of a connection to the address it answered, nil refusing it at the
// proxy; requests counts what a server there was asked for.
type anthropicLine struct {
	egress   *Egress
	config   *tls.Config
	tries    atomic.Int32
	requests atomic.Int32
	answer   atomic.Bool
	target   string
}

func newAnthropicLine(t *testing.T, behind func(l *anthropicLine, client net.Conn)) *anthropicLine {
	t.Helper()
	l := &anthropicLine{}
	l.answer.Store(true)
	resolver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		q := new(dns.Msg)
		if q.Unpack(body) != nil {
			t.Error("invalid DNS request")
			return
		}
		reply := new(dns.Msg).SetReply(q)
		if l.answer.Load() {
			reply.Answer = append(reply.Answer, &dns.A{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60}, A: net.ParseIP(anthropicTestAddress)})
		}
		body, _ = reply.Pack()
		w.Write(body)
	}))
	t.Cleanup(resolver.Close)
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { l.requests.Add(1) }))
	t.Cleanup(server.Close)
	l.target = server.Listener.Addr().String()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		address := r.Host
		if address != net.JoinHostPort(anthropicTestAddress, "443") {
			if u, _ := url.Parse(resolver.URL); address != u.Host {
				t.Errorf("the line was asked for %s", address)
			}
		} else if l.tries.Add(1); behind == nil {
			http.Error(w, "refused", http.StatusBadGateway)
			return
		}
		client, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
		rw.Flush()
		if address == net.JoinHostPort(anthropicTestAddress, "443") {
			behind(l, client)
			return
		}
		joinTest(client, address)
	}))
	t.Cleanup(proxy.Close)
	c := DefaultConfig()
	c.ProxyURL, c.DNSURL, c.DNS = proxy.URL, resolver.URL, NewDNSOptions(nil, nil, false)
	e, err := NewEgress(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.client.CloseIdleConnections)
	pool := resolver.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs.Clone()
	e.client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: pool}
	// The test servers' certificate is for this name.
	l.egress, l.config = e, &tls.Config{ServerName: "example.com", RootCAs: pool}
	return l
}

func joinTest(client net.Conn, address string) {
	target, err := net.Dial("tcp", address)
	if err != nil {
		client.Close()
		return
	}
	go func() { defer client.Close(); defer target.Close(); io.Copy(target, client) }()
	go func() { defer client.Close(); defer target.Close(); io.Copy(client, target) }()
}

func TestAnthropicProbeNamesTheStepThatFailed(t *testing.T) {
	reaches := func(l *anthropicLine, client net.Conn) { joinTest(client, l.target) }
	closes := func(_ *anthropicLine, client net.Conn) { client.Close() }
	for _, test := range []struct {
		name   string
		behind func(*anthropicLine, net.Conn)
		setup  func(*anthropicLine)
		want   AnthropicFailure
		tries  int32
	}{
		{"reached", reaches, nil, "", 1},
		{"node or target unreachable", closes, nil, AnthropicCut, 2},
		{"cut after the client's hello", func(_ *anthropicLine, client net.Conn) {
			client.Read(make([]byte, 64))
			client.(*net.TCPConn).SetLinger(0)
			client.Close()
		}, nil, AnthropicCut, 2},
		{"refused by the proxy", nil, nil, AnthropicNoConnect, 2},
		{"no address", reaches, func(l *anthropicLine) { l.answer.Store(false) }, AnthropicNoAddress, 0},
		{"another site answers", reaches, func(l *anthropicLine) { l.config.ServerName = "anthropic.test" }, AnthropicCertificate, 2},
		{"cut once", func(l *anthropicLine, client net.Conn) {
			if l.tries.Load() == 1 {
				client.Close()
				return
			}
			joinTest(client, l.target)
		}, nil, "", 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			l := newAnthropicLine(t, test.behind)
			if test.setup != nil {
				test.setup(l)
			}
			got, err := probeAnthropic(t.Context(), l.egress, l.config, 0)
			if got != test.want || (err == nil) != (test.want == "") {
				t.Fatalf("%q, %v", got, err)
			}
			if n := l.tries.Load(); n != test.tries {
				t.Fatalf("%d connections, want %d", n, test.tries)
			}
			if l.requests.Load() != 0 {
				t.Fatal("a request was sent")
			}
		})
	}
}

func TestAnthropicProbeEndsWithItsCaller(t *testing.T) {
	held := make(chan net.Conn, 1)
	l := newAnthropicLine(t, func(_ *anthropicLine, client net.Conn) { held <- client })
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	got, err := probeAnthropic(ctx, l.egress, l.config, 0)
	if got != AnthropicNoReply || err == nil || l.tries.Load() != 1 {
		t.Fatalf("%q, %v after %d connections", got, err, l.tries.Load())
	}
	(<-held).Close()
}
