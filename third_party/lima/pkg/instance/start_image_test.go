// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package instance

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/opencontainers/go-digest"
	"gotest.tools/v3/assert"

	"github.com/lima-vm/lima/v2/pkg/downloader"
	"github.com/lima-vm/lima/v2/pkg/driver"
	"github.com/lima-vm/lima/v2/pkg/limatype"
	"github.com/lima-vm/lima/v2/pkg/limatype/filenames"
	"github.com/lima-vm/lima/v2/pkg/registry"
	"github.com/lima-vm/lima/v2/pkg/store"
)

// imageDriver stands in for a hypervisor. Its CreateDisk renames the image as
// QEMU's does.
type imageDriver struct {
	driver.Driver
	inst *limatype.Instance
}

func (d *imageDriver) Info(context.Context) driver.Info { return driver.Info{Name: "imagetest"} }
func (d *imageDriver) Configure(_ context.Context, inst *limatype.Instance) (*driver.ConfiguredDriver, error) {
	d.inst = inst
	return &driver.ConfiguredDriver{Driver: d}, nil
}
func (d *imageDriver) Validate(context.Context) error { return nil }
func (d *imageDriver) Create(context.Context) error   { return nil }
func (d *imageDriver) InspectStatus(context.Context, *limatype.Instance) string {
	return limatype.StatusStopped
}

func (d *imageDriver) CreateDisk(context.Context) error {
	disk := filepath.Join(d.inst.Dir, filenames.Disk)
	if _, err := os.Stat(disk); err == nil {
		return nil
	}
	return os.Rename(filepath.Join(d.inst.Dir, filenames.Image), disk)
}

// imageInstance is an instance whose image is complete in the download cache,
// and a function that prepares its start.
func imageInstance(t *testing.T, image []byte) (dir string, prepare func() error) {
	t.Helper()
	root := t.TempDir()
	home, cache := filepath.Join(root, "lima"), filepath.Join(root, "cache")
	t.Setenv("LIMA_HOME", home)
	t.Setenv("CAGE_LIMA_CACHE_DIR", cache)
	const url = "https://images.invalid/image.raw"
	sum := digest.SHA512.FromBytes(image)
	shad := filepath.Join(cache, "download", "by-url-sha256", downloader.CacheKey(url))
	assert.NilError(t, os.MkdirAll(shad, 0o700))
	assert.NilError(t, os.WriteFile(filepath.Join(shad, "data"), image, 0o600))
	assert.NilError(t, os.WriteFile(filepath.Join(shad, "sha512.digest"), []byte(sum), 0o600))
	dir = filepath.Join(home, "vm")
	assert.NilError(t, os.MkdirAll(dir, 0o700))
	config := fmt.Sprintf("vmType: imagetest\nmountType: reverse-sshfs\nimages:\n- location: %q\n  arch: %q\n  digest: %q\ncontainerd: {user: false, system: false}\n",
		url, limatype.NewArch(runtime.GOARCH), sum)
	assert.NilError(t, os.WriteFile(filepath.Join(dir, filenames.LimaYAML), []byte(config), 0o600))
	registry.Register(t.Context(), func() driver.Driver { return &imageDriver{} })
	return dir, func() error {
		inst, err := store.Inspect(t.Context(), "vm")
		assert.NilError(t, err)
		inst.Disk = int64(len(image))
		_, err = Prepare(t.Context(), inst, "agent")
		return err
	}
}

// A copy that a stopped start cut off must not become the disk: the image is
// taken from the cache again, and what the copy left goes.
func TestPrepareCopiesAnUnusedImageAgain(t *testing.T) {
	image := bytes.Repeat([]byte("0123456789abcdef"), 1<<14)
	dir, prepare := imageInstance(t, image)
	assert.NilError(t, os.WriteFile(filepath.Join(dir, "image"), image[:1000], 0o600))
	assert.NilError(t, os.WriteFile(filepath.Join(dir, "image.tmp.123.1"), image[:1000], 0o600))

	assert.NilError(t, prepare())
	disk, err := os.ReadFile(filepath.Join(dir, "disk"))
	assert.NilError(t, err)
	assert.Assert(t, bytes.Equal(disk, image), "the disk is not the whole image")
	left, err := filepath.Glob(filepath.Join(dir, "image*"))
	assert.NilError(t, err)
	assert.Equal(t, len(left), 0, "%v", left)
}

// A disk in use is the guest's: whatever else is there, it stays.
func TestPrepareKeepsTheDisk(t *testing.T) {
	image := bytes.Repeat([]byte("0123456789abcdef"), 1<<10)
	dir, prepare := imageInstance(t, image)
	used := bytes.Repeat([]byte("used by a guest "), 1<<10)
	assert.NilError(t, os.WriteFile(filepath.Join(dir, "disk"), used, 0o600))
	assert.NilError(t, prepare())
	disk, err := os.ReadFile(filepath.Join(dir, "disk"))
	assert.NilError(t, err)
	assert.Assert(t, bytes.Equal(disk, used))
}
