package cage

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGuestStartMissingToolRecovery(t *testing.T) {
	skipGuestScriptOnWindows(t)
	for _, tool := range []string{"chromium", "code-server", "Xtigervnc", "openbox", "websockify"} {
		t.Run(tool, func(t *testing.T) {
			chromium := filepath.Join(t.TempDir(), "chromium")
			if tool != "chromium" {
				if err := os.WriteFile(chromium, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
					t.Fatal(err)
				}
			}
			// Simulate installed commands without running guest services on the host.
			script := `command() {
  if [[ "$1" == -v ]]; then [[ "$2" != "$MISSING_TOOL" ]]; else builtin command "$@"; fi
}
sudo() { echo 'unexpected privileged action' >&2; exit 91; }
` + strings.ReplaceAll(guestStart, "/usr/bin/chromium", filepath.ToSlash(chromium))
			cmd := exec.Command("bash", "-c", script)
			cmd.Env = append(os.Environ(), "MISSING_TOOL="+tool)
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), "Missing "+tool) {
				t.Fatalf("missing tool did not stop startup: %v %s", err, out)
			}
			for _, want := range []string{"older base", "cage start --reset", "disk", "lost"} {
				if !strings.Contains(string(out), want) {
					t.Errorf("recovery lacks %q: %s", want, out)
				}
			}
			if (tool == "chromium" || tool == "code-server") && !strings.Contains(string(out), "cage update-tools") {
				t.Errorf("missing tool has no in-place recovery: %s", out)
			}
		})
	}
}

// A first install can write the display governor before anything else has
// created /usr/local/libexec.
func TestDisplayGovernorCreatesLibexecFirst(t *testing.T) {
	script := displayGovernorScript()
	made := strings.Index(script, "install -d -m 0755 /usr/local/libexec\n")
	written := strings.Index(script, "/usr/local/libexec/display-governor")
	if made < 0 || written < made {
		t.Fatalf("libexec is not created before the governor is written:\n%s", script[:min(len(script), 200)])
	}
}

// The service that hands out the GPU outputs keeps running the program it
// started with. A run that installs a different program starts the service
// again after the program is in place, unless a desktop has an output: then
// the new program waits for a run when none has. The same program, or a
// service that is not running, is left alone.
func TestDisplayOutputsServiceStartsAgainOnANewProgram(t *testing.T) {
	shell, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash unavailable")
	}
	if _, err := exec.LookPath("cmp"); err != nil {
		t.Skip("cmp unavailable")
	}
	run := func(t *testing.T, root string, active bool) string {
		t.Helper()
		slash := filepath.ToSlash(root)
		log := slash + "/sudo.log"
		stubs := `sudo() {
  printf '%s\n' "$*" >> '` + log + `'
  case "$1" in tee|install|chmod|cmp|mv|rm|touch) "$@" ;; esac
}
systemctl() { [ "$1" = is-active ] && ` + map[bool]string{true: "true", false: "false"}[active] + `; }
python3() { [ -e '` + slash + `/desktop-on-an-output' ]; }
`
		script := strings.ReplaceAll(displayGovernorScript(), "/usr/local/libexec", slash+"/usr/local/libexec")
		script = strings.ReplaceAll(script, "/run/gpu-display", slash+"/run/gpu-display")
		_ = os.Remove(filepath.Join(root, "sudo.log"))
		if err := os.MkdirAll(filepath.Join(root, "run/gpu-display"), 0o755); err != nil {
			t.Fatal(err)
		}
		// From standard input: the programs make the script longer than a
		// command line may be on Windows.
		cmd := exec.Command(shell)
		cmd.Stdin = strings.NewReader("set -euo pipefail\n" + stubs + script + "\necho files-written\n")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "files-written") {
			t.Fatalf("the start stopped: %v\n%s", err, out)
		}
		left, _ := filepath.Glob(filepath.Join(root, "usr/local/libexec/*.new.*"))
		if len(left) > 0 {
			t.Fatalf("temporary programs left behind: %v", left)
		}
		recorded, _ := os.ReadFile(filepath.Join(root, "sudo.log"))
		return string(recorded)
	}
	const restart = "systemctl restart gpu-display.service"
	program := func(root string) string { return filepath.Join(root, "usr/local/libexec/gpu-display") }
	earlier := func(t *testing.T, root string) {
		t.Helper()
		if err := os.WriteFile(program(root), []byte("#!/usr/bin/python3\n# earlier\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	waiting := func(root string) bool {
		_, err := os.Stat(filepath.Join(root, "run/gpu-display/program-changed"))
		return err == nil
	}

	root := t.TempDir()
	// A first install: the service cannot be running yet.
	if recorded := run(t, root, false); strings.Contains(recorded, restart) {
		t.Fatalf("restarted a service that is not running:\n%s", recorded)
	}
	installed, err := os.ReadFile(program(root))
	if err != nil || !strings.Contains(string(installed), "class Broker") {
		t.Fatalf("the program was not installed: %v", err)
	}
	// The same program again, the service running.
	if recorded := run(t, root, true); strings.Contains(recorded, restart) || strings.Contains(recorded, "mv -f") {
		t.Fatalf("replaced or restarted for the same program:\n%s", recorded)
	}
	// An earlier program on disk, the service running on it.
	earlier(t, root)
	recorded := run(t, root, true)
	written := strings.LastIndex(recorded, "mv -f "+filepath.ToSlash(program(root)))
	if again := strings.Index(recorded, restart); again < 0 || written < 0 || again < written || waiting(root) {
		t.Fatalf("not restarted after the new program took its place:\n%s", recorded)
	}
	// The same, while a desktop has an output: the program waits.
	earlier(t, root)
	if err := os.WriteFile(filepath.Join(root, "desktop-on-an-output"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if recorded := run(t, root, true); strings.Contains(recorded, restart) || !waiting(root) {
		t.Fatalf("restarted under a desktop, or forgot the new program:\n%s", recorded)
	}
	if recorded := run(t, root, true); strings.Contains(recorded, restart) || !waiting(root) {
		t.Fatalf("restarted under a desktop, or forgot the new program:\n%s", recorded)
	}
	// Once no desktop has one, a later run (the same program) starts it.
	if err := os.Remove(filepath.Join(root, "desktop-on-an-output")); err != nil {
		t.Fatal(err)
	}
	if recorded := run(t, root, true); !strings.Contains(recorded, restart) || waiting(root) {
		t.Fatalf("the waiting program did not start:\n%s", recorded)
	}
	// An earlier program, the service not running: its next start has the new one.
	earlier(t, root)
	if recorded := run(t, root, false); strings.Contains(recorded, restart) || waiting(root) {
		t.Fatalf("restarted a service that is not running:\n%s", recorded)
	}
}
