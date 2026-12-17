//go:build !windows

package vm

import "os"

// openConsole opens the serial log for reading; an open file does not keep
// it from being removed here.
func openConsole(path string) (*os.File, error) { return os.Open(path) }
