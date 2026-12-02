package managedproxy

import (
	"slices"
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
