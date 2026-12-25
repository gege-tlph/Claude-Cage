package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

// deploy/cloud/build-guest.sh feeds containerInstallScript's output into the
// build container, then accepts the committed image only if the files it
// expects exist. Every file the acceptance step requires must be one the
// install scripts (or the build script itself) actually put there, otherwise a
// rename on the guest side fails every image build (#1651).
func TestCloudImageCheckRequiresOnlyFilesTheInstallScriptsWrite(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "deploy", "cloud", "build-guest.sh"))
	if err != nil {
		t.Fatal(err)
	}
	build := string(raw)
	start := strings.Index(build, "'test ! -s /etc/machine-id;")
	if start < 0 {
		t.Fatal("image acceptance command not found in build-guest.sh")
	}
	check := build[start:]
	check = check[:strings.Index(check, "\n")]

	var written strings.Builder
	for _, kind := range []string{"tools", "services"} {
		script, err := containerInstallScript(kind)
		if err != nil {
			t.Fatal(err)
		}
		written.WriteString(script)
	}
	installed := written.String()
	copied := regexp.MustCompile(`engine cp "\$cage_binary" "\$cage_container_id:([^"]+)"`).FindAllStringSubmatch(build, -1)

	required := regexp.MustCompile(`test -[sxf] (/[^;'\s]+)`).FindAllStringSubmatch(check, -1)
	if len(required) == 0 {
		t.Fatal("image acceptance checks no installed files")
	}
	for _, match := range required {
		path := match[1]
		ok := strings.Contains(installed, "tee "+path+" ")
		for _, cp := range copied {
			ok = ok || cp[1] == path
		}
		if !ok {
			t.Errorf("image acceptance requires %s, which neither the install scripts nor build-guest.sh write", path)
		}
	}
}

// cloudImageInstallSteps is the part of build-guest.sh that feeds the two
// generated install scripts to a shell in the build container.
func cloudImageInstallSteps(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "deploy", "cloud", "build-guest.sh"))
	if err != nil {
		t.Fatal(err)
	}
	_, block, found := strings.Cut(string(raw), "> \"$cage_stage/install-services.sh\"\n")
	steps, _, end := strings.Cut(block, `engine exec --interactive "$cage_container_id" sh -s`)
	if !found || !end {
		t.Fatal("install steps not found in build-guest.sh")
	}
	return steps
}

// Both install scripts are Bash: the APT functions they share keep an exit
// code in a variable named status, which zsh reserves as read-only, so there
// the first package install ends the step. A text check, for every host.
func TestCloudImageInstallStepsUseBash(t *testing.T) {
	shells := regexp.MustCompile(`"\$cage_container_id" (.+?) *\\\n *< "\$cage_stage/install-`).FindAllStringSubmatch(cloudImageInstallSteps(t), -1)
	if len(shells) == 0 {
		t.Fatal("no install script is fed to a shell in build-guest.sh")
	}
	for _, shell := range shells {
		if shell[1] != "bash -l" {
			t.Errorf("an install script is run by %q, want bash -l", shell[1])
		}
	}
}

// Runs the install steps as build-guest.sh does, with the shared APT
// functions as both scripts, up to a line after a successful apt-get.
func TestCloudImageInstallStepsCanRunAPT(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the image is built under Bash on Linux")
	}
	steps := cloudImageInstallSteps(t)
	dir := t.TempDir()
	fixture := []byte("set -eu\nsudo() { return 0; }\n" + cage.APTFunctions + "cage_apt_get update\necho installed\n")
	for _, step := range []string{"tools", "services"} {
		if err := os.WriteFile(filepath.Join(dir, "install-"+step+".sh"), fixture, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Only the container is replaced: the shell the step names runs here, with
	// the script on its standard input.
	cmd := exec.Command("bash", "-ec", `cage_stage=$PWD
cage_container_id=fixture
engine() { while [[ $1 != "$cage_container_id" ]]; do shift; done; shift; "$@"; }
`+steps)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "PATH=" + os.Getenv("PATH")}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("install steps: %v\n%s", err, out)
	}
	for _, step := range []string{"tools", "services"} {
		log, err := os.ReadFile(filepath.Join(dir, step+".log"))
		if err != nil || !strings.Contains(string(log), "installed\n") {
			t.Errorf("the %s step did not finish: %v\n%s", step, err, log)
		}
	}
}

// The images are built on a network of the private engine. Without its
// userland proxy the engine refuses to create one where br_netfilter is not
// loaded, which an ordinary user cannot do.
func TestCloudEngineCreatesNetworksWithoutBrNetfilter(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "deploy", "cloud", "cage-container-engine.service"))
	if err != nil {
		t.Fatal(err)
	}
	unit := string(raw)
	if strings.Contains(unit, "--userland-proxy=false") && !strings.Contains(unit, "\nEnvironment=DOCKER_IGNORE_BR_NETFILTER_ERROR=1\n") {
		t.Fatal("the engine refuses to create networks on a server without br_netfilter")
	}
}
