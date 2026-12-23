package cage

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/paths"
)

const backupPrefix = "state-backup-"

// formerStorage is a folder outside the profile that held the environment's
// storage: one it was moved from, one a reset set aside, or one a move did not
// finish writing. id is what its marker said then, "" when that is not known:
// the folder can have been given to another environment since, or be on
// another disk that has the same path.
type formerStorage struct{ id, directory string }

// name is how KeptStorage names a former folder: its ID, "@" and its path.
func (f formerStorage) name() string { return f.id + "@" + f.directory }

func parseFormerStorage(name string) (formerStorage, bool) {
	id, directory, ok := strings.Cut(name, "@")
	return formerStorage{id, directory}, ok && (id == "" || validStorageID(id)) && filepath.IsAbs(directory)
}

// backupIDs are the IDs of the folders outside the profile that r.Backups
// lists, by path. Records of earlier versions have none; the first such folder
// has its ID in the name of the copy the move there left in the profile.
func (r storageRecord) backupIDs(profile string) map[string]string {
	ids := maps.Clone(r.BackupIDs)
	if ids == nil {
		ids = map[string]string{}
	}
	for i := 1; i < len(r.Backups); i++ {
		id, first := strings.CutPrefix(filepath.Base(r.Backups[i-1]), backupPrefix)
		if first && validStorageID(id) && ids[r.Backups[i]] == "" && !StorageContains(profile, r.Backups[i]) {
			ids[r.Backups[i]] = id
		}
	}
	return ids
}

// former lists the folders outside the profile the storage was moved from.
func (r storageRecord) former(profile string) []formerStorage {
	var list []formerStorage
	ids := r.backupIDs(profile)
	for _, dir := range r.Backups {
		if f := (formerStorage{ids[dir], dir}); filepath.IsAbs(dir) && !StorageContains(profile, dir) && !slices.Contains(list, f) {
			list = append(list, f)
		}
	}
	return list
}

// formerOfReset lists the folders outside the profile that the records a reset
// set aside in archive lead to.
func formerOfReset(profile, archive string) []formerStorage {
	var list []formerStorage
	if record, err := readStorageRecord(archive); err == nil && record.Directory != "" {
		list = append(record.former(profile), formerStorage{record.ID, record.Directory})
	} else if target, err := os.Readlink(filepath.Join(archive, "state")); err == nil && filepath.IsAbs(target) {
		// A link made by hand, with no record of what it leads to.
		if strings.EqualFold(filepath.Base(target), "state") {
			target = filepath.Dir(target)
		}
		list = append(list, formerStorage{"", target})
	}
	var move storageMove
	if data, err := os.ReadFile(filepath.Join(archive, pendingFile)); err == nil && json.Unmarshal(data, &move) == nil &&
		validStorageID(move.Next.ID) && filepath.IsAbs(move.Next.Directory) {
		list = append(list, formerStorage{move.Next.ID, move.Next.Directory})
	}
	return list
}

// storageInUse is where the state folder of the profile really is, "" when it
// leads nowhere.
func storageInUse(profile string) string {
	real, err := paths.Resolve(storageAnchor(profile))
	if err != nil {
		return ""
	}
	return real
}

func overlapsInUse(path, inUse string) bool {
	if real, err := StoragePhysicalPath(path); err == nil {
		path = real
	}
	return inUse != "" && StoragePathsOverlap(path, inUse)
}

// KeptStorage names the copies of the environment's storage kept besides the
// one in use, whole disks included: those in the profile by their folder's
// name (what the first move left, what resets set aside), folders elsewhere
// that the storage was moved from as formerStorage.name does.
func KeptStorage(profile string) ([]string, error) {
	lock, err := openStorageLock(profile, false)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	entries, err := os.ReadDir(profile)
	if err != nil {
		return nil, err
	}
	record, err := readStorageRecord(profile)
	if err != nil {
		return nil, err
	}
	inUse := storageInUse(profile)
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		// A copy taken into use again by a link made by hand is none.
		if (strings.HasPrefix(name, backupPrefix) || strings.HasPrefix(name, resetPrefix)) &&
			!(entry.IsDir() && overlapsInUse(filepath.Join(profile, name), inUse)) {
			names = append(names, name)
		}
	}
	for _, former := range record.former(profile) {
		names = append(names, former.name())
	}
	return names, nil
}

// RemoveKeptStorage deletes the copies names lists, as KeptStorage gave them
// now or earlier. remove deletes one copy of the state folder, which can be a
// link; it may leave files in it that are to stay. Elsewhere than in the
// profile only the state folder goes, not the downloads beside it, and only
// while the marker there has the ID of this environment's storage.
//
// left are the folders outside the profile with a copy that was not deleted:
// their disk is away or refuses it, or they are not certain to be this
// environment's. They stay on record.
func RemoveKeptStorage(profile string, names []string, remove func(state string) error) (left []string, err error) {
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
	entries, err := os.ReadDir(profile)
	if err != nil {
		return nil, err
	}
	inUse := storageInUse(profile)
	var former []formerStorage
	var copies, archives []string
	for _, name := range names {
		path := filepath.Join(profile, name)
		if f, ok := parseFormerStorage(name); ok {
			former = append(former, f)
		} else if filepath.Base(name) != name {
			continue
		} else if strings.HasPrefix(name, backupPrefix) {
			copies = append(copies, path)
			for _, entry := range entries {
				// A reset since then has set it aside with the rest.
				if strings.HasPrefix(entry.Name(), resetPrefix) && entry.IsDir() {
					copies = append(copies, filepath.Join(profile, entry.Name(), name))
				}
			}
		} else if strings.HasPrefix(name, resetPrefix) {
			archives = append(archives, path)
		}
	}

	// Records can name one folder with several IDs, and only the last is still
	// there: what is left shows once all of them had their turn.
	all := slices.Clone(former)
	for _, archive := range archives {
		all = append(all, formerOfReset(profile, archive)...)
	}
	for _, f := range all {
		f.remove(inUse, remove)
	}
	for _, f := range all {
		if !f.gone(inUse) && !slices.ContainsFunc(left, func(dir string) bool { return sameStoragePath(dir, f.directory) }) {
			left = append(left, f.directory)
		}
	}

	var failures []error
	for _, path := range copies {
		if info, err := os.Lstat(path); err == nil && !(info.IsDir() && overlapsInUse(path, inUse)) {
			failures = append(failures, remove(path))
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			failures = append(failures, err)
		}
	}
	for _, path := range archives {
		info, err := os.Lstat(path)
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			failures = append(failures, err)
		case !info.IsDir():
			failures = append(failures, remove(path))
		case !overlapsInUse(path, inUse):
			cleared := !slices.ContainsFunc(formerOfReset(profile, path), func(f formerStorage) bool { return !f.gone(inUse) })
			failures = append(failures, removeResetArchive(path, cleared, remove))
		}
	}

	ids := record.backupIDs(profile)
	backups := slices.DeleteFunc(slices.Clone(record.Backups), func(dir string) bool {
		if StorageContains(profile, dir) {
			_, err := os.Lstat(dir)
			return errors.Is(err, os.ErrNotExist)
		}
		f := formerStorage{ids[dir], dir}
		return slices.Contains(former, f) && f.gone(inUse)
	})
	if len(backups) != len(record.Backups) {
		maps.DeleteFunc(ids, func(dir, _ string) bool { return !slices.Contains(backups, dir) })
		record.Backups, record.BackupIDs = backups, ids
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
		case name == "state" && !cleared && !entry.IsDir():
			// A link says as much as a record.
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

// gone reports whether no copy is left in the folder. The storage in use there
// is not a copy.
func (f formerStorage) gone(inUse string) bool {
	state := filepath.Join(f.directory, "state")
	if overlapsInUse(state, inUse) {
		return true
	}
	if _, err := os.Lstat(state); !errors.Is(err, os.ErrNotExist) {
		return false
	}
	if _, err := os.Lstat(f.directory); err == nil {
		return true
	}
	// Deleted by hand, or on a disk that is away: that leaves no parent folder,
	// or an empty one it was mounted on.
	entries, err := os.ReadDir(filepath.Dir(f.directory))
	return storageVolumeOnline(f.directory, storageVolumeContainers(runtime.GOOS)) && (err != nil || len(entries) > 0)
}

// remove deletes the copy in the folder if it is certain to be this
// environment's.
func (f formerStorage) remove(inUse string, remove func(state string) error) {
	state, marker := filepath.Join(f.directory, "state"), filepath.Join(f.directory, storageMarker)
	for path, folder := range map[string]bool{f.directory: true, state: true, marker: false} {
		if info, err := os.Lstat(path); err != nil || folder != info.IsDir() || !folder && !info.Mode().IsRegular() {
			return
		}
	}
	id, err := os.ReadFile(marker)
	if err != nil || f.id == "" || string(id) != f.id || overlapsInUse(state, inUse) || stoppedStorage(state) != nil {
		return
	}
	if remove(state) == nil && os.Remove(marker) == nil {
		_ = os.Remove(f.directory)
	}
}
