package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnsupportedMacVolume(t *testing.T) {
	for _, tc := range []struct {
		fs      string
		subtype uint32
		local   bool
		want    string
	}{
		{"apfs", 1, true, ""},
		{"hfs", 0, true, ""}, // works when the whole virtual disk fits on it
		{"exfat", 0, true, "exFAT"},
		{"msdos", 0, true, "FAT"},
		{"msdos", 1, true, "FAT"},
		{"msdos", 2, true, "FAT32"},
		{"ntfs", 0, true, "NTFS"},
		{"ufsd_NTFS", 0, true, "NTFS"},
		{"tuxera_ntfs", 0, true, "NTFS"},
		{"smbfs", 0, false, VolumeNetwork},
		{"nfs", 0, false, VolumeNetwork},
		{"afpfs", 0, false, VolumeNetwork},
		{"webdav", 0, false, VolumeNetwork},
		{"macfuse", 0, false, VolumeNetwork}, // sshfs, rclone
	} {
		if got := unsupportedMacVolume(tc.fs, tc.subtype, tc.local); got != tc.want {
			t.Errorf("%s, subtype %d, local %v: %q, want %q", tc.fs, tc.subtype, tc.local, got, tc.want)
		}
	}
}

// The volume of an environment moved to another disk is read through the
// profile's link (state -> the other disk), also before Lima made its folder.
// Native QA mounts the volumes, for example images from hdiutil, and lists
// them with what each one is called: "exFAT=/tmp/a:network=/tmp/b:=/tmp/c".
func TestUnsupportedVolumeThroughALink(t *testing.T) {
	volumes := "=" + t.TempDir() // the disk of a Mac itself
	if listed := os.Getenv("CAGE_TEST_VOLUMES"); listed != "" {
		volumes += string(filepath.ListSeparator) + listed
	}
	for _, volume := range filepath.SplitList(volumes) {
		want, dir, ok := strings.Cut(volume, "=")
		if !ok {
			t.Fatalf("no name for %q", volume)
		}
		link := filepath.Join(t.TempDir(), "state")
		if err := os.Symlink(dir, link); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{dir, filepath.Join(dir, "cage-qa-absent", "lima"), link, filepath.Join(link, "cage-qa-absent", "lima")} {
			if got := UnsupportedVolume(path); got != want {
				t.Errorf("%s: %q, want %q", path, got, want)
			}
		}
	}
}
