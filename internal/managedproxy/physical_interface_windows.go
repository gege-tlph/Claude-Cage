package managedproxy

import (
	"context"
	"errors"
	"runtime"
	"time"
	"unsafe"

	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"golang.org/x/sys/windows"
)

const windowsHardwareInterface = 1 << 0 // MIB_IF_ROW2.InterfaceAndOperStatusFlags.HardwareInterface

// Only virtual adapters (a Windows VM, a cloud host) also end here. A new
// value each time: the workbench completes a failure for the job it ends.
func errNoWindowsInterface() error {
	return usererror.Because("原因是找不到可用的 IPv4 出口网卡", "连接以太网、Wi-Fi 或 PPPoE 宽带后重试", nil)
}

func windowsPhysicalInterface(ctx context.Context) (string, error) {
	// IP Helper calls are synchronous. Check the deadline between calls and
	// reject late results when a call returns.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	adapters, err := windowsPhysicalAdapters(ctx)
	if err != nil {
		return "", usererror.Because("原因是读不出 Windows 的网卡信息", "重试", err)
	}
	if err := ctx.Err(); err != nil {
		return "", usererror.Because("原因是查询 Windows 网卡超时（10 秒）", "重试", err)
	}
	if len(adapters) == 0 {
		return "", errNoWindowsInterface()
	}
	var table *windows.MibIpForwardTable2
	if err := windows.GetIpForwardTable2(windows.AF_INET, &table); err != nil {
		return "", usererror.Because("原因是读不出 Windows 的 IPv4 路由", "重试", err)
	}
	if table == nil {
		return "", errNoWindowsInterface()
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))
	if err := ctx.Err(); err != nil {
		return "", usererror.Because("原因是查询 Windows IPv4 路由超时（10 秒）", "重试", err)
	}
	name := selectWindowsPhysicalInterface(adapters, table.Rows())
	if name == "" {
		return "", errNoWindowsInterface()
	}
	return name, nil
}

func windowsPhysicalAdapters(ctx context.Context) (map[uint32]windowsPhysicalAdapter, error) {
	list, err := windowsAdapterInfos(ctx)
	if err != nil {
		return nil, err
	}
	// The automatic choice sees connected adapters only, as before D31.
	var up []windowsAdapterInfo
	for _, a := range list {
		if a.up {
			up = append(up, a)
		}
	}
	return windowsUplinkAdapters(up), nil
}

// skipAdapterDNSInfo is GAA_FLAG_SKIP_DNS_INFO: it leaves out the DNS suffixes,
// which nothing here reads. Windows asks its DNS service for them, and that is
// most of what a call costs.
const skipAdapterDNSInfo = 0x800

var getAdaptersAddresses = windows.GetAdaptersAddresses

// readWindowsAdapters returns the first of the adapters the IP Helper
// reports, connected or not, with their unicast addresses; nil without any.
func readWindowsAdapters(ctx context.Context) (*windows.IpAdapterAddresses, error) {
	size := uint32(15000) // Recommended initial buffer for GetAdaptersAddresses.
	flags := uint32(windows.GAA_FLAG_SKIP_ANYCAST | windows.GAA_FLAG_SKIP_MULTICAST | windows.GAA_FLAG_SKIP_DNS_SERVER | skipAdapterDNSInfo)
	for attempts := 0; ; attempts++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		buffer := make([]byte, size)
		first := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buffer[0]))
		// AF_UNSPEC also lists hardware adapters whose IPv4 binding moved to a
		// Hyper-V external switch; IPv4 eligibility is checked per adapter.
		err := getAdaptersAddresses(windows.AF_UNSPEC, flags, 0, first, &size)
		if errors.Is(err, windows.ERROR_BUFFER_OVERFLOW) && size > uint32(len(buffer)) && attempts < 3 {
			continue
		}
		if errors.Is(err, windows.ERROR_NO_DATA) {
			return nil, nil
		}
		if err == nil {
			return first, nil
		}
		if flags&skipAdapterDNSInfo == 0 {
			return nil, err
		}
		// A Windows version may refuse the flag.
		flags &^= skipAdapterDNSInfo
		size = max(size, 15000)
	}
}

// windowsAdapterInfos reads every adapter the IP Helper reports, connected
// or not; up tells which are.
func windowsAdapterInfos(ctx context.Context) ([]windowsAdapterInfo, error) {
	first, err := readWindowsAdapters(ctx)
	if err != nil {
		return nil, err
	}
	var list []windowsAdapterInfo
	var pppoeConnections map[string]bool
	for adapter := first; adapter != nil; adapter = adapter.Next {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if adapter.IfIndex == 0 {
			continue
		}
		row := windows.MibIfRow2{InterfaceIndex: adapter.IfIndex}
		// WithoutStatistics avoids asking the driver for counters that we do not need.
		if err := windows.GetIfEntry2Ex(windows.MibIfEntryNormalWithoutStatistics, &row); err != nil {
			continue
		}
		address := preferredWindowsIPv4(adapter.FirstUnicastAddress)
		info := windowsAdapterInfo{
			index:    adapter.IfIndex,
			metric:   adapter.Ipv4Metric,
			hardware: row.InterfaceAndOperStatusFlags&windowsHardwareInterface != 0,
			up:       adapter.OperStatus == windows.IfOperStatusUp && row.OperStatus == windows.IfOperStatusUp,
			ipv4:     address != "",
			address:  address,
		}
		if n := min(int(adapter.PhysicalAddressLength), len(adapter.PhysicalAddress)); n > 0 {
			info.mac = append([]byte(nil), adapter.PhysicalAddress[:n]...)
		}
		if adapter.FriendlyName != nil {
			info.name = windows.UTF16PtrToString(adapter.FriendlyName)
		}
		if adapter.Description != nil {
			info.description = windows.UTF16PtrToString(adapter.Description)
		}
		// VPNs use IF_TYPE_PPP too; RAS tells a PPPoE dial-up connection apart.
		if row.Type == windows.IF_TYPE_PPP && info.ipv4 && info.up {
			if pppoeConnections == nil {
				pppoeConnections = windowsPPPoEConnections(ctx)
			}
			info.pppoe = pppoeConnections[info.name]
		}
		list = append(list, info)
	}
	runtime.KeepAlive(first)
	return list, nil
}

// preferredWindowsIPv4 is the first preferred, routable IPv4 address.
func preferredWindowsIPv4(first *windows.IpAdapterUnicastAddress) string {
	for address := first; address != nil; address = address.Next {
		if address.DadState != windows.IpDadStatePreferred || address.Address.Sockaddr == nil {
			continue
		}
		ip := address.Address.IP()
		if ip.To4() != nil && !ip.IsLinkLocalUnicast() && !ip.IsLoopback() && !ip.IsUnspecified() {
			return ip.To4().String()
		}
	}
	return ""
}

// listWindowsInterfaces is the card list of the network settings (D31): the
// adapters the automatic choice accepts, and hardware adapters that are
// not connected or have no IPv4.
func listWindowsInterfaces(ctx context.Context) ([]PhysicalNIC, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	list, err := windowsAdapterInfos(ctx)
	if err != nil {
		return nil, usererror.Because("原因是读不出 Windows 的网卡信息", "重试", err)
	}
	var up []windowsAdapterInfo
	for _, a := range list {
		if a.up {
			up = append(up, a)
		}
	}
	accepted := windowsUplinkAdapters(up)
	routed := map[uint32]bool{}
	var table *windows.MibIpForwardTable2
	if windows.GetIpForwardTable2(windows.AF_INET, &table) == nil && table != nil {
		routed = windowsDefaultRouted(accepted, table.Rows())
		windows.FreeMibTable(unsafe.Pointer(table))
	}
	return windowsListedInterfaces(list, accepted, routed), nil
}

// windowsDefaultRouted marks the adapters with an IPv4 default route the
// automatic choice would count (selectWindowsPhysicalInterface).
func windowsDefaultRouted(adapters map[uint32]windowsPhysicalAdapter, routes []windows.MibIpForwardRow2) map[uint32]bool {
	routed := map[uint32]bool{}
	for _, route := range routes {
		adapter, ok := adapters[route.InterfaceIndex]
		if !ok || route.DestinationPrefix.Prefix.Family != windows.AF_INET || route.DestinationPrefix.PrefixLength != 0 ||
			route.NextHop.Family != windows.AF_INET || route.Loopback != 0 {
			continue
		}
		nextHop := (*windows.RawSockaddrInet4)(unsafe.Pointer(&route.NextHop))
		if nextHop.Addr == [4]byte{} && !adapter.pppoe {
			continue
		}
		routed[route.InterfaceIndex] = true
	}
	return routed
}

func selectWindowsPhysicalInterface(adapters map[uint32]windowsPhysicalAdapter, routes []windows.MibIpForwardRow2) string {
	// windowsUplinkAdapters kept only what counts as physical on this machine
	// and carries IPv4.
	candidates := map[uint32]*uplink{}
	for index, adapter := range adapters {
		candidates[index] = &uplink{Name: adapter.name, Physical: true, IPv4: true, Order: index}
	}
	for _, route := range routes {
		c := candidates[route.InterfaceIndex]
		if c == nil || route.DestinationPrefix.Prefix.Family != windows.AF_INET || route.DestinationPrefix.PrefixLength != 0 ||
			route.NextHop.Family != windows.AF_INET || route.Loopback != 0 {
			continue
		}
		nextHop := (*windows.RawSockaddrInet4)(unsafe.Pointer(&route.NextHop))
		// A PPPoE default route is on-link: traffic goes to the peer directly.
		if nextHop.Addr == [4]byte{} && !adapters[route.InterfaceIndex].pppoe {
			continue
		}
		metric := uint64(route.Metric) + uint64(adapters[route.InterfaceIndex].metric)
		if !c.Routed || metric < c.Metric {
			c.Routed, c.Metric = true, metric
		}
	}
	name, _ := bestUplink(candidates)
	return name
}
