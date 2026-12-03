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

// bindRelaySupported: the relay mode exists on this platform (#777, #1163).
const bindRelaySupported = false

func bindRelayFailureQualifies(error) bool { return false }
