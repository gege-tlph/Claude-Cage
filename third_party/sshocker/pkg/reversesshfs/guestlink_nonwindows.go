//go:build !windows

package reversesshfs

import "os"

func (h *rootedHandlers) guestLinkTarget(string, os.FileInfo) (string, bool, error) {
	return "", false, nil
}

func rejectGuestLinkFile(*os.File, os.FileInfo) error { return nil }

func presentGuestLinks(*os.File, []os.FileInfo) error { return nil }
