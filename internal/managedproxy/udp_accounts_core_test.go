package managedproxy

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/shadowudp"
	"github.com/Lee-xeo/Claude-Cage/internal/udpentrytest"
)

// Datagrams of an account route leave from its own exit or not at all: the
// environment's exit carries UDP here and would be seen sending them.
func TestCoreSendsAccountUDPFromItsOwnExit(t *testing.T) {
	if os.Getenv("CAGE_PROXY_INTEGRATION") != "1" {
		t.Skip("requires a test binary beside the bundled Mihomo")
	}
	core, err := CorePath()
	if err != nil {
		t.Fatal(err)
	}
	// Each exit answers with its name, so a reply tells who sent.
	exit := func(name string) *udpentrytest.Entry {
		return udpentrytest.Start(t, 0, name, func(d udpentrytest.Datagram) []udpentrytest.Reply {
			return []udpentrytest.Reply{{From: d.To, Payload: append([]byte(name+":"), d.Payload...)}}
		})
	}
	main, one, two := exit("main"), exit("one"), exit("two")
	oneAddress := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(one.Port))
	front := udpentrytest.Start(t, 0, "front", func(d udpentrytest.Datagram) []udpentrytest.Reply {
		conn, err := net.Dial("udp4", d.To.String())
		if err != nil {
			return nil
		}
		defer conn.Close()
		_, _ = conn.Write(d.Payload)
		_ = conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		buf := make([]byte, 65535)
		n, err := conn.Read(buf)
		if err != nil {
			return nil
		}
		return []udpentrytest.Reply{{From: d.To, Payload: buf[:n]}}
	})
	ss := func(name string, port int) string {
		user := base64.RawURLEncoding.EncodeToString([]byte("aes-128-gcm:" + name))
		return fmt.Sprintf("ss://%s@%s:%d#%s", user, protocolHost, port, name)
	}
	profile := t.TempDir()
	s, err := Load(profile)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for i, node := range []struct{ name, config string }{
		{"main", ss("main", main.Port)}, {"one", ss("one", one.Port)}, {"two", ss("two", two.Port)}, {"front", ss("front", front.Port)},
		{"tcp", fmt.Sprintf("proxies:\n  - {name: tcp, server: %s, port: %d, type: http}\n", protocolHost, one.Port)},
	} {
		if err := s.Import(fmt.Sprint(i), "", []byte(node.config), fmt.Sprint(i), 0, ""); err != nil {
			t.Fatal(err)
		}
		ids[node.name] = s.Sources[i].Nodes[0].ID
	}
	port, release, err := reserveMixedPort()
	if err != nil {
		t.Fatal(err)
	}
	release()
	s.Chain, s.Selected, s.Port = []string{ids["main"]}, ids["main"], port
	s.AccountVias = []AccountVia{{Exit: ids["one"], Via: ids["front"]}}
	prepareCoreSocket(t, profile)
	raw := s.addUDPEntry(profile, localProtocolRuntime(t, s, profile))
	log := startProtocolCore(t, core, Dir(profile), raw)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	waitForProtocol(t, "the core", func() bool { return API(ctx, profile, "GET", "/proxies/"+Group, nil, nil) == nil })

	destination := netip.MustParseAddrPort("203.0.113.9:3478")
	ask := func(entry AccountUDPEntry, payload string) (string, netip.AddrPort) {
		conn, err := net.Dial("udp4", entry.Address().String())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		session := shadowudp.NewSession(entry.Server, entry.Key)
		buf := make([]byte, 65535)
		for range 4 {
			_, _ = conn.Write(session.Seal(destination, []byte(payload)))
			_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
			n, err := conn.Read(buf)
			if err != nil {
				continue
			}
			from, reply, ok := session.Open(buf[:n])
			if !ok {
				t.Fatal("a reply that does not open")
			}
			return string(reply), from
		}
		return "", netip.AddrPort{}
	}
	entries := map[string]AccountUDPEntry{}
	for name, route := range map[string]string{"one": ids["one"], "two": ids["two"], "main": ids["main"], "tcp": ids["tcp"], "one behind front": AccountRouteID(ids["one"], ids["front"])} {
		if entries[name], err = s.AccountUDPEntry(profile, route); err != nil {
			t.Fatal(name, err)
		}
	}
	for _, name := range []string{"one", "two", "main", "one", "one behind front"} {
		want := name
		if name == "one behind front" {
			want = "one"
		}
		if got, from := ask(entries[name], "from "+name); got != want+":from "+name || from != destination {
			t.Errorf("%s: reply %q from %v\n%s", name, got, from, protocolLogTail(log))
		}
	}
	for _, d := range front.Take() {
		if d.To != oneAddress {
			t.Errorf("the 前置 was asked to send to %v", d.To)
		}
	}
	for _, e := range []*udpentrytest.Entry{main, one, two} {
		for _, d := range e.Take() {
			if d.To != destination {
				t.Errorf("%s was asked to send to %v", e.Password, d.To)
			}
		}
	}
	// The mixed port's UDP side takes datagrams of any program here.
	if conn, err := net.Dial("udp4", fmt.Sprintf("127.0.0.1:%d", s.Port)); err == nil {
		packet := append(shadowudp.AppendAddress([]byte{0, 0, 0}, destination), "stranger"...)
		_, _ = conn.Write(packet)
		_ = conn.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
		if n, err := conn.Read(make([]byte, 2048)); err == nil {
			t.Errorf("the mixed port answered a datagram: %d bytes", n)
		}
		conn.Close()
	}
	for _, e := range []*udpentrytest.Entry{main, one, two, front} {
		if seen := e.Take(); len(seen) != 0 {
			t.Errorf("the mixed port sent a datagram through %s", e.Password)
		}
	}
	unknown := entries["one"]
	unknown.Key[0]++
	for name, entry := range map[string]AccountUDPEntry{"an exit without UDP": entries["tcp"], "an unknown user": unknown} {
		if got, _ := ask(entry, "refused"); got != "" {
			t.Errorf("%s: %q", name, got)
		}
		for _, e := range []*udpentrytest.Entry{main, one, two, front} {
			if seen := e.Take(); len(seen) != 0 {
				t.Errorf("%s: %s sent %d datagrams", name, e.Password, len(seen))
			}
		}
	}
}
