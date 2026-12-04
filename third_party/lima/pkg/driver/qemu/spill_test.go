// SPDX-License-Identifier: Apache-2.0
package qemu

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lima-vm/lima/v2/pkg/limatype"
)

func TestSpillDiskArgs(t *testing.T) {
	args := strings.Join(spillDiskArgs("virtio-blk-pci", `C:\a,b\memory-spill.qcow2`), " ")
	for _, want := range []string{`file=C:\a,,b\memory-spill.qcow2,`, "discard=unmap", "werror=report", "cache=unsafe", "serial=memory-spill", "num-queues=1"} {
		if !strings.Contains(args, want) {
			t.Fatalf("%q lacks %q", args, want)
		}
	}
}

// Each start replaces a leftover disk with an empty one; size 0 leaves none.
func TestCreateSpillDiskReplacesLeftover(t *testing.T) {
	dir := t.TempDir()
	leftover := filepath.Join(dir, spillDiskName)
	if err := os.WriteFile(leftover, make([]byte, 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	if path, err := createSpillDisk(context.Background(), limatype.X8664, dir, 0); err != nil || path != "" {
		t.Fatalf("size 0: %q %v", path, err)
	}
	if _, err := os.Stat(leftover); !os.IsNotExist(err) {
		t.Fatalf("leftover kept: %v", err)
	}
	if _, err := exec.LookPath("qemu-img"); err != nil {
		if exe, _, err := Exe(limatype.X8664); err != nil || !fileExists(filepath.Join(filepath.Dir(exe), "qemu-img"+filepath.Ext(exe))) {
			t.Skip("qemu-img not found")
		}
	}
	path, err := createSpillDisk(context.Background(), limatype.X8664, dir, 4<<30)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() > 4<<20 {
		t.Fatalf("not an empty qcow2: %v %v", info, err)
	}
	if err := removeSpillDisk(path); err != nil || fileExists(path) {
		t.Fatalf("not removed: %v", err)
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
