package cage

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
)

// The GPU display's parts are installed only for a start with the device or
// on request, never stop the start, and a second run changes nothing.
func TestGPUDisplaySetup(t *testing.T) {
	shell, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash unavailable")
	}
	profile, err := guestprofile.New(guestprofile.Options{Username: "alex", BrowserUsername: "web"})
	if err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, root, env string, apt int) (string, string) {
		t.Helper()
		slash := filepath.ToSlash(root)
		log := slash + "/sudo.log"
		// Guest paths move under root; commands are recorded, and those that
		// write files run there.
		stubs := `sudo() {
  printf '%s\n' "$*" >> '` + log + `'
  case "$1" in
    tee|mv|rm|install) "$@" ;;
    env) cat >/dev/null; return ` + map[bool]string{true: "0", false: "100"}[apt == 0] + ` ;;
  esac
}
dpkg() { echo amd64; }
dpkg-query() { if [ -f '` + slash + `/installed' ]; then echo 'install ok installed'; fi; }
getent() { [ -f '` + slash + `/accounts' ]; }
id() { [ -f '` + slash + `/accounts' ]; }
systemctl() { return 1; }
cage_prepare_debian_sources() { :; }
`
		script := profile.Linux(gpuDisplaySetup)
		for _, p := range []string{"/sys/bus/pci/devices", "/etc/default/grub.d", "/etc/systemd/system", "/sys/class/drm"} {
			script = strings.ReplaceAll(script, p, slash+p)
		}
		for _, d := range []string{"/etc/default/grub.d", "/etc/systemd/system"} {
			if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		_ = os.Remove(filepath.Join(root, "sudo.log"))
		// From a file: as one argument a script of this length is cut short
		// on Windows, and what is left of it ends without an error.
		file := filepath.Join(root, "start.sh")
		if err := os.WriteFile(file, []byte("set -euo pipefail\n"+env+stubs+script+"\necho setup-finished\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(shell, filepath.ToSlash(file))
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "setup-finished") {
			t.Fatalf("the start stopped: %v\n%s", err, out)
		}
		recorded, _ := os.ReadFile(filepath.Join(root, "sudo.log"))
		return string(out), string(recorded)
	}
	device := func(t *testing.T, root, vendor, id string) {
		dir := filepath.Join(root, "sys/bus/pci/devices/pci-02")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, "vendor"), []byte(vendor+"\n"), 0o644)
		os.WriteFile(filepath.Join(dir, "device"), []byte(id+"\n"), 0o644)
	}

	t.Run("no device, no request", func(t *testing.T) {
		root := t.TempDir()
		device(t, root, "0x1af4", "0x1041")
		if _, recorded := run(t, root, "", 0); recorded != "" {
			t.Fatalf("installed without the device:\n%s", recorded)
		}
	})
	for _, c := range []struct{ name, env string }{{"device", ""}, {"request", "GPU_DISPLAY_INSTALL=1\n"}} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			if c.name == "device" {
				device(t, root, "0x1af4", "0x1050")
			}
			out, recorded := run(t, root, c.env, 0)
			for _, want := range []string{
				"apt-get install -y --no-install-recommends --no-remove linux-image-amd64 sway swaybg seatd xwayland libgl1-mesa-dri libegl-mesa0",
				"update-grub",
				"groupadd --system gpu-desktops",
				"useradd --system --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin --groups video,render gpu-display",
				"usermod -a -G gpu-desktops alex",
				"usermod -a -G gpu-desktops web",
				"systemctl daemon-reload",
				"systemctl enable gpu-display.service",
			} {
				if !strings.Contains(recorded, want) {
					t.Errorf("missing %q in:\n%s", want, recorded)
				}
			}
			if strings.Contains(recorded, " update ") || strings.Contains(recorded, "systemctl start") {
				t.Errorf("fetched indexes or started without outputs:\n%s", recorded)
			}
			if !strings.Contains(out, "after the environment restarts") {
				t.Errorf("no restart notice:\n%s", out)
			}
			// It names its steps in order and says when it is through.
			at := -1
			for _, step := range []string{"CAGE_STEP gpu-packages\n", "CAGE_STEP gpu-kernel\n", "CAGE_STEP gpu-service\n", "CAGE_STEP gpu-done\n"} {
				next := strings.Index(out, step)
				if next <= at {
					t.Fatalf("step %q missing or out of order:\n%s", strings.TrimSpace(step), out)
				}
				at = next
			}
			grub, _ := os.ReadFile(filepath.Join(root, "etc/default/grub.d/90-gpu-display.cfg"))
			unit, _ := os.ReadFile(filepath.Join(root, "etc/systemd/system/gpu-display.service"))
			if !strings.Contains(string(grub), `GRUB_DEFAULT="gnulinux-advanced-$gpu_display_root>gnulinux-$gpu_display_kernel-advanced-$gpu_display_root"`) ||
				!strings.Contains(string(unit), "ExecStart=/usr/local/libexec/gpu-display serve") ||
				!strings.Contains(string(unit), "\nTimeoutStopSec=10\n") {
				t.Fatalf("grub defaults or unit not written:\n%s\n%s", grub, unit)
			}
			// Installed: the next start writes and reloads nothing.
			os.WriteFile(filepath.Join(root, "installed"), nil, 0o644)
			os.WriteFile(filepath.Join(root, "accounts"), nil, 0o644)
			out, recorded = run(t, root, c.env, 0)
			if strings.Contains(out, "CAGE_STEP") {
				t.Errorf("second run named steps with nothing to install:\n%s", out)
			}
			for _, unwanted := range []string{"apt-get", "update-grub", "daemon-reload", "groupadd", "useradd"} {
				if strings.Contains(recorded, unwanted) {
					t.Errorf("second run did %q:\n%s", unwanted, recorded)
				}
			}
		})
	}
	t.Run("outputs present", func(t *testing.T) {
		root := t.TempDir()
		device(t, root, "0x1af4", "0x1050")
		os.MkdirAll(filepath.Join(root, "sys/class/drm/card0-Virtual-1"), 0o755)
		if _, recorded := run(t, root, "", 0); !strings.Contains(recorded, "systemctl start gpu-display.service") {
			t.Fatalf("service not started with outputs:\n%s", recorded)
		}
	})
	t.Run("install fails", func(t *testing.T) {
		root := t.TempDir()
		device(t, root, "0x1af4", "0x1050")
		out, recorded := run(t, root, "", 1)
		if !strings.Contains(out, "CAGE_STEP gpu-packages\n") || !strings.Contains(out, "CAGE_STEP gpu-done\n") {
			t.Fatalf("a failed install left its steps open:\n%s", out)
		}
		if !strings.Contains(out, "GPU display setup failed") || strings.Contains(recorded, "useradd") {
			t.Fatalf("a failed install went on or stopped the start:\n%s\n%s", out, recorded)
		}
		if !strings.Contains(recorded, "-o APT::Update::Error-Mode=any update") {
			t.Fatalf("no index update before the second try:\n%s", recorded)
		}
	})
}
