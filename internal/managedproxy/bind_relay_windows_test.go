package managedproxy

import (
	"net"
	"os"

	"golang.org/x/sys/windows"
)

func qualifyingDialError() error {
	return &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connectex", windows.WSAEADDRNOTAVAIL)}
}
