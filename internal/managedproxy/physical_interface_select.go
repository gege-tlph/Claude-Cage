package managedproxy

import (
	"bytes"
	"strings"
)

type windowsPhysicalAdapter struct {
	name   string
	metric uint32
	pppoe  bool
}

// windowsAdapterInfo is what the IP Helper reports for one Up adapter.
type windowsAdapterInfo struct {
	index       uint32
	name        string
	description string
	metric      uint32
	hardware    bool   // MIB_IF_ROW2 HardwareInterface
	pppoe       bool   // an active built-in Windows PPPoE connection (RAS)
	ipv4        bool   // has a preferred, routable IPv4 address
	address     string // that address (D31's card list)
	up          bool   // connected; the automatic choice sees only these
	mac         []byte // permanent or current link-layer address
}

// windowsUplinkAdapters keeps hardware adapters and built-in PPPoE
// connections (#745) that carry IPv4. When a
// hardware adapter is bound to a Hyper-V external switch it has no IPv4 of its
// own; the host's address sits on the management vEthernet adapter, which
// reuses the hardware adapter's MAC. Only such an exact twin of an Up hardware
// adapter without IPv4 is accepted alongside hardware adapters.
//
// If no hardware adapter or exact MAC twin exists — for example on a Hyper-V
// soft-router host whose physical NIC is dedicated to the router VM and whose
// host IPv4 sits on an internal-switch vEthernet with its own MAC — fall back
// strictly to host Hyper-V Virtual Ethernet Adapters with a valid unicast MAC
// and preferred IPv4. Final selection still requires a non-zero-nexthop IPv4
// default route in selectWindowsPhysicalInterface, so Default Switch, WSL,
// VPN, TUN, TAP and other virtual adapters stay excluded.
func windowsUplinkAdapters(list []windowsAdapterInfo) map[uint32]windowsPhysicalAdapter {
	var bridged [][]byte
	for _, a := range list {
		if a.hardware && !a.ipv4 && validMAC(a.mac) {
			bridged = append(bridged, a.mac)
		}
	}
	out := map[uint32]windowsPhysicalAdapter{}
	for _, a := range list {
		if a.index == 0 || a.name == "" || !a.ipv4 {
			continue
		}
		accept := a.hardware || a.pppoe
		if !accept && validMAC(a.mac) {
			matches := 0
			for _, mac := range bridged {
				if bytes.Equal(mac, a.mac) {
					matches++
				}
			}
			accept = matches == 1
		}
		if accept {
			out[a.index] = windowsPhysicalAdapter{name: a.name, metric: a.metric, pppoe: a.pppoe}
		}
	}
	if len(out) > 0 {
		return out
	}
	for _, a := range list {
		if a.index == 0 || a.name == "" || a.hardware || !a.ipv4 || !validMAC(a.mac) {
			continue
		}
		if isHyperVVirtualEthernet(a.description) {
			out[a.index] = windowsPhysicalAdapter{name: a.name, metric: a.metric}
		}
	}
	return out
}

// windowsListedInterfaces is the card list (D31): what the automatic choice
// accepts, connected and with IPv4, and every hardware adapter besides,
// whatever its state.
func windowsListedInterfaces(list []windowsAdapterInfo, accepted map[uint32]windowsPhysicalAdapter, routed map[uint32]bool) []PhysicalNIC {
	var cards []PhysicalNIC
	seen := map[string]bool{}
	for _, a := range list {
		if a.name == "" || seen[a.name] {
			continue
		}
		if _, ok := accepted[a.index]; !ok && !a.hardware {
			continue
		}
		seen[a.name] = true
		cards = append(cards, PhysicalNIC{Name: a.name, IPv4: a.address, DefaultRoute: routed[a.index], Up: a.up})
	}
	return cards
}

func isHyperVVirtualEthernet(description string) bool {
	const prefix = "Hyper-V Virtual Ethernet Adapter"
	d := strings.TrimSpace(description)
	if !strings.HasPrefix(d, prefix) {
		return false
	}
	rest := d[len(prefix):]
	if rest == "" {
		return true
	}
	if !strings.HasPrefix(rest, " #") || len(rest) == 2 {
		return false
	}
	for i := 2; i < len(rest); i++ {
		if rest[i] < '0' || rest[i] > '9' {
			return false
		}
	}
	return true
}

func validMAC(mac []byte) bool {
	return len(mac) == 6 && !bytes.Equal(mac, make([]byte, 6)) && mac[0]&1 == 0
}
