//go:build !windows

package managedproxy

import "net"

// localInterfaceAddrs lists this machine's addresses.
var localInterfaceAddrs = net.InterfaceAddrs

// hostInterfaces is netHostInterfaces.
var hostInterfaces = netHostInterfaces
