package managedproxy

import (
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

// bindControl pins a socket to iface the way the core does (SO_BINDTODEVICE),
// with the source address set by the dialer as well (#777, #1163).
func bindControl(iface *net.Interface) func(network, address string, c syscall.RawConn) error {
	return func(_, _ string, c syscall.RawConn) error {
		var opErr error
		err := c.Control(func(fd uintptr) {
			opErr = unix.BindToDevice(int(fd), iface.Name)
		})
		if err != nil {
			return err
		}
		return opErr
	}
}

// bindRelaySupported: the relay mode exists on this platform (#777, #1163).
const bindRelaySupported = true

// bindRelayFailureQualifies: the device-bound dial timed out, as #1163
// reports on single-interface hosts.
func bindRelayFailureQualifies(err error) bool {
	return dialTimedOut(err)
}
