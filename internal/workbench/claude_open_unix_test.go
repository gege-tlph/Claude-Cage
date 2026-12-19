//go:build !windows

package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// claudeOpenScript is the claude:// handler the launcher writes in a display.
func claudeOpenScript(t *testing.T) string {
	t.Helper()
	_, rest, ok := strings.Cut(linuxAccountDesktop, "cat > \"$opener/claude-open\" <<'OPEN'\n")
	script, _, end := strings.Cut(rest, "\nOPEN\n")
	if !ok || !end {
		t.Fatal("linux-account-desktop.sh installs no claude-open")
	}
	return script
}

// The default Desktop's sign-in page opens in an account browser's display;
// its callback goes back to that Desktop, once, and only while the mark of
// that page is fresh. Any other callback is for the display's own Desktop.
func TestClaudeOpenReturnsTheDefaultDesktopSignIn(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh unavailable")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	for name, body := range map[string]string{
		"claude-open": claudeOpenScript(t),
		"sudo":        "#!/bin/sh\nprintf 'default %s %s\\n' \"$(cat)\" \"$*\" >> \"$LOG\"\nexit \"${HANDOFF:-0}\"\n",
		"desktop":     "#!/bin/sh\nprintf 'own %s\\n' \"$*\" >> \"$LOG\"\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mark := filepath.Join(dir, "desktop-return")
	const callback = "claude://login?code=1"
	for _, tc := range []struct {
		name, url, handoff, want string
		age                      time.Duration // of the mark; negative: none
		kept                     bool
	}{
		{"marked", callback, "0", "default " + callback, time.Minute, false},
		{"not marked", callback, "0", "own --user-data-dir=x " + callback, -1, false},
		{"an old mark", callback, "0", "own --user-data-dir=x " + callback, time.Hour, true},
		{"the default Desktop is gone", callback, "1", "own --user-data-dir=x " + callback, time.Minute, true},
		{"not a callback", "https://example.org/", "0", "own --user-data-dir=x https://example.org/", time.Minute, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_ = os.Remove(log)
			_ = os.Remove(mark)
			if tc.age >= 0 {
				if err := os.WriteFile(mark, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				then := time.Now().Add(-tc.age)
				if err := os.Chtimes(mark, then, then); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(sh, filepath.Join(dir, "claude-open"), filepath.Join(dir, "desktop"), "--user-data-dir=x", tc.url)
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "LOG="+log, "HANDOFF="+tc.handoff, "XDG_RUNTIME_DIR="+dir)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			data, err := os.ReadFile(log)
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if err != nil || !strings.HasPrefix(lines[len(lines)-1], tc.want) {
				t.Fatalf("%v: %q, want %q", err, data, tc.want)
			}
			// The address is never an argument sudo records.
			if strings.HasPrefix(lines[0], "default") && strings.Count(lines[0], callback) != 1 {
				t.Fatalf("%q", lines[0])
			}
			if _, err := os.Stat(mark); (err == nil) != tc.kept {
				t.Fatalf("mark kept: %v", err == nil)
			}
		})
	}
}
