//go:build !windows

package hostbridge

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// openExact opens the file or folder at path, whose links are already
// resolved, following no link on the way. It creates nothing.
func openExact(path string, flag int) (*os.File, error) {
	folder, err := openExactFolder(filepath.Dir(path), false)
	if err != nil {
		return nil, err
	}
	defer unix.Close(folder)
	fd, err := openAt(folder, filepath.Base(path), flag|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, exactError("open", folder, filepath.Base(path), path, err)
	}
	return os.NewFile(uintptr(fd), path), nil
}

// createExact creates the file at path, and the folders missing above it, and
// opens it for writing. A file already there is fs.ErrExist.
func createExact(path string, perm os.FileMode) (*os.File, error) {
	folder, err := openExactFolder(filepath.Dir(path), true)
	if err != nil {
		return nil, err
	}
	defer unix.Close(folder)
	fd, err := openAt(folder, filepath.Base(path), unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW, uint32(perm.Perm()))
	if err != nil {
		return nil, &fs.PathError{Op: "create", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}

// openExactFolder opens the folder at path one name at a time, each inside
// the folder just opened, so no link is followed whenever it was put there.
func openExactFolder(path string, create bool) (int, error) {
	folder, err := openFolderAt(unix.AT_FDCWD, "/")
	if err != nil {
		return -1, &fs.PathError{Op: "open", Path: "/", Err: err}
	}
	for _, name := range strings.Split(path, "/") {
		if name == "" {
			continue
		}
		next, err := openFolderAt(folder, name)
		if create && errors.Is(err, unix.ENOENT) {
			if err = unix.Mkdirat(folder, name, 0o755); err == nil || errors.Is(err, unix.EEXIST) {
				next, err = openFolderAt(folder, name)
			}
		}
		if err != nil {
			err = exactError("open", folder, name, path, err)
			unix.Close(folder)
			return -1, err
		}
		unix.Close(folder)
		folder = next
	}
	return folder, nil
}

// openFolderAt opens a folder to reach what is in it, which needs no right to
// list it where the system can tell the two apart.
func openFolderAt(folder int, name string) (fd int, err error) {
	for _, access := range folderAccess {
		fd, err = openAt(folder, name, access|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
		if !errors.Is(err, unix.EACCES) {
			break
		}
	}
	return fd, err
}

func openAt(folder int, name string, flag int, perm uint32) (int, error) {
	for {
		fd, err := unix.Openat(folder, name, flag|unix.O_CLOEXEC, perm)
		if err != unix.EINTR {
			return fd, err
		}
	}
}

// exactError is err from opening name in folder, or that path changed when
// name is a link.
func exactError(op string, folder int, name, path string, err error) error {
	if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
		var info unix.Stat_t
		if unix.Fstatat(folder, name, &info, unix.AT_SYMLINK_NOFOLLOW) != nil || info.Mode&unix.S_IFMT == unix.S_IFLNK {
			return &changedPathError{path}
		}
	}
	return &fs.PathError{Op: op, Path: path, Err: err}
}
