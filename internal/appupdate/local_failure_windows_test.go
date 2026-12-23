package appupdate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

const diskFull = syscall.Errno(windows.ERROR_DISK_FULL)

// hold opens path without sharing until the test ends or release runs, as
// backup and security software does.
func hold(t *testing.T, path string) (release func()) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() { windows.CloseHandle(h) }
}

func TestHeldProgramFileKeepsThePatch(t *testing.T) {
	p := newPatchRelease(t)
	release := hold(t, filepath.Join(p.installed, "Cage.exe"))
	_, err := p.update(context.Background())
	release()
	if err == nil || !strings.Contains(err.Error(), "原因是安装目录中的 Cage.exe 正被其他程序占用") {
		t.Fatalf("while held: %v", err)
	}
	if skip, _ := os.ReadFile(p.job(patchSkip)); len(skip) != 0 || len(p.requests[p.Archive.Name]) != 0 {
		t.Fatalf("a held file gave up the patch: skip %q, requests %q", skip, p.requests)
	}
	state, err := p.update(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	p.patched(t, state)
}
