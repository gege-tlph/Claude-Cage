package managedproxy

import (
	"context"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// HostTUNAdapter names the adapter of another proxy app's TUN mode or a
// full-tunnel VPN: an Up adapter, not an uplink, that carries this computer's
// IPv4 default route. Its stack then takes the core's connections through the
// physical adapter, and TCP nodes time out (#614). "" when there is none or
// the adapters cannot be read.
func HostTUNAdapter() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	uplinks, err := windowsPhysicalAdapters(ctx)
	if err != nil {
		return ""
	}
	var table *windows.MibIpForwardTable2
	if windows.GetIpForwardTable2(windows.AF_INET, &table) != nil || table == nil {
		return ""
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))
	var routed []uint32
	for _, route := range table.Rows() {
		if route.DestinationPrefix.Prefix.Family == windows.AF_INET && route.DestinationPrefix.PrefixLength <= 1 && route.Loopback == 0 {
			routed = append(routed, route.InterfaceIndex)
		}
	}
	for _, index := range tunRouteInterfaces(uplinks, routed) {
		row := windows.MibIfRow2{InterfaceIndex: index}
		if windows.GetIfEntry2Ex(windows.MibIfEntryNormalWithoutStatistics, &row) != nil || row.OperStatus != windows.IfOperStatusUp {
			continue
		}
		if name := windows.UTF16ToString(row.Alias[:]); name != "" {
			return name
		}
		return windows.UTF16ToString(row.Description[:])
	}
	return ""
}
