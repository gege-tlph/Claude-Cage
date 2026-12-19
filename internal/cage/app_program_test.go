package cage

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// claude-desktop-program runs /usr/bin/claude-desktop while the package has
// it, and otherwise the program the package now starts; without one it fails.
func TestClaudeDesktopProgramFollowsThePackage(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}
	script := claudeDesktopProgramScript()
	start := strings.Index(script, "<<'CAGE_DESKTOP_PROGRAM'\n")
	end := strings.LastIndex(script, "CAGE_DESKTOP_PROGRAM\n")
	if start < 0 || end < start || !strings.Contains(script, "sudo chmod 0755 "+ClaudeDesktopProgram) {
		t.Fatalf("installer:\n%s", script)
	}
	helper := filepath.Join(t.TempDir(), "claude-desktop-program")
	if err := os.WriteFile(helper, []byte(script[start+len("<<'CAGE_DESKTOP_PROGRAM'\n"):end]), 0o644); err != nil {
		t.Fatal(err)
	}
	launcher := "#!/bin/sh\nexec /usr/lib/claude-desktop/claude-desktop \"$@\"\n"
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string
		fails bool
	}{
		{"named", map[string]string{"/usr/bin/claude-desktop": launcher, "/usr/share/applications/claude-desktop.desktop": "[Desktop Entry]\nExec=/usr/lib/claude/claude %u\n", "/usr/lib/claude/claude": launcher}, "/usr/bin/claude-desktop", false},
		{"moved", map[string]string{"/usr/share/applications/com.anthropic.Claude.desktop": "[Desktop Entry]\nType=Application\nExec=/usr/lib/claude/claude %u\n", "/usr/lib/claude/claude": launcher}, "/usr/lib/claude/claude", false},
		{"renamed in /usr/bin", map[string]string{"/usr/bin/claude": launcher}, "/usr/bin/claude", false},
		{"not installed", map[string]string{}, "0", true},
	} {
		root := t.TempDir()
		var list strings.Builder
		for name, body := range tc.files {
			path := filepath.Join(root, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
			list.WriteString(name + "\n")
		}
		if err := os.MkdirAll(filepath.Join(root, "var", "lib", "dpkg", "info"), 0o755); err != nil {
			t.Fatal(err)
		}
		if len(tc.files) > 0 {
			if err := os.WriteFile(filepath.Join(root, "var", "lib", "dpkg", "info", "claude-desktop.list"), []byte(list.String()), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command(python, "-I", helper)
		cmd.Env = append(os.Environ(), "DPKG_ROOT="+root)
		out, err := cmd.Output()
		if got := strings.TrimSpace(string(out)); got != tc.want || (err != nil) != tc.fails {
			t.Fatalf("%s: %v %q, want %q", tc.name, err, got, tc.want)
		}
	}
}
