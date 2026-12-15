package cage

import (
	"os/exec"
	"testing"
)

func TestDisplayInputScript(t *testing.T) {
	py := findPythonForTest(t)
	cmd := exec.CommandContext(t.Context(), py, "-I", "display-input.test.py")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("display-input.test.py failed: %v\n%s", err, out)
	}
}
