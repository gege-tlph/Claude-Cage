package hostbridge

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// linkFolder points link at the folder target: a junction on Windows, which
// needs no privilege, a symlink elsewhere.
func linkFolder(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		return
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func writeTestFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// folderNames is every path under root, for comparing before and after.
func folderNames(t *testing.T, root string) string {
	t.Helper()
	var names []string
	if err := filepath.WalkDir(root, func(path string, _ os.DirEntry, err error) error {
		names = append(names, path)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return strings.Join(names, "\n")
}

// A folder of the path the user was shown is replaced by a link while the
// question is open: every operation is refused, and the place the link leads
// to is neither read nor changed.
func TestFileToolsRefuseAPathThatLeadsElsewhereAfterTheAnswer(t *testing.T) {
	const private = "private text"
	for _, tc := range []struct {
		name string
		run  func(c Command, folder string) (string, error)
	}{
		{"read", func(c Command, folder string) (string, error) {
			out, err := c.readLocalFile(t.Context(), readLocalFileInput{Path: filepath.Join(folder, "a.txt")})
			return out.Content, err
		}},
		{"overwrite", func(c Command, folder string) (string, error) {
			_, err := c.writeLocalFile(t.Context(), writeLocalFileInput{Path: filepath.Join(folder, "a.txt"), Content: "x"})
			return "", err
		}},
		{"append", func(c Command, folder string) (string, error) {
			_, err := c.writeLocalFile(t.Context(), writeLocalFileInput{Path: filepath.Join(folder, "a.txt"), Content: "x", Append: true})
			return "", err
		}},
		{"create", func(c Command, folder string) (string, error) {
			_, err := c.writeLocalFile(t.Context(), writeLocalFileInput{Path: filepath.Join(folder, "new.txt"), Content: "x"})
			return "", err
		}},
		{"create by appending", func(c Command, folder string) (string, error) {
			_, err := c.writeLocalFile(t.Context(), writeLocalFileInput{Path: filepath.Join(folder, "new.txt"), Content: "x", Append: true})
			return "", err
		}},
		{"create in a new folder", func(c Command, folder string) (string, error) {
			_, err := c.writeLocalFile(t.Context(), writeLocalFileInput{Path: filepath.Join(folder, "more", "deep", "new.txt"), Content: "x"})
			return "", err
		}},
		{"edit", func(c Command, folder string) (string, error) {
			_, err := c.editLocalFile(t.Context(), editLocalFileInput{Path: filepath.Join(folder, "a.txt"), OldText: "text", NewText: "x"})
			return "", err
		}},
		{"list", func(c Command, folder string) (string, error) {
			out, err := c.listLocalDir(t.Context(), listLocalDirInput{Path: folder})
			if len(out.Entries) > 0 {
				return private, err
			}
			return "", err
		}},
		{"search", func(c Command, folder string) (string, error) {
			out, err := c.searchLocalFiles(t.Context(), searchLocalFilesInput{Dir: folder, Query: "text"})
			if len(out.Matches) > 0 {
				return private, err
			}
			return "", err
		}},
		{"command", func(c Command, folder string) (string, error) {
			out, err := c.run(t.Context(), commandInput{Command: "echo x > made.txt", Dir: folder})
			return out.Output, err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			folder, outside := filepath.Join(root, "project", "notes"), filepath.Join(root, "outside")
			writeTestFile(t, filepath.Join(folder, "a.txt"), "harmless text")
			writeTestFile(t, filepath.Join(outside, "a.txt"), private)
			before := folderNames(t, outside)
			swap := func() error {
				if err := os.Rename(folder, folder+"-old"); err != nil {
					return err
				}
				linkFolder(t, outside, folder)
				return nil
			}
			c := Command{
				AllowAnyDir: true,
				Approve:     func(context.Context, CommandRequest) error { return swap() },
				ApproveFile: func(context.Context, FileRequest) error { return swap() },
			}
			got, err := tc.run(c, folder)
			if err == nil {
				t.Error("the request was carried out")
			}
			if strings.Contains(got, private) {
				t.Errorf("returned %q from the folder the link leads to", got)
			}
			if after := folderNames(t, outside); after != before {
				t.Errorf("the folder the link leads to changed:\n%s", after)
			}
			if data, err := os.ReadFile(filepath.Join(outside, "a.txt")); err != nil || string(data) != private {
				t.Errorf("the file the link leads to is now %q %v", data, err)
			}
			if data, err := os.ReadFile(filepath.Join(folder+"-old", "a.txt")); err != nil || string(data) != "harmless text" {
				t.Errorf("the file that was asked about is now %q %v", data, err)
			}
			if err != nil && !strings.Contains(err.Error(), "changed while the request waited") {
				t.Errorf("the refusal does not say why: %v", err)
			}
		})
	}
}

// The file itself, not a folder above it, becomes a link.
func TestFileToolsRefuseAFileReplacedByALink(t *testing.T) {
	root := t.TempDir()
	file, private := filepath.Join(root, "a.txt"), filepath.Join(root, "private.txt")
	writeTestFile(t, private, "private")
	if err := os.Symlink(private, filepath.Join(root, "probe")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	c := Command{AllowAnyDir: true, ApproveFile: func(context.Context, FileRequest) error {
		_ = os.Remove(file)
		return os.Symlink(private, file)
	}}
	writeTestFile(t, file, "harmless")
	if out, err := c.readLocalFile(t.Context(), readLocalFileInput{Path: file}); err == nil {
		t.Errorf("read %q", out.Content)
	}
	for _, existed := range []bool{true, false} {
		_ = os.Remove(file)
		if existed {
			writeTestFile(t, file, "harmless")
		}
		if _, err := c.writeLocalFile(t.Context(), writeLocalFileInput{Path: file, Content: "x"}); err == nil {
			t.Error("the write went through the link")
		}
	}
	if data, _ := os.ReadFile(private); string(data) != "private" {
		t.Errorf("the link's target is now %q", data)
	}
}

// A new file under a link whose target is missing would be created where the
// link points: it is refused before the user is asked about the wrong place.
func TestWriteRefusesALinkToNowhere(t *testing.T) {
	root := t.TempDir()
	missing, link := filepath.Join(root, "missing"), filepath.Join(root, "project", "link")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	linkFolder(t, missing, link)
	c := Command{AllowAnyDir: true, ApproveFile: func(_ context.Context, r FileRequest) error {
		t.Errorf("asked about %s", r.Path)
		return nil
	}}
	for _, path := range []string{link, filepath.Join(link, "a.txt"), filepath.Join(link, "sub", "a.txt")} {
		_, err := c.writeLocalFile(t.Context(), writeLocalFileInput{Path: path, Content: "x"})
		if err == nil || !strings.Contains(err.Error(), "does not exist") {
			t.Errorf("%s: %v", path, err)
		}
	}
	if _, err := os.Lstat(missing); err == nil {
		t.Error("the link's target was created")
	}
}

// A link that was there when the user was asked is no obstacle: the path
// shown is the place it leads to, and that is what is used.
func TestFileToolsWorkThroughALinkThatWasThereBefore(t *testing.T) {
	root := t.TempDir()
	real, link := filepath.Join(root, "real"), filepath.Join(root, "link")
	writeTestFile(t, filepath.Join(real, "sub", "a.txt"), "one two")
	linkFolder(t, real, link)
	var shown []string
	c := Command{AllowAnyDir: true, ApproveFile: func(_ context.Context, r FileRequest) error {
		shown = append(shown, r.Path)
		return nil
	}}
	file := filepath.Join(link, "sub", "a.txt")
	if out, err := c.readLocalFile(t.Context(), readLocalFileInput{Path: file}); err != nil || out.Content != "one two" {
		t.Errorf("read %q %v", out.Content, err)
	}
	if _, err := c.editLocalFile(t.Context(), editLocalFileInput{Path: file, OldText: "one two", NewText: "1"}); err != nil {
		t.Error(err)
	}
	if out, err := c.writeLocalFile(t.Context(), writeLocalFileInput{Path: file, Content: " 2", Append: true}); err != nil || out.Created {
		t.Errorf("append: %+v %v", out, err)
	}
	if data, _ := os.ReadFile(filepath.Join(real, "sub", "a.txt")); string(data) != "1 2" {
		t.Errorf("after the edit and the append: %q", data)
	}
	for _, name := range []string{"b.txt", filepath.Join("new", "deep", "c.txt")} {
		if out, err := c.writeLocalFile(t.Context(), writeLocalFileInput{Path: filepath.Join(link, name), Content: "text"}); err != nil || !out.Created {
			t.Errorf("create %s: %+v %v", name, out, err)
		}
		if data, err := os.ReadFile(filepath.Join(real, name)); err != nil || string(data) != "text" {
			t.Errorf("%s holds %q %v", name, data, err)
		}
	}
	if out, err := c.listLocalDir(t.Context(), listLocalDirInput{Path: link, MaxDepth: 4}); err != nil || len(out.Entries) != 6 {
		t.Errorf("list: %+v %v", out, err)
	}
	if out, err := c.searchLocalFiles(t.Context(), searchLocalFilesInput{Dir: link, Query: "text"}); err != nil || len(out.Matches) != 2 {
		t.Errorf("search: %+v %v", out, err)
	}
	if out, err := c.run(t.Context(), commandInput{Command: "echo ok", Dir: link}); err != nil || !strings.Contains(out.Output, "ok") {
		t.Errorf("command: %+v %v", out, err)
	}
	for _, path := range shown {
		if strings.Contains(path, link) {
			t.Errorf("asked about %s, a path through the link", path)
		}
	}
}
