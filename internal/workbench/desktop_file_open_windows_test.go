package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func withShellThread(t *testing.T) {
	t.Helper()
	runtime.LockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && err != windows.Errno(windows.S_FALSE) {
		runtime.UnlockOSThread()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		windows.CoUninitialize()
		runtime.UnlockOSThread()
	})
}

func shellItemPath(t *testing.T, item unsafe.Pointer) string {
	t.Helper()
	buffer := make([]uint16, windows.MAX_PATH)
	if ok, _, _ := fileShell.NewProc("SHGetPathFromIDListW").Call(uintptr(item), uintptr(unsafe.Pointer(&buffer[0]))); ok == 0 {
		t.Fatal("the shell item names no path")
	}
	return windows.UTF16ToString(buffer)
}

// The item that opens is the folder or file asked for, whatever lies beside
// it under the same name.
func TestParseShellItemNamesThePathItself(t *testing.T) {
	withShellThread(t)
	project := filepath.Join(t.TempDir(), "项目 #+%,;")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"report", "report.v1", "archive.zip", "run.cmd"} {
		folder := filepath.Join(project, "folders", name)
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, program := range []string{".cmd", ".bat", ".exe", ".com", ".lnk"} {
			if err := os.WriteFile(folder+program, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		item, err := parseShellItem(folder, true)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := shellItemPath(t, item); !strings.EqualFold(got, folder) {
			t.Errorf("opening %s would open %s", folder, got)
		}
		windows.CoTaskMemFree(item)
		// A path that was a file when it was checked.
		if item, err := parseShellItem(folder, false); err == nil {
			windows.CoTaskMemFree(item)
			t.Errorf("the folder %s was accepted as a file", name)
		}
	}
	for _, name := range []string{"notes.txt", "notes", "data.zip", "run.cmd"} {
		file := filepath.Join(project, "files", name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{file, file + ".cmd"} {
			if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		item, err := parseShellItem(file, false)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := shellItemPath(t, item); !strings.EqualFold(got, file) {
			t.Errorf("opening %s would open %s", file, got)
		}
		windows.CoTaskMemFree(item)
		// A path that was a folder when it was checked.
		if item, err := parseShellItem(file, true); err == nil {
			windows.CoTaskMemFree(item)
			t.Errorf("the file %s was accepted as a folder", name)
		}
	}
	// A name with a program beside it, and nothing of its own.
	lone := filepath.Join(project, "lone")
	if err := os.WriteFile(lone+".cmd", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, directory := range []bool{true, false} {
		if item, err := parseShellItem(lone, directory); err == nil {
			t.Errorf("a missing path resolved to %s", shellItemPath(t, item))
			windows.CoTaskMemFree(item)
		}
	}
}

// Opens a folder on the desktop, so it runs only when asked for.
func TestDesktopFolderOpensBesideProgram(t *testing.T) {
	if os.Getenv("CAGE_TEST_NATIVE_OPEN") != "1" {
		t.Skip("explicit desktop integration test")
	}
	project := t.TempDir()
	folder, marker := filepath.Join(project, "report"), filepath.Join(project, "ran.txt")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(folder+".cmd", []byte("@echo ran> \"%~dp0ran.txt\"\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := openGuestRequestedFile(folder, "open"); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		time.Sleep(100 * time.Millisecond)
		if _, err := os.Stat(marker); err == nil {
			t.Fatal("opening the folder ran the program beside it")
		}
	}
}
