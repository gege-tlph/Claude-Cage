package managedproxy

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
