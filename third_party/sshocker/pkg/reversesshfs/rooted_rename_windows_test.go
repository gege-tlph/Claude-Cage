//go:build windows

package reversesshfs

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// A one-character name made the buffer shorter than the structure, and
// NtSetInformationFile refused it: `mv x a` failed on a shared folder (seen
// with upstream contribution #1446).
func TestSetNameOneCharacter(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "x"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	open := func(path string, access uint32) windows.Handle {
		t.Helper()
		p, err := windows.UTF16PtrFromString(path)
		if err != nil {
			t.Fatal(err)
		}
		h, err := windows.CreateFile(p, access, fileShareAll, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { windows.CloseHandle(h) })
		return h
	}
	parent := open(dir, windows.FILE_TRAVERSE|0x2 /* FILE_ADD_FILE */ |windows.SYNCHRONIZE)
	src := open(filepath.Join(dir, "x"), windows.DELETE|windows.SYNCHRONIZE)
	if err := setName(src, fileRenameInformationEx, 0, parent, "a"); err != nil {
		t.Fatalf("rename to a one-character name: %v", ntError(err))
	}
	if _, err := os.Stat(filepath.Join(dir, "a")); err != nil {
		t.Fatal(err)
	}
}
