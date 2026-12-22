//go:build !windows

package host

import "golang.org/x/sys/unix"

// statfsFreeGiB is the space free for an unprivileged user on dir's file
// system. One that does not report its size, as a WebDAV volume may, is not
// full: its free space is unknown.
func statfsFreeGiB(dir string) (int, bool) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir+"/.", &st); err != nil || st.Blocks == 0 {
		return 0, false
	}
	return int(uint64(st.Bavail) * blockSize(&st) >> 30), true
}
