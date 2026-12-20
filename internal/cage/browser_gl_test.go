package cage

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const browserGLVariables = "MESA_GL_VERSION_OVERRIDE=4.5\nMESA_GLSL_VERSION_OVERRIDE=450\n"

// runBrowserGLStep runs the start's step under root with a gpu-names that
// answers ANSWER, and returns what browser-gl.env holds afterwards ("" for no
// file).
func runBrowserGLStep(t *testing.T, shell, root, answer string) string {
	t.Helper()
	slash := filepath.ToSlash(root)
	stubs := `sudo() {
  case "$1" in
    tee|install|mv|rm) "$@" ;;
    /usr/local/libexec/gpu-names) [ "$*" = '/usr/local/libexec/gpu-names browser-gl' ] || exit 9
      ` + answer + ` ;;
    *) exit 9 ;;
  esac
}
`
	script := browserGLScript()
	for _, p := range []string{"/etc/chromium.d", "/run/gpu-display"} {
		script = strings.ReplaceAll(script, p, slash+p)
	}
	cmd := exec.Command(shell)
	cmd.Stdin = strings.NewReader("set -euo pipefail\n" + stubs + script + "\necho step-finished\n")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "step-finished") {
		t.Fatalf("the start stopped: %v\n%s", err, out)
	}
	if left, _ := filepath.Glob(filepath.Join(root, "run/gpu-display/*.new")); len(left) > 0 {
		t.Fatalf("temporary files left behind: %v", left)
	}
	written, err := os.ReadFile(filepath.Join(root, "run/gpu-display/browser-gl.env"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(written)
}

// What gpu-names settles is there for this boot; without an answer, or when
// the card cannot be asked, an earlier one goes and the start carries on.
func TestBrowserGLStep(t *testing.T) {
	shell, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash unavailable")
	}
	root := t.TempDir()
	settled := `printf 'MESA_GL_VERSION_OVERRIDE=4.5\nMESA_GLSL_VERSION_OVERRIDE=450\n'`
	for _, step := range []struct{ name, answer, want string }{
		{"a driver that reaches 4.3 to 4.5", settled, browserGLVariables},
		{"the same again", settled, browserGLVariables},
		{"no answer, as from a driver that reaches 4.6", ":", ""},
		{"settled once more", settled, browserGLVariables},
		{"the card cannot be asked", "return 1", ""},
		{"still not", "return 1", ""},
	} {
		if got := runBrowserGLStep(t, shell, root, step.answer); got != step.want {
			t.Fatalf("%s: browser-gl.env = %q, want %q", step.name, got, step.want)
		}
	}
}

// glVersionOf runs SCRIPT, which starts printGLVersion, and returns what that
// prints: the version variables the program gets.
func glVersionOf(t *testing.T, shell, script string) string {
	t.Helper()
	cmd := exec.Command(shell)
	cmd.Stdin = strings.NewReader(script)
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "MESA_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return strings.ReplaceAll(string(out), "\r\n", "\n")
}

const printGLVersion = `sh -c 'env | grep ^MESA_ | LC_ALL=C sort -r; echo started'`

// Chromium's launcher sources every file in /etc/chromium.d with sh and then
// becomes Chromium: the variables reach the program, nothing else in the file
// does, and without the file Chromium starts as before.
func TestChromiumReadsItsGLVersion(t *testing.T) {
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh unavailable")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash unavailable")
	}
	root := t.TempDir()
	launcher := "set -eu\nfor file in '" + filepath.ToSlash(root) + "'/etc/chromium.d/*; do . \"$file\"; done\nexec " + printGLVersion + "\n"
	runBrowserGLStep(t, bash, root, "return 1")
	if got := glVersionOf(t, shell, launcher); got != "started\n" {
		t.Fatalf("without a settled version Chromium got %q", got)
	}
	runBrowserGLStep(t, bash, root, `printf '%s\n' MESA_GL_VERSION_OVERRIDE=4.5 MESA_GLSL_VERSION_OVERRIDE=450 MESA_DEBUG=1 'MESA_GL_VERSION_OVERRIDE=$(touch x)'`)
	if got := glVersionOf(t, shell, launcher); got != browserGLVariables+"started\n" {
		t.Fatalf("Chromium got %q", got)
	}
}

// The default Desktop's session passes the variables to Claude Desktop only,
// and starts it with the same command as before when there are none.
func TestClaudeDesktopSessionReadsItsGLVersion(t *testing.T) {
	shell, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash unavailable")
	}
	file := filepath.ToSlash(filepath.Join(t.TempDir(), "browser-gl.env"))
	const launch = `/usr/local/libexec/input-session ${gl_version[@]+env "${gl_version[@]}"} /usr/bin/python3 -I /usr/local/bin/client_runtime.py "$program"`
	if strings.Count(claudeDesktopSession, launch) != 1 {
		t.Fatal("the session does not start Claude Desktop with its OpenGL version")
	}
	var read string
	for _, line := range strings.Split(claudeDesktopSession, "\n") {
		if strings.HasPrefix(line, "mapfile -t gl_version ") {
			read = strings.ReplaceAll(line, "/run/gpu-display/browser-gl.env", file)
		}
	}
	script := "set -euo pipefail\n" + read + "\n" + `${gl_version[@]+env "${gl_version[@]}"} ` + printGLVersion + "\necho \"session ${MESA_GL_VERSION_OVERRIDE-none}\"\n"
	if got := glVersionOf(t, shell, script); got != "started\nsession none\n" {
		t.Fatalf("without a settled version Claude Desktop got %q", got)
	}
	if err := os.WriteFile(file, []byte(browserGLVariables+"PATH=/nowhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := glVersionOf(t, shell, script); got != browserGLVariables+"started\nsession none\n" {
		t.Fatalf("Claude Desktop got %q", got)
	}
}
