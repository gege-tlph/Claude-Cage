package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// An archive with a compressed template is listed with the space it takes,
// not with the size its files read as.
func TestArchiveSizeIsTheSpaceTaken(t *testing.T) {
	dir := t.TempDir()
	disk := filepath.Join(dir, "lima-base", "disk")
	if err := os.MkdirAll(filepath.Dir(disk), 0o700); err != nil {
		t.Fatal(err)
	}
	const size = 4 << 20
	if err := os.WriteFile(disk, make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Server{}
	if n := s.measureDirBytes(dir); n != size+2 {
		t.Fatalf("ordinary files: %d bytes", n)
	}
	if out, err := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "compact.exe"), "/c", "/exe:xpress16k", disk).CombinedOutput(); err != nil {
		t.Skipf("this volume does not compress files: %v %s", err, out)
	}
	if n := s.measureDirBytes(dir); n >= size/2 {
		t.Fatalf("compressed: %d bytes", n)
	}
}
