package workbench

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// maintenanceRemote is the remote command a start sends, with the
// environment's folder as named. prepare sets up the profile first.
func maintenanceRemote(t *testing.T, directory string, prepare func(*Server)) string {
	t.Helper()
	connect := maintenanceSSH
	t.Cleanup(func() { maintenanceSSH = connect })
	var remote string
	maintenanceSSH = func(_ *Server, ctx context.Context, args ...string) *exec.Cmd {
		remote = args[len(args)-1]
		cmd := exec.CommandContext(ctx, os.Args[0])
		cmd.Env = append(os.Environ(), "TEST_MAINTENANCE_COMMAND=done")
		return cmd
	}
	s := testServer(t)
	if err := writePrivate(filepath.Join(s.profile, "environment.json"), map[string]string{"directory": directory}); err != nil {
		t.Fatal(err)
	}
	if prepare != nil {
		prepare(s)
	}
	if err := StartGuestServices(context.Background(), s.configPath, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	return remote
}

// The guest's login shell only starts Bash: it may be fish, which reads no
// `if …; then …; fi`, and then no start would get past it.
func TestStartCommandDoesNotDependOnTheLoginShell(t *testing.T) {
	remote := maintenanceRemote(t, t.TempDir(), nil)
	quoted, ok := strings.CutPrefix(remote, "exec /bin/bash --noprofile --norc -c '")
	if !ok || !strings.HasSuffix(quoted, "'") || !strings.Contains(quoted, "systemd-run") {
		t.Fatalf("the login shell is given more than Bash to run: %s", remote)
	}
}

// Quotes, a dollar sign and a line break reach the commands inside as they
// are, and the script on standard input reaches systemd-run whole.
func TestStartCommandKeepsItsQuoting(t *testing.T) {
	if runtime.GOOS == "windows" && os.Getenv("MSYSTEM") == "" {
		t.Skip("needs a Bash with /bin/bash of its own")
	}
	shell, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	// Windows cannot name such a folder; the record is all that is read.
	const name = "it's $HOME `x`\nnext"
	directory := filepath.Join(t.TempDir(), name)
	remote := maintenanceRemote(t, directory, nil)

	// Stand-ins: a unit still stopping, a systemctl that would read standard
	// input, and a systemd-run that shows its arguments and its input.
	stubs := `systemctl() { if [ "$1" = is-active ]; then echo deactivating; else cat; fi; }
timeout() { shift; "$@"; }
sudo() { "$@"; }
systemd-run() { printf '%s\0' "$@"; printf 'input:'; cat; }
export -f systemctl timeout sudo systemd-run
`
	cmd := exec.Command(shell, "--noprofile", "--norc", "-c", stubs+remote)
	cmd.Stdin = strings.NewReader("echo '$1'\nsecond line\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	parts := strings.Split(string(out), "\x00")
	if len(parts) < 4 {
		t.Fatalf("systemd-run did not run: %q", out)
	}
	if got, want := parts[len(parts)-4], "--working-directory="+guestPath(directory); got != want {
		t.Errorf("folder %q, want %q", got, want)
	}
	if got := parts[len(parts)-3:]; got[0] != "/bin/bash" || got[1] != "-se" || got[2] != "input:echo '$1'\nsecond line\n" {
		t.Errorf("command and input: %q", got)
	}
}
