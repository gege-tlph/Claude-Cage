package cage

import (
	"bufio"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
)

// holdTunnel grants a tunnel and never answers in it. closed reports the end
// of the tunnel: only that shows that the caller let go of it.
func holdTunnel(w http.ResponseWriter, closed chan struct{}) {
	conn, buffered, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\n")
	if _, err = io.Copy(io.Discard, buffered); err == nil {
		close(closed)
	}
}

func TestExitProbeSuccessClosesTheTunnelStillInItsHandshake(t *testing.T) {
	closed := make(chan struct{})
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "primary.example:443" {
			holdTunnel(w, closed)
			return
		}
		conn, buffered, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\n")
		if _, err := http.ReadRequest(bufio.NewReader(buffered)); err == nil {
			_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 7\r\n\r\n8.8.8.8")
		}
	}))
	defer p.Close()
	cfg := DefaultConfig()
	cfg.ProxyURL = p.URL
	e, err := NewEgress(cfg)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{DialContext: e.DialContext, DisableKeepAlives: true}, Timeout: exitProbeRequestTimeout}
	services := []exitProbeService{{endpoint: "https://primary.example/"}, {endpoint: "http://backup.example/"}}
	ip, err := probeExitIPServices(t.Context(), client, services, 100*time.Millisecond, "")
	client.CloseIdleConnections()
	if err != nil || ip != "8.8.8.8" {
		t.Fatalf("backup service: %q, %v", ip, err)
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("the first tunnel stayed open after another service had answered")
	}
}

// The dial of a tunnel goes on without the query that began it, so a resolver
// that never answers its TLS handshake must not keep the tunnel for good.
func TestDNSClosesATunnelWhoseTLSIsNeverAnswered(t *testing.T) {
	resolver := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		q := new(dns.Msg)
		if q.Unpack(data) != nil {
			t.Error("invalid DNS request")
			return
		}
		reply, _ := new(dns.Msg).SetReply(q).Pack()
		_, _ = w.Write(reply)
	}))
	resolver.EnableHTTP2 = true
	resolver.StartTLS()
	defer resolver.Close()
	healthy, _ := testProxy(t)
	var tunnels atomic.Int32
	closed := make(chan struct{})
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tunnels.Add(1) == 1 {
			holdTunnel(w, closed)
			return
		}
		healthy.Config.Handler.ServeHTTP(w, r)
	}))
	defer p.Close()
	cfg := DefaultConfig()
	cfg.ProxyURL, cfg.DNSURL = p.URL, resolver.URL
	cfg.DNS = DNSOptions{} // the resolver alone, without the public fallback
	e, err := NewEgress(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { e.dnsClient().CloseIdleConnections() }()
	e.client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: resolver.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs}
	if _, err := e.ExchangeDNS(t.Context(), new(dns.Msg).SetQuestion("lookup.example.", dns.TypeA)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
	case <-time.After(dnsAttemptTimeout + time.Second):
		t.Fatal("the tunnel without a TLS answer outlived the query's time limit")
	}
}
