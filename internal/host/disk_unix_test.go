//go:build !windows

package host

import (
	"testing"

	"golang.org/x/sys/unix"
)

// /proc and the automounter's folder of a Mac report no size, like a WebDAV
// volume. That is not a disk without free space.
func TestFreeGiBWithoutASize(t *testing.T) {
	checked := false
	for _, dir := range []string{"/proc", "/System/Volumes/Data/home"} {
		var st unix.Statfs_t
		if err := unix.Statfs(dir, &st); err != nil || st.Blocks != 0 {
			continue
		}
		checked = true
		if free, ok := FreeGiB(dir); ok {
			t.Errorf("%s: %d GiB free, want unknown", dir, free)
		}
	}
	if !checked {
		t.Skip("every volume here reports its size")
	}
}
