package reversesshfs

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/lima-vm/sshocker/pkg/util"
	"github.com/pkg/sftp"
	"golang.org/x/sys/windows"
)

// serveConfined runs serve on the pipes a project share has: the workbench
// holds one end of each, and its ssh process the other.
func serveConfined(t *testing.T, serve func(io.ReadWriteCloser) error) (*sftp.Client, <-chan error) {
	t.Helper()
	requests, clientOut, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	clientIn, replies, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		err := serve(&util.RWC{ReadCloser: requests, WriteCloser: replies})
		requests.Close()
		replies.Close()
		done <- err
		close(done)
	}()
	t.Cleanup(func() { clientOut.Close(); clientIn.Close(); <-done })
	client, err := sftp.NewClientPipe(clientIn, clientOut)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return client, done
}

var confinedServers = map[string]func(io.ReadWriteCloser, string) error{
	"confined": func(rwc io.ReadWriteCloser, root string) error {
		return ServeConfined(rwc, root, false, []string{".git"})
	},
	"confined as owner": func(rwc io.ReadWriteCloser, root string) error {
		return ServeConfinedAs(rwc, root, Owner{UID: 1000, GID: 1000}, false, []string{".git"})
	},
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The mounts of the VM itself, which it cannot run without, keep the
// directory they were given.
func TestRootedKeepsItsDirectory(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "base")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	client, _, _ := serveRooted(t, root, false)
	if _, err := client.Stat(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root, filepath.Join(parent, "renamed")); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Errorf("rename of the mounted directory: %v", err)
	}
	if err := os.Remove(root); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Errorf("removal of the mounted directory: %v", err)
	}
	time.Sleep(1200 * time.Millisecond)
	f, err := client.Create(filepath.Join(root, "file"))
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := os.RemoveAll(root); err == nil {
		t.Error("the mounted directory was removed")
	}
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		t.Fatalf("mounted directory: %v, %v", fi, err)
	}
	if err := client.Mkdir(filepath.Join(root, "dir")); err != nil {
		t.Fatalf("the mount no longer works: %v", err)
	}
}

func TestConfinedRootMovedByHost(t *testing.T) {
	for name, serve := range confinedServers {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			root, moved := filepath.Join(parent, "demo"), filepath.Join(parent, "renamed")
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
			note := filepath.Join(root, "note.txt")
			writeFile(t, note, "original")
			client, done := serveConfined(t, func(rwc io.ReadWriteCloser) error { return serve(rwc, root) })
			if _, err := client.Stat(note); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(root, moved); err != nil {
				t.Fatalf("the shared folder cannot be renamed: %v", err)
			}
			// Writes are refused from the first one on, and leave nothing.
			if f, err := client.Create(filepath.Join(root, "late")); err == nil {
				f.Close()
				t.Error("wrote to a folder that was moved away")
			}
			if err := client.Mkdir(filepath.Join(root, "late")); err == nil {
				t.Error("created a directory in a folder that was moved away")
			}
			if err := client.Remove(note); err == nil {
				t.Error("removed a file of a folder that was moved away")
			}
			// Another folder of the same name was not shared.
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
			writeFile(t, note, "replacement")
			time.Sleep(250 * time.Millisecond)
			if f, err := client.Open(note); err == nil {
				data, _ := io.ReadAll(f)
				f.Close()
				t.Errorf("read %q from a folder that was moved away", data)
			}
			if _, err := client.ReadDir(root); err == nil {
				t.Error("listed a folder that was moved away")
			}
			select {
			case err := <-done:
				if !errors.Is(err, ErrDirectoryGone) {
					t.Errorf("the share of a moved folder ended with %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the share of a moved folder does not end")
			}
			for dir, want := range map[string]string{root: "replacement", moved: "original"} {
				entries, err := os.ReadDir(dir)
				if err != nil || len(entries) != 1 {
					t.Errorf("%s has %v, %v", dir, entries, err)
				}
				if data, err := os.ReadFile(filepath.Join(dir, "note.txt")); err != nil || string(data) != want {
					t.Errorf("%s: %q, %v", dir, data, err)
				}
			}
		})
	}
}

func TestConfinedRootDeletedByHost(t *testing.T) {
	posix := func(root string) error { return os.RemoveAll(root) }
	// As FAT32 and older programs delete: the name stays until the last
	// handle of the directory is closed.
	pending := func(root string) error {
		if err := os.Remove(filepath.Join(root, "note.txt")); err != nil {
			return err
		}
		name, err := windows.UTF16PtrFromString(root)
		if err != nil {
			return err
		}
		fh, err := windows.CreateFile(name, windows.DELETE, fileShareAll, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err != nil {
			return err
		}
		defer windows.CloseHandle(fh)
		deleteFile := uint8(1)
		return windows.SetFileInformationByHandle(fh, windows.FileDispositionInfo, &deleteFile, 1)
	}
	for how, remove := range map[string]func(string) error{"posix": posix, "pending": pending} {
		for name, serve := range confinedServers {
			t.Run(name+" "+how, func(t *testing.T) {
				root := filepath.Join(t.TempDir(), "demo")
				if err := os.Mkdir(root, 0o700); err != nil {
					t.Fatal(err)
				}
				writeFile(t, filepath.Join(root, "note.txt"), "original")
				client, done := serveConfined(t, func(rwc io.ReadWriteCloser) error { return serve(rwc, root) })
				if _, err := client.ReadDir(root); err != nil {
					t.Fatal(err)
				}
				if err := remove(root); err != nil {
					t.Fatalf("the shared folder cannot be deleted: %v", err)
				}
				select {
				case err := <-done:
					if !errors.Is(err, ErrDirectoryGone) {
						t.Errorf("the share of a deleted folder ended with %v", err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("the share of a deleted folder does not end")
				}
				if err := os.Mkdir(root, 0o700); err != nil {
					t.Fatalf("the name of the deleted folder is still taken: %v", err)
				}
			})
		}
	}
}

// A share that ends the usual way leaves nothing that watches the folder.
func TestConfinedRootReleasedAfterDisconnect(t *testing.T) {
	root := filepath.Join(t.TempDir(), "demo")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	client, done := serveConfined(t, func(rwc io.ReadWriteCloser) error { return ServeConfined(rwc, root, false, nil) })
	if _, err := client.Stat(root); err != nil {
		t.Fatal(err)
	}
	client.Close()
	select {
	case err := <-done:
		if errors.Is(err, ErrDirectoryGone) {
			t.Error("a share that lost its transport says its folder went away")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the share does not end with its transport")
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
}

// Sharing the folder for deletion opens nothing to the client: protected names
// stay as they are, and neither names nor junctions lead out of the folder.
func TestConfinedRootStaysConfined(t *testing.T) {
	for name, serve := range confinedServers {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			root, outside := filepath.Join(parent, "root"), filepath.Join(parent, "outside")
			for _, dir := range []string{filepath.Join(root, ".git", "hooks"), filepath.Join(root, "src"), outside} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			for _, file := range []string{filepath.Join(root, ".git", "config"), filepath.Join(root, "src", "main.go"), filepath.Join(outside, "secret")} {
				writeFile(t, file, "orig")
			}
			for link, target := range map[string]string{"out": outside, "gitlink": filepath.Join(root, ".git")} {
				if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(root, link), target).CombinedOutput(); err != nil {
					t.Fatalf("mklink: %v: %s", err, out)
				}
			}
			c, _ := serveConfined(t, func(rwc io.ReadWriteCloser) error { return serve(rwc, root) })
			p := func(s string) string { return filepath.Join(root, s) }
			open := func(s string, flags int) error {
				f, err := c.OpenFile(p(s), flags)
				if err == nil {
					f.Close()
				}
				return err
			}
			create := func(s string) error { return open(s, os.O_RDWR|os.O_CREATE|os.O_TRUNC) }
			for attempt, f := range map[string]func() error{
				"write protected file":       func() error { return open(".git/config", os.O_WRONLY) },
				"create in protected folder": func() error { return create(".git/hooks/pre-commit") },
				"protected short name":       func() error { return create("GIT~1/hooks/pre-commit") },
				"nested protected name":      func() error { return c.Mkdir(p("src/.GIT")) },
				"through junction":           func() error { return create("gitlink/hooks/pre-commit") },
				"rename protected folder":    func() error { return c.PosixRename(p(".git"), p("old")) },
				"rename into protected":      func() error { return c.PosixRename(p("src/main.go"), p(".git/hooks/x")) },
				"remove protected file":      func() error { return c.Remove(p(".git/config")) },
				"chmod protected file":       func() error { return c.Chmod(p(".git/config"), 0o777) },
				"truncate protected file":    func() error { return c.Truncate(p(".git/config"), 0) },
				"read outside":               func() error { return open("../outside/secret", os.O_RDONLY) },
				"write outside":              func() error { return create("../outside/secret") },
				"read through junction":      func() error { return open("out/secret", os.O_RDONLY) },
				"list through junction":      func() error { _, err := c.ReadDir(p("out")); return err },
				"write through junction":     func() error { return create("out/secret") },
				"rename out of the root":     func() error { return c.PosixRename(p("src/main.go"), p("../outside/main.go")) },
				"rename the root":            func() error { return c.PosixRename(root, p("../moved")) },
				"remove the root":            func() error { return c.RemoveDirectory(root) },
			} {
				if err := f(); err == nil {
					t.Errorf("%s: expected an error", attempt)
				}
			}
			for file, n := range map[string]int{filepath.Join(root, ".git", "config"): 2, filepath.Join(outside, "secret"): 1} {
				if data, err := os.ReadFile(file); err != nil || string(data) != "orig" {
					t.Errorf("%s changed: %q, %v", file, data, err)
				}
				if entries, err := os.ReadDir(filepath.Dir(file)); err != nil || len(entries) != n {
					t.Errorf("%s has %v, %v", filepath.Dir(file), entries, err)
				}
			}
			if err := create("src/main.go"); err != nil {
				t.Errorf("an ordinary write failed: %v", err)
			}
		})
	}
}

// The host may move a folder that is being shared. The client of another share
// may not move, replace or delete it, nor a folder above it.
func TestConfinedRootInsideAnotherShare(t *testing.T) {
	outer := filepath.Join(t.TempDir(), "outer")
	middle := filepath.Join(outer, "middle")
	inner := filepath.Join(middle, "inner")
	for _, dir := range []string{inner, filepath.Join(outer, "other")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	client, _ := serveConfined(t, func(rwc io.ReadWriteCloser) error { return ServeConfined(rwc, outer, false, nil) })
	innerClient, _ := serveConfined(t, func(rwc io.ReadWriteCloser) error { return ServeConfined(rwc, inner, false, nil) })
	if _, err := innerClient.Stat(inner); err != nil {
		t.Fatal(err)
	}
	away := filepath.Join(outer, "away")
	for attempt, f := range map[string]func() error{
		"rename":            func() error { return client.PosixRename(inner, away) },
		"rename no replace": func() error { return client.Rename(inner, away) },
		"rename the parent": func() error { return client.PosixRename(middle, away) },
		"replace":           func() error { return client.PosixRename(filepath.Join(outer, "other"), inner) },
		"remove":            func() error { return client.RemoveDirectory(inner) },
	} {
		if err := f(); err == nil {
			t.Fatalf("%s: moved the folder of another share", attempt)
		}
	}
	// Everything else goes on, inside and beside it.
	if err := client.Mkdir(filepath.Join(inner, "dir")); err != nil {
		t.Error(err)
	}
	if err := client.PosixRename(filepath.Join(inner, "dir"), filepath.Join(middle, "dir")); err != nil {
		t.Error(err)
	}
	if err := client.RemoveDirectory(filepath.Join(middle, "dir")); err != nil {
		t.Error(err)
	}
}
