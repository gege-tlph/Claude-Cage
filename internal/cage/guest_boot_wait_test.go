package cage

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The swap devices are made anew at each boot, so the initramfs must not
// wait for a resume device: the start sets RESUME=none once, outside
// containers, leaves a resume setting already in place alone, and a failed
// rebuild neither stops the start nor keeps the setting.
func TestStartScriptDropsResumeDevice(t *testing.T) {
	container := strings.Index(guestMemory, "systemd-detect-virt --container --quiet")
	guard := strings.Index(guestMemory, "[ ! -e /etc/initramfs-tools/conf.d/resume ]")
	if container < 0 || guard < container {
		t.Fatalf("the resume setting must follow the container check (container %d, guard %d)", container, guard)
	}
	block := guestMemory[guard:]
	for _, want := range []string{
		"printf 'RESUME=none\\n' | sudo tee /etc/initramfs-tools/conf.d/resume",
		"if ! sudo update-initramfs -u -k all",
		"sudo rm -f /etc/initramfs-tools/conf.d/resume",
	} {
		if !strings.Contains(block, want) {
			t.Fatalf("resume block lacks %q:\n%s", want, block)
		}
	}
	if !strings.Contains(componentStartScript(), "RESUME=none") {
		t.Fatal("the start script does not carry the resume setting")
	}
}

// The window manager starts after the display; the display counts as
// started only once its socket takes connections.
func TestBrowserDisplayStartsWithItsSocket(t *testing.T) {
	start := strings.Index(guestServices, "/etc/systemd/system/browser-display.service")
	if start < 0 {
		t.Fatal("no browser-display unit")
	}
	unit := guestServices[start:]
	unit = unit[:strings.Index(unit, "\nUNIT\n")]
	if !strings.Contains(unit, "ExecStartPost=/usr/bin/timeout 30 /bin/sh -c 'until [ -S /tmp/.X11-unix/X77 ]; do sleep 0.1; done'") {
		t.Fatalf("browser-display does not wait for its socket:\n%s", unit)
	}
	stale := strings.Index(unit, "ExecStartPre=-/usr/bin/rm -f /tmp/.X11-unix/X77\n")
	if stale < 0 || stale > strings.Index(unit, "ExecStart=") {
		t.Fatalf("a socket left from before would end the wait at once:\n%s", unit)
	}
	if strings.Contains(unit, "$") {
		t.Fatalf("systemd would expand $ in the unit:\n%s", unit)
	}
}

// A start reaches the network for the Debian sources only before a package
// install: every install a start may run probes them first, and the start's
// preparation defines the probe without running it.
func TestStartProbesDebianSourcesOnlyBeforeAnInstall(t *testing.T) {
	if strings.Contains(DebianSourcesOnDemand, "apt-helper") && !strings.HasPrefix(DebianSourcesOnDemand, "cage_prepare_debian_sources() {\n") {
		t.Fatalf("the probe must stay inside its function:\n%.200s", DebianSourcesOnDemand)
	}
	if !strings.HasSuffix(DebianSourcesOnDemand, "\n}\n") || !strings.Contains(DebianSourcesOnDemand, DebianMirrorsScript) {
		t.Fatal("the start's preparation does not wrap the whole probe")
	}
	for name, script := range map[string]string{"guest-start.sh": guestStart, "guest-services.sh": guestServices, "guest-audio.sh": guestAudio, "guest-tools.sh": guestTools} {
		lines := strings.Split(script, "\n")
		for i, line := range lines {
			if strings.HasPrefix(strings.TrimSpace(line), "#") || !strings.Contains(line, "apt-get") || !strings.Contains(line, " install ") || strings.Contains(line, "--simulate") {
				continue
			}
			probed := false
			for j := i - 1; j >= 0 && j >= i-8; j-- {
				if strings.TrimSpace(lines[j])+"\n" == DebianSourcesBeforeInstall {
					probed = true
					break
				}
			}
			if !probed {
				t.Errorf("%s line %d installs without probing the sources first: %s", name, i+1, strings.TrimSpace(line))
			}
		}
	}
}

// During a start the privileged writes that change nothing are skipped and
// every other one runs as written: the same bytes, the same mode and the same
// folder cost no sudo call.
func TestStartSudoSkipsWritesThatChangeNothing(t *testing.T) {
	skipGuestScriptOnWindows(t)
	bash := guestBash(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	work := filepath.Join(dir, "work")
	for _, d := range []string{bin, work} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	log := filepath.Join(dir, "sudo.log")
	if err := os.WriteFile(filepath.Join(bin, "sudo"), []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$SUDO_LOG\"\nexec \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	same := filepath.Join(dir, "same")
	other := filepath.Join(dir, "other")
	folder := filepath.Join(dir, "folder")
	for path, body := range map[string]string{same: "kept\n", other: "old\n"} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "set -euo pipefail\ncage_maintenance_dir=" + work + "\n" + guestStartSudo + `
out=$(printf 'kept\n' | sudo tee "$SAME")
[ "$out" = kept ]
printf 'new\n' | sudo tee "$OTHER" >/dev/null
sudo chmod 0644 "$SAME"
sudo chmod 0600 "$OTHER"
sudo install -d -m 0755 "$FOLDER"
sudo install -d -m 0700 "$FOLDER"
sudo rm -f "$SAME.none"
`
	cmd := exec.Command(bash, "-c", script)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "SUDO_LOG="+log, "SAME="+same, "OTHER="+other, "FOLDER="+folder)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	got, _ := os.ReadFile(log)
	want := "tee " + other + "\nchmod 0600 " + other + "\ninstall -d -m 0700 " + folder + "\nrm -f " + same + ".none\n"
	if string(got) != want {
		t.Fatalf("sudo calls:\n%s\nwant:\n%s", got, want)
	}
	if b, _ := os.ReadFile(other); string(b) != "new\n" {
		t.Fatalf("changed file not written: %q", b)
	}
	// Without the operation's folder nothing is skipped.
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command(bash, "-c", "set -euo pipefail\n"+guestStartSudo+"\nprintf 'kept\\n' | sudo tee \"$SAME\" >/dev/null\n")
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "SUDO_LOG="+log, "SAME="+same)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got, _ := os.ReadFile(log); string(got) != "tee "+same+"\n" {
		t.Fatalf("sudo calls without the folder: %q", got)
	}
}
