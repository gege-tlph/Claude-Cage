package cage

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func newStorageFixture(t *testing.T) (string, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "AppData", "Local"))
	t.Setenv("APPDATA", filepath.Join(root, "AppData", "Roaming"))
	t.Setenv("USERPROFILE", root)
	profile := filepath.Join(root, "profile")
	if err := os.Mkdir(profile, 0700); err != nil {
		t.Fatal(err)
	}
	return profile, root
}

func writeStorageFixture(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func assertStorageFile(t *testing.T, path string, want []byte) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(b, want) {
		t.Fatalf("storage content mismatch in %s: %v", path, err)
	}
}

func TestStorageMovePreservesLegacyDiskAndColdBackup(t *testing.T) {
	profile, root := newStorageFixture(t)
	file := filepath.Join("lima", "instance", "disk")
	payload := make([]byte, (3<<20)+41)
	copy(payload, []byte("guest header"))
	copy(payload[3<<20:], []byte("guest tail"))
	writeStorageFixture(t, filepath.Join(profile, "state", file), payload)
	writeStorageFixture(t, filepath.Join(profile, "account.json"), []byte("account"))
	target := filepath.Join(root, "中文 folder")
	loc, err := MoveStorage(context.Background(), profile, target, storageExpectation(t, profile), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !loc.Custom || !loc.HasEnvironment || loc.Backup == "" {
		t.Fatal(loc)
	}
	if info, err := os.Stat(filepath.Join(target, "state", file)); err != nil || info.Size() != int64(len(payload)) {
		t.Fatalf("stored disk size: %v %v", info, err)
	}
	assertStorageFile(t, filepath.Join(loc.Backup, file), payload)
	assertStorageFile(t, filepath.Join(profile, "state", file), payload)
	assertStorageFile(t, filepath.Join(profile, "account.json"), []byte("account"))
	old := loc.Backup
	target2 := filepath.Join(root, "second")
	loc, err = MoveStorage(context.Background(), profile, target2, storageExpectation(t, profile), nil)
	if err != nil {
		t.Fatal(err)
	}
	if loc.Backup != target {
		t.Fatal(loc)
	}
	assertStorageFile(t, filepath.Join(target, "state", file), payload)
	assertStorageFile(t, filepath.Join(profile, "state", file), payload)
	paths, err := StoragePrivatePaths(profile)
	if err != nil || len(paths) != 3 || paths[0] != old {
		t.Fatalf("private paths %v, %v", paths, err)
	}
	if err := os.Rename(target2, target2+"-offline"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := AcquireStorageUse(profile); err == nil {
		t.Fatal("started with missing volume")
	}
}

func TestStorageRefusesBusyAndRollsBackCancelledCopy(t *testing.T) {
	profile, root := newStorageFixture(t)
	lease, _, err := AcquireStorageUse(profile)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "new")
	if _, err = MoveStorage(context.Background(), profile, target, storageExpectation(t, profile), nil); err == nil {
		t.Fatal("concurrent move admitted")
	}
	lease.Close()
	instance := filepath.Join(profile, "state", "lima", "vm")
	pid := filepath.Join(instance, "qemu.pid")
	writeStorageFixture(t, pid, []byte(strconv.Itoa(os.Getpid())))
	if _, err = MoveStorage(context.Background(), profile, target, storageExpectation(t, profile), nil); err == nil {
		t.Fatal("running VM admitted")
	}
	if err = os.Remove(pid); err != nil {
		t.Fatal(err)
	}
	writeStorageFixture(t, filepath.Join(instance, "disk"), []byte("original"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err = MoveStorage(ctx, profile, target, storageExpectation(t, profile), func(int64, int64) { cancel() }); err == nil {
		t.Fatal("ignored cancel")
	}
	assertStorageFile(t, filepath.Join(instance, "disk"), []byte("original"))
	if _, err := MoveStorage(context.Background(), profile, target, storageExpectation(t, profile), nil); err != nil {
		t.Fatal("retry after cancellation:", err)
	}
}

func TestStorageFirstUseAndCrashRollback(t *testing.T) {
	profile, root := newStorageFixture(t)
	first := filepath.Join(root, "fresh")
	loc, err := MoveStorage(context.Background(), profile, first, storageExpectation(t, profile), nil)
	if err != nil {
		t.Fatal(err)
	}
	if loc.HasEnvironment || loc.Backup != "" || !loc.Custom {
		t.Fatal(loc)
	}
	payload := []byte("preserved")
	writeStorageFixture(t, filepath.Join(profile, "state", "user-data"), payload)
	target := filepath.Join(root, "interrupted")
	id := "1234567890abcdef1234567890abcdef"
	if err = os.MkdirAll(filepath.Join(target, "state"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = claimStorageTarget(target, id); err != nil {
		t.Fatal(err)
	}
	if err = claimStorageTarget(filepath.Join(target, "state"), id); err != nil {
		t.Fatal(err)
	}
	p := storageMove{Next: storageRecord{Directory: target, ID: id}, PreviousCustom: true}
	if err = writeStorageJSON(filepath.Join(profile, pendingFile), p); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(storageAnchor(profile), filepath.Join(profile, "state-backup-"+id)); err != nil {
		t.Fatal(err)
	}
	if err = linkStorage(storageAnchor(profile), filepath.Join(target, "state")); err != nil {
		t.Fatal(err)
	}
	loc, err = GetStorageLocation(profile)
	if err != nil || loc.Directory != first {
		t.Fatalf("recovery: %+v %v", loc, err)
	}
	assertStorageFile(t, filepath.Join(profile, "state", "user-data"), payload)
	if _, err := MoveStorage(context.Background(), profile, target, storageExpectation(t, profile), nil); err != nil {
		t.Fatal("retry after crash:", err)
	}
}

func TestStorageRollbackLeavesUnownedDestinationUntouched(t *testing.T) {
	profile, root := newStorageFixture(t)
	target := filepath.Join(root, "external")
	id := "abcdef1234567890abcdef1234567890"
	foreign := filepath.Join(target, "state", "user-files")
	writeStorageFixture(t, foreign, []byte("existing"))
	if err := claimStorageTarget(target, id); err != nil {
		t.Fatal(err)
	}
	if err := writeStorageJSON(filepath.Join(profile, pendingFile), storageMove{Next: storageRecord{Directory: target, ID: id}}); err != nil {
		t.Fatal(err)
	}
	if _, err := GetStorageLocation(profile); err != nil {
		t.Fatal(err)
	}
	assertStorageFile(t, foreign, []byte("existing"))
}

func storageExpectation(t *testing.T, profile string) StorageLocation {
	t.Helper()
	loc, err := GetStorageLocation(profile)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// An attached test volume lets native QA exercise a genuine cross-volume
// copy. The parent is never modified beyond the unique temporary folder.
func TestStorageAcrossMountedVolume(t *testing.T) {
	base := os.Getenv("CAGE_TEST_STORAGE_VOLUME")
	if base == "" {
		t.Skip("set CAGE_TEST_STORAGE_VOLUME to a writable second volume")
	}
	profile, _ := newStorageFixture(t)
	testDir, err := os.MkdirTemp(base, "cage-storage-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(testDir) })
	if runtime.GOOS == "windows" && strings.EqualFold(filepath.VolumeName(profile), filepath.VolumeName(testDir)) {
		t.Fatal("CAGE_TEST_STORAGE_VOLUME must be on a different drive from the temporary profile")
	}
	data := make([]byte, 2<<20)
	copy(data[len(data)-32:], []byte("second volume"))
	rel := filepath.Join("lima", "guest", "disk")
	writeStorageFixture(t, filepath.Join(profile, "state", rel), data)
	loc, err := MoveStorage(context.Background(), profile, testDir, storageExpectation(t, profile), nil)
	if err != nil {
		t.Fatal(err)
	}
	assertStorageFile(t, filepath.Join(testDir, "state", rel), data)
	assertStorageFile(t, filepath.Join(loc.Backup, rel), data)
	assertStorageFile(t, filepath.Join(profile, "state", rel), data)
}

func TestStorageRejectsStaleFirstUseDecision(t *testing.T) {
	profile, root := newStorageFixture(t)
	fresh := storageExpectation(t, profile)
	data := []byte("already running user data")
	disk := filepath.Join(profile, "state", "lima", "vm", "disk")
	writeStorageFixture(t, disk, data)
	if _, err := MoveStorage(context.Background(), profile, filepath.Join(root, "target"), fresh, nil); err == nil {
		t.Fatal("silently migrated a disk created after first-use confirmation")
	}
	assertStorageFile(t, disk, data)
}

func TestStorageResolvesAliasesToPrivateDisk(t *testing.T) {
	profile, root := newStorageFixture(t)
	target := filepath.Join(root, "private disk")
	loc, err := MoveStorage(context.Background(), profile, target, storageExpectation(t, profile), nil)
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "project-looking-alias")
	if err := linkStorage(alias, loc.Directory); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(alias)
	logical := filepath.Join(alias, "state", "future-file")
	physical, err := StoragePhysicalPath(logical)
	if err != nil || !StorageContains(target, physical) {
		t.Fatalf("private path escaped through alias: %s: %v", physical, err)
	}
}

// A storage directory the user deleted can come back empty, for example made
// again by hand. Holding no file, it is reported as missing, so a new location
// can be chosen instead of the settings page failing (#453). A directory with
// any file in it, such as a different disk in its place, stays unavailable.
func TestStorageDeletedAndRecreatedEmptyIsMissing(t *testing.T) {
	for _, tc := range []struct {
		name    string
		recover func(t *testing.T, dir string)
		missing bool
	}{
		{"deleted", func(*testing.T, string) {}, true},
		{"empty directory", func(t *testing.T, dir string) {
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"empty folders only", func(t *testing.T, dir string) {
			if err := os.MkdirAll(filepath.Join(dir, "state", "lima"), 0700); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"a file left", func(t *testing.T, dir string) {
			writeStorageFixture(t, filepath.Join(dir, "state", "lima", "base", "disk"), []byte("data"))
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile, root := newStorageFixture(t)
			dir := filepath.Join(root, "Cage", "CageData")
			if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
				t.Fatal(err)
			}
			if _, err := MoveStorage(context.Background(), profile, dir, storageExpectation(t, profile), nil); err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			tc.recover(t, dir)
			loc, err := GetStorageLocation(profile)
			if got := errors.Is(err, ErrStorageMissing) && loc.Missing; got != tc.missing {
				t.Fatalf("missing = %v, want %v: %+v %v", got, tc.missing, loc, err)
			}
			if err == nil {
				t.Fatal("unavailable storage reported as usable")
			}
			if !tc.missing {
				return
			}
			// The missing location can be replaced by a new, empty one.
			next := filepath.Join(root, "Next")
			moved, err := MoveStorage(context.Background(), profile, next, loc, nil)
			if err != nil || !sameStoragePath(moved.Directory, next) {
				t.Fatalf("replace missing storage: %+v %v", moved, err)
			}
			if loc, err = GetStorageLocation(profile); err != nil || !sameStoragePath(loc.Directory, next) {
				t.Fatalf("after replacement: %+v %v", loc, err)
			}
		})
	}
}

func TestDeletedStorageLinkWithoutRecordCanBeReplaced(t *testing.T) {
	profile, root := newStorageFixture(t)
	external := filepath.Join(root, "CageData")
	target := filepath.Join(external, "state")
	if err := os.MkdirAll(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := linkStorage(storageAnchor(profile), target); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(external); err != nil {
		t.Fatal(err)
	}
	loc, err := GetStorageLocation(profile)
	if !errors.Is(err, ErrStorageMissing) || !loc.Missing || loc.Directory != external {
		t.Fatalf("deleted CageData without a storage record: %+v %v", loc, err)
	}
	replacement := filepath.Join(root, "NewCageData")
	moved, err := MoveStorage(context.Background(), profile, replacement, loc, nil)
	if err != nil || moved.Missing || moved.Directory == external {
		t.Fatalf("replacement: %+v %v", moved, err)
	}
	if _, err := os.Stat(filepath.Join(replacement, "state")); err != nil {
		t.Fatal(err)
	}
}

func TestRealAnchorIsNotTreatedAsDeletedStorage(t *testing.T) {
	profile, root := newStorageFixture(t)
	external := filepath.Join(root, "CageData")
	writeStorageFixture(t, filepath.Join(profile, "state", "lima", "instance", "disk"), []byte("local-disk"))
	writeStorageFixture(t, filepath.Join(profile, locationFile), []byte(`{"directory":"`+filepath.ToSlash(external)+`","id":"0123456789abcdef0123456789abcdef"}`))
	loc, err := GetStorageLocation(profile)
	if errors.Is(err, ErrStorageMissing) || loc.Missing {
		t.Fatalf("local state was offered as a deleted directory: %+v %v", loc, err)
	}
	if err == nil || !strings.Contains(err.Error(), "重新连接原磁盘") {
		t.Fatalf("expected the reconnect error, got %+v %v", loc, err)
	}
}

// A storage folder removed together with its parent on a volume that is still
// online can be replaced like any deleted one (#1649). A volume that may be
// unplugged keeps the reconnect error, so a new location never forks from
// data still on the disk.
func TestStorageRemovedWithParentIsMissingOnlyWhileVolumeOnline(t *testing.T) {
	for _, tc := range []struct {
		name    string
		online  bool
		missing bool
	}{
		{"parent removed, volume online", true, true},
		{"volume unplugged, empty mount point left", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile, root := newStorageFixture(t)
			volume := filepath.Join(root, "Volume")
			dir := filepath.Join(volume, "Parent", "CageData")
			if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
				t.Fatal(err)
			}
			if _, err := MoveStorage(context.Background(), profile, dir, storageExpectation(t, profile), nil); err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(filepath.Join(volume, "Parent")); err != nil {
				t.Fatal(err)
			}
			if tc.online {
				// Something else stays on the online volume.
				writeStorageFixture(t, filepath.Join(volume, "other.txt"), []byte("other"))
			}
			loc, err := GetStorageLocation(profile)
			if got := errors.Is(err, ErrStorageMissing) && loc.Missing; got != tc.missing {
				t.Fatalf("missing = %v, want %v: %+v %v", got, tc.missing, loc, err)
			}
			if !tc.missing {
				if err == nil || !strings.Contains(err.Error(), "重新连接原磁盘") {
					t.Fatalf("expected the reconnect error, got %+v %v", loc, err)
				}
				return
			}
			next := filepath.Join(root, "Next")
			if moved, err := MoveStorage(context.Background(), profile, next, loc, nil); err != nil || !sameStoragePath(moved.Directory, next) {
				t.Fatalf("replace missing storage: %+v %v", moved, err)
			}
		})
	}
}

// Under a folder where removable volumes are mounted, the folder itself
// remaining says nothing about the volume: it must still be mounted there.
func TestStorageVolumeContainerWithoutMountedVolumeIsOffline(t *testing.T) {
	_, root := newStorageFixture(t)
	container := filepath.Join(root, "Volumes")
	writeStorageFixture(t, filepath.Join(container, "Other", "file"), []byte("x"))
	missing := filepath.Join(container, "Unplugged", "Parent", "CageData")
	if storageVolumeOnline(missing, []string{container}) {
		t.Fatal("unmounted volume under a mount container was taken as online")
	}
	if !storageVolumeOnline(missing, nil) {
		t.Fatal("non-empty ancestor outside a container should count as online")
	}
}

// The registered storage is intact, but the profile link reaches it through a
// hop this caller cannot follow (#1565). This is a link/access-context failure,
// not an unplugged disk or deleted storage, and must not allow replacement.
func TestUnresolvableAnchorWithIntactStorageIsNotReconnectOrMissing(t *testing.T) {
	profile, root := newStorageFixture(t)
	dir := filepath.Join(root, "CageData")
	if _, err := MoveStorage(context.Background(), profile, dir, storageExpectation(t, profile), nil); err != nil {
		t.Fatal(err)
	}
	disk := filepath.Join(dir, "state", "lima", "vm", "disk")
	writeStorageFixture(t, disk, []byte("user-disk"))
	record, err := os.ReadFile(filepath.Join(profile, locationFile))
	if err != nil {
		t.Fatal(err)
	}
	// Re-point profile/state through an intermediate real link (a junction on
	// Windows), which must still pass every normal check.
	anchor := storageAnchor(profile)
	hop := filepath.Join(root, "hop")
	if err = linkStorage(hop, filepath.Join(dir, "state")); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(anchor); err != nil {
		t.Fatal(err)
	}
	if err = linkStorage(anchor, hop); err != nil {
		t.Fatal(err)
	}
	if loc, err := GetStorageLocation(profile); err != nil || !loc.HasEnvironment || !sameStoragePath(loc.Directory, dir) {
		t.Fatalf("chained link before removal: %+v %v", loc, err)
	}
	expected := storageExpectation(t, profile)
	// Remove only the hop: the anchor link still reads, but cannot resolve.
	if err = os.Remove(hop); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Readlink(anchor); err != nil {
		t.Fatalf("anchor link should remain readable: %v", err)
	}
	loc, err := GetStorageLocation(profile)
	if !errors.Is(err, ErrStorageAnchorUnresolved) {
		t.Fatalf("expected unresolved anchor error, got %+v %v", loc, err)
	}
	if errors.Is(err, ErrStorageMissing) || loc.Missing || strings.Contains(err.Error(), "重新连接原磁盘") {
		t.Fatalf("intact storage reported as missing or disconnected: %+v %v", loc, err)
	}
	if !loc.Custom || !sameStoragePath(loc.Directory, dir) {
		t.Fatalf("unexpected location: %+v", loc)
	}
	if _, _, err := AcquireStorageUse(profile); !errors.Is(err, ErrStorageAnchorUnresolved) {
		t.Fatalf("started through an unresolvable anchor: %v", err)
	}
	// Neither the previous nor a missing-style expectation admits new storage.
	next := filepath.Join(root, "Next")
	for _, exp := range []StorageLocation{expected, {Directory: dir, Custom: true, Missing: true}} {
		if _, err := MoveStorage(context.Background(), profile, next, exp, nil); err == nil {
			t.Fatalf("replaced intact storage with %+v", exp)
		}
	}
	if _, err := os.Lstat(next); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("new storage was created: %v", err)
	}
	// Nothing was rebound or rewritten.
	assertStorageFile(t, filepath.Join(profile, locationFile), record)
	assertStorageFile(t, disk, []byte("user-disk"))
	if target, err := os.Readlink(anchor); err != nil || !sameStoragePath(target, hop) {
		t.Fatalf("anchor was rebound: %q %v", target, err)
	}
	// A wrong storage ID keeps the stricter reconnect error.
	if err = os.WriteFile(filepath.Join(dir, storageMarker), []byte("ffffffffffffffffffffffffffffffff"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = GetStorageLocation(profile); errors.Is(err, ErrStorageAnchorUnresolved) || err == nil || !strings.Contains(err.Error(), "重新连接原磁盘") {
		t.Fatalf("foreign storage ID must not be reported as a link problem: %v", err)
	}
}
