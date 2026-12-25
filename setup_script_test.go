package agentvm

import (
	"os/exec"
	"runtime"
	"testing"
)

// tests/setup-script.sh: the setup script's blocks, run against stubs.
func TestSetupScript(t *testing.T) {
	runScript(t, "tests/setup-script.sh")
}

func runScript(t *testing.T, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("runs in a Linux guest, or on macOS and Linux")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	out, err := exec.Command(bash, script).CombinedOutput()
	if err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}

// tests/cloud-lifecycle.sh: SSH deployment's server script, run against
// stubs. It deploys to Linux servers and uses their tools.
func TestCloudLifecycle(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("runs on Linux")
	}
	runScript(t, "tests/cloud-lifecycle.sh")
}
