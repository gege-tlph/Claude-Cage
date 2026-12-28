package host

import (
	"strings"

	"golang.org/x/sys/unix"
)

func unsupportedVolume(dir string) string {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return ""
	}
	return unsupportedMacVolume(unix.ByteSliceToString(st.Fstypename[:]), st.Fssubtype, st.Flags&unix.MNT_LOCAL != 0)
}

// unsupportedMacVolume judges a volume by what statfs says of it. macOS only
// reads NTFS; the drivers that also write it have NTFS in their names
// (ufsd_NTFS, tuxera_ntfs) and keep no private permissions either.
func unsupportedMacVolume(fs string, subtype uint32, local bool) string {
	const fat32 = 2 // 0 is FAT12, 1 is FAT16
	switch fs = strings.ToLower(fs); {
	case fs == "exfat":
		return "exFAT"
	case fs == "msdos" && subtype == fat32:
		return "FAT32"
	case fs == "msdos":
		return "FAT"
	case strings.Contains(fs, "ntfs"):
		return "NTFS"
	case !local:
		return VolumeNetwork
	}
	return ""
}
