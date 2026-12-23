package workbench

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/guestos"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/hostimage"
	"github.com/Lee-xeo/Claude-Cage/internal/state"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
)

// removedGuestsDir, in state, holds environments of systems Cage no longer
// runs, kept by choice while starting a new Debian environment.
// It is on the same disk as the environment, so setting one aside only
// renames its files.
const removedGuestsDir = "guests-removed"

// removedGuestManifest is written next to an environment set aside: moved
// paths keep their place relative to state, the profile's records are copied
// under profile/.
type removedGuestManifest struct {
	Version   int      `json:"version"`
	System    string   `json:"system"`
	CreatedAt int64    `json:"created_at"`
	Moved     []string `json:"moved"`
	Copied    []string `json:"copied,omitempty"`
	Removed   []string `json:"removed,omitempty"`
}

// abandonedEnvironmentSystem names the no longer supported Linux system of
// the existing environment, or of an installation an earlier version
// recorded, "" when there is none.
func (s *Server) abandonedEnvironmentSystem() string {
	if system := hostimage.AbandonedEnvironment(filepath.Join(s.profile, "state")); system != "" {
		return system
	}
	if pending, err := guestos.LoadInstallation(s.profile); err == nil && pending != nil && hostimage.AbandonedLinux(pending.System) {
		return pending.System
	}
	return ""
}

func (s *Server) abandonedVMRunning(ctx context.Context, name string) (bool, error) {
	if s.abandonedVMState != nil {
		return s.abandonedVMState(ctx, name)
	}
	// The Lima home cmd/cage uses: with moved storage, the default one
	// would make a running VM look missing.
	home, logical := s.commandLimaHome()
	inst, err := vm.InstanceAt(ctx, home, logical, name)
	if errors.Is(err, vm.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// A Broken VM whose config is readable still has one of its processes.
	return inst.Status == vm.Running || inst.Orphaned || inst.Status == vm.Broken && inst.ConfigErr == nil, nil
}

// oldStateRemoval deletes what is left of old environments, but not the system
// images downloaded for them: guest-media/ubuntu-*, and those in the download
// cache (limaDownloads) that the cache in use does not have. Links are
// removed, never followed.
type oldStateRemoval struct {
	// downloads is the download cache in use.
	downloads string
	failures  []error
}

// limaDownloads is where a storage folder keeps its downloads, one folder each
// with the file in data. At the default location that is the state folder.
var limaDownloads = filepath.Join("cache", "lima", "download", "by-url-sha256")

// cache deletes the folder dir, which is path in the storage folder, but the
// downloads in it.
func (r *oldStateRemoval) cache(dir, path string) {
	r.each(dir, func(child string, entry os.DirEntry) {
		name := filepath.Join(path, entry.Name())
		switch {
		case entry.IsDir() && path == limaDownloads && !r.downloaded(child, entry.Name()):
		case entry.IsDir() && strings.HasPrefix(limaDownloads+string(filepath.Separator), name+string(filepath.Separator)):
			r.cache(child, name)
		default:
			r.remove(child)
		}
	})
}

// downloaded reports whether the download in dir is unfinished or in the cache
// in use as well.
func (r *oldStateRemoval) downloaded(dir, name string) bool {
	old, err := os.Lstat(filepath.Join(dir, "data"))
	if err != nil || !old.Mode().IsRegular() {
		return true
	}
	used, err := os.Stat(filepath.Join(r.downloads, name, "data"))
	return r.downloads != "" && err == nil && used.Size() == old.Size()
}

func (r *oldStateRemoval) remove(path string) {
	if err := host.RemoveAllWritable(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		r.failures = append(r.failures, err)
	}
}

// each calls visit for what is in dir, a real directory, then removes dir if
// nothing is left in it.
func (r *oldStateRemoval) each(dir string, visit func(path string, entry os.DirEntry)) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		r.failures = append(r.failures, err)
		return
	}
	for _, entry := range entries {
		visit(filepath.Join(dir, entry.Name()), entry)
	}
	_ = os.Remove(dir)
}

// state deletes a folder with the files of an environment laid out as in the
// state folder: a copy of that, or one environment set aside in it.
func (r *oldStateRemoval) state(dir string, entry os.DirEntry) {
	if !entry.IsDir() {
		r.remove(dir)
		return
	}
	r.each(dir, func(path string, entry os.DirEntry) {
		switch {
		case entry.IsDir() && entry.Name() == removedGuestsDir:
			r.each(path, r.state)
		case entry.IsDir() && entry.Name() == "cache":
			r.cache(path, "cache")
		case entry.IsDir() && entry.Name() == "guest-media":
			r.each(path, func(media string, entry os.DirEntry) {
				if image, _ := filepath.Match("ubuntu-*", entry.Name()); !image || !entry.IsDir() {
					r.remove(media)
				}
			})
		default:
			r.remove(path)
		}
	})
}

// removeSetAsideGuests deletes the environments setAsideAbandonedEnvironment
// moved whose folder chosen names, but not the images downloaded for them.
func removeSetAsideGuests(stateDir string, chosen func(name string) bool) error {
	var r oldStateRemoval
	root := filepath.Join(stateDir, removedGuestsDir)
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		// A link in its place: only with all of them, which "" stands for.
		if chosen("") {
			r.remove(root)
		}
		return errors.Join(r.failures...)
	}
	r.each(root, func(path string, entry os.DirEntry) {
		if chosen(entry.Name()) {
			r.state(path, entry)
		}
	})
	return errors.Join(r.failures...)
}

// removeKeptState deletes a copy of the state folder that a move or a reset of
// the environment's storage kept.
func (s *Server) removeKeptState(dir string) error {
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var r oldStateRemoval
	if location, err := cage.GetStorageLocation(s.profile); err == nil {
		r.downloads = filepath.Join(location.Directory, limaDownloads)
	}
	r.state(dir, fs.FileInfoToDirEntry(info))
	err = errors.Join(r.failures...)
	if err != nil {
		diagnostics.Log("error", "storage", "deleting an old copy of the environment storage: "+diagnostics.Redact(err.Error()))
	}
	return err
}

// setAsideAbandonedEnvironment moves every file of an environment created
// from a no longer supported system to state/guests-removed/<system>-<time>,
// so that the next start creates a Debian environment. Nothing is deleted:
// on any failure everything moved so far is put back. It runs under the
// operation lock.
func (s *Server) setAsideAbandonedEnvironment() (string, error) {
	system := s.abandonedEnvironmentSystem()
	if system == "" {
		return "", errors.New("没有需要保留的旧 Ubuntu 环境")
	}
	stateDir := filepath.Join(s.profile, "state")
	s.setMessage("正在停止旧 Ubuntu 环境…")
	if err := s.hookStopEnv(s.operationContext()); err != nil {
		return "", fmt.Errorf("停止旧 Ubuntu 环境失败，未做任何改动：%w", err)
	}
	entries, err := os.ReadDir(filepath.Join(stateDir, "lima"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	var machines []string
	for _, entry := range entries {
		// _config and the other underscore folders are Lima's own, shared
		// with the next environment.
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), "_") {
			machines = append(machines, entry.Name())
		}
	}
	for _, name := range machines {
		running, err := s.abandonedVMRunning(s.operationContext(), name)
		if err != nil {
			return "", fmt.Errorf("无法确认旧环境 %s 已停止，未做任何改动：%w", name, err)
		}
		if running {
			return "", fmt.Errorf("旧环境 %s 仍在运行，请先关闭它后重试；未做任何改动", name)
		}
	}

	var moves []string
	for _, name := range machines {
		moves = append(moves, filepath.Join("lima", name))
		moves = append(moves, state.Owned(name)...)
	}
	moves = append(moves, state.BaseVersion, state.BaseBuiltBy)
	caches, _ := filepath.Glob(filepath.Join(stateDir, "guest-media", "ubuntu-*"))
	for _, cache := range caches {
		moves = append(moves, filepath.Join("guest-media", filepath.Base(cache)))
	}
	// The image choice goes last: until it has moved, the environment is
	// still refused as it was.
	for _, name := range hostimage.ChoiceFiles() {
		moves = append(moves, filepath.Join("guest-media", name))
	}
	present := moves[:0]
	for _, rel := range moves {
		if _, err := os.Lstat(filepath.Join(stateDir, rel)); err == nil {
			present = append(present, rel)
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	moves = present

	// The installation record lives in the profile, which may be on another
	// disk than state: it is copied, and removed once everything moved.
	var removed []string
	if pending, err := guestos.LoadInstallation(s.profile); err == nil && pending != nil && hostimage.AbandonedLinux(pending.System) {
		removed = []string{"guest-install-media-" + pending.ID.String() + ".json", "guest-install.json"}
	}
	copied := []string{guestprofile.Filename}
	records := map[string][]byte{}
	for _, name := range append(append([]string{}, copied...), removed...) {
		data, err := os.ReadFile(filepath.Join(s.profile, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		records[name] = data
	}

	root := filepath.Join(stateDir, removedGuestsDir)
	if err := host.EnsurePrivateDir(root); err != nil {
		return "", err
	}
	base := system + "-" + time.Now().Format("20060102-150405")
	target := filepath.Join(root, base)
	for i := 2; ; i++ {
		if err = os.Mkdir(target, 0o700); !errors.Is(err, os.ErrExist) {
			break
		}
		target = filepath.Join(root, fmt.Sprintf("%s-%d", base, i))
	}
	if err != nil {
		return "", err
	}
	if err := host.EnsurePrivateDir(target); err != nil {
		_ = os.Remove(target)
		return "", err
	}
	s.setMessage("正在把旧 Ubuntu 环境原样移到 " + filepath.Join("state", removedGuestsDir, filepath.Base(target)) + " …")

	manifest := removedGuestManifest{Version: 1, System: system, CreatedAt: time.Now().Unix(), Moved: []string{}}
	var done []string
	var deleted []string
	rollback := func() {
		ok := true
		for i := len(done) - 1; i >= 0; i-- {
			if os.Rename(filepath.Join(target, done[i]), filepath.Join(stateDir, done[i])) != nil {
				ok = false
			}
		}
		for _, name := range deleted {
			if os.WriteFile(filepath.Join(s.profile, name), records[name], 0o600) != nil {
				ok = false
			}
		}
		// Keep the folder whenever anything could not be put back.
		if ok {
			_ = os.RemoveAll(target)
		}
	}
	for name, data := range records {
		path := filepath.Join(target, "profile", name)
		if err := host.EnsurePrivateDir(filepath.Dir(path)); err != nil {
			rollback()
			return "", err
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			rollback()
			return "", err
		}
		manifest.Copied = append(manifest.Copied, name)
	}
	for _, rel := range moves {
		destination := filepath.Join(target, rel)
		if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
			rollback()
			return "", err
		}
		if err := os.Rename(filepath.Join(stateDir, rel), destination); err != nil {
			rollback()
			return "", fmt.Errorf("移动旧 Ubuntu 环境的 %s 失败，已全部放回原处：%w", rel, err)
		}
		done = append(done, rel)
		manifest.Moved = append(manifest.Moved, filepath.ToSlash(rel))
	}
	for _, name := range removed {
		if _, ok := records[name]; ok {
			manifest.Removed = append(manifest.Removed, name)
		}
	}
	if err := writePrivate(filepath.Join(target, "manifest.json"), manifest); err != nil {
		rollback()
		return "", err
	}
	for _, name := range manifest.Removed {
		if err := os.Remove(filepath.Join(s.profile, name)); err != nil {
			rollback()
			return "", err
		}
		deleted = append(deleted, name)
	}
	return target, nil
}
