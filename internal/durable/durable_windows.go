package durable

import (
	"errors"

	"golang.org/x/sys/windows"
)

func syncDir(string) error { return nil }

// replaceBusy: another open handle refused the replacement for now.
func replaceBusy(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}
