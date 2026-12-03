package managedproxy

import (
	"encoding/binary"
	"net"
	"syscall"

	"golang.org/x/sys/windows"
)

// ipUnicastIF is IP_UNICAST_IF (ws2ipdef.h): for IPv4 it takes the
// interface index in network byte order.
const ipUnicastIF = 31

// bindControl pins a socket to iface the way the core does, with the source
// address set by the dialer as well (the relay's whole point, #777).
func bindControl(iface *net.Interface) func(network, address string, c syscall.RawConn) error {
	return func(_, _ string, c syscall.RawConn) error {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(iface.Index))
		value := int(binary.LittleEndian.Uint32(b[:]))
		var opErr error
		err := c.Control(func(fd uintptr) {
			opErr = windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IP, ipUnicastIF, value)
		})
		if err != nil {
			return err
		}
		return opErr
	}
}

// bindRelaySupported: the relay mode exists on this platform (#777, #1163).
const bindRelaySupported = true
