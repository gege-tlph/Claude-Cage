// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package instance

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
	"gotest.tools/v3/assert"

	"github.com/lima-vm/lima/v2/pkg/limatype"
)

// A clone that fails after its disk was copied, here at a file that another
// program holds, takes the copy along; the source and an instance that was
// there before stay. A rename moves the files: what it moved must stay.
func TestFailedCloneLeavesNothing(t *testing.T) {
	// Short: the instances' sockets have to fit in it.
	home, err := os.MkdirTemp("", "cl")
	assert.NilError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("LIMA_HOME", home)
	from := filepath.Join(home, "from")
	assert.NilError(t, os.Mkdir(from, 0o700))
	for name, data := range map[string]string{"disk": "a disk", "lima-version": "2.0.0", "lima.yaml": "vmType: qemu\n"} {
		assert.NilError(t, os.WriteFile(filepath.Join(from, name), []byte(data), 0o600))
	}
	name, err := windows.UTF16PtrFromString(filepath.Join(from, "lima-version"))
	assert.NilError(t, err)
	held, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	assert.NilError(t, err)
	defer func() { _ = windows.CloseHandle(held) }()
	inst := &limatype.Instance{Name: "from", Dir: from, Status: limatype.StatusStopped}

	_, err = CloneOrRename(t.Context(), inst, "to", false)
	assert.ErrorContains(t, err, "lima-version")
	_, err = os.Stat(filepath.Join(home, "to"))
	assert.Assert(t, os.IsNotExist(err), "the failed clone is still there: %v", err)
	disk, err := os.ReadFile(filepath.Join(from, "disk"))
	assert.NilError(t, err)
	assert.Equal(t, string(disk), "a disk")

	other := filepath.Join(home, "other", "disk")
	assert.NilError(t, os.Mkdir(filepath.Dir(other), 0o700))
	assert.NilError(t, os.WriteFile(other, []byte("another disk"), 0o600))
	_, err = CloneOrRename(t.Context(), inst, "other", false)
	assert.ErrorContains(t, err, "already exists")
	_, err = os.Stat(other)
	assert.NilError(t, err)

	_, err = CloneOrRename(t.Context(), inst, "renamed", true)
	assert.ErrorContains(t, err, "lima-version")
	disk, err = os.ReadFile(filepath.Join(home, "renamed", "disk"))
	assert.NilError(t, err)
	assert.Equal(t, string(disk), "a disk")
}
