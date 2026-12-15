package cage

import (
	"os/exec"
	"testing"
)

func TestGPUDisplayScript(t *testing.T) {
	py := findPythonForTest(t)
	cmd := exec.CommandContext(t.Context(), py, "-I", "gpu-display.test.py")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("gpu-display.test.py failed: %v\n%s", err, out)
	}
}
