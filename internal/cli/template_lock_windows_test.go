package cli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/state"
	"github.com/Lee-xeo/Claude-Cage/internal/vm/vmtest"
	"github.com/Lee-xeo/Claude-Cage/internal/vmname"
)

// The base is not compressed while a start clones it or a setup replaces it:
// both take the same lock.
func TestBaseLockHoldsBackCompression(t *testing.T) {
	te := newTestEnv(t, vmtest.New())
	disk := filepath.Join(string(te.state), "lima", vmname.Template, "disk")
	if err := os.MkdirAll(filepath.Dir(disk), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(disk, make([]byte, 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := te.state.Write(state.BaseVersion, []byte("100\n")); err != nil {
		t.Fatal(err)
	}
	unlock, err := te.lockVM(t.Context(), vmname.Template)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if before, _, err := cage.CompressTemplate(string(te.state)); before != 0 || !errors.Is(err, cage.ErrTemplateLater) {
		t.Fatalf("%d %v", before, err)
	}
}
