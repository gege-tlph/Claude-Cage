package managedproxy

import (
	"context"
	"errors"
	"net"
	"slices"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"golang.org/x/sys/windows"
)

var unicastAddrs = host.InterfaceAddrs

// localInterfaceAddrs lists this machine's addresses, read fresh on every
// call. When the address table cannot be read or is empty, the standard list
// decides: without one, a node on this machine would pass as a remote node.
var localInterfaceAddrs = func() ([]net.Addr, error) {
	if addrs, err := unicastAddrs(); err == nil && len(addrs) > 0 {
		return addrs, nil
	}
	return net.InterfaceAddrs()
}

// hostInterfaces is netHostInterfaces from one read of the adapter list:
// net.Interfaces and every Interface.Addrs each read the whole list again.
var hostInterfaces = func() ([]net.Interface, func(net.Interface) ([]net.Addr, error), error) {
	interfaces, addrs, err := windowsHostInterfaces()
	if err != nil || len(interfaces) == 0 {
		return netHostInterfaces()
	}
	return interfaces, func(iface net.Interface) ([]net.Addr, error) { return addrs[iface.Index], nil }, nil
}

// windowsHostInterfaces returns the interfaces net.Interfaces does, with
// their index, name and up, running and loopback flags only, and their
// unicast addresses by index.
func windowsHostInterfaces() ([]net.Interface, map[int][]net.Addr, error) {
	first, err := readWindowsAdapters(context.Background())
	if err != nil {
		return nil, nil, err
	}
	var interfaces []net.Interface
	addrs := map[int][]net.Addr{}
	for adapter := first; adapter != nil; adapter = adapter.Next {
		iface := net.Interface{Index: int(adapter.IfIndex), Name: windows.UTF16PtrToString(adapter.FriendlyName)}
		if iface.Index == 0 { // An adapter without IPv4.
			iface.Index = int(adapter.Ipv6IfIndex)
		}
		if adapter.OperStatus == windows.IfOperStatusUp {
			iface.Flags |= net.FlagUp | net.FlagRunning
		}
		if adapter.IfType == windows.IF_TYPE_SOFTWARE_LOOPBACK {
			iface.Flags |= net.FlagLoopback
		}
		interfaces = append(interfaces, iface)
		for address := adapter.FirstUnicastAddress; address != nil; address = address.Next {
			ip := slices.Clone(address.Address.IP())
			if ip == nil {
				return nil, nil, errors.New("unknown address family in the adapter list")
			}
			addrs[iface.Index] = append(addrs[iface.Index], &net.IPNet{IP: ip, Mask: net.CIDRMask(int(address.OnLinkPrefixLength), len(ip)*8)})
		}
	}
	return interfaces, addrs, nil
}
