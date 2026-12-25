//go:build !windows

package hostbridge

import (
	"os"
	"path/filepath"
	"testing"
)

// A folder on the way that may be passed through but not listed does not stop
// the file tools, as it does not stop any other program.
func TestFileToolsPassThroughAFolderThatCannotBeListed(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root lists every folder")
	}
	closed := filepath.Join(t.TempDir(), "closed")
	file := filepath.Join(closed, "open", "a.txt")
	writeTestFile(t, file, "text")
	if err := os.Chmod(closed, 0o311); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o755) })
	c := Command{AllowAnyDir: true}
	if out, err := c.readLocalFile(t.Context(), readLocalFileInput{Path: file}); err != nil || out.Content != "text" {
		t.Errorf("read %q %v", out.Content, err)
	}
	if _, err := c.writeLocalFile(t.Context(), writeLocalFileInput{Path: filepath.Join(filepath.Dir(file), "b.txt"), Content: "x"}); err != nil {
		t.Error(err)
	}
}
