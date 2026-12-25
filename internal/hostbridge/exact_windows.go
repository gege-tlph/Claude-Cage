package hostbridge

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Lee-xeo/Claude-Cage/internal/paths"
	"golang.org/x/sys/windows"
)

// handlePath is replaced by tests.
var handlePath = paths.HandlePath

// openExact opens the file or folder at path, whose links are already
// resolved, and refuses it when the open file is somewhere else. It creates
// and truncates nothing, so a refused file is left as it was.
func openExact(path string, flag int) (*os.File, error) {
	f, err := os.OpenFile(path, flag&^(os.O_CREATE|os.O_TRUNC), 0)
	if err != nil {
		return nil, err
	}
	if err := checkOpened(f, path); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// createExact creates the file at path, and the folders missing above it, and
// opens it for writing. A file already there is fs.ErrExist. Each one is
// created inside a folder already open and checked, not by its path.
func createExact(path string, perm os.FileMode) (*os.File, error) {
	folder := filepath.Dir(path)
	var missing []string
	root, err := os.OpenRoot(folder)
	for errors.Is(err, fs.ErrNotExist) && filepath.Dir(folder) != folder {
		missing = append(missing, filepath.Base(folder))
		folder = filepath.Dir(folder)
		root, err = os.OpenRoot(folder)
	}
	if err != nil {
		return nil, err
	}
	defer func() { root.Close() }()
	if err := checkRoot(root, folder); err != nil {
		return nil, err
	}
	for i := len(missing) - 1; i >= 0; i-- {
		if err := root.Mkdir(missing[i], 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		next, err := root.OpenRoot(missing[i])
		if err != nil {
			return nil, err
		}
		root.Close()
		root, folder = next, filepath.Join(folder, missing[i])
		if err := checkRoot(root, folder); err != nil {
			return nil, err
		}
	}
	return root.OpenFile(filepath.Base(path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
}

func checkRoot(root *os.Root, path string) error {
	f, err := root.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	return checkOpened(f, path)
}

// checkOpened refuses f when it is not the file or folder at path.
func checkOpened(f *os.File, path string) error {
	conn, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var at string
	var named bool
	var nameErr error
	if err := conn.Control(func(h uintptr) { at, named, nameErr = handlePath(windows.Handle(h)) }); err != nil {
		return err
	}
	if nameErr != nil {
		return &fs.PathError{Op: "open", Path: path, Err: nameErr}
	}
	if !named {
		// The driver cannot say where the open file is: compare it with
		// what the path leads to now.
		if err := checkExactPath(path); err != nil {
			return err
		}
		opened, err := f.Stat()
		if err != nil {
			return err
		}
		now, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !os.SameFile(opened, now) {
			return &changedPathError{path}
		}
		return nil
	}
	if !paths.Equal(paths.Host(at), paths.Host(path)) {
		return &changedPathError{path}
	}
	return nil
}
