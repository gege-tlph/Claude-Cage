//go:build !windows && !linux

package managedproxy

import (
	"net"
	"syscall"
)

// bindControl: the relay runs only on Windows and Linux (#777, #1163); the
// source address alone is set elsewhere.
func bindControl(*net.Interface) func(network, address string, c syscall.RawConn) error {
	return nil
}
