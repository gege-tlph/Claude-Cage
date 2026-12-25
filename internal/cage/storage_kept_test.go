package cage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

var diskForTest = filepath.Join("lima", "vm", "disk")

func moveStorageForTest(t *testing.T, profile, dir string) {
	t.Helper()
	if _, err := MoveStorage(context.Background(), profile, dir, storageExpectation(t, profile), nil); err != nil {
		t.Fatal(err)
	}
}

// movedForTest is an environment moved to each of the folders in turn, with a
// download beside every one, as the image cache is.
func movedForTest(t *testing.T, names ...string) (profile string, dirs []string) {
	t.Helper()
	profile, root := newStorageFixture(t)
	volumeForTest(t, "")
	writeStorageFixture(t, filepath.Join(profile, "state", diskForTest), []byte("environment"))
	for _, name := range names {
		dir := filepath.Join(root, name)
		moveStorageForTest(t, profile, dir)
		writeStorageFixture(t, filepath.Join(dir, "cache", "lima", "image"), []byte("download"))
		dirs = append(dirs, dir)
	}
	return profile, dirs
}

// volumeForTest makes every folder be on this volume; "" is a system that
// cannot tell.
func volumeForTest(t *testing.T, volume string) {
	t.Helper()
	previous := volumeOfStorage
	t.Cleanup(func() { volumeOfStorage = previous })
	volumeOfStorage = func(string) string { return volume }
}

func emptyForTest(t *testing.T, dir string) {
	t.Helper()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
}

func resetForTest(t *testing.T, profile string) (archive string) {
	t.Helper()
	archive, err := ResetStorage(profile)
	if err != nil {
		t.Fatal(err)
	}
	return archive
}

func keptForTest(t *testing.T, profile string) []string {
	t.Helper()
	names, err := KeptStorage(profile)
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// removeKeptForTest deletes names, or all copies there are now, and expects
// left to be these folders.
func removeKeptForTest(t *testing.T, profile string, names []string, left ...string) {
	t.Helper()
	if names == nil {
		names = keptForTest(t, profile)
	}
	got, err := RemoveKeptStorage(profile, names, host.RemoveAllWritable)
	if err != nil || !slices.Equal(got, left) {
		t.Fatalf("left %q, not %q (%v)", got, left, err)
	}
}

func assertGone(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("%s is still there (%v)", path, err)
		}
	}
}

func assertDisk(t *testing.T, storage, want string) {
	t.Helper()
	assertStorageFile(t, filepath.Join(storage, "state", diskForTest), []byte(want))
}

// The copies every move left go; the storage in use and the downloads beside a
// former one stay, and the record no longer names a copy.
func TestRemoveKeptStorageTakesTheCopiesOfMoves(t *testing.T) {
	profile, dirs := movedForTest(t, "first", "second", "third")
	names := keptForTest(t, profile)
	if len(names) != 3 || !strings.HasPrefix(names[0], backupPrefix) {
		t.Fatalf("copies: %q", names)
	}
	removeKeptForTest(t, profile, names)
	assertGone(t, filepath.Join(profile, names[0]))
	for _, dir := range dirs[:2] {
		assertGone(t, filepath.Join(dir, "state"), filepath.Join(dir, storageMarker))
		assertStorageFile(t, filepath.Join(dir, "cache", "lima", "image"), []byte("download"))
	}
	assertDisk(t, profile, "environment")
	loc, err := GetStorageLocation(profile)
	if err != nil || !sameStoragePath(loc.Directory, dirs[2]) || loc.Backup != "" || len(keptForTest(t, profile)) != 0 {
		t.Fatalf("location afterwards: %+v, %v", loc, err)
	}
}

// Only the copies named go, and the others are still known afterwards.
func TestRemoveKeptStorageLeavesWhatIsNotNamed(t *testing.T) {
	profile, dirs := movedForTest(t, "first", "second", "third")
	names := keptForTest(t, profile)
	removeKeptForTest(t, profile, names[:2])
	assertGone(t, filepath.Join(profile, names[0]), filepath.Join(dirs[0], "state"))
	assertDisk(t, dirs[1], "environment")
	if now := keptForTest(t, profile); !slices.Equal(now, names[2:]) {
		t.Fatalf("copies afterwards: %q", now)
	}
	removeKeptForTest(t, profile, nil)
	assertGone(t, filepath.Join(dirs[1], "state"))
}

// Records of earlier versions have no IDs. The first folder's is in the name
// of the copy in the profile; a later one is left, as nothing tells it.
func TestRemoveKeptStorageOfAnEarlierVersion(t *testing.T) {
	profile, dirs := movedForTest(t, "first", "second", "third")
	record, err := readStorageRecord(profile)
	if err != nil || len(record.BackupMarks) != 2 {
		t.Fatalf("record: %+v, %v", record, err)
	}
	record.BackupMarks = nil
	if err := writeStorageJSON(filepath.Join(profile, locationFile), record); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		removeKeptForTest(t, profile, nil, dirs[1])
		assertGone(t, filepath.Join(dirs[0], "state"))
		assertDisk(t, dirs[1], "environment")
	}
}

// A folder that another environment uses by now is never touched, whenever it
// was given away and however often the deletion runs.
func TestRemoveKeptStorageLeavesAnotherEnvironmentsStorage(t *testing.T) {
	profile, dirs := movedForTest(t, "first", "second")
	first, root := dirs[0], filepath.Dir(profile)
	other := filepath.Join(root, "other")
	writeStorageFixture(t, filepath.Join(other, "state", diskForTest), []byte("another's"))
	emptyForTest(t, first)
	moveStorageForTest(t, other, first)
	check := func(when string) {
		t.Helper()
		if _, err := GetStorageLocation(other); err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		assertDisk(t, other, "another's")
	}
	// The second folder is deleted by hand, so it is no copy of the next move.
	emptyForTest(t, dirs[1])
	missing, err := GetStorageLocation(profile)
	if !missing.Missing {
		t.Fatal(missing, err)
	}
	if _, err := MoveStorage(context.Background(), profile, filepath.Join(root, "third"), missing, nil); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		removeKeptForTest(t, profile, nil, first)
		check("after the deletion")
	}
	resetForTest(t, profile)
	removeKeptForTest(t, profile, nil, first)
	check("after a reset and a deletion")
}

// Without its marker, on a disk that is away, on a mount point left empty or
// refusing the deletion, a copy is left, named, and still known: it goes once
// it can.
func TestRemoveKeptStorageNamesWhatItCannotDelete(t *testing.T) {
	type change struct{ before, after func() }
	rename := func(t *testing.T, from, to string) {
		t.Helper()
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	remove := host.RemoveAllWritable
	for name, prepare := range map[string]func(t *testing.T, first string) change{
		"without its marker": func(t *testing.T, first string) change {
			marker := filepath.Join(first, storageMarker)
			return change{func() { rename(t, marker, marker+"-away") }, func() { rename(t, marker+"-away", marker) }}
		},
		"mount point left empty": func(t *testing.T, first string) change {
			disk := filepath.Dir(first)
			return change{func() {
				rename(t, disk, disk+"-away")
				if err := os.Mkdir(disk, 0700); err != nil {
					t.Fatal(err)
				}
			}, func() { emptyForTest(t, disk); rename(t, disk+"-away", disk) }}
		},
		"refused": func(_ *testing.T, first string) change {
			return change{func() {
				remove = func(state string) error {
					if strings.HasPrefix(state, first) {
						return os.ErrPermission
					}
					return host.RemoveAllWritable(state)
				}
			}, func() { remove = host.RemoveAllWritable }}
		},
	} {
		t.Run(name, func(t *testing.T) {
			profile, dirs := movedForTest(t, filepath.Join("disk", "first"), "second")
			first := dirs[0]
			change := prepare(t, first)
			change.before()
			for range 2 {
				if left, err := RemoveKeptStorage(profile, keptForTest(t, profile), func(state string) error { return remove(state) }); err != nil || !slices.Equal(left, []string{first}) {
					t.Fatalf("left %q, %v", left, err)
				}
			}
			change.after()
			assertDisk(t, first, "environment")
			removeKeptForTest(t, profile, nil)
			assertGone(t, filepath.Join(first, "state"))
		})
	}
}

// A drive that is not there at all.
func TestRemoveKeptStorageOnAMissingDrive(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("drive letters")
	}
	away := ""
	for letter := 'Z'; letter > 'C' && away == ""; letter-- {
		if _, err := os.Stat(string(letter) + `:\`); os.IsNotExist(err) {
			away = string(letter) + `:\environment`
		}
	}
	profile, _ := movedForTest(t, "first")
	removeKeptForTest(t, profile, []string{strings.Repeat("a", 32) + "@" + away}, away)
}

// What a reset set aside goes with the storage its record leads to, copies of
// earlier moves included. A link in it is not followed.
func TestRemoveKeptStorageTakesWhatResetsSetAside(t *testing.T) {
	profile, dirs := movedForTest(t, "first", "second")
	archive := resetForTest(t, profile)
	writeStorageFixture(t, filepath.Join(profile, "state", diskForTest), []byte("new environment"))
	if names := keptForTest(t, profile); !slices.Equal(names, []string{filepath.Base(archive)}) {
		t.Fatalf("copies: %q", names)
	}
	removeKeptForTest(t, profile, nil)
	assertGone(t, archive, filepath.Join(dirs[0], "state"), filepath.Join(dirs[1], "state"))
	assertStorageFile(t, filepath.Join(dirs[1], "cache", "lima", "image"), []byte("download"))
	assertDisk(t, profile, "new environment")
}

// The same folder used again after each of two resets: only the last ID is
// still there, and nothing is left once that went.
func TestRemoveKeptStorageOfOneFolderSetAsideTwice(t *testing.T) {
	profile, dirs := movedForTest(t, "first")
	resetForTest(t, profile)
	emptyForTest(t, dirs[0])
	writeStorageFixture(t, filepath.Join(profile, "state", diskForTest), []byte("second"))
	moveStorageForTest(t, profile, dirs[0])
	resetForTest(t, profile)
	removeKeptForTest(t, profile, nil)
	assertGone(t, dirs[0])
	if names := keptForTest(t, profile); len(names) != 0 {
		t.Fatalf("copies afterwards: %q", names)
	}
}

// A former folder that is in use again holds no copy: it is neither deleted
// nor named as something to delete.
func TestRemoveKeptStorageLeavesAFormerFolderInUse(t *testing.T) {
	profile, dirs := movedForTest(t, "first")
	archive := resetForTest(t, profile)
	emptyForTest(t, dirs[0])
	writeStorageFixture(t, filepath.Join(profile, "state", diskForTest), []byte("in use"))
	moveStorageForTest(t, profile, dirs[0])
	removeKeptForTest(t, profile, nil)
	assertDisk(t, dirs[0], "in use")
	assertGone(t, archive)
	if names := keptForTest(t, profile); len(names) != 0 {
		t.Fatalf("copies afterwards: %q", names)
	}
}

// A copy in the profile taken into use again by a link made by hand.
func TestRemoveKeptStorageLeavesACopyLinkedIntoUse(t *testing.T) {
	profile, _ := newStorageFixture(t)
	writeStorageFixture(t, filepath.Join(profile, "state", diskForTest), []byte("environment"))
	archive := resetForTest(t, profile)
	if err := linkStorage(filepath.Join(profile, "state"), filepath.Join(archive, "state")); err != nil {
		t.Fatal(err)
	}
	if names := keptForTest(t, profile); len(names) != 0 {
		t.Fatalf("copies: %q", names)
	}
	removeKeptForTest(t, profile, []string{filepath.Base(archive)})
	assertDisk(t, profile, "environment")
}

// Names noted earlier still find their copies after a reset set the records
// aside, and none that took their place since.
func TestRemoveKeptStorageByNamesNotedEarlier(t *testing.T) {
	profile, dirs := movedForTest(t, "first", "second", "third")
	names := keptForTest(t, profile)
	archive := resetForTest(t, profile)
	emptyForTest(t, dirs[1])
	writeStorageFixture(t, filepath.Join(profile, "state", diskForTest), []byte("later"))
	moveStorageForTest(t, profile, dirs[1])
	moveStorageForTest(t, profile, filepath.Join(filepath.Dir(profile), "fourth"))
	removeKeptForTest(t, profile, names, dirs[1])
	assertGone(t, filepath.Join(archive, names[0]), filepath.Join(dirs[0], "state"))
	assertDisk(t, dirs[1], "later")
	assertDisk(t, dirs[2], "environment")
}

// A storage folder linked by hand has no record that says whose it is. The
// link that leads there stays with it.
func TestRemoveKeptStorageLeavesAFolderLinkedByHand(t *testing.T) {
	for _, name := range []string{"state", "CageData"} {
		profile, root := newStorageFixture(t)
		volumeForTest(t, "")
		storage := filepath.Join(root, "by-hand", name)
		writeStorageFixture(t, filepath.Join(storage, diskForTest), []byte("environment"))
		if err := linkStorage(filepath.Join(profile, "state"), storage); err != nil {
			t.Fatal(err)
		}
		archive := resetForTest(t, profile)
		for range 2 {
			removeKeptForTest(t, profile, nil, storage)
			assertStorageFile(t, filepath.Join(storage, diskForTest), []byte("environment"))
		}
		emptyForTest(t, filepath.Dir(storage))
		removeKeptForTest(t, profile, nil)
		assertGone(t, archive)
	}
}

// A move that stopped halfway and was set aside: the unfinished copy goes too,
// but nothing else in that folder.
func TestRemoveKeptStorageTakesAnUnfinishedMove(t *testing.T) {
	profile, dirs := movedForTest(t, "first")
	target, id := filepath.Join(filepath.Dir(profile), "target"), strings.Repeat("c", 32)
	writeStorageFixture(t, filepath.Join(target, "state", diskForTest), []byte("half"))
	writeStorageFixture(t, filepath.Join(target, "mine.txt"), []byte("mine"))
	if err := errors.Join(claimStorageTarget(target, id), claimStorageTarget(filepath.Join(target, "state"), id),
		linkStorage(filepath.Join(profile, ".storage-link-"+id), filepath.Join(target, "state")),
		writeStorageJSON(filepath.Join(profile, pendingFile), storageMove{Next: storageRecord{Directory: target, ID: id, Backups: dirs}, PreviousCustom: true})); err != nil {
		t.Fatal(err)
	}
	archive := resetForTest(t, profile)
	removeKeptForTest(t, profile, nil)
	assertGone(t, archive, filepath.Join(dirs[0], "state"), filepath.Join(target, "state"))
	assertStorageFile(t, filepath.Join(target, "mine.txt"), []byte("mine"))
}

// The profile reached through a link, as records written either way name it.
func TestRemoveKeptStorageOfALinkedProfile(t *testing.T) {
	profile, dirs := movedForTest(t, "first")
	link := filepath.Join(filepath.Dir(profile), "link")
	if err := linkStorage(link, profile); err != nil {
		t.Fatal(err)
	}
	moveStorageForTest(t, link, filepath.Join(filepath.Dir(profile), "second"))
	removeKeptForTest(t, link, nil)
	assertGone(t, filepath.Join(dirs[0], "state"))
	assertDisk(t, profile, "environment")
	if names := keptForTest(t, profile); len(names) != 0 {
		t.Fatalf("copies afterwards: %q", names)
	}
}

// Once the volume a folder was on is known, another disk at the same path does
// not hide that the copy is still on the old one, and a folder deleted by hand
// or given away on the same disk is no copy any more.
func TestRemoveKeptStorageTellsDisksApart(t *testing.T) {
	moved := func(t *testing.T) (profile, disk, first string) {
		profile, root := newStorageFixture(t)
		volumeForTest(t, "11111111")
		writeStorageFixture(t, filepath.Join(profile, "state", diskForTest), []byte("environment"))
		disk = filepath.Join(root, "disk")
		first = filepath.Join(disk, "first")
		moveStorageForTest(t, profile, first)
		moveStorageForTest(t, profile, filepath.Join(root, "second"))
		return profile, disk, first
	}
	rename := func(t *testing.T, from, to string) {
		t.Helper()
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	for name, there := range map[string]string{"another folder": "other.txt", "the same folder": filepath.Join("first", "other.txt"), "another environment": filepath.Join("first", "state", diskForTest)} {
		t.Run(name, func(t *testing.T) {
			profile, disk, first := moved(t)
			names := keptForTest(t, profile)
			rename(t, disk, disk+"-away")
			writeStorageFixture(t, filepath.Join(disk, there), []byte("another disk"))
			if name == "another environment" {
				writeStorageFixture(t, filepath.Join(first, storageMarker), []byte(strings.Repeat("e", 32)))
			}
			volumeForTest(t, "22222222")
			for range 2 {
				removeKeptForTest(t, profile, names, first)
				assertStorageFile(t, filepath.Join(disk, there), []byte("another disk"))
			}
			emptyForTest(t, disk)
			rename(t, disk+"-away", disk)
			volumeForTest(t, "11111111")
			removeKeptForTest(t, profile, nil)
			assertGone(t, first)
		})
	}
	t.Run("deleted by hand", func(t *testing.T) {
		profile, _, first := moved(t)
		emptyForTest(t, first)
		removeKeptForTest(t, profile, nil)
		if names := keptForTest(t, profile); len(names) != 0 {
			t.Fatalf("copies afterwards: %q", names)
		}
	})
	t.Run("given away", func(t *testing.T) {
		profile, _, first := moved(t)
		emptyForTest(t, first)
		writeStorageFixture(t, filepath.Join(first, "state", diskForTest), []byte("another's"))
		writeStorageFixture(t, filepath.Join(first, storageMarker), []byte(strings.Repeat("e", 32)))
		removeKeptForTest(t, profile, nil)
		assertDisk(t, first, "another's")
	})
}

func TestStorageVolumeID(t *testing.T) {
	dir := t.TempDir()
	id := storageVolumeID(dir)
	if (runtime.GOOS == "windows") != (id != "") {
		t.Fatalf("volume of %s: %q", dir, id)
	}
	if missing := storageVolumeID(filepath.Join(dir, "not", "there")); missing != id {
		t.Errorf("a folder that is not there is on %q, not %q", missing, id)
	}
}

// The only folder in its parent goes whole, and so do the record and the
// archive that name it.
func TestRemoveKeptStorageTakesTheOnlyFolderOnADisk(t *testing.T) {
	for _, reset := range []bool{false, true} {
		profile, root := newStorageFixture(t)
		volumeForTest(t, "")
		writeStorageFixture(t, filepath.Join(profile, "state", diskForTest), []byte("environment"))
		first := filepath.Join(root, "disk", "first")
		moveStorageForTest(t, profile, first)
		moveStorageForTest(t, profile, filepath.Join(root, "other", "second"))
		if reset {
			resetForTest(t, profile)
		}
		removeKeptForTest(t, profile, nil)
		assertGone(t, first)
		if names := keptForTest(t, profile); len(names) != 0 {
			t.Fatalf("reset %v, copies afterwards: %q", reset, names)
		}
	}
}

// What the deletion of a copy leaves on purpose does not make it a copy.
func TestRemoveKeptStorageCountsKeptFilesAsDeleted(t *testing.T) {
	profile, dirs := movedForTest(t, "first", "second")
	image := filepath.Join("guest-media", "image")
	writeStorageFixture(t, filepath.Join(dirs[0], "state", image), []byte("image"))
	resetForTest(t, profile)
	left, err := RemoveKeptStorage(profile, keptForTest(t, profile), func(state string) error {
		return host.RemoveAllWritable(filepath.Join(state, "lima"))
	})
	if err != nil || len(left) != 0 {
		t.Fatalf("left %q, %v", left, err)
	}
	assertStorageFile(t, filepath.Join(dirs[0], "state", image), []byte("image"))
	assertGone(t, filepath.Join(dirs[0], storageMarker))
}

// Stopped between the state folder and the marker, the folder is empty after
// the next run.
func TestRemoveKeptStorageAfterAnInterruption(t *testing.T) {
	profile, root := newStorageFixture(t)
	writeStorageFixture(t, filepath.Join(profile, "state", diskForTest), []byte("environment"))
	first := filepath.Join(root, "first")
	moveStorageForTest(t, profile, first)
	moveStorageForTest(t, profile, filepath.Join(root, "second"))
	emptyForTest(t, filepath.Join(first, "state"))
	removeKeptForTest(t, profile, nil)
	assertGone(t, first)
}

// A copy linked into use can hold the records of others, which still go.
func TestRemoveKeptStorageKnownFromACopyInUse(t *testing.T) {
	profile, dirs := movedForTest(t, "first", "second")
	backup := keptForTest(t, profile)[0]
	archive := resetForTest(t, profile)
	if err := linkStorage(filepath.Join(profile, "state"), filepath.Join(archive, backup)); err != nil {
		t.Fatal(err)
	}
	removeKeptForTest(t, profile, nil)
	assertGone(t, filepath.Join(dirs[0], "state"), filepath.Join(dirs[1], "state"))
	assertDisk(t, profile, "environment")
}

// The storage in use can be reached through an archive that is a link itself.
func TestRemoveKeptStorageLeavesALinkInUse(t *testing.T) {
	profile, root := newStorageFixture(t)
	elsewhere := filepath.Join(root, "elsewhere")
	writeStorageFixture(t, filepath.Join(elsewhere, "state", diskForTest), []byte("environment"))
	archive := filepath.Join(profile, resetPrefix+"20260101-000000")
	if err := errors.Join(linkStorage(archive, elsewhere), linkStorage(filepath.Join(profile, "state"), filepath.Join(archive, "state"))); err != nil {
		t.Fatal(err)
	}
	removeKeptForTest(t, profile, nil)
	removeKeptForTest(t, profile, []string{filepath.Base(archive)})
	assertDisk(t, profile, "environment")
}
