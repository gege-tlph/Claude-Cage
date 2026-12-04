// SPDX-License-Identifier: Apache-2.0
package qemu

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/lima-vm/lima/v2/pkg/executil"
	"github.com/lima-vm/lima/v2/pkg/limatype"
)

// spillDiskName is the instance's swap disk (driver.SpillDiskSize): made
// empty for each start, removed when QEMU exits. Cage's storage move skips
// it by this name (cage.SpillDiskName).
const spillDiskName = "memory-spill.qcow2"

// spillDiskSerial names the disk to the guest (/sys/block/vdX/serial).
const spillDiskSerial = "memory-spill"

// createSpillDisk replaces the instance's swap disk with an empty one of
// size bytes, a qcow2 file of a few hundred KiB that grows only as the guest
// writes to it. One left by a QEMU that did not exit cleanly goes here.
// With size 0 there is none, and "" is returned.
func createSpillDisk(ctx context.Context, arch limatype.Arch, instanceDir string, size uint64) (string, error) {
	path := filepath.Join(instanceDir, spillDiskName)
	if err := removeSpillDisk(path); err != nil {
		return "", err
	}
	if size == 0 {
		return "", nil
	}
	img := "qemu-img"
	if exe, _, err := Exe(arch); err == nil {
		beside := filepath.Join(filepath.Dir(exe), "qemu-img"+filepath.Ext(exe))
		if _, err := os.Stat(beside); err == nil {
			img = beside
		}
	}
	cmd := exec.CommandContext(ctx, img, "create", "-q", "-f", "qcow2", path, strconv.FormatUint(size, 10))
	cmd.SysProcAttr = executil.BackgroundSysProcAttr
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = removeSpillDisk(path)
		return "", fmt.Errorf("qemu-img create %s: %w: %s", spillDiskName, err, strings.TrimSpace(string(out)))
	}
	return path, nil
}

// removeSpillDisk removes path, "" or missing included.
func removeSpillDisk(path string) error {
	if path == "" {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// spillDiskArgs attach the swap disk. What the guest frees in it is reused
// in the file (discard; on Windows the file does not shrink until it is
// removed), its contents need no flushing (cache=unsafe), and
// a full host disk fails the guest's write instead of pausing the VM
// (werror=report). One queue: on Windows every queue of every disk takes one
// of QEMU's 64 wait handles (cage.WindowsMaxCPUs).
func spillDiskArgs(virtioBlk, path string) []string {
	return []string{
		"-drive", fmt.Sprintf("file=%s,if=none,id=memory-spill,format=qcow2,discard=unmap,detect-zeroes=unmap,cache=unsafe,werror=report,rerror=report", strings.ReplaceAll(path, ",", ",,")),
		"-device", fmt.Sprintf("%s,drive=memory-spill,serial=%s,num-queues=1", virtioBlk, spillDiskSerial),
	}
}
