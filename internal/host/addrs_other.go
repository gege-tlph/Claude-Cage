//go:build !windows

package host

import "net"

// InterfaceAddrs lists this machine's addresses.
func InterfaceAddrs() ([]net.Addr, error) { return net.InterfaceAddrs() }
