package containerenv

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"net/netip"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/udpentrytest"
	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
)

// udpGuest is a guest network card: it answers ARP and sends datagrams.
type udpGuest struct {
	conn                 net.Conn
	guestMAC, gatewayMAC net.HardwareAddr
	write                sync.Mutex
	in                   chan gopacket.Packet
	refused              chan uint16 // the port an unreachable answer is for
	echoes               chan *layers.ICMPv4
}

func (g *udpGuest) frame(parts ...gopacket.SerializableLayer) {
	b := gopacket.NewSerializeBuffer()
	if err := gopacket.SerializeLayers(b, gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}, parts...); err != nil {
		panic(err)
	}
	g.write.Lock()
	defer g.write.Unlock()
	_ = writeFrame(g.conn, b.Bytes())
}

func (g *udpGuest) send(source uint16, destination string, payload []byte) {
	to := netip.MustParseAddrPort(destination)
	ip := &layers.IPv4{Version: 4, IHL: 5, TTL: 64, Protocol: layers.IPProtocolUDP, SrcIP: net.ParseIP(GuestIP), DstIP: to.Addr().AsSlice()}
	udp := &layers.UDP{SrcPort: layers.UDPPort(source), DstPort: layers.UDPPort(to.Port())}
	_ = udp.SetNetworkLayerForChecksum(ip)
	g.frame(&layers.Ethernet{SrcMAC: g.guestMAC, DstMAC: g.gatewayMAC, EthernetType: layers.EthernetTypeIPv4}, ip, udp, gopacket.Payload(payload))
}

func (g *udpGuest) read() {
	var fragments []byte // of one ICMP message, which come in order
	for {
		frame, err := readFrame(g.conn, make([]byte, maxFrameSize))
		if err != nil {
			return
		}
		p := gopacket.NewPacket(bytes.Clone(frame), layers.LayerTypeEthernet, gopacket.Default)
		if a, ok := p.Layer(layers.LayerTypeARP).(*layers.ARP); ok && a.Operation == layers.ARPRequest {
			go g.frame(&layers.Ethernet{SrcMAC: g.guestMAC, DstMAC: g.gatewayMAC, EthernetType: layers.EthernetTypeARP},
				&layers.ARP{AddrType: layers.LinkTypeEthernet, Protocol: layers.EthernetTypeIPv4, HwAddressSize: 6, ProtAddressSize: 4, Operation: layers.ARPReply,
					SourceHwAddress: g.guestMAC, SourceProtAddress: net.ParseIP(GuestIP).To4(), DstHwAddress: a.SourceHwAddress, DstProtAddress: a.SourceProtAddress})
			continue
		}
		if ip, ok := p.Layer(layers.LayerTypeIPv4).(*layers.IPv4); ok && ip.Protocol == layers.IPProtocolICMPv4 && (ip.FragOffset != 0 || ip.Flags&layers.IPv4MoreFragments != 0) {
			fragments = append(fragments[:min(len(fragments), int(ip.FragOffset)*8)], ip.Payload...)
			if ip.Flags&layers.IPv4MoreFragments != 0 {
				continue
			}
			p = gopacket.NewPacket(bytes.Clone(fragments), layers.LayerTypeICMPv4, gopacket.Default)
		}
		if icmp, ok := p.Layer(layers.LayerTypeICMPv4).(*layers.ICMPv4); ok {
			if icmp.TypeCode == layers.CreateICMPv4TypeCode(layers.ICMPv4TypeDestinationUnreachable, layers.ICMPv4CodePort) {
				select {
				case g.refused <- binary.BigEndian.Uint16(icmp.Payload[20:]):
				default:
				}
			}
			if icmp.TypeCode.Type() == layers.ICMPv4TypeEchoReply {
				select {
				case g.echoes <- icmp:
				default:
				}
			}
			continue
		}
		if p.Layer(layers.LayerTypeUDP) == nil {
			continue
		}
		select {
		case g.in <- p:
		default:
		}
	}
}

// answered sends one datagram and tells whether its echo came back, from the
// address it was sent to and to the port it was sent from.
func (g *udpGuest) answered(t *testing.T, source uint16, destination string, payload []byte) bool {
	t.Helper()
	g.send(source, destination, payload)
	select {
	case p := <-g.in:
		ip, udp := p.Layer(layers.LayerTypeIPv4).(*layers.IPv4), p.Layer(layers.LayerTypeUDP).(*layers.UDP)
		from, _ := netip.AddrFromSlice(ip.SrcIP.To4())
		if got := netip.AddrPortFrom(from, uint16(udp.SrcPort)); got.String() != destination || uint16(udp.DstPort) != source || !bytes.Equal(udp.Payload, payload) {
			t.Fatalf("%v answered port %d with %d bytes", got, udp.DstPort, len(udp.Payload))
		}
		return true
	case <-time.After(400 * time.Millisecond):
		return false
	}
}

// From the guest's network card to the proxy core's entry and back: UDP goes
// through while the gate is open with a proven route, only to public
// addresses, and nothing of it reaches the entry otherwise.
func TestGuestDatagramsFollowTheGate(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.json")
	store, err := managedproxy.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	store.Sources = []managedproxy.Source{{ID: "source", Name: "Fixture", Nodes: []managedproxy.Node{{ID: "node", Name: "Exit", Type: "socks5",
		Config: map[string]any{"name": "node", "type": "socks5", "server": "203.0.113.10", "port": 1080}}}}}
	store.Selected, store.Revision = "node", "applied"
	if err := store.Save(dir); err != nil {
		t.Fatal(err)
	}
	cfg := cage.DefaultConfig()
	cfg.ProxyURL, cfg.ProxyRevision = store.Endpoint(), store.Revision
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := managedproxy.Write(configPath, data); err != nil {
		t.Fatal(err)
	}
	if cfg, err = cage.Load(configPath); err != nil {
		t.Fatal(err)
	}
	entry := udpentrytest.Start(t, 0, "entry", udpentrytest.Echo)
	record, _ := json.Marshal(managedproxy.UDPEntry{Port: entry.Port, Password: entry.Password})
	if err := managedproxy.Write(filepath.Join(managedproxy.Dir(dir), managedproxy.UDPEntryFile), record); err != nil {
		t.Fatal(err)
	}
	network, err := newNetwork(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	stop, err := cage.StartGateControl(configPath, dir, network.Gate)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	client, err := cage.OpenGateClient(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	host, card := net.Pipe()
	defer card.Close()
	go func() { _ = network.Run(ctx, host) }()
	guest := &udpGuest{conn: card, in: make(chan gopacket.Packet, 64), refused: make(chan uint16, 64)}
	guest.guestMAC, _ = net.ParseMAC(GuestMAC)
	guest.gatewayMAC, _ = net.ParseMAC(GatewayMAC)
	go guest.read()

	refused := func(name string, source uint16, destination string) {
		t.Helper()
		entry.Take()
		if guest.answered(t, source, destination, []byte(name)) || len(entry.Take()) != 0 {
			t.Fatalf("%s: the datagram left the guest", name)
		}
	}
	// told: the guest hears at once that the datagram goes nowhere.
	told := func(name string, source uint16) {
		t.Helper()
		for len(guest.refused) > 0 {
			<-guest.refused
		}
		for range 5 { // the first one after a flow ended may meet its old socket
			refused(name, source, "1.1.1.1:3478")
			if len(guest.refused) > 0 {
				if port := <-guest.refused; port != source {
					t.Fatalf("%s: port %d was told", name, port)
				}
				return
			}
		}
		t.Fatalf("%s: no port unreachable", name)
	}
	open := func(udp bool) {
		t.Helper()
		checking, err := client.BeginCheck(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if udp {
			if _, err := client.SetUDP(ctx, checking, &cage.UDPRoute{IP: "8.8.4.4", Port: entry.Port, Shared: true}); err != nil {
				t.Fatal(err)
			}
			refused("still checking", 40000, "1.1.1.1:3478")
		}
		report := cage.SafetyReport{Policy: cage.SafetyPolicyVersion, ID: "udp", RunID: checking.RunID, CheckID: checking.CheckID, Configuration: checking.Configuration, CreatedAt: time.Now()}
		for _, id := range []string{"egress_policy", "proxy_transport", "dns_transport", "guest_settings", "browser_settings", "filesystem_boundary", "management_boundary", "fail_closed", "udp_policy", "ipv6_policy", "exit_consistency"} {
			report.Checks = append(report.Checks, cage.SafetyCheck{ID: id, Title: id, Critical: true, State: cage.CheckPassed, Evidence: "fixture", CheckedAt: report.CreatedAt})
		}
		if state, err := client.Grant(ctx, report); err != nil || state.UDP != udp {
			t.Fatalf("%+v %v", state, err)
		}
	}

	refused("closed", 40000, "1.1.1.1:3478")
	open(false)
	if len(guest.refused) != 0 {
		t.Fatal("a closed network answered")
	}
	told("no proven route", 40001)
	open(true)
	large := bytes.Repeat([]byte("x"), 1400)
	for _, destination := range []string{"1.1.1.1:3478", "8.8.8.8:19302"} {
		if !guest.answered(t, 40002, destination, []byte("hello")) || !guest.answered(t, 40002, destination, large) {
			t.Fatalf("no answer from %s", destination)
		}
	}
	clients := map[netip.AddrPort]bool{}
	for _, d := range entry.Take() {
		clients[d.Client] = true
	}
	if len(clients) != 1 {
		t.Fatalf("one guest socket left from %d ports", len(clients))
	}
	for name, destination := range map[string]string{
		"DNS": "8.8.8.8:53", "a private address": "192.168.1.1:3478", "this machine": GatewayIP + ":3478",
		"multicast": "239.255.255.250:1900", "link local": "169.254.169.254:3478",
	} {
		refused(name, 40004, destination)
	}
	if len(guest.refused) != 0 {
		t.Fatal("an address UDP never goes to was answered")
	}
	state, err := client.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if state, err = client.SetUDP(ctx, state, nil); err != nil || state.UDP || state.Mode != cage.GateOpen {
		t.Fatalf("%+v %v", state, err)
	}
	told("route withdrawn, same socket", 40002)
	open(true)
	if !guest.answered(t, 40002, "1.1.1.1:3478", []byte("again")) {
		t.Fatal("the same guest socket stays without UDP")
	}
	if _, err := client.Close(ctx, "stopped"); err != nil {
		t.Fatal(err)
	}
	refused("closed, same socket", 40002, "1.1.1.1:3478")
}
