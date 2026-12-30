package workbench

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/offlinepack"
)

// TestDisplayPackagesGuest stands in for the guest: it answers with a file
// and keeps its input.
func TestDisplayPackagesGuest(t *testing.T) {
	if os.Getenv("TEST_DISPLAY_GUEST") == "" {
		t.Skip("the stand-in guest")
	}
	input, _ := io.ReadAll(os.Stdin)
	if err := os.WriteFile(os.Getenv("TEST_DISPLAY_INPUT"), input, 0o600); err != nil {
		os.Exit(3)
	}
	os.Stdout.WriteString(os.Getenv("TEST_DISPLAY_REPLY"))
	if os.Getenv("TEST_DISPLAY_FAIL") != "" {
		os.Exit(1)
	}
	os.Exit(0)
}

type displayGuestCall struct {
	command string
	input   string
}

// tarNames are the files of a tar stream.
func tarNames(t *testing.T, data string) []string {
	t.Helper()
	var names []string
	for r := tar.NewReader(strings.NewReader(data)); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return names
		}
		if err != nil {
			t.Fatalf("not a whole tar stream: %v", err)
		}
		if h.Typeflag == tar.TypeReg {
			names = append(names, h.Name)
		}
	}
}

func TestCopyDisplayPackages(t *testing.T) {
	files := map[string]string{
		"apt/sources.list":                                    "deb file:/var/cache/cage-offline/apt/debian trixie main\n",
		"apt/debian/dists/trixie/InRelease":                   "signed",
		"apt/archives/linux-image-amd64_6.12.122-1_amd64.deb": "kernel",
		"apt/archives/xwayland_2%3a24.1.6-1_amd64.deb":        "xwayland",
		"apt/archives/chromium_156.0.1-1_amd64.deb":           "not one of the display's",
		"tools/" + strings.Repeat("a", 64) + "/mise.tar.gz":   "tool",
	}
	const selected = "CAGE_DISPLAY_DEB linux-image-amd64_6.12.122-1_amd64.deb\nCAGE_DISPLAY_DEB xwayland_2%3a24.1.6-1_amd64.deb\n"
	run := func(t *testing.T, replies []string, fail int, change func(dir string)) []displayGuestCall {
		t.Helper()
		dir := t.TempDir()
		m := &offlinepack.Manifest{}
		for name, content := range files {
			p := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256([]byte(content))
			m.Files = append(m.Files, offlinepack.File{Path: name, Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:])})
		}
		if change != nil {
			change(dir)
		}
		find, connect := findFullPackage, maintenanceSSH
		t.Cleanup(func() { findFullPackage, maintenanceSSH = find, connect })
		findFullPackage = func() (string, *offlinepack.Manifest, error) { return dir, m, nil }
		var commands, inputs []string
		maintenanceSSH = func(_ *Server, ctx context.Context, args ...string) *exec.Cmd {
			i := len(commands)
			commands = append(commands, args[len(args)-1])
			inputs = append(inputs, filepath.Join(t.TempDir(), "input"))
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDisplayPackagesGuest$")
			cmd.Env = append(os.Environ(), "TEST_DISPLAY_GUEST=1", "TEST_DISPLAY_INPUT="+inputs[i])
			if i < len(replies) {
				cmd.Env = append(cmd.Env, "TEST_DISPLAY_REPLY="+replies[i])
			}
			if i == fail {
				cmd.Env = append(cmd.Env, "TEST_DISPLAY_FAIL=1")
			}
			return cmd
		}
		var out bytes.Buffer
		copyDisplayPackages(context.Background(), testServer(t), &out)
		var calls []displayGuestCall
		for i, command := range commands {
			input, err := os.ReadFile(inputs[i])
			if err != nil {
				t.Fatal(err)
			}
			calls = append(calls, displayGuestCall{command, string(input)})
		}
		return calls
	}
	removed := func(call displayGuestCall) bool { return call.input == "sudo rm -rf "+displayPackagesRoot }

	t.Run("missing", func(t *testing.T) {
		calls := run(t, []string{"CAGE_DISPLAY_MISSING linux-image-amd64 xwayland\n", "", selected, ""}, -1, nil)
		if len(calls) != 4 {
			t.Fatalf("%d calls, want 4: %+v", len(calls), calls)
		}
		indexes := tarNames(t, calls[1].input)
		slices.Sort(indexes)
		if want := []string{"apt/debian/dists/trixie/InRelease", "apt/sources.list"}; !slices.Equal(indexes, want) {
			t.Errorf("indexes %q, want %q", indexes, want)
		}
		debs := tarNames(t, calls[3].input)
		slices.Sort(debs)
		if want := []string{"apt/archives/linux-image-amd64_6.12.122-1_amd64.deb", "apt/archives/xwayland_2%3a24.1.6-1_amd64.deb"}; !slices.Equal(debs, want) {
			t.Errorf("archives %q, want %q", debs, want)
		}
		if strings.Contains(calls[1].command, "/ready") || !strings.Contains(calls[3].command, "sudo touch "+displayPackagesRoot+"/ready") {
			t.Errorf("the copy is marked ready at the wrong time: %+v", calls)
		}
	})
	t.Run("nothing missing", func(t *testing.T) {
		if calls := run(t, []string{""}, -1, nil); len(calls) != 1 {
			t.Fatalf("copied for nothing: %+v", calls)
		}
	})
	t.Run("guest refuses", func(t *testing.T) {
		calls := run(t, []string{"CAGE_DISPLAY_MISSING xwayland\n"}, 2, nil)
		if len(calls) != 4 || !removed(calls[3]) {
			t.Fatalf("half a copy stays: %+v", calls)
		}
	})
	t.Run("damaged archive", func(t *testing.T) {
		calls := run(t, []string{"CAGE_DISPLAY_MISSING linux-image-amd64\n", "", selected}, -1, func(dir string) {
			if err := os.WriteFile(filepath.Join(dir, "apt/archives/linux-image-amd64_6.12.122-1_amd64.deb"), []byte("KERNEL"), 0o644); err != nil {
				t.Fatal(err)
			}
		})
		if len(calls) != 4 || !removed(calls[3]) {
			t.Fatalf("a damaged archive was sent, or the copy stays: %+v", calls)
		}
	})
	t.Run("no full package", func(t *testing.T) {
		find, connect := findFullPackage, maintenanceSSH
		t.Cleanup(func() { findFullPackage, maintenanceSSH = find, connect })
		findFullPackage = func() (string, *offlinepack.Manifest, error) { return "", nil, nil }
		maintenanceSSH = func(*Server, context.Context, ...string) *exec.Cmd {
			t.Fatal("asked the guest without a full package")
			return nil
		}
		copyDisplayPackages(context.Background(), testServer(t), io.Discard)
	})
}

// The copy asks for what the guest's script installs, from the folder it
// installs it from.
func TestDisplayPackagesMatchTheGuestScript(t *testing.T) {
	setup, err := os.ReadFile(filepath.Join("..", "cage", "gpu-display-setup.sh"))
	if err != nil {
		t.Fatal(err)
	}
	list := regexp.MustCompile(`packages='([^']+)'`)
	installed, copied := list.FindSubmatch(setup), list.FindStringSubmatch(displayPackagesScript)
	if installed == nil || copied == nil || string(installed[1]) != copied[1] {
		t.Fatalf("the guest installs %q, the copy holds %q", installed, copied)
	}
	for _, script := range []string{string(setup), displayPackagesScript} {
		if !strings.Contains(script, "root="+displayPackagesRoot+"\n") && !strings.Contains(script, "root="+displayPackagesRoot+" ") {
			t.Error("the scripts and the host name different folders")
		}
	}
	// Both leave the cloud kernel out in the same way, or the copy would lack
	// an archive the installation asks for.
	if !strings.Contains(string(setup), "-o APT::Get::Upgrade-By-Source-Package=false ") ||
		!strings.Contains(displayPackagesScript, `'APT::Get::Upgrade-By-Source-Package "false";'`) {
		t.Error("the guest and the copy upgrade packages of the same source differently")
	}
}
