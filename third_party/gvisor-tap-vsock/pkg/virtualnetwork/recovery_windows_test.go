package virtualnetwork

import (
	"bufio"
	"context"
	"encoding/binary"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/containers/gvisor-tap-vsock/pkg/types"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/link/ethernet"
	"gvisor.dev/gvisor/pkg/tcpip/network/arp"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
)

// Bulk data to a guest that receives every segment is sent once. The guest is
// a second stack behind the socket and framing QEMU uses.
func TestBulkDataIsNotResent(t *testing.T) {
	vn, err := New(&types.Configuration{MTU: 1500, Subnet: "192.168.5.0/24", GatewayIP: "192.168.5.2", GatewayMacAddress: "5a:94:ef:e4:0c:dd"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	path := filepath.Join(t.TempDir(), "q")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		if c, err := l.Accept(); err == nil {
			_ = vn.AcceptQemu(ctx, c)
		}
	}()
	link, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer link.Close()

	ch := channel.New(4096, 1514, tcpip.LinkAddress("\x52\x54\x00\x00\x00\x01"))
	guest := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, arp.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol},
	})
	if err := guest.CreateNIC(1, ethernet.New(ch)); err != nil {
		t.Fatal(err)
	}
	address := tcpip.AddrFrom4([4]byte{192, 168, 5, 15})
	if err := guest.AddProtocolAddress(1, tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber, AddressWithPrefix: address.WithPrefix()}, stack.AddressProperties{}); err != nil {
		t.Fatal(err)
	}
	guest.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: 1}})
	go func() {
		for {
			pkt := ch.ReadContext(ctx)
			if pkt == nil {
				return
			}
			frame := binary.BigEndian.AppendUint32(nil, uint32(pkt.Size()))
			frame = append(frame, pkt.ToView().AsSlice()...)
			pkt.DecRef()
			if _, err := link.Write(frame); err != nil {
				return
			}
		}
	}()
	go func() {
		r := bufio.NewReaderSize(link, 68<<10) // what QEMU reads at once
		var size [4]byte
		for {
			if _, err := io.ReadFull(r, size[:]); err != nil {
				return
			}
			b := make([]byte, binary.BigEndian.Uint32(size[:]))
			if _, err := io.ReadFull(r, b); err != nil {
				return
			}
			pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(b)})
			ch.InjectInbound(0, pkt)
			pkt.DecRef()
		}
	}()

	server, err := gonet.ListenTCP(guest, tcpip.FullAddress{NIC: 1, Addr: address, Port: 5000}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	const total = 64 << 20
	received := make(chan int64, 1)
	go func() {
		c, err := server.Accept()
		if err != nil {
			received <- -1
			return
		}
		n, _ := io.Copy(io.Discard, c)
		received <- n
	}()
	c, err := vn.DialContextTCP(ctx, "192.168.5.15:5000")
	if err != nil {
		t.Fatal(err)
	}
	block := make([]byte, 64<<10)
	for sent := 0; sent < total; sent += len(block) {
		if _, err := c.Write(block); err != nil {
			t.Fatal(err)
		}
	}
	c.Close()
	select {
	case n := <-received:
		if n != total {
			t.Fatalf("the guest received %d of %d bytes", n, total)
		}
	case <-ctx.Done():
		t.Fatal("the transfer did not end")
	}
	sent, resent := vn.stack.Stats().TCP.SegmentsSent.Value(), vn.stack.Stats().TCP.Retransmits.Value()
	t.Logf("%d segments sent, %d of them again", sent, resent)
	// A busy computer may let a retransmission timer run out now and then.
	if resent*100 > sent {
		t.Fatalf("%d of %d segments were sent again to a guest that lost none", resent, sent)
	}
}
