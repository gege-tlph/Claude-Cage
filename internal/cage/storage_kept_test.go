package cage

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

func everyCopy(string) bool { return true }

// moveStorageForTest moves the storage to dir and puts a download beside it,
// as the image cache is.
func moveStorageForTest(t *testing.T, profile, dir string) {
	t.Helper()
	if _, err := MoveStorage(context.Background(), profile, dir, storageExpectation(t, profile), nil); err != nil {
		t.Fatal(err)
	}
	writeStorageFixture(t, filepath.Join(dir, "cache", "lima", "image"), []byte("download"))
}

// movedTwiceForTest is an environment moved out of the profile and then on, so
// that each move left a copy.
func movedTwiceForTest(t *testing.T) (profile, first, second string) {
	t.Helper()
	profile, root := newStorageFixture(t)
	writeStorageFixture(t, filepath.Join(profile, "state", "lima", "vm", "disk"), []byte("environment"))
	first, second = filepath.Join(root, "first"), filepath.Join(root, "second")
	moveStorageForTest(t, profile, first)
	moveStorageForTest(t, profile, second)
	return profile, first, second
}

func keptStorageForTest(t *testing.T, profile string) []string {
	t.Helper()
	names, err := KeptStorage(profile)
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func assertGone(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("%s is still there (%v)", path, err)
		}
	}
}

// The copies every move left go; the storage in use and the downloads beside a
// former one stay, and the record no longer names a copy.
func TestRemoveKeptStorageTakesTheCopiesOfMoves(t *testing.T) {
	profile, first, second := movedTwiceForTest(t)
	names := keptStorageForTest(t, profile)
	if len(names) != 2 || !strings.HasPrefix(names[0], backupPrefix) || !sameStoragePath(names[1], first) {
		t.Fatalf("copies: %q", names)
	}
	left, err := RemoveKeptStorage(profile, everyCopy, host.RemoveAllWritable)
	if err != nil || len(left) != 0 {
		t.Fatalf("left %q, %v", left, err)
	}
	assertGone(t, filepath.Join(profile, names[0]), filepath.Join(first, "state"), filepath.Join(first, storageMarker))
	assertStorageFile(t, filepath.Join(first, "cache", "lima", "image"), []byte("download"))
	assertStorageFile(t, filepath.Join(profile, "state", "lima", "vm", "disk"), []byte("environment"))
	loc, err := GetStorageLocation(profile)
	if err != nil || !sameStoragePath(loc.Directory, second) || loc.Backup != "" || len(keptStorageForTest(t, profile)) != 0 {
		t.Fatalf("location afterwards: %+v, %v", loc, err)
	}
}

// Only the chosen copies go.
func TestRemoveKeptStorageLeavesWhatIsNotChosen(t *testing.T) {
	profile, first, _ := movedTwiceForTest(t)
	inProfile := keptStorageForTest(t, profile)[0]
	if left, err := RemoveKeptStorage(profile, func(name string) bool { return name == inProfile }, host.RemoveAllWritable); err != nil || len(left) != 0 {
		t.Fatal(left, err)
	}
	assertGone(t, filepath.Join(profile, inProfile))
	assertStorageFile(t, filepath.Join(first, "state", "lima", "vm", "disk"), []byte("environment"))
	if names := keptStorageForTest(t, profile); len(names) != 1 || !sameStoragePath(names[0], first) {
		t.Fatalf("copies afterwards: %q", names)
	}
}

// A former folder that another environment uses by now, one without its
// marker and one on a disk that is away are left, named and kept on record.
func TestRemoveKeptStorageLeavesWhatIsNotItsOwn(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, profile, first string) string{
		"given to another environment": func(t *testing.T, _, first string) string {
			marker := filepath.Join(first, storageMarker)
			if err := os.WriteFile(marker, []byte(strings.Repeat("a", 32)), 0600); err != nil {
				t.Fatal(err)
			}
			later := time.Now().Add(time.Hour)
			if err := os.Chtimes(marker, later, later); err != nil {
				t.Fatal(err)
			}
			return first
		},
		"without its marker": func(t *testing.T, _, first string) string {
			if err := os.Remove(filepath.Join(first, storageMarker)); err != nil {
				t.Fatal(err)
			}
			return first
		},
		"disk away": func(t *testing.T, profile, first string) string {
			away := "/mnt/cage-disk-that-is-away/environment"
			if runtime.GOOS == "windows" {
				away = ""
				for letter := 'Z'; letter > 'C' && away == ""; letter-- {
					if _, err := os.Stat(string(letter) + `:\`); os.IsNotExist(err) {
						away = string(letter) + `:\environment`
					}
				}
			}
			record, err := readStorageRecord(profile)
			if err != nil || away == "" {
				t.Fatal(err)
			}
			for i, dir := range record.Backups {
				if sameStoragePath(dir, first) {
					record.Backups[i] = away
				}
			}
			if err := writeStorageJSON(filepath.Join(profile, locationFile), record); err != nil {
				t.Fatal(err)
			}
			return away
		},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "disk away" && runtime.GOOS == "darwin" {
				t.Skip("/mnt is not where macOS mounts disks")
			}
			profile, first, _ := movedTwiceForTest(t)
			kept := change(t, profile, first)
			left, err := RemoveKeptStorage(profile, everyCopy, host.RemoveAllWritable)
			if err != nil || len(left) != 1 || !sameStoragePath(left[0], kept) {
				t.Fatalf("left %q, %v", left, err)
			}
			assertStorageFile(t, filepath.Join(first, "state", "lima", "vm", "disk"), []byte("environment"))
			if names := keptStorageForTest(t, profile); len(names) != 1 || !sameStoragePath(names[0], kept) {
				t.Fatalf("copies afterwards: %q", names)
			}
		})
	}
}

// What a reset set aside goes with the storage its record leads to, copies of
// earlier moves included. A link in it is not followed.
func TestRemoveKeptStorageTakesWhatResetsSetAside(t *testing.T) {
	profile, first, second := movedTwiceForTest(t)
	archive, err := ResetStorage(profile)
	if err != nil {
		t.Fatal(err)
	}
	writeStorageFixture(t, filepath.Join(profile, "state", "lima", "vm", "disk"), []byte("new environment"))
	if names := keptStorageForTest(t, profile); !slices.Equal(names, []string{filepath.Base(archive)}) {
		t.Fatalf("copies: %q", names)
	}
	left, err := RemoveKeptStorage(profile, everyCopy, host.RemoveAllWritable)
	if err != nil || len(left) != 0 {
		t.Fatalf("left %q, %v", left, err)
	}
	assertGone(t, archive, filepath.Join(first, "state"), filepath.Join(second, "state"))
	assertStorageFile(t, filepath.Join(second, "cache", "lima", "image"), []byte("download"))
	assertStorageFile(t, filepath.Join(profile, "state", "lima", "vm", "disk"), []byte("new environment"))
}

// The records a reset set aside stay as long as something they lead to does:
// a later deletion can still find it.
func TestRemoveKeptStorageKeepsTheRecordOfWhatIsLeft(t *testing.T) {
	profile, first, second := movedTwiceForTest(t)
	archive, err := ResetStorage(profile)
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(second, storageMarker)
	id, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte(strings.Repeat("b", 32)), 0600); err != nil {
		t.Fatal(err)
	}
	left, err := RemoveKeptStorage(profile, everyCopy, host.RemoveAllWritable)
	if err != nil || len(left) != 1 || !sameStoragePath(left[0], second) {
		t.Fatalf("left %q, %v", left, err)
	}
	assertGone(t, filepath.Join(first, "state"), filepath.Join(archive, "state"))
	assertStorageFile(t, filepath.Join(second, "state", "lima", "vm", "disk"), []byte("environment"))
	if err := os.WriteFile(marker, id, 0600); err != nil {
		t.Fatal(err)
	}
	if left, err = RemoveKeptStorage(profile, everyCopy, host.RemoveAllWritable); err != nil || len(left) != 0 {
		t.Fatalf("left later %q, %v", left, err)
	}
	assertGone(t, archive, filepath.Join(second, "state"))
}

// A storage folder linked by hand has no record that says whose it is.
func TestRemoveKeptStorageLeavesAFolderLinkedByHand(t *testing.T) {
	profile, root := newStorageFixture(t)
	target := filepath.Join(root, "by-hand", "state")
	writeStorageFixture(t, filepath.Join(target, "lima", "vm", "disk"), []byte("environment"))
	if err := linkStorage(filepath.Join(profile, "state"), target); err != nil {
		t.Fatal(err)
	}
	archive, err := ResetStorage(profile)
	if err != nil {
		t.Fatal(err)
	}
	left, err := RemoveKeptStorage(profile, everyCopy, host.RemoveAllWritable)
	if err != nil || len(left) != 1 || !sameStoragePath(left[0], target) {
		t.Fatalf("left %q, %v", left, err)
	}
	assertStorageFile(t, filepath.Join(target, "lima", "vm", "disk"), []byte("environment"))
	assertGone(t, filepath.Join(archive, "state"))
}
