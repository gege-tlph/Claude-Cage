package managedproxy

import (
	"maps"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

func TestTUNRouteInterfacesSkipsUplinks(t *testing.T) {
	uplinks := map[uint32]windowsPhysicalAdapter{
		7:  {name: "WLAN"},
		12: {name: "vEthernet (External)"}, // Hyper-V external switch: an uplink
	}
	got := tunRouteInterfaces(uplinks, []uint32{7, 12, 31, 31, 0, 44})
	if want := []uint32{31, 44}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := tunRouteInterfaces(uplinks, []uint32{7, 12}); len(got) != 0 {
		t.Fatalf("only uplinks: got %v", got)
	}
}

// #614 against adapter lists shaped like real Windows machines (cases by the
// cage-13 review, 12-03): another app's TUN or a VPN counts; an uplink that
// carries the physical route never does.
func TestTUNRouteInterfacesOnTypicalMachines(t *testing.T) {
	wlanMAC := []byte{0x10, 0x20, 0x30, 0x40, 0x50, 0x60}
	ethMAC := []byte{0x10, 0x20, 0x30, 0x40, 0x50, 0x61}
	ethMAC2 := []byte{0x10, 0x20, 0x30, 0x40, 0x50, 0x62}
	vMAC := []byte{0x00, 0x15, 0x5d, 0x01, 0x02, 0x03}
	wlan := windowsAdapterInfo{index: 7, name: "WLAN", description: "Intel(R) Wi-Fi 6 AX201", metric: 35, hardware: true, ipv4: true, mac: wlanMAC}
	cases := []struct {
		name     string
		adapters []windowsAdapterInfo
		routes   []uint32 // interfaces carrying 0/0 or a /1
		want     []uint32
	}{
		{"plain WLAN", []windowsAdapterInfo{wlan}, []uint32{7}, nil},
		{"Clash Verge / mihomo TUN (wintun, no MAC), 0/1 + 128/1",
			[]windowsAdapterInfo{wlan, {index: 31, name: "Meta", description: "Meta Tunnel", metric: 0, ipv4: true}},
			[]uint32{7, 31, 31}, []uint32{31}},
		{"WireGuard full tunnel (wintun)",
			[]windowsAdapterInfo{wlan, {index: 40, name: "wg0", description: "WireGuard Tunnel", metric: 5, ipv4: true}},
			[]uint32{7, 40, 40}, []uint32{40}},
		{"OpenVPN TAP (own MAC)",
			[]windowsAdapterInfo{wlan, {index: 41, name: "OpenVPN TAP-Windows6", description: "TAP-Windows Adapter V9", ipv4: true, mac: []byte{0, 0xff, 1, 2, 3, 4}}},
			[]uint32{7, 41, 41}, []uint32{41}},
		{"Windows built-in VPN (PPP, not PPPoE)",
			[]windowsAdapterInfo{wlan, {index: 42, name: "Work VPN", description: "WAN Miniport (IKEv2)", ipv4: true}},
			[]uint32{7, 42}, []uint32{42}},
		{"PPPoE dial-up as the uplink",
			[]windowsAdapterInfo{{index: 8, name: "Ethernet", hardware: true, mac: ethMAC}, {index: 43, name: "宽带连接", ipv4: true, pppoe: true}},
			[]uint32{43}, nil},
		{"Hyper-V external switch carries the physical route",
			[]windowsAdapterInfo{{index: 8, name: "Ethernet", hardware: true, mac: ethMAC}, {index: 12, name: "vEthernet (External)", description: "Hyper-V Virtual Ethernet Adapter #2", ipv4: true, mac: ethMAC}},
			[]uint32{12}, nil},
		{"Hyper-V Default Switch + WSL vEthernet (no default route)",
			[]windowsAdapterInfo{wlan, {index: 20, name: "vEthernet (Default Switch)", description: "Hyper-V Virtual Ethernet Adapter", ipv4: true, mac: vMAC}, {index: 21, name: "vEthernet (WSL (Hyper-V firewall))", description: "Hyper-V Virtual Ethernet Adapter #3", ipv4: true, mac: []byte{0, 0x15, 0x5d, 9, 9, 9}}},
			[]uint32{7}, nil},
		{"Network Bridge with two hardware members",
			[]windowsAdapterInfo{{index: 8, name: "Ethernet", hardware: true, mac: ethMAC}, {index: 9, name: "Ethernet 2", hardware: true, mac: ethMAC2}, {index: 50, name: "网桥", description: "Microsoft Network Adapter Multiplexor Driver", ipv4: true, mac: ethMAC}},
			[]uint32{50}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := tunRouteInterfaces(windowsUplinkAdapters(c.adapters), c.routes)
			if !slices.Equal(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

// macRoutes reads routes written as "0.0.0.0/0 en0", with I after the
// interface for one that is scoped to it, as netstat marks it.
func macRoutes(t *testing.T, text string) []darwinRoute {
	t.Helper()
	var routes []darwinRoute
	for line := range strings.SplitSeq(text, ", ") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			t.Fatalf("not a route: %q", line)
		}
		routes = append(routes, darwinRoute{prefix: netip.MustParsePrefix(fields[0]), iface: fields[1], scoped: len(fields) == 3 && fields[2] == "I"})
	}
	return routes
}

// #614 on a Mac, against routing tables shaped like real ones: a tunnel that
// takes the internet counts, however its app adds the routes; the uplink
// never does.
func TestDarwinTUNAdapterOnTypicalMacs(t *testing.T) {
	const (
		card = "127.0.0.0/8 lo0, 169.254.0.0/16 en0, 192.168.1.0/24 en0, 192.168.1.20/32 en0, 224.0.0.0/4 en0, 255.255.255.255/32 en0"
		// The card has the default route, or a scoped one beside a VPN's.
		wifi   = "0.0.0.0/0 en0, " + card
		beside = "0.0.0.0/0 en0 I, " + card
		// Over the default route, as mihomo and sing-box add them.
		wide = "1.0.0.0/8 utun6, 2.0.0.0/7 utun6, 4.0.0.0/6 utun6, 8.0.0.0/5 utun6, 16.0.0.0/4 utun6, 32.0.0.0/3 utun6, 64.0.0.0/2 utun6, 128.0.0.0/1 utun6"
	)
	for _, tc := range []struct {
		name, routes string
		services     map[string]darwinService
		want         string
	}{
		{"Wi-Fi; the utun interfaces of macOS have no IPv4 route", wifi, nil, ""},
		{"Wi-Fi and Ethernet", "0.0.0.0/0 en7, 192.168.7.0/24 en7, " + beside, nil, ""},
		{"no network", "127.0.0.0/8 lo0", nil, ""},
		{"a scoped default route only", "0.0.0.0/0 utun6 I, " + beside, nil, ""},

		{"mihomo or sing-box TUN", wifi + ", " + wide + ", 198.18.0.0/16 utun6", nil, "utun6"},
		{"TUN that leaves out a country's networks",
			wifi + ", " + wide + ", 14.0.0.0/8 en0, 27.0.0.0/8 en0, 36.0.0.0/6 en0, 42.0.0.0/8 en0, 58.0.0.0/7 en0, 60.0.0.0/7 en0, 101.0.0.0/8 en0, 106.0.0.0/8 en0, 110.0.0.0/7 en0, 112.0.0.0/5 en0, 120.0.0.0/6 en0, 171.0.0.0/8 en0, 180.0.0.0/6 en0, 202.0.0.0/7 en0, 210.0.0.0/7 en0, 218.0.0.0/7 en0, 220.0.0.0/6 en0",
			nil, "utun6"},
		{"TUN for fake addresses only", wifi + ", 198.18.0.0/16 utun6", nil, ""},
		{"OpenVPN with redirect-gateway def1", wifi + ", 0.0.0.0/1 utun5, 128.0.0.0/1 utun5, 10.8.0.0/24 utun5", nil, "utun5"},
		{"ZeroTier with a default route", wifi + ", 0.0.0.0/1 feth2931, 128.0.0.0/1 feth2931", nil, "feth2931"},
		// The routes upstream #1367 lists.
		{"company VPN beside the card's default route",
			wifi + ", 1.0.0.0/8 utun4, 2.0.0.0/7 utun4, 4.0.0.0/6 utun4, 8.0.0.0/5 utun4, 128.0.0.0/1 utun4", nil, "utun4"},

		{"Surge, Shadowrocket or WireGuard, a network extension", "0.0.0.0/0 utun6, 198.18.0.0/15 utun6, " + beside,
			map[string]darwinService{"en0": {name: "Wi-Fi"}, "utun6": {name: "Shadowrocket"}}, "Shadowrocket"},
		{"WireGuard that leaves out private networks",
			wifi + ", 0.0.0.0/5 utun6, 8.0.0.0/7 utun6, 11.0.0.0/8 utun6, 12.0.0.0/6 utun6, 16.0.0.0/4 utun6, 32.0.0.0/3 utun6, 64.0.0.0/2 utun6, 128.0.0.0/3 utun6, 160.0.0.0/5 utun6, 168.0.0.0/6 utun6, 172.0.0.0/12 utun6, 172.32.0.0/11 utun6, 172.64.0.0/10 utun6, 172.128.0.0/9 utun6, 173.0.0.0/8 utun6, 174.0.0.0/7 utun6, 176.0.0.0/4 utun6, 192.0.0.0/9 utun6, 193.0.0.0/8 utun6, 194.0.0.0/7 utun6, 196.0.0.0/6 utun6, 200.0.0.0/5 utun6, 208.0.0.0/4 utun6",
			map[string]darwinService{"utun6": {name: "wg0"}}, "wg0"},
		{"IKEv2", "0.0.0.0/0 ipsec0, " + beside, map[string]darwinService{"ipsec0": {name: "公司 VPN"}}, "公司 VPN"},
		{"VPN for a company's networks", wifi + ", 10.0.0.0/8 utun3, 17.0.0.0/8 utun3, 172.16.0.0/12 utun3",
			map[string]darwinService{"utun3": {name: "公司 VPN"}}, ""},

		{"Tailscale", wifi + ", 100.64.0.0/10 utun4, 100.100.100.100/32 utun4, 10.20.0.0/16 utun4",
			map[string]darwinService{"utun4": {name: "Tailscale"}}, ""},
		{"Tailscale with an exit node", "0.0.0.0/0 utun4, 100.64.0.0/10 utun4, " + beside,
			map[string]darwinService{"utun4": {name: "Tailscale"}}, "Tailscale"},
		{"TUN over a Tailscale exit node", "0.0.0.0/0 utun4, 100.64.0.0/10 utun4, " + wide + ", " + beside,
			map[string]darwinService{"utun4": {name: "Tailscale"}}, "utun6"},

		{"PPPoE is the uplink", "0.0.0.0/0 ppp0, " + card, map[string]darwinService{"ppp0": {"宽带", "PPPoE"}}, ""},
		{"TUN over PPPoE", "0.0.0.0/0 ppp0, " + wide + ", " + card, map[string]darwinService{"ppp0": {"宽带", "PPPoE"}}, "utun6"},
		{"company VPN over PPPoE, which carries more",
			"0.0.0.0/0 ppp0, 8.0.0.0/5 utun4, 128.0.0.0/2 utun4, " + card, map[string]darwinService{"ppp0": {"宽带", "PPPoE"}}, "utun4"},
		{"L2TP VPN for all traffic", "0.0.0.0/0 ppp0, " + beside, map[string]darwinService{"ppp0": {"Work VPN", "L2TP"}}, "Work VPN"},
		{"ppp of an unknown kind", "0.0.0.0/0 ppp0, " + beside, nil, ""},

		{"bridge as the uplink", "0.0.0.0/0 bridge0, 127.0.0.0/8 lo0, 192.168.1.0/24 bridge0", nil, ""},
		{"virtual machines and Internet Sharing", wifi + ", 192.168.2.0/24 bridge100, 192.168.64.0/24 bridge101, 172.16.5.0/24 vmnet8", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			routes := macRoutes(t, tc.routes)
			if got := darwinTUNAdapter(routes, tc.services); got != tc.want {
				t.Errorf("got %q, want %q; carried %v", got, tc.want, darwinCarried(routes))
			}
		})
	}
}

// The listing of scutil on macOS 26. The card is as captured there; the VPN of
// a network extension, L2TP and PPPoE follow Apple's SCSchemaDefinitions.h. A
// service macOS made for itself has no Setup entry, and a value nested in an
// entry is not the entry's.
func TestDarwinServicesReadsScutil(t *testing.T) {
	const listing = `<dictionary> {
  Setup:/Network/Service/91D115CD-9CDD-44AD-8603-63622EA63037 : <dictionary> {
    UserDefinedName : Ethernet
  }
  Setup:/Network/Service/91D115CD-9CDD-44AD-8603-63622EA63037/IPv4 : <dictionary> {
    ConfigMethod : DHCP
  }
  Setup:/Network/Service/91D115CD-9CDD-44AD-8603-63622EA63037/Interface : <dictionary> {
    DeviceName : en0
    Hardware : Ethernet
    Type : Ethernet
    UserDefinedName : Ethernet
  }
  Setup:/Network/Service/A0000000-0000-0000-0000-000000000001 : <dictionary> {
    UserDefinedName : 公司 VPN (总部)
  }
  Setup:/Network/Service/A0000000-0000-0000-0000-000000000001/Interface : <dictionary> {
    SubType : com.example.vpn
    Type : VPN
  }
  Setup:/Network/Service/A0000000-0000-0000-0000-000000000002 : <dictionary> {
    UserDefinedName : Work : L2TP
  }
  Setup:/Network/Service/A0000000-0000-0000-0000-000000000002/Interface : <dictionary> {
    SubType : L2TP
    Type : PPP
  }
  Setup:/Network/Service/A0000000-0000-0000-0000-000000000003/Interface : <dictionary> {
    DeviceName : en7
    SubType : PPPoE
    Type : PPP
  }
  State:/Network/Service/91D115CD-9CDD-44AD-8603-63622EA63037/IPv4 : <dictionary> {
    AdditionalRoutes : <array> {
      0 : <dictionary> {
        DestinationAddress : 10.0.2.15
        InterfaceName : en9
        SubnetMask : 255.255.255.255
      }
    }
    Addresses : <array> {
      0 : 10.0.2.15
    }
    ConfirmedInterfaceName : en0
    InterfaceName : en0
    Router : 10.0.2.2
  }
  State:/Network/Service/A0000000-0000-0000-0000-000000000001/IPv4 : <dictionary> {
    InterfaceName : utun6
  }
  State:/Network/Service/A0000000-0000-0000-0000-000000000002/IPv4 : <dictionary> {
    InterfaceName : ppp1
  }
  State:/Network/Service/A0000000-0000-0000-0000-000000000003/IPv4 : <dictionary> {
    InterfaceName : ppp0
  }
  State:/Network/Service/A0000000-0000-0000-0000-000000000004 : <dictionary> {
    PrimaryRank : Scoped
  }
  State:/Network/Service/A0000000-0000-0000-0000-000000000004/IPv4 : <dictionary> {
    InterfaceName : utun2
  }
}
`
	want := map[string]darwinService{
		"en0":   {name: "Ethernet"},
		"utun6": {name: "公司 VPN (总部)", kind: "com.example.vpn"},
		"ppp1":  {name: "Work : L2TP", kind: "L2TP"},
		"ppp0":  {kind: "PPPoE"},
	}
	if got := darwinServices(listing); !maps.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for _, empty := range []string{"", "<dictionary> {\n}\n", "  No such key\n"} {
		if got := darwinServices(empty); len(got) != 0 {
			t.Fatalf("%q: got %v", empty, got)
		}
	}
}
