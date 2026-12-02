package managedproxy

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// HostTUNActive reports whether a virtual adapter carries this computer's
// IPv4 default route (0.0.0.0/0, or the 0.0.0.0/1 + 128.0.0.0/1 pair TUN modes
// install): another proxy app's TUN mode is on. Its stack then answers or
// drops the core's connections through the physical adapter, and TCP nodes
// time out (#614). Hardware adapters, PPP links and Hyper-V switches do not
// count.
func HostTUNActive() bool {
	var table *windows.MibIpForwardTable2
	if windows.GetIpForwardTable2(windows.AF_INET, &table) != nil || table == nil {
		return false
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))
	checked := map[uint32]bool{}
	for _, route := range table.Rows() {
		if route.DestinationPrefix.Prefix.Family != windows.AF_INET || route.DestinationPrefix.PrefixLength > 1 ||
			route.Loopback != 0 || checked[route.InterfaceIndex] {
			continue
		}
		checked[route.InterfaceIndex] = true
		row := windows.MibIfRow2{InterfaceIndex: route.InterfaceIndex}
		if windows.GetIfEntry2Ex(windows.MibIfEntryNormalWithoutStatistics, &row) != nil ||
			row.OperStatus != windows.IfOperStatusUp || row.InterfaceAndOperStatusFlags&windowsHardwareInterface != 0 ||
			row.Type == windows.IF_TYPE_PPP {
			continue
		}
		if strings.HasPrefix(windows.UTF16ToString(row.Description[:]), "Hyper-V Virtual Ethernet") {
			continue
		}
		return true
	}
	return false
}
