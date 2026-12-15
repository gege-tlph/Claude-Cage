package cage

import (
	"os/exec"
	"testing"
)

func TestGPUNamesScript(t *testing.T) {
	py := findPythonForTest(t)
	cmd := exec.CommandContext(t.Context(), py, "-I", "gpu-names.test.py")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("gpu-names.test.py failed: %v\n%s", err, out)
	}
}
