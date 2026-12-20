package containerenv

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
)

// echoProxy is a SOCKS5 proxy that accepts every connection before it reached
// anything, as the proxy core does. Port 80 of there is server.
func echoProxy(t *testing.T, there, server string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				buf := make([]byte, 262)
				if _, err := io.ReadFull(c, buf[:2]); err != nil {
					return
				}
				_, _ = io.ReadFull(c, buf[:buf[1]])
				_, _ = c.Write([]byte{5, 0})
				if _, err := io.ReadFull(c, buf[:10]); err != nil || buf[3] != 1 {
					return
				}
				dst := netip.AddrPortFrom(netip.AddrFrom4([4]byte(buf[4:8])), binary.BigEndian.Uint16(buf[8:10]))
				_, _ = c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
				if dst.String() != there+":80" {
					return
				}
				up, err := net.Dial("tcp", server)
				if err != nil {
					return
				}
				defer up.Close()
				go func() { _, _ = io.Copy(up, c) }()
				_, _ = io.Copy(c, up)
			}()
		}
	}()
	return "socks5://" + listener.Addr().String()
}

// A ping from the guest is answered for an address that answers through the
// proxy, and for no other.
func TestGuestPingsFollowTheRoute(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	cfg := cage.DefaultConfig()
	cfg.ProxyURL = echoProxy(t, "8.8.8.8", server.Listener.Addr().String())
	network, err := newNetwork(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	host, card := net.Pipe()
	defer card.Close()
	go func() { _ = network.Run(ctx, host) }()
	guest := &udpGuest{conn: card, echoes: make(chan *layers.ICMPv4, 64), refused: make(chan uint16, 64), in: make(chan gopacket.Packet, 64)}
	guest.guestMAC, _ = net.ParseMAC(GuestMAC)
	guest.gatewayMAC, _ = net.ParseMAC(GatewayMAC)
	go guest.read()

	ping := func(dst string, sequence uint16, size int, wait time.Duration) bool {
		t.Helper()
		ip := &layers.IPv4{Version: 4, IHL: 5, TTL: 64, Id: sequence, Protocol: layers.IPProtocolICMPv4, SrcIP: net.ParseIP(GuestIP), DstIP: net.ParseIP(dst)}
		echo := &layers.ICMPv4{TypeCode: layers.CreateICMPv4TypeCode(layers.ICMPv4TypeEchoRequest, 0), Id: 7, Seq: sequence}
		payload := bytes.Repeat([]byte{byte(sequence)}, size)
		message := gopacket.NewSerializeBuffer()
		if err := gopacket.SerializeLayers(message, gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}, echo, gopacket.Payload(payload)); err != nil {
			t.Fatal(err)
		}
		// In fragments where it does not fit, as the guest's kernel sends it.
		for rest, at := message.Bytes(), 0; ; {
			part := rest[:min(len(rest), 1480)]
			rest = rest[len(part):]
			ip.FragOffset, ip.Flags = uint16(at/8), 0
			if len(rest) > 0 {
				ip.Flags = layers.IPv4MoreFragments
			}
			guest.frame(&layers.Ethernet{SrcMAC: guest.guestMAC, DstMAC: guest.gatewayMAC, EthernetType: layers.EthernetTypeIPv4}, ip, gopacket.Payload(part))
			at += len(part)
			if len(rest) == 0 {
				break
			}
		}
		select {
		case reply := <-guest.echoes:
			if reply.Seq != sequence || reply.Id != 7 || !bytes.Equal(reply.Payload, payload) {
				t.Fatalf("%s: answer %d with %d bytes", dst, reply.Seq, len(reply.Payload))
			}
			return true
		case <-time.After(wait):
			return false
		}
	}
	if !ping(GatewayIP, 1, 56, 3*time.Second) {
		t.Fatal("the gateway does not answer for itself")
	}
	if ping("8.8.8.8", 2, 56, 300*time.Millisecond) {
		t.Fatal("answered while the network is closed")
	}
	if err := network.Gate.BeginCheck(); err != nil {
		t.Fatal(err)
	}
	if ping("8.8.8.8", 3, 56, 300*time.Millisecond) {
		t.Fatal("answered while checking")
	}
	state := network.Gate.Status()
	report := cage.SafetyReport{Policy: cage.SafetyPolicyVersion, ID: "echo", RunID: state.RunID, CheckID: state.CheckID, Configuration: state.Configuration, CreatedAt: time.Now()}
	for _, id := range []string{"egress_policy", "proxy_transport", "dns_transport", "guest_settings", "browser_settings", "filesystem_boundary", "management_boundary", "fail_closed", "udp_policy", "ipv6_policy", "exit_consistency"} {
		report.Checks = append(report.Checks, cage.SafetyCheck{ID: id, Title: id, Critical: true, State: cage.CheckPassed, Evidence: "fixture", CheckedAt: report.CreatedAt})
	}
	if err := network.Gate.Grant(report); err != nil {
		t.Fatal(err)
	}
	if !ping("8.8.8.8", 4, 56, 3*time.Second) || !ping("8.8.8.8", 5, 4000, 3*time.Second) {
		t.Fatal("no answer for an address that answers")
	}
	denied := network.Gate.Status().Counters
	for sequence, dst := range []string{"1.1.1.1", "203.0.113.9", "10.0.0.1", "192.168.1.1", "224.0.0.1"} {
		if ping(dst, uint16(10+sequence), 56, 500*time.Millisecond) {
			t.Errorf("%s was answered for", dst)
		}
	}
	if got := network.Gate.Status().Counters; got != denied {
		t.Errorf("pings counted as refused connections: %+v", got)
	}
	network.Gate.Close("stopped")
	if ping("8.8.8.8", 20, 56, 300*time.Millisecond) {
		t.Fatal("answered after the network closed")
	}
}
