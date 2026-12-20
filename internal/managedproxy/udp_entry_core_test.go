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

	"github.com/Lee-xeo/Claude-Cage/internal/udpentrytest"
)

// Datagrams of the UDP entry leave from the exit node or not at all. The
// 前置 here carries UDP well, so a core that fell back to it, with an exit
// that cannot send UDP, would be seen asking it for the destination.
func TestCoreSendsUDPFromTheExitOnly(t *testing.T) {
	if os.Getenv("CAGE_PROXY_INTEGRATION") != "1" {
		t.Skip("requires a test binary beside the bundled Mihomo")
	}
	core, err := CorePath()
	if err != nil {
		t.Fatal(err)
	}
	destination := netip.MustParseAddrPort("203.0.113.9:3478")
	ss := func(name string, port int) string {
		user := base64.RawURLEncoding.EncodeToString([]byte("aes-128-gcm:" + name))
		return fmt.Sprintf("ss://%s@%s:%d#%s", user, protocolHost, port, name)
	}
	yamlNode := func(fields string) func(int) string {
		return func(port int) string {
			return fmt.Sprintf("proxies:\n  - {name: exit, server: %s, port: %d, %s}\n", protocolHost, port, fields)
		}
	}
	for _, c := range []struct {
		name    string
		exit    func(port int) string
		answers bool // the exit server answers
		works   bool
	}{
		{"exit carries UDP", func(port int) string { return ss("exit", port) }, true, true},
		{"exit drops UDP", func(port int) string { return ss("exit", port) }, false, false},
		{"exit without UDP", yamlNode("type: http"), false, false},
		{"exit imported with UDP off", yamlNode("type: socks5, udp: false"), false, false},
		{"exit unreachable", yamlNode("type: trojan, password: p, sni: " + protocolHost + ", skip-cert-verify: true"), false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var answer func(udpentrytest.Datagram) []udpentrytest.Reply
			if c.answers {
				answer = udpentrytest.Echo
			}
			exit := udpentrytest.Start(t, 0, "exit", answer)
			exitAddress := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(exit.Port))
			relay := udpentrytest.Start(t, 0, "relay", func(d udpentrytest.Datagram) []udpentrytest.Reply {
				if d.To != exitAddress {
					return nil
				}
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
			profile := t.TempDir()
			s, err := Load(profile)
			if err != nil {
				t.Fatal(err)
			}
			for i, node := range []string{ss("relay", relay.Port), c.exit(exit.Port)} {
				if err := s.Import(fmt.Sprint(i), "", []byte(node), fmt.Sprint(i), 0, ""); err != nil {
					t.Fatal(err)
				}
			}
			s.Chain = []string{s.Sources[0].Nodes[0].ID, s.Sources[1].Nodes[0].ID}
			s.Selected, s.Port = s.Chain[1], 0
			prepareCoreSocket(t, profile)
			raw := s.addUDPEntry(profile, localProtocolRuntime(t, s, profile))
			entry, err := LoadUDPEntry(profile)
			if err != nil {
				t.Fatal(err)
			}
			log := startProtocolCore(t, core, Dir(profile), raw)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			waitForProtocol(t, "the core", func() bool { return API(ctx, profile, "GET", "/proxies/"+Group, nil, nil) == nil })
			client := udpentrytest.Dial(t, entry.Port, entry.Password)
			var reply udpentrytest.Reply
			ok := false
			for attempt := 0; attempt < 4 && !ok; attempt++ {
				client.Send(destination, []byte("from the guest"))
				reply, ok = client.Receive(700 * time.Millisecond)
			}
			if ok != c.works || ok && (reply.From != destination || string(reply.Payload) != "from the guest") {
				t.Errorf("reply %v %+v\n%s", ok, reply, protocolLogTail(log))
			}
			for _, d := range relay.Take() {
				if d.To != exitAddress {
					t.Errorf("the 前置 was asked to send to %v", d.To)
				}
			}
			seen := exit.Take()
			if c.works && len(seen) == 0 {
				t.Error("the exit saw nothing")
			}
			for _, d := range seen {
				if d.To != destination {
					t.Errorf("the exit was asked to send to %v", d.To)
				}
			}
			// A program on this machine without the entry's password.
			stranger := udpentrytest.Dial(t, entry.Port, s.Auth)
			stranger.Send(destination, []byte("stranger"))
			if _, ok := stranger.Receive(300 * time.Millisecond); ok || len(exit.Take()) != 0 {
				t.Error("the entry served a program without its password")
			}
		})
	}
}
