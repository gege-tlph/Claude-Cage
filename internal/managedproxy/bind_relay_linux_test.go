package managedproxy

import (
	"net"
	"os"
)

func qualifyingDialError() error {
	return &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}
}
