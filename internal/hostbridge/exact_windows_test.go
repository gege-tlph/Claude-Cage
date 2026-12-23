package hostbridge

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// Some drivers cannot say where an open file is: the path is resolved again
// and compared instead, which still refuses another folder's file.
func TestFileToolsWorkWhereTheDriverCannotNameAnOpenFile(t *testing.T) {
	defer func(before func(windows.Handle) (string, bool, error)) { handlePath = before }(handlePath)
	handlePath = func(windows.Handle) (string, bool, error) { return "", false, nil }
	root := t.TempDir()
	folder, outside := filepath.Join(root, "notes"), filepath.Join(root, "outside")
	writeTestFile(t, filepath.Join(folder, "a.txt"), "harmless")
	writeTestFile(t, filepath.Join(outside, "a.txt"), "private")
	c := Command{AllowAnyDir: true}
	if out, err := c.readLocalFile(t.Context(), readLocalFileInput{Path: filepath.Join(folder, "a.txt")}); err != nil || out.Content != "harmless" {
		t.Fatalf("read %q %v", out.Content, err)
	}
	if _, err := c.writeLocalFile(t.Context(), writeLocalFileInput{Path: filepath.Join(folder, "new", "b.txt"), Content: "x"}); err != nil {
		t.Fatal(err)
	}
	c.ApproveFile = func(context.Context, FileRequest) error {
		if err := os.Rename(folder, folder+"-old"); err != nil {
			return err
		}
		linkFolder(t, outside, folder)
		return nil
	}
	if out, err := c.readLocalFile(t.Context(), readLocalFileInput{Path: filepath.Join(folder, "a.txt")}); err == nil {
		t.Fatalf("read %q through the link", out.Content)
	}
}

// Windows drops dots and spaces at the end of a name: the user is shown the
// name the file gets.
func TestWriteShowsTheNameTheFileGets(t *testing.T) {
	root := t.TempDir()
	shown := ""
	c := Command{AllowAnyDir: true, ApproveFile: func(_ context.Context, r FileRequest) error {
		shown = r.Path
		return nil
	}}
	out, err := c.writeLocalFile(t.Context(), writeLocalFileInput{Path: filepath.Join(root, "a.txt. ."), Content: "x"})
	if err != nil || filepath.Base(shown) != "a.txt" || out.Path != shown {
		t.Fatalf("shown %s, wrote %+v, %v", shown, out, err)
	}
	if _, err := os.Stat(filepath.Join(root, "a.txt")); err != nil {
		t.Fatal(err)
	}
}
