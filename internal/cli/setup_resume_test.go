package cli

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/offlinepack"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
	"github.com/Lee-xeo/Claude-Cage/internal/vm/vmtest"
)

const setupProgressCleanup = `rm -f "$HOME/.cache/workbench/package-setup" "$HOME/.cache/workbench/package-setup.new"`

// Exercise the actual installer sent to bash, with downloads and privileged
// operations replaced. Each retry starts a fresh shell on the same disk.
func TestSetupResumesFailedPackage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("runs the Debian guest script using POSIX tools")
	}
	home := t.TempDir()
	t.Setenv(cage.ConfigEnv, filepath.Join(t.TempDir(), "config.json"))
	t.Setenv(offlinepack.DataEnv, t.TempDir())
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	te := newTestEnv(t, vmtest.New())
	if err := os.WriteFile(te.state.Path("setup.sh"), []byte("set -eu\ntest \"$FAIL\" != services\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(fail, choices, want string) {
		t.Helper()
		te.fake.ShellFunc = func(_ string, o vm.ShellOpts) int {
			data, _ := io.ReadAll(o.Stdin)
			script := string(data)
			prefix, body, found := strings.Cut(script, "AGENT_VM_INSTALL_PYTHON=")
			switch {
			case found:
				script = `jq() { echo '{}'; }
sudo() {
  case "$1" in
  env|tee) cat >/dev/null ;;
  esac
}
` + prefix + `
cage_install_tool() {
  echo "$1" >> "$HOME/log"
  if [ "$1" = code-server ]; then
    code_server_schemas() { mkdir -p "$(dirname "$2")"; echo '{}' > "$2"; }
  fi
  if [ "$1" = "$FAIL" ]; then return 17; fi
  printf '#!/bin/sh\necho 1.2.3\n' > "$HOME/.local/bin/$1"
  chmod +x "$HOME/.local/bin/$1"
}
` + "AGENT_VM_INSTALL_PYTHON=" + body
				script = strings.ReplaceAll(script, "/tmp/agent-vm-proxy.sudoers", "$HOME/proxy.sudoers")
				script = strings.ReplaceAll(script, ". /etc/os-release;", "ID=debian;")
				script = strings.ReplaceAll(script, "/proc/vmstat", "/dev/null")
			case strings.Contains(script, `test "$FAIL" != services`):
			default:
				// The installation's last step (guest-finish.sh) changes APT's
				// configuration: not run here.
				return 0
			}
			cmd := exec.Command("bash", "-s")
			cmd.Stdin = strings.NewReader("timeout() { :; }\n" + script)
			cmd.Env = append(os.Environ(), "HOME="+home, "FAIL="+fail)
			out, err := cmd.CombinedOutput()
			if !strings.Contains(want, "mise") && strings.Contains(string(out), "Installing base packages...") {
				t.Fatalf("replayed base packages: %s", out)
			}
			if err != nil {
				if cmd.ProcessState.ExitCode() != 17 && !(fail == "services" && cmd.ProcessState.ExitCode() == 1) {
					t.Fatalf("unexpected failure: %v\n%s", err, out)
				}
				return cmd.ProcessState.ExitCode()
			}
			return 0
		}
		if code := te.setupBase([]string{"setup", "--preinstall=" + choices}); (code == 0) != (fail == "") {
			t.Fatalf("unexpected setup result %d: %s", code, te.out())
		}
		b, _ := os.ReadFile(filepath.Join(home, "log"))
		if got := strings.Join(strings.Fields(string(b)), " "); got != want {
			t.Fatalf("installs %q, want %q\n%s", got, want, te.out())
		}
		if err := os.Remove(filepath.Join(home, "log")); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	const choices = "gh,claude,code-server"
	run("claude", choices, "mise gh claude")
	run("code-server", choices, "claude code-server")
	run("code-server", choices, "code-server")
	if err := os.Remove(filepath.Join(bin, "claude")); err != nil {
		t.Fatal(err)
	}
	run("code-server", choices, "claude code-server")
	run("services", choices, "code-server")
	// A failure in the service stage must not repeat any successful tool.
	run("services", choices, "")
	run("", "gh,code-server", "mise gh code-server")
	if _, err := os.Stat(filepath.Join(home, ".cache", "workbench", "package-setup")); !os.IsNotExist(err) {
		t.Fatalf("completed disk retained setup progress: %v", err)
	}
}

// The revision a resumed build compares changes with the source of the
// downloads, so stages finished from the full package are not kept for a
// build that downloads, or the other way round. The second stage removes the
// progress record, and a resumed build says so instead of creating a VM.
func TestSetupRevisionFollowsTheDownloadSource(t *testing.T) {
	t.Setenv(cage.ConfigEnv, filepath.Join(t.TempDir(), "config.json"))
	te := newTestEnv(t, vmtest.New())
	if err := os.WriteFile(te.state.Path("setup.sh"), []byte("echo services\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(data string, failInstall bool) (revision, second string) {
		t.Helper()
		t.Setenv(offlinepack.DataEnv, data)
		te.fake.ShellFunc = func(_ string, o vm.ShellOpts) int {
			b, _ := io.ReadAll(o.Stdin)
			script := string(b)
			if strings.Contains(script, "AGENT_VM_INSTALL_PYTHON=") {
				for line := range strings.Lines(script) {
					if v, ok := strings.CutPrefix(line, "setup_revision="); ok {
						revision = strings.TrimSpace(v)
					}
				}
				if failInstall {
					return 1
				}
			}
			if strings.Contains(script, "echo services") {
				second = script
			}
			return 0
		}
		te.setupBase([]string{"setup", "--preinstall=gh"})
		return revision, second
	}
	network := t.TempDir()
	first, _ := run(network, true)
	if len(first) != 64 {
		t.Fatalf("revision %q", first)
	}
	resumed, second := run(network, false)
	if resumed != first {
		t.Fatalf("same choices and source gave %q, then %q", first, resumed)
	}
	if !strings.Contains(te.out(), "Resuming installation in the existing base VM...") || strings.Contains(te.out(), "Creating base VM...") || strings.Contains(te.out(), "Installing packages inside VM...") {
		t.Fatalf("resumed build output: %s", te.out())
	}
	if !strings.HasSuffix(strings.TrimSpace(second), setupProgressCleanup) {
		t.Fatalf("second stage keeps the progress record: %q", second)
	}
	offline, _ := run(offlineDataDir(t, "deb file:/x trixie main\n"), false)
	if offline == "" || offline == first {
		t.Fatalf("the full package's build reused revision %q", offline)
	}
	if setupRevision("export AGENT_VM_INSTALL_GH=1\n", false) == setupRevision("export AGENT_VM_INSTALL_GH=0\n", false) {
		t.Fatal("the revision ignores the choices")
	}
}
