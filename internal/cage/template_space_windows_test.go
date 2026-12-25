package cage

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/Lee-xeo/Claude-Cage/internal/vmname"
)

// templateForTest makes a finished template with a disk of some megabytes in
// a state folder with a name such as a user picks, on NTFS.
func templateForTest(t *testing.T) (state, disk string, data []byte) {
	t.Helper()
	battery, free := templateOnBattery, templateFree
	templateOnBattery = func() bool { return false }
	t.Cleanup(func() { templateOnBattery, templateFree = battery, free })
	state = filepath.Join(t.TempDir(), "Cage lite 环境", "state")
	disk = filepath.Join(state, "lima", vmname.Template, "disk")
	if err := os.MkdirAll(filepath.Dir(disk), 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range 1 << 17 {
		data = append(data, byte(i), byte(i>>8), byte(i>>16), 0)
	}
	data = bytes.Repeat(data, 8)
	writeTemplate(t, state, disk, data)
	if todo, err := compressible(disk); err != nil {
		t.Fatal(err)
	} else if !todo {
		t.Skip("the temporary folder is not on NTFS")
	}
	return state, disk, data
}

func writeTemplate(t *testing.T, state, disk string, data []byte) {
	t.Helper()
	if err := os.WriteFile(disk, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, ".agent-vm-base-version"), []byte("100\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// checkTemplate: the disk reads as data, compressed or not.
func checkTemplate(t *testing.T, disk string, data []byte, compressed bool) {
	t.Helper()
	if todo, err := compressible(disk); err != nil || todo == compressed {
		t.Fatalf("compressed: %v, want %v: %v", !todo, compressed, err)
	}
	if got, err := os.ReadFile(disk); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("the disk reads differently: %v", err)
	}
}

func TestCompressTemplate(t *testing.T) {
	state, disk, data := templateForTest(t)
	dated := time.Unix(1700000000, 0)
	if err := os.Chtimes(disk, dated, dated); err != nil {
		t.Fatal(err)
	}
	before, after, err := CompressTemplate(state)
	if err != nil || before != int64(len(data)) || after <= 0 || after > before*7/10 {
		t.Fatalf("%d bytes now take %d: %v", before, after, err)
	}
	checkTemplate(t, disk, data, true)
	info, err := os.Stat(disk)
	if err != nil || info.Size() != int64(len(data)) || !info.ModTime().Equal(dated) {
		t.Fatalf("size or date changed: %v %v", info, err)
	}
	if n := HostBytes(disk, info); n != after {
		t.Fatalf("counts for %d bytes, takes %d", n, after)
	}
	if usage, err := DiskImageUsage(filepath.Dir(disk)); err != nil || usage.HostAllocatedBytes != after {
		t.Fatalf("shown as %+v: %v", usage, err)
	}
	// Done: the file itself says so, wherever it is moved.
	if before, _, err := CompressTemplate(state); err != nil || before != 0 {
		t.Fatalf("compressed twice: %d %v", before, err)
	}
	archive := filepath.Join(state, "archive")
	if err := os.Rename(filepath.Dir(disk), archive); err != nil {
		t.Fatal(err)
	}
	checkTemplate(t, filepath.Join(archive, "disk"), data, true)
	if err := os.Rename(archive, filepath.Dir(disk)); err != nil {
		t.Fatal(err)
	}
	// A storage move copies it whole, to an ordinary file.
	moved := filepath.Join(t.TempDir(), "moved")
	if err := os.Mkdir(moved, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := copyStorage(t.Context(), state, moved, nil); err != nil {
		t.Fatal(err)
	}
	movedDisk := filepath.Join(moved, "lima", vmname.Template, "disk")
	checkTemplate(t, movedDisk, data, false)
	if before, after, err := CompressTemplate(moved); err != nil || after >= before {
		t.Fatalf("after a move: %d %d %v", before, after, err)
	}
	checkTemplate(t, movedDisk, data, true)
	// So is a template built anew.
	if err := os.Remove(disk); err != nil {
		t.Fatal(err)
	}
	data = append(data, "newer"...)
	writeTemplate(t, state, disk, data)
	if before, _, err := CompressTemplate(state); err != nil || before == 0 {
		t.Fatalf("a new template: %d %v", before, err)
	}
	checkTemplate(t, disk, data, true)
}

// A state folder that is a link to another place, as a moved storage is.
func TestCompressTemplateThroughStorageLink(t *testing.T) {
	state, disk, data := templateForTest(t)
	link := filepath.Join(t.TempDir(), "state")
	if err := linkStorage(link, state); err != nil {
		t.Fatal(err)
	}
	if before, after, err := CompressTemplate(link); err != nil || after >= before {
		t.Fatalf("%d %d %v", before, after, err)
	}
	checkTemplate(t, disk, data, true)
}

// Nothing is touched when it is not the time, and the lock is given back.
func TestCompressTemplateLeavesItAlone(t *testing.T) {
	state, disk, data := templateForTest(t)
	refused := func(name string, later bool) {
		t.Helper()
		before, _, err := CompressTemplate(state)
		if before != 0 || errors.Is(err, ErrTemplateLater) != later {
			t.Errorf("%s: %d %v", name, before, err)
		}
		checkTemplate(t, disk, data, false)
	}

	templateOnBattery = func() bool { return true }
	refused("on battery", true)
	templateOnBattery = func() bool { return false }

	lock, err := lockTemplate(state)
	if err != nil || lock == nil {
		t.Fatalf("the lock was not given back: %v", err)
	}
	refused("cloned or replaced now", true)
	lock.Close()

	templateFree = func(string) (uint64, error) { return uint64(len(data)) - 1, nil }
	refused("little space", false)
	templateFree = freeBytes

	marker := filepath.Join(state, ".agent-vm-base-version")
	if err := os.Rename(marker, marker+".aside"); err != nil {
		t.Fatal(err)
	}
	refused("not finished", false)
	if err := os.Rename(marker+".aside", marker); err != nil {
		t.Fatal(err)
	}

	name, err := windows.UTF16PtrFromString(disk)
	if err != nil {
		t.Fatal(err)
	}
	held, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	refused("open in another program", false)
	_ = windows.CloseHandle(held)

	if before, _, err := CompressTemplate(state); err != nil || before == 0 {
		t.Fatalf("afterwards: %d %v", before, err)
	}
	checkTemplate(t, disk, data, true)
}
