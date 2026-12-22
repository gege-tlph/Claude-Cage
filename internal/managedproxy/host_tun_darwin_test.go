package managedproxy

import (
	"context"
	"crypto/x509"
	"net"
	"net/http/httptest"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// The routing table of the Mac this runs on. Every Mac has this route.
func TestDarwinRoutesReadsTheTable(t *testing.T) {
	routes := darwinRoutes()
	if loopback := (darwinRoute{prefix: netip.MustParsePrefix("127.0.0.0/8"), iface: "lo0"}); !slices.Contains(routes, loopback) {
		t.Fatalf("no %v in %v", loopback, routes)
	}
	t.Logf("HostTUNAdapter: %q", HostTUNAdapter())
}

// scutil still lists the services as darwinServices reads them: the card a Mac
// is online through has a name there.
func TestDarwinServicesReadsThisMac(t *testing.T) {
	listing, err := runDarwinScutilServices(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	services := darwinServices(string(listing))
	for _, route := range darwinRoutes() {
		if route.prefix.Bits() == 0 && strings.HasPrefix(route.iface, "en") && services[route.iface].name == "" {
			t.Errorf("no name for %s in %v:\n%s", route.iface, services, listing)
		}
	}
}

// Bound to the loopback interface, so that no network is needed: a listener
// and a closed port both answer, an address elsewhere does not.
func TestAnswersThroughAnInterface(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	loopback, err := net.InterfaceByName("lo0")
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	open, elsewhere := darwinServer{address: listener.Addr().String()}, darwinServer{address: "192.0.2.1:443"}
	if !answersThrough(ctx, loopback, []darwinServer{elsewhere, open}) {
		t.Error("a server that answers was not heard beside one that does not")
	}
	listener.Close()
	if !answersThrough(ctx, loopback, []darwinServer{open}) {
		t.Error("a refusal is an answer")
	}
	if answersThrough(ctx, loopback, []darwinServer{elsewhere}) || answersThrough(ctx, loopback, nil) {
		t.Error("nobody answered")
	}
}

// A Mac that is offline with a TUN on: the TUN accepts the connection, and
// then nothing comes. That is no sign of the internet.
func TestHandshakesTellAServerFromATUN(t *testing.T) {
	server := httptest.NewTLSServer(nil)
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	silent, err := net.Listen("tcp4", "127.0.0.1:0") // the system accepts for it
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	real, tun := darwinServer{server.Listener.Addr().String(), "example.com"}, darwinServer{silent.Addr().String(), "example.com"}
	if !handshakes(t.Context(), []darwinServer{tun, real}, roots) {
		t.Error("a server that answers was not heard beside a TUN that does not")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if handshakes(ctx, []darwinServer{tun}, roots) {
		t.Error("an accepted connection counts as the internet")
	}
	// A hotel's login page answers for everyone, with a certificate of its own.
	if handshakes(t.Context(), []darwinServer{{real.address, "apple.com"}}, roots) {
		t.Error("somebody else's certificate counts as the server")
	}
}

// With no tunnel there is nothing to name. The card of this Mac is asked for
// real only when a test run says so: it takes a network.
func TestHostTUNAdapterOnThisMac(t *testing.T) {
	if os.Getenv("CAGE_TEST_HOST_NETWORK") == "" {
		t.Skip("set CAGE_TEST_HOST_NETWORK=1 to ask this Mac's network")
	}
	started := time.Now()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	adapter, answers, online := HostTUNAdapter(), darwinCardAnswers(ctx), handshakes(ctx, darwinServers(), nil)
	t.Logf("tunnel in the way: %q; the card gets answers: %v; online: %v; %s", adapter, answers, online, time.Since(started).Round(time.Millisecond))
	if answers && adapter != "" {
		t.Error("a tunnel was named although the card works")
	}
}
