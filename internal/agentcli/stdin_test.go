package agentcli

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPendingInputNeverBlocks(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if pendingInput(r) {
		t.Fatal("an open, empty pipe has no input")
	}
	if _, err := w.Write([]byte(`{"username":"x"}`)); err != nil {
		t.Fatal(err)
	}
	if !pendingInput(r) {
		t.Fatal("written pipe data was not noticed")
	}
	empty, closed, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer empty.Close()
	closed.Close()
	w.Close()
	if pendingInput(empty) {
		t.Fatal("a closed, empty pipe has no input")
	}
	dir := t.TempDir()
	for name, content := range map[string]string{"empty": "", "full": "{}"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := pendingInput(f); got != (content != "") {
			t.Errorf("%s file: %v", name, got)
		}
		f.Close()
	}
}

// A parent that read stdin to its end hands on a handle at EOF (#1201).
func TestPendingInputIgnoresConsumedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "in")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := io.ReadAll(f); err != nil {
		t.Fatal(err)
	}
	if pendingInput(f) {
		t.Fatal("a file read to its end has no input")
	}
}

// .NET writes a UTF-8 byte order mark when it closes a redirected stdin it
// never wrote to (#1365); that alone is not input.
func TestPendingInputIgnoresLoneBOM(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows peeks the pipe without reading it")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if _, err := w.Write(utf8BOM); err != nil {
		t.Fatal(err)
	}
	if pendingInput(r) {
		t.Fatal("a lone byte order mark is not input")
	}
	if _, err := w.Write([]byte("{}")); err != nil {
		t.Fatal(err)
	}
	if !pendingInput(r) {
		t.Fatal("data after the byte order mark was not noticed")
	}
}
