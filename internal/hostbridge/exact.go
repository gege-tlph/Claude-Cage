package hostbridge

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/Lee-xeo/Claude-Cage/internal/paths"
)

// A file tool resolves the links in a path, shows the resolved path to the
// user and waits for the answer. The functions here then open what is at that
// path and nothing else: a file or folder reached through a link that was not
// there before is refused before anything is read, changed or created.

// changedPathError is a path that leads somewhere else than when it was
// resolved.
type changedPathError struct{ path string }

func (e *changedPathError) Error() string {
	return fmt.Sprintf("%s changed while the request waited: part of the path was replaced or now leads somewhere else, so nothing was done; check the path and try again", e.path)
}

func pathChanged(err error) bool {
	_, changed := errors.AsType[*changedPathError](err)
	return changed
}

// readExactFolder lists the folder at path, unsorted.
func readExactFolder(path string) ([]fs.DirEntry, error) {
	f, err := openExact(path, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}

// readExactFile reads the file at path, up to limit bytes.
func readExactFile(path string, limit int64) ([]byte, error) {
	f, err := openExact(path, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

// checkExactPath refuses a path, whose links are already resolved, that leads
// somewhere else now. It is for a folder a command starts in: the system takes
// that as a path, so it can only be checked just before.
func checkExactPath(path string) error {
	now, err := paths.Resolve(path)
	if err != nil {
		return err
	}
	if !paths.Equal(paths.Host(now), paths.Host(path)) {
		return &changedPathError{path}
	}
	return nil
}
