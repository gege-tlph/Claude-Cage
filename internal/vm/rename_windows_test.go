package vm

import (
	"io"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/Lee-xeo/Claude-Cage/internal/durable"
)

// A VM whose disk a program still holds, as a QEMU that has not exited does,
// is not renamed: every file is where it was, and it can still be cloned.
func TestLimaRenameHeld(t *testing.T) {
	l := newTestLima(t)
	ctx := t.Context()
	none := []Mount{}
	if err := l.Create(ctx, "build", "template:debian-13", Settings{Mounts: &none}, io.Discard); err != nil {
		t.Fatal(err)
	}
	disk := filepath.Join(os.Getenv("LIMA_HOME"), "build", "disk")
	if err := os.WriteFile(disk, []byte("a disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := vmFiles(t, "build")
	name, err := windows.UTF16PtrFromString(disk)
	if err != nil {
		t.Fatal(err)
	}
	held, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(held) }()
	retries := durable.ReplaceRetries
	durable.ReplaceRetries = 1
	defer func() { durable.ReplaceRetries = retries }()
	if err := l.Rename(ctx, "build", "base"); err == nil {
		t.Fatal("renamed a VM whose disk is in use")
	}
	if !maps.Equal(vmFiles(t, "build"), before) {
		t.Fatal("a refused rename changed the VM")
	}
	if err := l.Clone(ctx, "build", "base"); err != nil {
		t.Fatalf("clone after a refused rename: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(os.Getenv("LIMA_HOME"), "base", "disk")); err != nil || string(data) != "a disk" {
		t.Fatalf("%q %v", data, err)
	}
}
