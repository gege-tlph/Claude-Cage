package managedproxy

import (
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// tunRouteInterfaces returns, in route order and once each, the interfaces
// that carry an IPv4 default route (0/0, or the 0/1 + 128/1 pair TUN modes
// install) but are not uplinks. windowsUplinkAdapters decides what an uplink
// is, so a network bridge, a Hyper-V external switch or a PPPoE link that
// carries the physical route never counts as another app's adapter.
func tunRouteInterfaces(uplinks map[uint32]windowsPhysicalAdapter, defaultRouteInterfaces []uint32) []uint32 {
	var out []uint32
	seen := map[uint32]bool{}
	for _, index := range defaultRouteInterfaces {
		if _, uplink := uplinks[index]; uplink || index == 0 || seen[index] {
			continue
		}
		seen[index] = true
		out = append(out, index)
	}
	return out
}

// darwinRoute is one IPv4 route of a Mac.
type darwinRoute struct {
	prefix netip.Prefix
	iface  string
	// Only connections bound to iface follow it (RTF_IFSCOPE).
	scoped bool
}

// darwinService is what macOS knows of the connection on an interface: its
// name in System Settings and, for a ppp one, its kind (L2TP, PPPoE). A TUN
// that an app made by itself has neither.
type darwinService struct{ name, kind string }

// The interfaces of a TUN mode or a VPN: utun nearly always, ipsec for the
// system's IKEv2, ppp for its L2TP, feth for ZeroTier, tap for OpenVPN's
// Ethernet mode. Cards, bridges and virtual machine networks are named
// otherwise.
var darwinTunnel = regexp.MustCompile(`^(?:utun|ipsec|ppp|feth|tap)[0-9]+$`)

// darwinInternetShare: a tunnel meant for the internet carries more than a
// quarter of all IPv4 addresses, even when it leaves out private networks or
// a whole country. One for a company or a tailnet carries a few /8 at most.
const darwinInternetShare = int64(1) << 30

// darwinTUNAdapter names the tunnel that takes this Mac's connections to the
// internet, or returns "". The default route alone does not tell: a VPN of
// the system owns it, but the TUN mode of mihomo or sing-box leaves it to the
// card and covers it with wide routes (1/8, 2/7, 4/6 … 128/1), and so does
// OpenVPN (0/1 and 128/1).
func darwinTUNAdapter(routes []darwinRoute, services map[string]darwinService) string {
	adapter, most := "", darwinInternetShare
	for iface, addresses := range darwinCarried(routes) {
		if addresses <= most || !darwinTunnel.MatchString(iface) {
			continue
		}
		// PPPoE is how the Mac is online, and an unknown kind may be too.
		if strings.HasPrefix(iface, "ppp") && services[iface].kind != "L2TP" {
			continue
		}
		adapter, most = iface, addresses
	}
	if name := services[adapter].name; name != "" {
		return name
	}
	return adapter
}

// darwinCarried counts the IPv4 addresses each interface carries for
// connections bound to none. An address follows its narrowest route.
func darwinCarried(routes []darwinRoute) map[string]int64 {
	routes = slices.DeleteFunc(slices.Clone(routes), func(r darwinRoute) bool { return r.scoped })
	// Sorted, a prefix comes right before those inside it.
	slices.SortFunc(routes, func(a, b darwinRoute) int { return a.prefix.Compare(b.prefix) })
	carried := map[string]int64{}
	var around []darwinRoute // the routes whose prefix holds this one, widest first
	for _, route := range routes {
		for len(around) > 0 && !around[len(around)-1].prefix.Contains(route.prefix.Addr()) {
			around = around[:len(around)-1]
		}
		addresses := int64(1) << (32 - route.prefix.Bits())
		if len(around) > 0 {
			carried[around[len(around)-1].iface] -= addresses
		}
		carried[route.iface] += addresses
		around = append(around, route)
	}
	return carried
}

// darwinServiceEntry is one entry of the listing: where it is (Setup or
// State), the service, what it describes, and its values.
var darwinServiceEntry = regexp.MustCompile(`(?ms)^  (\w+):/Network/Service/([^/\n]+)(/\w+)? : <dictionary> \{\n(.*?)^  \}$`)

// darwinServices reads scutil's listing of the network services, by the
// interface each one runs on.
func darwinServices(listing string) map[string]darwinService {
	ifaces, names, kinds := map[string]string{}, map[string]string{}, map[string]string{}
	for _, entry := range darwinServiceEntry.FindAllStringSubmatch(listing, -1) {
		service, values := entry[2], entry[4]
		switch entry[1] + entry[3] {
		case "State/IPv4":
			ifaces[service] = darwinServiceValue(values, "InterfaceName")
		case "Setup":
			names[service] = darwinServiceValue(values, "UserDefinedName")
		case "Setup/Interface":
			kinds[service] = darwinServiceValue(values, "SubType")
		}
	}
	services := map[string]darwinService{}
	for service, iface := range ifaces {
		if known := (darwinService{names[service], kinds[service]}); iface != "" && known != (darwinService{}) {
			services[iface] = known
		}
	}
	return services
}

// darwinServiceValue is a value of an entry itself: those nested in it are
// indented further.
func darwinServiceValue(values, name string) string {
	for line := range strings.Lines(values) {
		if value, ok := strings.CutPrefix(line, "    "+name+" : "); ok {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
