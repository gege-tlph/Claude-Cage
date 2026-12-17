package vm

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

// QEMU's driver removes the serial log and QEMU writes a new one while the
// boot watch may hold the old one open for a read.
func TestConsoleReadLetsTheDriverReplaceTheLog(t *testing.T) {
	dir := t.TempDir()
	serial := filepath.Join(dir, "serial.log")
	if err := os.WriteFile(serial, []byte("Linux version old boot\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	start := serialOffset(dir)
	f, err := openConsole(serial)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := os.RemoveAll(serial); err != nil {
		t.Fatalf("remove while the console is read: %v", err)
	}
	if err := os.WriteFile(serial, []byte("Linux version new boot\n"), 0o600); err != nil {
		t.Fatalf("new log while the old one is open: %v", err)
	}
	if old, err := io.ReadAll(f); err != nil || string(old) != "Linux version old boot\n" {
		t.Fatalf("old log = %q, %v", old, err)
	}
	if console := readConsole(dir, start); string(console) != "Linux version new boot\n" {
		t.Fatalf("console = %q", console)
	}
}
