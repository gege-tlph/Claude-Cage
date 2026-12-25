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

// storageMark tells one storage folder from another at the same path: the ID in
// its marker and the volume it was on (storageVolumeID).
type storageMark struct {
	ID     string `json:"id"`
	Volume string `json:"volume,omitempty"`
}

// formerStorage is a folder outside the profile that held the environment's
// storage: one it was moved from, one a reset set aside, or one a move did not
// finish writing. The mark is what it had then, as far as that is known: the
// folder can have been given to another environment since, or be on another
// disk that has the same path.
type formerStorage struct {
	storageMark
	directory string
	// linked: a link made by hand led here, to the state folder itself.
	linked bool
}

// name is how KeptStorage names a former folder: its mark, "@" and its path.
func (f formerStorage) name() string {
	mark := f.ID
	if f.Volume != "" {
		mark += ":" + f.Volume
	}
	return mark + "@" + f.directory
}

func parseFormerStorage(name string) (formerStorage, bool) {
	mark, directory, ok := strings.Cut(name, "@")
	id, volume, _ := strings.Cut(mark, ":")
	return formerStorage{storageMark: storageMark{id, volume}, directory: directory}, ok && (id == "" || validStorageID(id)) && filepath.IsAbs(directory)
}

func (f formerStorage) state() string {
	if f.linked {
		return f.directory
	}
	return filepath.Join(f.directory, "state")
}

// backupMarks are the marks of the folders outside the profile that r.Backups
// lists, by path. Records of earlier versions have none; the first such folder
// has its ID in the name of the copy the move there left in the profile.
func (r storageRecord) backupMarks(profile string) map[string]storageMark {
	marks := maps.Clone(r.BackupMarks)
	if marks == nil {
		marks = map[string]storageMark{}
	}
	for i := 1; i < len(r.Backups); i++ {
		id, first := strings.CutPrefix(filepath.Base(r.Backups[i-1]), backupPrefix)
		if first && validStorageID(id) && marks[r.Backups[i]].ID == "" && !StorageContains(profile, r.Backups[i]) {
			marks[r.Backups[i]] = storageMark{ID: id}
		}
	}
	return marks
}

// former lists the folders outside the profile the storage was moved from.
func (r storageRecord) former(profile string) []formerStorage {
	var list []formerStorage
	marks := r.backupMarks(profile)
	for _, dir := range r.Backups {
		if f := (formerStorage{storageMark: marks[dir], directory: dir}); filepath.IsAbs(dir) && !StorageContains(profile, dir) && !slices.Contains(list, f) {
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
		list = append(record.former(profile), formerStorage{storageMark: storageMark{record.ID, record.Volume}, directory: record.Directory})
	} else if target, err := os.Readlink(filepath.Join(archive, "state")); err == nil {
		// Made by hand, with no record of what it leads to.
		if !filepath.IsAbs(target) {
			target = filepath.Join(profile, target)
		}
		list = append(list, formerStorage{directory: target, linked: true})
	}
	var move storageMove
	if data, err := os.ReadFile(filepath.Join(archive, pendingFile)); err == nil && json.Unmarshal(data, &move) == nil &&
		validStorageID(move.Next.ID) && filepath.IsAbs(move.Next.Directory) {
		list = append(list, formerStorage{storageMark: storageMark{move.Next.ID, move.Next.Volume}, directory: move.Next.Directory})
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
	former := record.former(profile)
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, backupPrefix) && !strings.HasPrefix(name, resetPrefix) {
			continue
		}
		if path := filepath.Join(profile, name); !overlapsInUse(path, inUse) {
			names = append(names, name)
		} else if strings.HasPrefix(name, resetPrefix) {
			// Taken into use again by a link made by hand: it is no copy, but
			// can know of some.
			former = append(former, slices.DeleteFunc(formerOfReset(profile, path), func(f formerStorage) bool { return f.linked })...)
		}
	}
	for _, f := range former {
		if name := f.name(); !slices.Contains(names, name) {
			names = append(names, name)
		}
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

	all := slices.Clone(former)
	for _, archive := range archives {
		all = append(all, formerOfReset(profile, archive)...)
	}
	var cleared []formerStorage
	for _, f := range all {
		if f.clear(inUse, remove) {
			cleared = append(cleared, f)
		}
	}
	// Records can name one folder with several IDs, of which it has the last.
	isClear := func(f formerStorage) bool {
		return slices.ContainsFunc(cleared, func(c formerStorage) bool { return c.directory == f.directory && c.Volume == f.Volume })
	}
	for _, f := range all {
		if !isClear(f) && !slices.Contains(left, f.directory) {
			left = append(left, f.directory)
		}
	}

	var failures []error
	for _, path := range copies {
		if _, err := os.Lstat(path); err == nil && !overlapsInUse(path, inUse) {
			failures = append(failures, remove(path))
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			failures = append(failures, err)
		}
	}
	for _, path := range archives {
		info, err := os.Lstat(path)
		switch {
		case errors.Is(err, os.ErrNotExist) || overlapsInUse(path, inUse):
		case err != nil:
			failures = append(failures, err)
		case !info.IsDir():
			failures = append(failures, remove(path))
		default:
			failures = append(failures, removeResetArchive(path, !slices.ContainsFunc(formerOfReset(profile, path), func(f formerStorage) bool { return !isClear(f) }), remove))
		}
	}

	marks := record.backupMarks(profile)
	backups := slices.DeleteFunc(slices.Clone(record.Backups), func(dir string) bool {
		if StorageContains(profile, dir) {
			_, err := os.Lstat(dir)
			return errors.Is(err, os.ErrNotExist)
		}
		f := formerStorage{storageMark: marks[dir], directory: dir}
		return slices.Contains(former, f) && isClear(f)
	})
	if len(backups) != len(record.Backups) {
		maps.DeleteFunc(marks, func(dir string, _ storageMark) bool { return !slices.Contains(backups, dir) })
		record.Backups, record.BackupMarks = backups, marks
		failures = append(failures, writeStorageJSON(filepath.Join(profile, locationFile), record))
	}
	// Last: with its marker a folder is still told after an interruption.
	for _, f := range cleared {
		f.release(inUse)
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

// marked reports whether the folder is certain to be this environment's.
func (f formerStorage) marked() bool {
	return f.ID != "" && f.marker() == f.ID
}

// marker is the ID the folder has now, or "".
func (f formerStorage) marker() string {
	path := filepath.Join(f.directory, storageMarker)
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	id, err := os.ReadFile(path)
	if err != nil || !validStorageID(string(id)) {
		return ""
	}
	return string(id)
}

// away reports whether the folder, which is not there, may be on a disk that is
// not connected, and not deleted by hand.
func (f formerStorage) away() bool {
	if !storageVolumeOnline(f.directory, storageVolumeContainers(runtime.GOOS)) {
		return true
	}
	if f.Volume != "" {
		return volumeOfStorage(f.directory) != f.Volume
	}
	// A disk that was mounted there leaves an empty folder.
	entries, err := os.ReadDir(filepath.Dir(f.directory))
	return err == nil && len(entries) == 0
}

var volumeOfStorage = storageVolumeID

// clear deletes the copy in the folder, if that is certain to be this
// environment's, and reports whether there is none now. The storage in use is
// not a copy.
func (f formerStorage) clear(inUse string, remove func(state string) error) bool {
	state := f.state()
	if overlapsInUse(state, inUse) {
		return true
	}
	info, err := os.Lstat(state)
	if errors.Is(err, os.ErrNotExist) {
		if _, err := os.Lstat(f.directory); err == nil && f.Volume == "" {
			return true
		}
		return !f.away()
	}
	if f.ID != "" && f.Volume != "" && !f.marked() && f.marker() != "" && !f.away() {
		// Emptied and given to another environment on the same disk.
		return true
	}
	if err != nil || !info.IsDir() || !f.marked() || stoppedStorage(state) != nil {
		return false
	}
	if info, err := os.Lstat(f.directory); err != nil || !info.IsDir() {
		return false
	}
	return remove(state) == nil
}

// release takes its marker from a folder without a copy, and the folder with it
// if nothing else is there.
func (f formerStorage) release(inUse string) {
	if !f.linked && f.marked() && !overlapsInUse(f.state(), inUse) && os.Remove(filepath.Join(f.directory, storageMarker)) == nil {
		_ = os.Remove(f.directory)
	}
}
