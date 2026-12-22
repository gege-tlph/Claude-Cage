package managedproxy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

// HostTUNAdapter names the tunnel of another proxy app's TUN mode or of a VPN
// that takes this Mac's connections to the internet, when nothing gets out
// through the physical card any more, which the core is bound to, and what is
// bound to nothing still does: nodes time out then (upstream #1367). Otherwise
// it returns "": most tunnels leave connections bound to the card alone, a
// node that does not answer is not their doing, and nor is a Mac that is
// offline. The name is the one in System Settings, or that of the interface
// (utun6) for a TUN an app made by itself. Cage lite makes none: its core runs
// with TUN off, and its virtual machines have their network inside a process.
func HostTUNAdapter() string {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	listing, _ := runDarwinScutilServices(ctx) // the interface's name does without
	adapter := darwinTUNAdapter(darwinRoutes(), darwinServices(string(listing)))
	if adapter == "" {
		return ""
	}
	// Both have the same time: on a slow network the card may only be late.
	ctx, cancel = context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	online := make(chan bool, 1)
	go func() { online <- handshakes(ctx, darwinServers(), nil) }()
	if darwinCardAnswers(ctx) || !<-online {
		return ""
	}
	return adapter
}

// darwinServer is a server on the internet and the name in its certificate.
type darwinServer struct{ address, name string }

// darwinServers are asked whether the internet answers: apple.com, which Macs
// reach from nearly everywhere, by an address it has had for years, and the
// DNS servers that nodes are looked up with. A network can be without those
// (measured 2026-12-22).
func darwinServers() []darwinServer {
	servers := []darwinServer{{"17.253.144.10:443", "apple.com"}}
	for _, raw := range BootstrapDNSURLs() {
		if u, err := url.Parse(raw); err == nil {
			servers = append(servers, darwinServer{net.JoinHostPort(u.Hostname(), "443"), u.Hostname()})
		}
	}
	return servers
}

// darwinCardAnswers: the internet answers through the physical card.
func darwinCardAnswers(ctx context.Context) bool {
	name, err := PhysicalInterface(ctx)
	if err != nil {
		return false
	}
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return false
	}
	return answersThrough(ctx, iface, darwinServers())
}

// answersThrough connects to the servers bound to iface, as the core binds its
// own connections. A refusal is an answer too.
func answersThrough(ctx context.Context, iface *net.Interface, servers []darwinServer) bool {
	dialer := net.Dialer{Control: func(_, _ string, c syscall.RawConn) error {
		var bound error
		err := c.Control(func(fd uintptr) {
			bound = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, iface.Index)
		})
		return errors.Join(err, bound)
	}}
	return anyAnswers(servers, func(server darwinServer) error {
		conn, err := dialer.DialContext(ctx, "tcp4", server.address)
		if err == nil {
			conn.Close()
		}
		if errors.Is(err, unix.ECONNREFUSED) {
			return nil
		}
		return err
	})
}

// handshakes connects to the servers bound to nothing, so that a tunnel takes
// it. A TUN accepts every connection itself, before it knows whether the
// server can be reached: only the server's certificate tells.
func handshakes(ctx context.Context, servers []darwinServer, roots *x509.CertPool) bool {
	return anyAnswers(servers, func(server darwinServer) error {
		dialer := tls.Dialer{Config: &tls.Config{ServerName: server.name, RootCAs: roots}}
		conn, err := dialer.DialContext(ctx, "tcp4", server.address)
		if err == nil {
			conn.Close()
		}
		return err
	})
}

// anyAnswers asks all servers at once and returns with the first answer.
func anyAnswers(servers []darwinServer, ask func(darwinServer) error) bool {
	answers := make(chan error, len(servers))
	for _, server := range servers {
		go func() { answers <- ask(server) }()
	}
	for range servers {
		if <-answers == nil {
			return true
		}
	}
	return false
}

// runDarwinScutilServices lists the network services with their names, kinds
// and interfaces, as documented in Apple's SCSchemaDefinitions.h.
func runDarwinScutilServices(ctx context.Context) ([]byte, error) {
	command := exec.CommandContext(ctx, "/usr/sbin/scutil")
	command.Stdin = strings.NewReader("show (State|Setup):/Network/Service/[^/]+(/IPv4|/Interface)? pattern\n")
	return command.Output()
}

// darwinRoutes reads the IPv4 routing table, without the routes to a single
// host: there is one for every open connection, and they carry one address.
func darwinRoutes() []darwinRoute {
	table, err := route.FetchRIB(unix.AF_INET, route.RIBTypeRoute, 0)
	if err != nil {
		return nil
	}
	messages, err := route.ParseRIB(route.RIBTypeRoute, table)
	if err != nil {
		return nil
	}
	interfaces, err := listNetInterfaces()
	if err != nil {
		return nil
	}
	names := map[int]string{}
	for _, iface := range interfaces {
		names[iface.Index] = iface.Name
	}
	var routes []darwinRoute
	for _, message := range messages {
		entry, ok := message.(*route.RouteMessage)
		if !ok || entry.Flags&unix.RTF_UP == 0 || entry.Flags&unix.RTF_HOST != 0 {
			continue
		}
		destination, ok := entry.Addrs[unix.RTAX_DST].(*route.Inet4Addr)
		if !ok {
			continue
		}
		mask, ok := entry.Addrs[unix.RTAX_NETMASK].(*route.Inet4Addr)
		if !ok {
			continue
		}
		length, bits := net.IPMask(mask.IP[:]).Size()
		if bits == 0 { // not a prefix
			continue
		}
		routes = append(routes, darwinRoute{
			prefix: netip.PrefixFrom(netip.AddrFrom4(destination.IP), length),
			iface:  names[entry.Index],
			scoped: entry.Flags&unix.RTF_IFSCOPE != 0,
		})
	}
	return routes
}
