// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package iso9660util

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"gotest.tools/v3/assert"
)

// setTempDir makes dir the temporary directory of this process.
func setTempDir(t *testing.T, dir string) {
	t.Helper()
	for _, name := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(name, dir)
	}
	assert.Equal(t, os.TempDir(), dir)
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	assert.NilError(t, err)
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestWriteLeavesNoWorkspace(t *testing.T) {
	broken := errors.New("broken file")
	for _, tc := range []struct {
		name    string
		content io.Reader
		want    error
	}{
		{"written", strings.NewReader("#!/bin/sh\n"), nil},
		{"unreadable entry", iotest.ErrReader(broken), broken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			temp := t.TempDir()
			setTempDir(t, temp)
			err := Write(filepath.Join(t.TempDir(), "cidata.iso"), "cidata", []Entry{
				{Path: "lima.env", Reader: strings.NewReader("LIMA_CIDATA_NAME=x\n")},
				{Path: "boot.Linux/00-setup.sh", Reader: tc.content},
			})
			assert.ErrorIs(t, err, tc.want)
			assert.Equal(t, len(names(t, temp)), 0, "left in the temporary directory: %v", names(t, temp))
		})
	}
}

// Only a folder that is certainly an abandoned workspace is removed.
func TestRemoveLeftWorkspaces(t *testing.T) {
	temp := t.TempDir()
	setTempDir(t, temp)
	files := []string{"lima-guestagent", "boot.sh", "lima.env"}
	day := 24 * time.Hour
	age := func(path string, d time.Duration) {
		at := time.Now().Add(-d)
		assert.NilError(t, os.Chtimes(path, at, at))
	}
	workspace := func(name string, old time.Duration, content ...string) string {
		dir := filepath.Join(temp, name)
		for _, f := range append(content, "boot.Linux/00-setup.sh") {
			assert.NilError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0o755))
			assert.NilError(t, os.WriteFile(filepath.Join(dir, f), []byte(f), 0o644))
			age(filepath.Join(dir, f), old)
		}
		age(filepath.Join(dir, "boot.Linux"), old)
		age(dir, old)
		return dir
	}
	workspace("diskfs_iso1", 2*day, files...)
	workspace("diskfs_iso4294967295", 30*day, files...)

	keep := []string{"diskfs_iso", "diskfs_iso12a", "diskfs_iso12345678901", "xdiskfs_iso12", "joliet12"}
	for _, name := range keep {
		workspace(name, 2*day, files...)
	}
	workspace("diskfs_iso20", day-time.Hour, files...)
	workspace("diskfs_iso21", 2*day, "boot.sh", "lima.env")
	touched := workspace("diskfs_iso22", 2*day, files...)
	age(filepath.Join(touched, "boot.Linux", "00-setup.sh"), time.Hour)
	workspace("diskfs_iso23", 2*day, "boot.sh", "lima.env", "lima-guestagent/file")
	assert.NilError(t, os.WriteFile(filepath.Join(temp, "diskfs_iso24"), nil, 0o644))
	age(filepath.Join(temp, "diskfs_iso24"), 2*day)
	keep = append(keep, "diskfs_iso20", "diskfs_iso21", "diskfs_iso22", "diskfs_iso23", "diskfs_iso24")

	// A link with the name, and the folder it leads to.
	target := filepath.Join(t.TempDir(), "target")
	assert.NilError(t, os.Rename(workspace("diskfs_iso25", 2*day, files...), target))
	link := filepath.Join(temp, "diskfs_iso25")
	if runtime.GOOS == "windows" {
		assert.NilError(t, exec.CommandContext(t.Context(), "cmd", "/c", "mklink", "/J", link, target).Run())
	} else {
		assert.NilError(t, os.Symlink(target, link))
	}
	keep = append(keep, "diskfs_iso25")

	RemoveLeftWorkspaces(files...)

	slices.Sort(keep)
	assert.DeepEqual(t, names(t, temp), keep)
	assert.DeepEqual(t, names(t, target), []string{"boot.Linux", "boot.sh", "lima-guestagent", "lima.env"})
	assert.DeepEqual(t, names(t, touched), []string{"boot.Linux", "boot.sh", "lima-guestagent", "lima.env"})
}

// A removal that stops half-way, here at a file in use, leaves a folder that
// the next one still recognizes.
func TestRemoveLeftWorkspaceResumes(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("an open file can be removed here")
	}
	temp := t.TempDir()
	setTempDir(t, temp)
	files := []string{"lima-guestagent", "boot.sh", "lima.env"}
	dir := filepath.Join(temp, "diskfs_iso7")
	old := time.Now().Add(-48 * time.Hour)
	reset := func() {
		assert.NilError(t, filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
			return errors.Join(err, os.Chtimes(path, old, old))
		}))
	}
	assert.NilError(t, os.MkdirAll(dir, 0o755))
	for _, name := range append([]string{"zz-last"}, files...) {
		assert.NilError(t, os.WriteFile(filepath.Join(dir, name), nil, 0o644))
	}
	reset()
	inUse, err := os.Open(filepath.Join(dir, "zz-last"))
	assert.NilError(t, err)
	RemoveLeftWorkspaces(files...)
	assert.DeepEqual(t, names(t, dir), []string{"boot.sh", "lima-guestagent", "lima.env", "zz-last"})
	assert.NilError(t, inUse.Close())
	reset()
	RemoveLeftWorkspaces(files...)
	assert.Equal(t, len(names(t, temp)), 0)
}
