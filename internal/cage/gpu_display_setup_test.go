package cage

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
)

// The GPU display's parts are installed only for a start with the device or
// on request, never stop the start, and a second run changes nothing; the
// cloud kernel goes once the generic one runs, and only by itself.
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
    systemctl) if [ "$2" = enable ]; then : > '` + slash + `/enabled'; fi ;;
    env) cat >/dev/null
      case "$*" in
        *" -s purge "*) cat '` + slash + `/simulate' 2>/dev/null ;;
        *" update") if [ -f '` + slash + `/update-works' ]; then return 0; fi ;;
      esac
      return ` + map[bool]string{true: "0", false: "100"}[apt == 0] + ` ;;
  esac
}
dpkg() { echo amd64; }
uname() { cat '` + slash + `/uname' 2>/dev/null || echo 6.12.48+deb13-cloud-amd64; }
dpkg-query() {
  case "$*" in
    *xcompmgr*) if [ -f '` + slash + `/installed' ] && [ ! -f '` + slash + `/no-compositor' ]; then echo 'install ok installed'; fi ;;
    *cloud-amd64*) if [ -f '` + slash + `/cloud' ]; then printf 'linux-image-cloud-amd64\tinstall ok installed\nlinux-image-6.12.48+deb13-cloud-amd64\tinstall ok installed\nlinux-image-6.1.0-9-cloud-amd64\tdeinstall ok config-files\n'; fi ;;
    *) if [ -f '` + slash + `/installed' ]; then echo 'install ok installed'; fi ;;
  esac
}
getent() { [ -f '` + slash + `/accounts' ]; }
id() { [ -f '` + slash + `/accounts' ]; }
systemctl() {
  if [ "$1" = is-enabled ]; then [ "$3" = gpu-display.service ] && [ -f '` + slash + `/enabled' ]; return; fi
  if [ "$1" = is-active ] && [ -f '` + slash + `/active' ]; then echo active; return 0; fi
  return 1
}
cage_prepare_debian_sources() { :; }
`
		// As in a start after one that finished.
		script := "guest_units_changed=\n" + guestUnits + profile.Linux(gpuDisplaySetup)
		for _, p := range []string{"/sys/bus/pci/devices", "/etc/default/grub.d", "/etc/systemd/system", "/sys/class/drm", "/var/cache/display-packages"} {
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
				"apt-get install -y --no-install-recommends --no-remove -o APT::Get::Upgrade-By-Source-Package=false linux-image-amd64 sway swaybg seatd xwayland libgl1-mesa-dri libegl-mesa0\n",
				"install -y --no-install-recommends --no-remove xcompmgr\n",
				"update-grub",
				"groupadd --system gpu-desktops",
				"useradd --system --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin --groups video,render gpu-display",
				"usermod -a -G gpu-desktops alex",
				"usermod -a -G gpu-desktops web",
				"systemctl daemon-reload",
				"systemctl enable --no-reload gpu-display.service",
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
			// A start asks for one more boot, after its steps; the base
			// build (the request) is stopped and cloned instead.
			if asked := strings.Contains(out, "CAGE_STEP gpu-done\nCAGE_GPU_DISPLAY restart\n"); asked != (c.name == "device") {
				t.Errorf("restart asked: %v\n%s", asked, out)
			}
			// At a start it names its steps in order and says when it is
			// through; the base build names none and says what it installs.
			if c.name == "device" {
				at := -1
				for _, step := range []string{"CAGE_STEP gpu-packages\n", "CAGE_STEP gpu-kernel\n", "CAGE_STEP gpu-service\n", "CAGE_STEP gpu-done\n"} {
					next := strings.Index(out, step)
					if next <= at {
						t.Fatalf("step %q missing or out of order:\n%s", strings.TrimSpace(step), out)
					}
					at = next
				}
			} else if strings.Contains(out, "CAGE_") || !strings.Contains(out, "Installing the GPU display packages: linux-image-amd64") {
				t.Fatalf("the base build named steps or no packages:\n%s", out)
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
			if strings.Contains(out, "CAGE_STEP") || strings.Contains(out, "CAGE_GPU_DISPLAY restart") {
				t.Errorf("second run named steps or asked for a restart with nothing to install:\n%s", out)
			}
			// A start tells whether the outputs' service runs; the base
			// build, which starts nothing, does not.
			if told := strings.Contains(out, "CAGE_GPU_DISPLAY off\n"); told != (c.name == "device") {
				t.Errorf("the service's state told %v:\n%s", told, out)
			}
			for _, unwanted := range []string{"apt-get", "update-grub", "daemon-reload", "groupadd", "useradd"} {
				if strings.Contains(recorded, unwanted) {
					t.Errorf("second run did %q:\n%s", unwanted, recorded)
				}
			}
		})
	}
	t.Run("upgrade only missing compositor", func(t *testing.T) {
		root := t.TempDir()
		device(t, root, "0x1af4", "0x1050")
		os.MkdirAll(filepath.Join(root, "sys/class/drm/card0-Virtual-1"), 0o755)
		run(t, root, "", 0)
		os.WriteFile(filepath.Join(root, "installed"), nil, 0o644)
		os.WriteFile(filepath.Join(root, "no-compositor"), nil, 0o644)
		out, recorded := run(t, root, "", 0)
		if !strings.Contains(recorded, "--no-remove xcompmgr") || strings.Contains(recorded, "update-grub") || strings.Contains(out, "CAGE_GPU_DISPLAY restart") {
			t.Fatalf("unexpected display update:\n%s\n%s", out, recorded)
		}
		// The optional compositor alone names no steps of the display.
		if strings.Contains(out, "CAGE_STEP") || strings.Contains(out, "Installing the GPU display packages") {
			t.Fatalf("the compositor named the display's steps:\n%s", out)
		}
	})
	// An upgraded environment whose display runs, without the compositor and
	// without the network: the failure names its step and exit code, the
	// display and the start go on, no step is named, and the next start
	// tries again.
	for _, c := range []struct{ name, works, step string }{{"compositor index update fails", "", "apt-get update failed (exit 100)"}, {"compositor install fails", "update-works", "apt-get install failed (exit 100)"}} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			device(t, root, "0x1af4", "0x1050")
			os.MkdirAll(filepath.Join(root, "sys/class/drm/card0-Virtual-1"), 0o755)
			run(t, root, "", 0)
			for _, name := range []string{"installed", "accounts", "active", "no-compositor", c.works} {
				if name != "" {
					os.WriteFile(filepath.Join(root, name), nil, 0o644)
				}
			}
			out, recorded := run(t, root, "", 1)
			if !strings.Contains(out, "xcompmgr not installed: "+c.step+"; the GPU display stays as it is") {
				t.Fatalf("no concrete compositor failure:\n%s", out)
			}
			if strings.Contains(out, "GPU display setup failed") || strings.Contains(out, "CAGE_STEP") || !strings.Contains(out, "CAGE_GPU_DISPLAY on\n") {
				t.Fatalf("the compositor failed the display or named steps:\n%s", out)
			}
			if !strings.Contains(recorded, "-o APT::Update::Error-Mode=any update") || !strings.Contains(recorded, "systemctl start gpu-display.service") {
				t.Fatalf("no index update, or the setup stopped:\n%s", recorded)
			}
			// The network back: the next start installs it, still without steps.
			out, recorded = run(t, root, "", 0)
			if !strings.Contains(recorded, "--no-remove xcompmgr") || strings.Contains(out, "xcompmgr not installed") || strings.Contains(out, "CAGE_STEP") {
				t.Fatalf("the next start did not install the compositor:\n%s\n%s", out, recorded)
			}
		})
	}
	t.Run("outputs present", func(t *testing.T) {
		root := t.TempDir()
		device(t, root, "0x1af4", "0x1050")
		os.MkdirAll(filepath.Join(root, "sys/class/drm/card0-Virtual-1"), 0o755)
		out, recorded := run(t, root, "", 0)
		if !strings.Contains(recorded, "systemctl start gpu-display.service") || strings.Contains(out, "CAGE_GPU_DISPLAY restart") {
			t.Fatalf("service not started with outputs, or a restart asked:\n%s\n%s", out, recorded)
		}
	})
	// In place, the cloud kernel installed: what the generic kernel running
	// and APT's plan for the removal make of it.
	cleanup := func(t *testing.T, running, simulate string) (string, string) {
		root := t.TempDir()
		device(t, root, "0x1af4", "0x1050")
		for name, body := range map[string]string{"installed": "", "accounts": "", "cloud": "", "uname": running + "\n", "simulate": simulate} {
			os.WriteFile(filepath.Join(root, name), []byte(body), 0o644)
		}
		// The first run writes the boot entry and the unit.
		run(t, root, "", 0)
		return run(t, root, "", 0)
	}
	const purge = "apt-get purge -y linux-image-cloud-amd64 linux-image-6.12.48+deb13-cloud-amd64\n"
	kernels := "Purg linux-image-cloud-amd64 [20250630]\nPurg linux-image-6.12.48+deb13-cloud-amd64 [6.12.48-1]\n"
	t.Run("cloud kernel goes under the generic one", func(t *testing.T) {
		out, recorded := cleanup(t, "6.12.48+deb13-amd64", kernels)
		if !strings.Contains(recorded, purge) || !strings.Contains(out, "Removing the former cloud kernel") {
			t.Fatalf("cloud kernel not removed:\n%s\n%s", out, recorded)
		}
	})
	t.Run("cloud kernel running", func(t *testing.T) {
		if _, recorded := cleanup(t, "6.12.48+deb13-cloud-amd64", kernels); strings.Contains(recorded, "purge") {
			t.Fatalf("touched the running kernel:\n%s", recorded)
		}
	})
	t.Run("cloud kernel would take more", func(t *testing.T) {
		out, recorded := cleanup(t, "6.12.48+deb13-amd64", kernels+"Remv cloud-guest-utils [0.33-1]\n")
		if strings.Contains(recorded, "purge -y") || !strings.Contains(out, "would also remove cloud-guest-utils.") {
			t.Fatalf("removed more than the cloud kernel, or said nothing:\n%s\n%s", out, recorded)
		}
	})
	// The host copied the full package's archives: they are installed, the
	// copy goes, and nothing is asked of the environment's own sources.
	fullPackage := func(t *testing.T, root string, ready bool) string {
		dir := filepath.Join(root, "var/cache/display-packages")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if ready {
			os.WriteFile(filepath.Join(dir, "ready"), nil, 0o644)
		}
		return dir
	}
	t.Run("full package", func(t *testing.T) {
		root := t.TempDir()
		device(t, root, "0x1af4", "0x1050")
		dir := fullPackage(t, root, true)
		out, recorded := run(t, root, "", 0)
		local := "APT_CONFIG=" + filepath.ToSlash(dir) + "/apt.conf apt-get install -y --no-install-recommends --no-remove linux-image-amd64 sway swaybg seatd xwayland libgl1-mesa-dri libegl-mesa0 xcompmgr\n"
		if !strings.Contains(recorded, local) || strings.Contains(recorded, "libegl-mesa0\n") {
			t.Fatalf("not installed from the full package alone:\n%s", recorded)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("the copy stays: %v", err)
		}
		if !strings.Contains(out, "CAGE_STEP gpu-done\nCAGE_GPU_DISPLAY restart\n") {
			t.Fatalf("no restart asked for:\n%s", out)
		}
	})
	t.Run("full package refused", func(t *testing.T) {
		root := t.TempDir()
		device(t, root, "0x1af4", "0x1050")
		dir := fullPackage(t, root, true)
		out, recorded := run(t, root, "", 1)
		if !strings.Contains(recorded, "-t /var/cache/apt/archives/ {} +") || !strings.Contains(recorded, "libegl-mesa0\n") || !strings.Contains(out, "they are downloaded instead") {
			t.Fatalf("the online installation did not follow:\n%s\n%s", out, recorded)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("the copy stays: %v", err)
		}
	})
	t.Run("full package half copied", func(t *testing.T) {
		root := t.TempDir()
		device(t, root, "0x1af4", "0x1050")
		fullPackage(t, root, false)
		if _, recorded := run(t, root, "", 0); strings.Contains(recorded, "display-packages/apt.conf") || !strings.Contains(recorded, "libegl-mesa0\n") {
			t.Fatalf("installed from half a copy:\n%s", recorded)
		}
	})
	t.Run("install fails", func(t *testing.T) {
		root := t.TempDir()
		device(t, root, "0x1af4", "0x1050")
		out, recorded := run(t, root, "", 1)
		if !strings.Contains(out, "CAGE_STEP gpu-packages\n") || !strings.Contains(out, "CAGE_STEP gpu-done\n") {
			t.Fatalf("a failed install left its steps open:\n%s", out)
		}
		if !strings.Contains(out, "GPU display setup failed") || strings.Contains(recorded, "useradd") || strings.Contains(out, "CAGE_GPU_DISPLAY restart") {
			t.Fatalf("a failed install went on or stopped the start:\n%s\n%s", out, recorded)
		}
		if !strings.Contains(recorded, "-o APT::Update::Error-Mode=any update") {
			t.Fatalf("no index update before the second try:\n%s", recorded)
		}
		// The status bar learns that the outputs' service does not run.
		if !strings.Contains(out, "CAGE_GPU_DISPLAY off\n") {
			t.Fatalf("the service's state was not told:\n%s", out)
		}
	})
}

// The base environment carries the direct display's parts where the host
// offers the direct display, and where the full package's data is collected.
func TestBaseSetupCarriesDisplayParts(t *testing.T) {
	profile, err := guestprofile.New(guestprofile.Options{Username: "alex", BrowserUsername: "web"})
	if err != nil {
		t.Fatal(err)
	}
	c := Config{GuestProfile: profile}
	t.Setenv(DisplayPartsEnv, "1")
	script := c.SetupScript()
	if !strings.Contains(script, "\nGPU_DISPLAY_INSTALL=1\n") || !strings.Contains(script, "usermod -a -G gpu-desktops alex") {
		t.Fatalf("no display parts in the base setup")
	}
	t.Setenv(DisplayPartsEnv, "")
	if got := strings.Contains(c.SetupScript(), "GPU_DISPLAY_INSTALL=1"); got != (runtime.GOOS == "windows") {
		t.Fatalf("display parts in the base setup on %s: %v", runtime.GOOS, got)
	}
}
