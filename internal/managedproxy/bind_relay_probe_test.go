//go:build windows || linux

package managedproxy

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestProbeBindRelayDecidesOnlyOnAClearDifference(t *testing.T) {
	refused := qualifyingDialError()
	other := errors.New("connection refused")
	target := []netip.AddrPort{netip.MustParseAddrPort("203.0.113.9:443")}
	source := netip.MustParseAddr("192.168.1.20")
	dial, iface := bindRelayDial, bindRelayInterface
	t.Cleanup(func() { bindRelayDial, bindRelayInterface = dial, iface })
	for _, tc := range []struct {
		name         string
		plain, bound []error // per attempt
		moves        bool    // the address changes during the probe
		want         bool
	}{
		{"plain refused, bound works", []error{refused, refused}, []error{nil, nil}, false, true},
		{"both work", []error{nil, nil}, []error{nil, nil}, false, false},
		{"both fail", []error{refused, refused}, []error{other, other}, false, false},
		{"plain fails otherwise", []error{other, other}, []error{nil, nil}, false, false},
		{"only once", []error{refused, nil}, []error{nil, nil}, false, false},
		{"bound once", []error{refused, refused}, []error{nil, other}, false, false},
		{"network moved", []error{refused, refused}, []error{nil, nil}, true, false},
	} {
		attempt := map[bool]int{}
		bindRelayDial = func(_ context.Context, _ *net.Interface, _ netip.Addr, withSource bool, _ netip.AddrPort) error {
			i := attempt[withSource]
			attempt[withSource]++
			if withSource {
				return tc.bound[i]
			}
			return tc.plain[i]
		}
		reads := 0
		bindRelayInterface = func(string) (*net.Interface, netip.Addr, error) {
			reads++
			if tc.moves && reads > 1 {
				return &net.Interface{Index: 7}, netip.MustParseAddr("192.168.1.21"), nil
			}
			return &net.Interface{Index: 7}, source, nil
		}
		if got := ProbeBindRelay(context.Background(), "WLAN", target); got.Needed != tc.want {
			t.Errorf("%s: needed=%v (%s), want %v", tc.name, got.Needed, got.Why, tc.want)
		}
	}
	// Private and IPv6 targets are never probed.
	bindRelayDial = func(context.Context, *net.Interface, netip.Addr, bool, netip.AddrPort) error {
		t.Fatal("dialed a target it must skip")
		return nil
	}
	bindRelayInterface = func(string) (*net.Interface, netip.Addr, error) { return &net.Interface{Index: 7}, source, nil }
	if got := ProbeBindRelay(context.Background(), "WLAN", []netip.AddrPort{netip.MustParseAddrPort("192.168.1.1:53"), netip.MustParseAddrPort("[2001:db8::1]:443")}); got.Needed {
		t.Fatal("decided without a public IPv4 target")
	}
}

func TestBindRelayProbeTargetsArePublicDirectEndpoints(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	config := `dns:
  default-nameserver: [223.5.5.5, 192.168.1.1]
  proxy-server-nameserver: ["https://1.1.1.1/dns-query#cage-bind-relay", "https://dns.example/dns-query"]
proxies:
  - {name: a, type: ss, server: 203.0.113.5, port: 8388}
  - {name: b, type: ss, server: 198.51.100.7, port: 443, dialer-proxy: a}
  - {name: c, type: ss, server: node.example, port: 443}
`
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	got := BindRelayProbeTargets(path)
	want := []netip.AddrPort{netip.MustParseAddrPort("1.1.1.1:443"), netip.MustParseAddrPort("223.5.5.5:53"), netip.MustParseAddrPort("203.0.113.5:8388")}
	if !slices.Equal(got, want) {
		t.Fatalf("targets %v, want %v", got, want)
	}
}
