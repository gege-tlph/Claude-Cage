// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package iso9660util

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/sirupsen/logrus"
)

// workspaceName is what Write calls the folder it collects an image in.
var workspaceName = regexp.MustCompile(`^diskfs_iso[0-9]{1,10}$`)

// RemoveLeftWorkspaces removes the workspaces that Write left in the temporary
// directory on Windows as long as it relied on go-diskfs to remove them, which
// does so before it closes their files. A folder is taken for one only if it
// has such a name, is no link, holds all of files directly, and nothing in it
// changed for a day. Everything else stays, and so does what cannot be removed.
//
// files go last and in the given order, so that a removal cut short can still
// be finished by the next one as long as the first of them is there.
func RemoveLeftWorkspaces(files ...string) {
	temp := os.TempDir()
	entries, err := os.ReadDir(temp)
	if err != nil {
		logrus.WithError(err).Debug("cannot look for old workspaces")
		return
	}
	removed := 0
	for _, e := range entries {
		dir := filepath.Join(temp, e.Name())
		if !workspaceName.MatchString(e.Name()) || !isLeftWorkspace(dir, files, time.Now().Add(-24*time.Hour)) {
			continue
		}
		if err := removeWorkspace(dir, files); err != nil {
			logrus.WithError(err).Debug("cannot remove an old workspace")
			continue
		}
		removed++
	}
	if removed > 0 {
		logrus.Infof("Removed %d old workspaces from the temporary directory", removed)
	}
}

func isLeftWorkspace(dir string, files []string, before time.Time) bool {
	// Neither a link nor a junction is a directory to Lstat.
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return false
	}
	for _, name := range files {
		if info, err := os.Lstat(filepath.Join(dir, name)); err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err == nil && !info.ModTime().Before(before) {
			err = errors.New("changed recently")
		}
		return err
	}) == nil
}

func removeWorkspace(dir string, files []string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !slices.Contains(files, e.Name()) {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	for _, name := range files {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return os.Remove(dir)
}
