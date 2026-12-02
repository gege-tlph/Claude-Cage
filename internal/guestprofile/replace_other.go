//go:build !windows

package guestprofile

// replaceBusy is false here: a rename replaces a file another process holds
// open.
func replaceBusy(error) bool { return false }
