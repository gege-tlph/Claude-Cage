package cage

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

const backupPrefix = "state-backup-"

// formerStorage is a folder outside the profile that holds a copy of the
// environment's storage: one the storage was moved from, one a reset set
// aside, or one a move did not finish writing.
type formerStorage struct {
	directory string
	// owned reports whether the storage marker there, with its content, is
	// still the one of this environment. The folder can have been emptied and
	// given to another environment since. Without it that cannot be told.
	owned func(id string, marker os.FileInfo) bool
}

// former lists the folders the storage r describes was moved from. Their IDs
// are not on record, but each was marked before the folder the storage went to
// next, and one given away since was marked again later than that.
func (r storageRecord) former(profile string) []formerStorage {
	var list []formerStorage
	places := append(slices.Clone(r.Backups), r.Directory)
	for i, dir := range r.Backups {
		// The first move leaves its copy in the profile (backupPrefix).
		if !filepath.IsAbs(dir) || StorageContains(profile, dir) {
			continue
		}
		next := filepath.Join(places[i+1], storageMarker)
		list = append(list, formerStorage{directory: dir, owned: func(_ string, marker os.FileInfo) bool {
			later, err := os.Lstat(next)
			return err == nil && later.Mode().IsRegular() && marker.ModTime().Before(later.ModTime())
		}})
	}
	return list
}

func markedAs(id string) func(string, os.FileInfo) bool {
	return func(marker string, _ os.FileInfo) bool { return marker == id }
}

// keptByReset lists the folders outside the profile that the records a reset
// set aside in archive lead to.
func keptByReset(profile, archive string) []formerStorage {
	var list []formerStorage
	if record, err := readStorageRecord(archive); err == nil && record.Directory != "" {
		list = append(record.former(profile), formerStorage{directory: record.Directory, owned: markedAs(record.ID)})
	} else if target, err := os.Readlink(filepath.Join(archive, "state")); err == nil {
		// A link made by hand, with no record of what it leads to.
		list = append(list, formerStorage{directory: target})
	}
	var move storageMove
	if data, err := os.ReadFile(filepath.Join(archive, pendingFile)); err == nil && json.Unmarshal(data, &move) == nil &&
		validStorageID(move.Next.ID) && filepath.IsAbs(move.Next.Directory) {
		list = append(list, formerStorage{directory: move.Next.Directory, owned: markedAs(move.Next.ID)})
	}
	return list
}

// keptInProfile names the copies of the storage in the profile: what the first
// move left and what resets set aside.
func keptInProfile(profile string) ([]string, error) {
	entries, err := os.ReadDir(profile)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), backupPrefix) || strings.HasPrefix(entry.Name(), resetPrefix) {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}

// KeptStorage names the copies of the environment's storage kept besides the
// one in use, whole disks included: those in the profile by their folder's
// name, folders elsewhere that the storage was moved from by their path.
func KeptStorage(profile string) ([]string, error) {
	lock, err := openStorageLock(profile, false)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	names, err := keptInProfile(profile)
	if err != nil {
		return nil, err
	}
	record, err := readStorageRecord(profile)
	if err != nil {
		return nil, err
	}
	for _, former := range record.former(profile) {
		names = append(names, former.directory)
	}
	return names, nil
}

// RemoveKeptStorage deletes the copies KeptStorage names that are chosen.
// remove deletes one copy of the state folder, which can be a link; it may
// leave files in it that are to stay. Elsewhere than in the profile only the
// state folder goes, not the downloads beside it, and only while its marker
// says that it is still this environment's.
//
// left are the folders not deleted because their disk is away or they are not
// certain to be this environment's any more; they stay on record.
func RemoveKeptStorage(profile string, chosen func(name string) bool, remove func(state string) error) (left []string, err error) {
	// The lease keeps a move from starting; it needs the lock alone.
	lock, err := openStorageLock(profile, false)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	record, err := readStorageRecord(profile)
	if err != nil {
		return nil, err
	}
	names, err := keptInProfile(profile)
	if err != nil {
		return nil, err
	}
	var failures []error
	// removeFormer reports whether the copy in the folder is gone.
	removeFormer := func(former formerStorage) bool {
		gone, err := former.remove(profile, record.Directory, remove)
		if err != nil {
			failures = append(failures, err)
		} else if !gone && !slices.Contains(left, former.directory) {
			left = append(left, former.directory)
		}
		return gone
	}

	// From the oldest on: each is told by the marker of the one after it.
	var cleared []string
	for _, former := range record.former(profile) {
		if chosen(former.directory) && removeFormer(former) {
			cleared = append(cleared, former.directory)
		}
	}
	for _, name := range names {
		if !chosen(name) {
			continue
		}
		path := filepath.Join(profile, name)
		info, err := os.Lstat(path)
		switch {
		case err != nil:
			failures = append(failures, err)
		case strings.HasPrefix(name, backupPrefix) || !info.IsDir():
			failures = append(failures, remove(path))
		default:
			all := true
			for _, former := range keptByReset(profile, path) {
				all = removeFormer(former) && all
			}
			failures = append(failures, removeResetArchive(path, all, remove))
		}
	}

	backups := slices.DeleteFunc(slices.Clone(record.Backups), func(dir string) bool {
		if StorageContains(profile, dir) {
			_, err := os.Lstat(dir)
			return errors.Is(err, os.ErrNotExist)
		}
		return slices.Contains(cleared, dir)
	})
	if len(backups) != len(record.Backups) {
		record.Backups = backups
		failures = append(failures, writeStorageJSON(filepath.Join(profile, locationFile), record))
	}
	return left, errors.Join(failures...)
}

// removeResetArchive deletes what a reset set aside in archive. The records
// go last, and stay unless every folder they lead to is cleared.
func removeResetArchive(archive string, cleared bool, remove func(state string) error) error {
	entries, err := os.ReadDir(archive)
	if err != nil {
		return err
	}
	var failures []error
	var records []string
	for _, entry := range entries {
		path := filepath.Join(archive, entry.Name())
		switch name := entry.Name(); {
		case name == locationFile || name == pendingFile:
			records = append(records, path)
		case name == "state" || strings.HasPrefix(name, backupPrefix):
			failures = append(failures, remove(path))
		default:
			failures = append(failures, host.RemoveAllWritable(path))
		}
	}
	if err := errors.Join(failures...); err != nil || !cleared {
		return err
	}
	for _, path := range records {
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	// Not empty with files in it that stay.
	_ = os.Remove(archive)
	return nil
}

// remove deletes the copy of the storage in f and reports whether none is left
// there.
func (f formerStorage) remove(profile, current string, remove func(state string) error) (bool, error) {
	info, err := os.Lstat(f.directory)
	if errors.Is(err, os.ErrNotExist) {
		// Deleted by hand, or on a disk that is away.
		return storageVolumeOnline(f.directory, storageVolumeContainers(runtime.GOOS)), nil
	}
	if err != nil || !info.IsDir() || f.owned == nil || StoragePathsOverlap(f.directory, profile) || current != "" && StoragePathsOverlap(f.directory, current) {
		return false, nil
	}
	state := filepath.Join(f.directory, "state")
	if info, err = os.Lstat(state); errors.Is(err, os.ErrNotExist) {
		return true, nil
	} else if err != nil || !info.IsDir() {
		return false, nil
	}
	path := filepath.Join(f.directory, storageMarker)
	marker, err := os.Lstat(path)
	if err != nil || !marker.Mode().IsRegular() {
		return false, nil
	}
	id, err := os.ReadFile(path)
	if err != nil || !validStorageID(string(id)) || !f.owned(string(id), marker) || stoppedStorage(state) != nil {
		return false, nil
	}
	if err := remove(state); err != nil {
		return false, err
	}
	if err := os.Remove(path); err != nil {
		return false, err
	}
	_ = os.Remove(f.directory)
	return true, nil
}
