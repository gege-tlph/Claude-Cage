package cage

import (
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestGPUDisplayScript(t *testing.T) {
	py := findPythonForTest(t)
	cmd := exec.CommandContext(t.Context(), py, "-I", "gpu-display.test.py")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("gpu-display.test.py failed: %v\n%s", err, out)
	}
}

// Whoever looks for a desktop's display server among the processes finds it
// by its name, its display number and its -auth file, on a GPU output as on
// Xtigervnc itself: the market's Linux Desktop plugin does.
func TestDisplayServerIsNamedXtigervncOnEveryDisplay(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	if out, err := exec.Command(bash, "-c", "test -r /proc/$$/cmdline").CombinedOutput(); err != nil {
		t.Skipf("no /proc to read command lines from: %v %s", err, out)
	}
	dir := filepath.ToSlash(t.TempDir())
	// Each prints its command line, one argument a line: gpu-display the one
	// the system shows for its process, run by bash in place of Python.
	for name, body := range map[string]string{
		"gpu-display": "#!/bin/bash\ntr '\\0' '\\n' < /proc/$$/cmdline\n",
		"Xtigervnc":   "#!/bin/bash\nprintf '%s\\n' \"$0\" \"$@\"\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script := strings.NewReplacer(
		"[ -S /run/gpu-display/broker.sock ]", `[ -n "$GPU_OUTPUTS" ]`,
		"/usr/local/libexec/gpu-display", `"$FIXTURE/gpu-display"`,
		"/usr/bin/python3", "/bin/bash",
		"/usr/bin/Xtigervnc", `"$FIXTURE/Xtigervnc"`,
	).Replace(displayServer)
	file := filepath.Join(dir, "display-server")
	if err := os.WriteFile(file, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	args := []string{":78", "-geometry", "1600x1000", "-rfbport", "-1", "-auth", "Xauthority", "-SecurityTypes", "VncAuth"}
	for _, outputs := range []string{"", "1"} {
		cmd := exec.Command(bash, append([]string{file}, args...)...)
		cmd.Env = append(os.Environ(), "FIXTURE="+dir, "GPU_OUTPUTS="+outputs)
		out, err := cmd.CombinedOutput()
		argv := strings.Split(strings.TrimSpace(string(out)), "\n")
		if err != nil || len(argv) < len(args)+1 {
			t.Fatalf("GPU outputs %q: %v\n%s", outputs, err, out)
		}
		if onOutput := slices.Contains(argv, dir+"/gpu-display"); onOutput != (outputs != "") {
			t.Errorf("GPU outputs %q: started %q", outputs, argv)
		}
		if name := path.Base(argv[0]); name != "Xtigervnc" {
			t.Errorf("GPU outputs %q: the display server is named %q", outputs, name)
		}
		if got := argv[len(argv)-len(args):]; !slices.Equal(got, args) {
			t.Errorf("GPU outputs %q: its arguments are %q, want %q", outputs, got, args)
		}
	}
}
