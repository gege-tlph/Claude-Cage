package cage

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every section of a start loads systemd's configuration only through
// guest_units_load, and enabling or disabling a unit does not load it again
// on its own: each load takes about 0.2 s of every start.
func TestStartSectionsLoadUnitsOnlyThroughTheHelper(t *testing.T) {
	enable := regexp.MustCompile(`systemctl\b[^\n;&|]*\b(enable|disable|reenable|preset|mask|unmask|link)\b[^\n;&|]*`)
	for name, script := range map[string]string{"start": componentStartScript(), "setup": GuestSetup + gpuDisplaySetup, "disk growth": GuestDiskGrowScript} {
		before, after, found := strings.Cut(script, guestUnits)
		if !found || strings.Contains(before, "guest_unit") || strings.Contains(after, guestUnits) {
			t.Errorf("%s: the helper is not there exactly once, before its first use", name)
		}
		for i, line := range strings.Split(before+after, "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "#") {
				continue
			}
			if strings.Contains(line, "daemon-reload") {
				t.Errorf("%s line %d loads the units whether or not one changed: %s", name, i+1, line)
			}
			if call := enable.FindString(line); call != "" && !strings.Contains(call, "--no-reload") {
				t.Errorf("%s line %d loads the units on its own: %s", name, i+1, line)
			}
			if strings.Contains(line, "tee /etc/systemd/system/") && !strings.Contains(line, "/gpu-display.service.new ") {
				t.Errorf("%s line %d writes a unit without noting a change: %s", name, i+1, line)
			}
		}
	}
}

// A start after one that did not finish loads the units on disk once before
// anything starts; after one that did, none until a section changes one.
func TestInterruptedStartLoadsUnits(t *testing.T) {
	script := markGuestStart("true")
	state := strings.Index(script, "guest_units_changed=\nif [ -e /etc/workbench/components.updating ]; then guest_units_changed=1; fi\n")
	marker := strings.Index(script, "with p.open('w')")
	if state < 0 || marker < state {
		t.Fatalf("the start does not read the marker before it writes its own (%d, %d)", state, marker)
	}
}

// The sections that have units, in the start's order, against a systemd that
// keeps what it loaded: how often it loads its configuration, and that
// nothing starts from a unit that changed on disk since.
func TestStartLoadsUnitsOnlyAfterAChange(t *testing.T) {
	shell := guestBash(t)
	if _, err := exec.LookPath("cmp"); err != nil {
		t.Skip("cmp unavailable")
	}
	root := t.TempDir()
	slash := filepath.ToSlash(root)
	units := filepath.Join(root, "etc/systemd/system")
	loaded := filepath.Join(root, "loaded")
	for _, dir := range []string{"etc/systemd/system", "etc/pulse/client.conf.d", "etc/sudoers.d", "etc/profile.d", "etc/zsh", "etc/default/grub.d", "etc/workbench", "etc/chromium/policies/managed",
		"usr/local/libexec", "usr/local/sbin", "usr/local/share/applications", "home/cage", "run", "loaded", "enabled", "sys/bus/pci/devices/pci-02", "sys/class/drm/card0-Virtual-1"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, path), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("etc/zsh/zshenv", "")
	write("home/cage/.bashrc", "")
	write("sys/bus/pci/devices/pci-02/vendor", "0x1af4\n")
	write("sys/bus/pci/devices/pci-02/device", "0x1050\n")
	write("enabled/seatd.service", "")
	stubs := `root='` + slash + `'
HOME=$root/home/cage
log() { printf '%s\n' "$*" >> "$root/log"; }
load() { rm -rf "$root/loaded"; cp -r "$root/etc/systemd/system" "$root/loaded"; log LOAD; }
systemctl() {
  local verb=$1 now=1 unit file
  shift
  case "$verb" in
    is-enabled) [ -e "$root/enabled/$2" ]; return ;;
    is-active) return 3 ;;
    daemon-reload) load; return ;;
    enable|disable)
      log "$verb $*"
      for unit; do
        case "$unit" in
          --no-reload) now= ;;
          -*) ;;
          *) if [ "$verb" = enable ]; then : > "$root/enabled/$unit"; else rm -f "$root/enabled/$unit"; fi ;;
        esac
      done
      if [ -n "$now" ]; then load; fi
      return ;;
    start|restart)
      for unit; do
        file=${unit%.service}.service
        # A unit systemd has not seen yet is read from the disk.
        [ -e "$root/loaded/$file" ] || continue
        cmp -s "$root/loaded/$file" "$root/etc/systemd/system/$file" || log "STALE $file"
      done
      log "$verb $*" ;;
  esac
}
sudo() {
  case "$1" in
    systemctl|tee|mv|rm|install) "$@" ;;
    # No process from before an update is left.
    python3) [ "$3" != - ] ;;
  esac
}
command() { :; }
python3() { :; }
systemd-detect-virt() { return 1; }
dpkg() { echo amd64; }
dpkg-query() { case "$*" in *cloud-amd64*) ;; *) echo 'install ok installed' ;; esac; }
uname() { echo 6.12.48+deb13-amd64; }
id() { echo 1000; }
getent() { case "$2" in cage-audio) return 2 ;; esac; }
pactl() { :; }
cage_apt_get() { :; }
cage_prepare_debian_sources() { :; }
`
	script := guestMigrate + "\n" + gpuDisplaySetup + "\n" + guestMemory + "\n" + guestDiskGrow + "\n" + guestAudio + "\n" + guestServices + "\nsudo systemctl restart browser-display browser-window-manager browser-session browser-web-viewer\n" + guestLegacyCleanup
	for _, path := range []string{"/etc/", "/usr/local/", "/home/cage", "/run/", "/sys/"} {
		script = strings.ReplaceAll(script, path, slash+path)
	}
	run := func(t *testing.T, state string) (loads int, recorded string) {
		t.Helper()
		_ = os.Remove(filepath.Join(root, "log"))
		write("start.sh", "set -euo pipefail\n"+stubs+state+guestUnits+script+"\necho start-finished\n")
		out, err := exec.Command(shell, slash+"/start.sh").CombinedOutput()
		if err != nil || !strings.Contains(string(out), "start-finished") {
			t.Fatalf("the start stopped: %v\n%s", err, out)
		}
		b, _ := os.ReadFile(filepath.Join(root, "log"))
		recorded = string(b)
		if strings.Contains(recorded, "STALE") {
			t.Fatalf("a service started from a unit that changed on disk:\n%s", recorded)
		}
		return strings.Count(recorded, "LOAD\n"), recorded
	}
	const finished, interrupted = "guest_units_changed=\n", "guest_units_changed=1\n"
	installed := func(t *testing.T) {
		t.Helper()
		for _, unit := range []string{"gpu-display", "memory-reserve", "memory-trim", "rootfs-grow", "audio-output", "browser-display", "browser-session", "browser-web-viewer", "code-editor", "display-governor", "browser-window-manager"} {
			disk, err := os.ReadFile(filepath.Join(units, unit+".service"))
			if err != nil || !strings.HasPrefix(string(disk), "[Unit]\n") {
				t.Fatalf("%s is not installed: %v\n%.80s", unit, err, disk)
			}
			known, _ := os.ReadFile(filepath.Join(loaded, unit+".service"))
			if string(known) != string(disk) {
				t.Fatalf("systemd does not know %s as it is on disk", unit)
			}
		}
	}

	// Nothing installed yet: every unit is written, enabled and loaded.
	if loads, recorded := run(t, finished); loads == 0 || strings.Count(recorded, "enable ") != 3 || !strings.Contains(recorded, "disable --no-reload --now seatd.service\n") {
		t.Fatalf("first start: %d loads\n%s", loads, recorded)
	}
	installed(t)
	// The start of an environment whose components are in place.
	if loads, recorded := run(t, finished); loads != 0 || strings.Contains(recorded, "able ") {
		t.Fatalf("a start that changes no unit loaded them %d times:\n%s", loads, recorded)
	}
	// An update changes a unit in each section that has any: each loads its own
	// before it starts it.
	changed := []string{"gpu-display", "memory-trim", "rootfs-grow", "audio-output", "browser-session"}
	for _, unit := range changed {
		write("etc/systemd/system/"+unit+".service", "[Unit]\nDescription=earlier\n")
		write("loaded/"+unit+".service", "[Unit]\nDescription=earlier\n")
	}
	if loads, recorded := run(t, finished); loads != len(changed) {
		t.Fatalf("%d units changed: %d loads\n%s", len(changed), loads, recorded)
	}
	installed(t)
	// A start that ended between writing a unit and loading it: the next one
	// finds the unit as written.
	write("loaded/browser-display.service", "[Unit]\nDescription=earlier\n")
	if loads, recorded := run(t, interrupted); loads != 1 {
		t.Fatalf("after an interrupted start: %d loads\n%s", loads, recorded)
	}
	installed(t)
	// A unit of an earlier version goes, one that is no longer enabled is
	// enabled again, and a drop-in changes: one load each.
	write("etc/systemd/system/cage-display.service", "[Unit]\nDescription=earlier\n")
	if err := os.Remove(filepath.Join(root, "enabled/memory-trim.service")); err != nil {
		t.Fatal(err)
	}
	write("etc/systemd/system/session-.scope.d/stop-timeout.conf", "[Scope]\n")
	if loads, recorded := run(t, finished); loads != 3 || !strings.Contains(recorded, "enable --no-reload memory-reserve.service memory-trim.service\n") {
		t.Fatalf("a former unit, a disabled one and a drop-in: %d loads\n%s", loads, recorded)
	}
	if _, err := os.Stat(filepath.Join(units, "cage-display.service")); !os.IsNotExist(err) {
		t.Fatal("the former unit stayed", err)
	}
	if b, _ := os.ReadFile(filepath.Join(loaded, "session-.scope.d/stop-timeout.conf")); string(b) != "[Scope]\nTimeoutStopSec=10s\n" {
		t.Fatalf("systemd does not know the drop-in: %q", b)
	}
}

// unitsIn returns the units a script writes, by name.
func unitsIn(script string) map[string]string {
	units := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^ *(?:sudo tee|guest_unit) /etc/systemd/system/\.?([a-z-]+)(?:\.service)?(?:\.new|\.tmp)?(?: >/dev/null)? <<'([A-Z_]+)'.*\n`).FindAllStringSubmatchIndex(script, -1) {
		text, _, _ := strings.Cut(script[m[1]:], "\n"+script[m[4]:m[5]]+"\n")
		units[script[m[2]:m[3]]+".service"] = text + "\n"
	}
	return units
}

// bootOrderLoop returns a loop in what waits for what at boot. A target waits
// for every unit it wants, except one that is ordered after it.
func bootOrderLoop(units map[string]string) []string {
	waits := map[string][]string{}
	for name, text := range units {
		wantedBy, after := []string{}, map[string]bool{}
		for _, line := range strings.Split(text, "\n") {
			key, value, _ := strings.Cut(line, "=")
			for _, other := range strings.Fields(value) {
				switch key {
				case "After":
					after[other] = true
					waits[name] = append(waits[name], other)
				case "Before":
					waits[other] = append(waits[other], name)
				case "WantedBy", "RequiredBy":
					wantedBy = append(wantedBy, other)
				}
			}
		}
		for _, target := range wantedBy {
			if !after[target] {
				waits[target] = append(waits[target], name)
			}
		}
	}
	done := map[string]bool{}
	var visit func(name string, path []string) []string
	visit = func(name string, path []string) []string {
		for i, earlier := range path {
			if earlier == name {
				return append(path[i:], name)
			}
		}
		if done[name] {
			return nil
		}
		for _, other := range waits[name] {
			if loop := visit(other, append(path[:len(path):len(path)], name)); loop != nil {
				return loop
			}
		}
		done[name] = true
		return nil
	}
	for name := range waits {
		if loop := visit(name, nil); loop != nil {
			return loop
		}
	}
	return nil
}

// The boot does not wait for the GPU outputs: their service starts at boot but
// after multi-user.target. No unit that target waits for may then wait for
// the outputs, or systemd would drop one of them from the boot.
func TestBootDoesNotWaitForGPUDisplay(t *testing.T) {
	units := unitsIn(componentStartScript() + ClaudeDesktopProvisionScript())
	for _, name := range []string{"gpu-display.service", "browser-display.service", "browser-session.service", "memory-reserve.service", "rootfs-grow.service", "audio-output.service", "desktop-session.service"} {
		if !strings.HasPrefix(units[name], "[Unit]\n") {
			t.Fatalf("%s not found in the scripts", name)
		}
	}
	display := units["gpu-display.service"]
	if !strings.Contains(display, "\nAfter=multi-user.target\n") || !strings.Contains(display, "\nWantedBy=multi-user.target\n") {
		t.Fatalf("the boot waits for the outputs, or does not start them:\n%s", display)
	}
	if !strings.Contains(units["browser-display.service"], "\nAfter=gpu-display.service\n") {
		t.Fatal("the browser's display does not wait for the outputs")
	}
	if loop := bootOrderLoop(units); loop != nil {
		t.Fatalf("boot order loop: %s", strings.Join(loop, " waits for "))
	}
	// A unit of the boot that waits for the outputs is such a loop.
	units["browser-display.service"] += "[Install]\nWantedBy=multi-user.target\n"
	if bootOrderLoop(units) == nil {
		t.Fatal("a loop through the browser's display goes unnoticed")
	}
}
