//go:build !windows

package workbench

import (
	"bytes"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An account Desktop unit is ready as soon as its session bus starts, before
// its account browser takes pages. The page sent right after the start found
// none (live test 12-13: 添加账号 → 账号浏览器 failed with 「账号浏览器没有响
// 应」 and a second click worked). The launcher now returns once the browser
// listens, and fails, stopping the unit, when the unit ends first.
func TestAccountBrowserLauncherWaitsForTheBrowser(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash unavailable")
	}
	const id = "0123456789abcdef01234567"
	for _, tc := range []struct {
		name    string
		listens bool
	}{{"the browser listens", true}, {"the unit ends first", false}} {
		t.Run(tc.name, func(t *testing.T) {
			// Short, for the length limit of a socket path.
			root, err := os.MkdirTemp("/tmp", "cg")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.RemoveAll(root) })
			home, fixture := t.TempDir(), t.TempDir()
			active := filepath.Join(fixture, "active")
			socket := filepath.Join(root, "desktop-"+id, "account-browser.sock")
			// Ready at once, as with the session bus.
			helper := filepath.Join(fixture, "desktop-start.sh")
			if err := os.WriteFile(helper, []byte("desktop_start() { mkdir -p \"$1\"; touch \"$FIXTURE/active\"; }\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			prelude := `sudo() { "$@"; }
flock() { :; }
systemctl() {
  case "$1" in
    is-active) [ -e "$FIXTURE/active" ] ;;
    stop) echo "$2" >> "$FIXTURE/stops"; rm -f "$FIXTURE/active" ;;
  esac
}
`
			script := strings.ReplaceAll(linuxAccountDesktop, `runtime="/run/$unit"`, `runtime="$RUNTIME_ROOT/$unit"`)
			script = strings.ReplaceAll(script, "/usr/local/lib/desktop-start.sh", helper)
			cmd := exec.Command(bash, "-s", "--", id, "default", "shared", "persistent", "browser")
			cmd.Stdin = strings.NewReader(prelude + script)
			cmd.Env = append(os.Environ(), "HOME="+home, "FIXTURE="+fixture, "RUNTIME_ROOT="+root)
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			exited := make(chan error, 1)
			go func() { exited <- cmd.Wait() }()
			t.Cleanup(func() { _ = cmd.Process.Kill() })

			for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				if _, err := os.Stat(active); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the unit was not started")
				}
			}
			select {
			case err := <-exited:
				t.Fatalf("the launcher returned before the browser listened: %v\n%s", err, out.String())
			case <-time.After(300 * time.Millisecond):
			}
			if tc.listens {
				listener, err := net.Listen("unix", socket)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { listener.Close() })
			} else if err := os.Remove(active); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-exited:
				if (err == nil) != tc.listens {
					t.Fatalf("launcher: %v\n%s", err, out.String())
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the launcher kept waiting")
			}
			// A unit whose browser never came is stopped; one that opened stays.
			stops, _ := os.ReadFile(filepath.Join(fixture, "stops"))
			if (len(stops) == 0) != tc.listens {
				t.Fatalf("stops %q", stops)
			}
		})
	}
}
