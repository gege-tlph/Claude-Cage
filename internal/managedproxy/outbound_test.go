package managedproxy

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

func useOutbound(t *testing.T, name string, cards []PhysicalNIC, err error) {
	t.Helper()
	oldList, oldName := listOutboundCards, OutboundInterface()
	listOutboundCards = func(context.Context) ([]PhysicalNIC, error) { return cards, err }
	SetOutboundInterface(name)
	t.Cleanup(func() {
		listOutboundCards = oldList
		SetOutboundInterface(oldName)
	})
}

// D31: a card chosen by hand is the only one bound; it never falls back.
func TestManualOutboundInterfaceIsTheOnlyCard(t *testing.T) {
	cards := []PhysicalNIC{
		{Name: "Wi-Fi 2", IPv4: "10.0.0.8", DefaultRoute: true, Up: true},
		{Name: "Ethernet", IPv4: "192.168.1.20", DefaultRoute: true, Up: true},
		{Name: "以太网 2", Up: false},
		{Name: "USB", Up: true},
	}
	useOutbound(t, "Ethernet", cards, nil)
	if name, err := PhysicalInterface(context.Background()); err != nil || name != "Ethernet" {
		t.Fatalf("manual card: %q, %v", name, err)
	}
	for _, tc := range []struct{ name, reason string }{
		{"Gone", "原因是找不到出口网卡「Gone」"},
		{"以太网 2", "原因是出口网卡「以太网 2」未连接"},
		{"USB", "原因是出口网卡「USB」没有 IPv4 地址"},
	} {
		SetOutboundInterface(tc.name)
		name, err := PhysicalInterface(context.Background())
		f, ok := usererror.AsFailure(err)
		if name != "" || !ok || f.Reason != tc.reason || f.Next != "把出口网卡改回自动，或换一张网卡" {
			t.Fatalf("%s: %q, %v", tc.name, name, err)
		}
		if len(f.Tools) != 2 || f.Tools[0] != usererror.ToolInterfaceAuto || f.Tools[1] != usererror.ToolSettingsNetwork || f.Route || f.Lead != "" {
			t.Fatalf("%s: tools %v, route %v, lead %q", tc.name, f.Tools, f.Route, f.Lead)
		}
	}
	read := errors.New("read failed")
	useOutbound(t, "Ethernet", nil, read)
	if _, err := PhysicalInterface(context.Background()); !errors.Is(err, read) {
		t.Fatalf("list error: %v", err)
	}
}

// A settings draft's card is looked up as the draft names it, not as the
// card in use; a draft card that cannot be used fails as the saved one would.
func TestDraftOutboundInterfaceIsLookedUpOverTheCardInUse(t *testing.T) {
	cards := []PhysicalNIC{
		{Name: "Wi-Fi 2", IPv4: "10.0.0.8", DefaultRoute: true, Up: true},
		{Name: "Ethernet", IPv4: "192.168.1.20", Up: true},
	}
	useOutbound(t, "Wi-Fi 2", cards, nil)
	if name, err := PhysicalInterfaceFor(context.Background(), " Ethernet "); err != nil || name != "Ethernet" {
		t.Fatalf("draft card: %q, %v", name, err)
	}
	name, err := PhysicalInterfaceFor(context.Background(), "Gone")
	if f, ok := usererror.AsFailure(err); name != "" || !ok || f.Reason != "原因是找不到出口网卡「Gone」" {
		t.Fatalf("missing draft card: %q, %v", name, err)
	}
	if name, err := PhysicalInterface(context.Background()); err != nil || name != "Wi-Fi 2" {
		t.Fatalf("card in use changed: %q, %v", name, err)
	}
}

func TestLoadOutboundInterfaceFromWorkbenchPreferences(t *testing.T) {
	old := OutboundInterface()
	t.Cleanup(func() { SetOutboundInterface(old) })
	profile := t.TempDir()
	if err := os.WriteFile(filepath.Join(profile, "workbench.json"), []byte(`{"outbound_interface":" Wi-Fi 2 ","bind_relay_off":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	LoadOutboundInterface(profile)
	if got := OutboundInterface(); got != "Wi-Fi 2" {
		t.Fatalf("loaded %q", got)
	}
	if err := os.WriteFile(filepath.Join(profile, "workbench.json"), []byte(`{`), 0600); err != nil {
		t.Fatal(err)
	}
	LoadOutboundInterface(profile)
	if got := OutboundInterface(); got != "" {
		t.Fatalf("broken file must mean automatic, got %q", got)
	}
	SetOutboundInterface("x")
	LoadOutboundInterface(t.TempDir())
	if got := OutboundInterface(); got != "" {
		t.Fatalf("missing file must mean automatic, got %q", got)
	}
}

func TestWindowsListedInterfacesKeepsDisconnectedHardware(t *testing.T) {
	mac := []byte{2, 0, 0, 0, 0, 1}
	list := []windowsAdapterInfo{
		{index: 3, name: "Ethernet", hardware: true, up: true, ipv4: true, address: "192.168.1.20", mac: mac},
		{index: 4, name: "以太网 2", hardware: true, up: false, mac: []byte{2, 0, 0, 0, 0, 2}},
		{index: 5, name: "Wi-Fi 2", hardware: true, up: true, ipv4: true, address: "10.0.0.8", mac: []byte{2, 0, 0, 0, 0, 3}},
		{index: 6, name: "vEthernet (WSL)", description: "Hyper-V Virtual Ethernet Adapter #2", up: true, ipv4: true, address: "172.20.0.1", mac: []byte{2, 0, 0, 0, 0, 4}},
		{index: 7, name: "Tailscale", description: "Tailscale Tunnel", up: true, ipv4: true, address: "100.64.0.1"},
		{index: 8, name: "宽带连接", pppoe: true, up: true, ipv4: true, address: "100.70.0.9"},
	}
	var up []windowsAdapterInfo
	for _, a := range list {
		if a.up {
			up = append(up, a)
		}
	}
	accepted := windowsUplinkAdapters(up)
	cards := windowsListedInterfaces(list, accepted, map[uint32]bool{3: true, 8: true})
	got := map[string]PhysicalNIC{}
	for _, c := range cards {
		got[c.Name] = c
	}
	if len(cards) != 4 || got["vEthernet (WSL)"].Name != "" || got["Tailscale"].Name != "" {
		t.Fatalf("listed %+v", cards)
	}
	if c := got["Ethernet"]; !c.Up || c.IPv4 != "192.168.1.20" || !c.DefaultRoute {
		t.Fatalf("Ethernet %+v", c)
	}
	if c := got["以太网 2"]; c.Up || c.IPv4 != "" || c.DefaultRoute {
		t.Fatalf("disconnected card %+v", c)
	}
	if c := got["Wi-Fi 2"]; !c.Up || c.DefaultRoute {
		t.Fatalf("Wi-Fi %+v", c)
	}
	if c := got["宽带连接"]; !c.DefaultRoute || c.IPv4 != "100.70.0.9" {
		t.Fatalf("PPPoE %+v", c)
	}
}

func TestDarwinListedInterfacesSkipsServiceInterfaces(t *testing.T) {
	hardware := strings.Join([]string{
		"Hardware Port: Wi-Fi", "Device: en0", "",
		"Hardware Port: Thunderbolt Ethernet", "Device: en5", "",
		"Hardware Port: Thunderbolt Bridge", "Device: bridge0", "",
	}, "\n")
	route := "   route to: default\ninterface: en0\n"
	interfaces := []net.Interface{{Name: "en0", Flags: net.FlagUp | net.FlagRunning}, {Name: "en5", Flags: net.FlagUp}, {Name: "bridge0", Flags: net.FlagUp | net.FlagRunning}}
	addrs := func(iface net.Interface) ([]net.Addr, error) {
		if iface.Name == "en0" {
			return []net.Addr{&net.IPNet{IP: net.ParseIP("fe80::1"), Mask: net.CIDRMask(64, 128)}, &net.IPNet{IP: net.ParseIP("192.168.2.4"), Mask: net.CIDRMask(24, 32)}}, nil
		}
		return nil, nil
	}
	cards := darwinListedInterfaces(hardware, route, interfaces, addrs)
	if len(cards) != 2 || cards[0] != (PhysicalNIC{Name: "en0", IPv4: "192.168.2.4", DefaultRoute: true, Up: true}) || cards[1] != (PhysicalNIC{Name: "en5"}) {
		t.Fatalf("listed %+v", cards)
	}
}
