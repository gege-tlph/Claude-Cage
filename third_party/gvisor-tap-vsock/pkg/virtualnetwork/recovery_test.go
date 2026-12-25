package virtualnetwork

import (
	"runtime"
	"testing"

	"github.com/containers/gvisor-tap-vsock/pkg/types"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
)

// The stack leaves RACK off where the clock is too coarse for it, and at
// gVisor's default elsewhere.
func TestTCPRecovery(t *testing.T) {
	vn, err := New(&types.Configuration{MTU: 1500, Subnet: "192.168.5.0/24", GatewayIP: "192.168.5.2", GatewayMacAddress: "5a:94:ef:e4:0c:dd"})
	if err != nil {
		t.Fatal(err)
	}
	want := tcpip.TCPRACKLossDetection
	if runtime.GOOS == "windows" {
		want = 0
	}
	var got tcpip.TCPRecovery
	if err := vn.stack.TransportProtocolOption(tcp.ProtocolNumber, &got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("TCP recovery option %#x, want %#x", got, want)
	}
}
