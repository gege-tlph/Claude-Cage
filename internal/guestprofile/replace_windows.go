package guestprofile

import (
	"errors"

	"golang.org/x/sys/windows"
)

// replaceBusy reports that Windows refused to replace guest-profile.json
// because another process holds it open without delete sharing: a virus
// scanner or the search indexer reading the file just written. It reads as
// access denied or a sharing violation and passes within moments.
func replaceBusy(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}
