package vm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lima-vm/lima/v2/pkg/instance"
	"github.com/lima-vm/lima/v2/pkg/limatype/filenames"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

// An unfinished base is given up only for what the guest itself showed: not
// for a stop, the host or the network.
// The consoles of the Debian image with its end cut off, as QEMU recorded them:
// with half of it there, and with all but the last twentieth.
const (
	cutImageConsole = "\x1b[2J\x1b[01;01H\x1b[=3hBdsDxe: loading Boot0001 \"UEFI Misc Device\" from PciRoot(0x0)/Pci(0x2,0x0)\r\n" +
		"BdsDxe: starting Boot0001 \"UEFI Misc Device\" from PciRoot(0x0)/Pci(0x2,0x0)\r\n" +
		"\x1b[02;25HGNU GRUB  version 2.12-9+deb13u2\n\r\n\r   Minimal BASH-like line editing is supported. For the first word, TAB   \n\r" +
		"   lists possible command completions.\n\r\n\r\n\rgrub> "
	cutInitrdConsole = "BdsDxe: starting Boot0001 \"UEFI Misc Device\" from PciRoot(0x0)/Pci(0x2,0x0)\r\n" +
		"error: no suitable video mode found.\n\r\x1b[0m  Booting `Debian GNU/Linux'\n\r\n\rLoading Linux 6.12.95+deb13-cloud-amd64 ...\n\r" +
		"Loading initial ramdisk ...\n\rEFI stub: ERROR: Failed to load initrd: 0x8000000000000001\r\nerror: image not loaded.\n\r\n\r" +
		"  Failed to boot both default and fallback entries.\n\r\n\rPress any key to continue...\n\r"
	// The whole image up to its kernel.
	wholeImageConsole = "BdsDxe: starting Boot0001 \"UEFI Misc Device\" from PciRoot(0x0)/Pci(0x2,0x0)\r\n" +
		"error: no suitable video mode found.\n\r\x1b[0m  Booting `Debian GNU/Linux'\n\r\n\rLoading Linux 6.12.95+deb13-cloud-amd64 ...\n\r" +
		"Loading initial ramdisk ...\n\r[    0.000000] Linux version 6.12.95+deb13-cloud-amd64\r\n"
)

func TestGuestVerdict(t *testing.T) {
	const (
		firmware = "BdsDxe: failed to load Boot0001 \"UEFI Misc Device\" from PciRoot(0x0): Not Found\n"
		shell    = firmware + "BdsDxe: loading Boot0003 \"EFI Internal Shell\" from Fv(x)/FvFile(y)\n"
		kernel   = "Linux version 6.12\n"
		oops     = kernel + "[    0.5] Oops: divide error: 0000 [#1] SMP NOPTI\n[    0.5] RIP: 0010:cpuid4_cache_lookup_regs+0x1e2/0x4d0\n"
		panicked = kernel + "Kernel panic - not syncing: VFS: Unable to mount root fs\n"
		login    = kernel + "Debian GNU/Linux 13 debian ttyS0\n\ndebian login: "
		reading  = `{"status":{"sshLocalPort":60022,"cloudInitProgress":{"logLine":"Get:1 https://deb.debian.org/debian trixie InRelease","active":true}}}` + "\n"
		// What the hostagent says of a log it could never read.
		unread = `{"status":{"cloudInitProgress":{"active":true}}}` + "\n" +
			`{"status":{"cloudInitProgress":{"logLine":"Cloud-init monitoring stopped before cloud-init reported completion"}}}` + "\n"
		driverEnd = `{"msg":"` + cage.HostAgentDriverEnd + `: \"exit status 1\""}` + "\n"
	)
	stalled := fmt.Errorf("%w for 10m0s", instance.ErrBootProgressTimeout)
	noKernel := errors.Join(errNoKernel, errors.New("context canceled"))
	exited := errors.New("hostagent process exited (see `ha.stderr.log`): exited before the instance was ready")
	degraded := errors.New("degraded, status={Running:true Degraded:true Errors:[failed to satisfy the essential requirement 1 of 3 `ssh`]}")
	download := errors.New("failed to download `https://cloud.debian.org/images/cloud/x.qcow2`: EOF")
	for _, c := range []struct {
		name                   string
		err                    error
		console, events, agent string
		want                   error
	}{
		{"nothing after the firmware", stalled, firmware, "", "", ErrGuestNotBooted},
		{"no kernel in time", noKernel, firmware, "", "", ErrGuestNotBooted},
		{"the firmware finds nothing to boot", stalled, firmware + "BdsDxe: No bootable option or device was found.\n", "", "", ErrGuestNotBooted},
		{"the firmware goes to its shell", stalled, shell, "", "", ErrGuestNotBooted},
		{"the boot loader finds no files", stalled, firmware + "error: unknown filesystem.\nEntering rescue mode...\ngrub rescue> ", "", "", ErrGuestNotBooted},
		{"half an image", stalled, cutImageConsole, "", "", ErrGuestNotBooted},
		{"an image without its end", stalled, cutInitrdConsole, "", "", ErrGuestNotBooted},
		{"the kernel finds no root", stalled, panicked, "", "", ErrGuestNotBooted},
		{"the kernel panics and QEMU ends", exited, panicked, "", driverEnd, ErrGuestNotBooted},
		{"the early userland finds no root", stalled, kernel + "Gave up waiting for root file system device.  Common problems:\n", "", "", ErrGuestNotBooted},
		{"QEMU finds the disk damaged", exited, "", "", `{"msg":"qemu[stderr]: qcow2: Marking image as corrupt: L2 table offset 0x1 unaligned"}` + "\n" + driverEnd, ErrGuestNotBooted},
		{"qemu-img cannot read the disk", errors.New("failed to get info for disk: qemu-img: Could not open 'disk': Could not read L1 table: Input/output error"), "", "", "", ErrGuestNotBooted},

		{"the kernel stops", stalled, kernel, unread, "", ErrGuestNotUsable},
		{"SSH never answers", degraded, kernel, "", "", ErrGuestNotUsable},
		{"a panic of another kind", stalled, kernel + "Kernel panic - not syncing: Fatal exception in interrupt\n", "", "", ErrGuestNotUsable},
		{"a login prompt, no SSH", stalled, login, "", "", ErrGuestNotUsable},
		{"the boot scripts fail", degraded, login, reading, "", ErrGuestNotUsable},

		{"the packages of the first boot stall", stalled, login, reading, "", nil},
		{"cloud-init does not end", errors.New("cloud-init did not report completion: no boot progress for 10m0s"), login, reading, "", nil},
		{"the processor's cache lookup", stalled, oops, "", "", nil},
		{"that lookup, then a panic", stalled, oops + "Kernel panic - not syncing: Fatal exception\n", "", "", nil},
		{"the host processor", errors.Join(errHostCPUBoot, errors.New("context canceled")), firmware, "", "", nil},
		{"a stop while the kernel starts", exited, kernel, "", "", nil},
		{"QEMU ends by itself", exited, kernel, "", driverEnd, nil},
		{"the firmware never ran", errors.Join(errNoFirmware, stalled), "", "", "", nil},
		{"WHPX", exited, firmware, "", `{"msg":"qemu[stderr]: WHPX: Unexpected VP exit code 4"}` + "\n" + driverEnd, nil},
		{"guest memory", exited, "", "", `{"msg":"qemu[stderr]: cannot set up guest memory 'pc.ram'"}` + "\n" + driverEnd, nil},
		{"the image cannot be downloaded", download, "", "", "", nil},
		{"another program holds the disk", errors.New("qemu-img: Could not open 'disk': The process cannot access the file because it is being used by another process."), "", "", "", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			// An earlier start's console says nothing about this one.
			serial := filepath.Join(dir, filenames.SerialLog)
			if err := os.WriteFile(serial, []byte(panicked), 0o600); err != nil {
				t.Fatal(err)
			}
			start, since := serialOffset(dir), time.Now().Add(-time.Second)
			for name, text := range map[string]string{
				filenames.SerialLog: panicked + c.console, filenames.HostAgentStdoutLog: c.events, filenames.HostAgentStderrLog: c.agent,
			} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if got := guestVerdict(c.err, dir, start, since, endOfStart(dir, start, since)); got != c.want {
				t.Fatalf("%v, want %v", got, c.want)
			}
		})
	}
}

// What a direct display or the host's sleep can bring about as well does not
// give a disk up; what the console says outright does, with either.
func TestGuestVerdictWithADisplayOrSleep(t *testing.T) {
	const (
		firmware = "BdsDxe: loading Boot0002\n"
		kernel   = firmware + "Linux version 6.12\n"
		nothing  = firmware + "BdsDxe: No bootable option or device was found.\n"
	)
	stalled := fmt.Errorf("%w for 10m0s", instance.ErrBootProgressTimeout)
	degraded := errors.New("degraded, status={Running:true}")
	display, slept := startEnd{display: true}, startEnd{slept: true}
	for _, c := range []struct {
		name    string
		err     error
		console string
		end     startEnd
		want    error
	}{
		{"a display, the kernel stops", stalled, kernel, display, ErrGuestNotUsable},
		{"a display, only the firmware", stalled, firmware, display, ErrGuestNotUsable},
		{"a display, no kernel in time", errNoKernel, firmware, display, ErrGuestNotUsable},
		{"a display, nothing to boot", stalled, nothing, display, ErrGuestNotBooted},
		{"asleep, only the firmware", stalled, firmware, slept, nil},
		{"asleep, the kernel stops", stalled, kernel, slept, nil},
		{"asleep, SSH does not answer", degraded, kernel + "debian login: ", slept, nil},
		{"asleep, no kernel in the time awake", errNoKernel, firmware, slept, ErrGuestNotBooted},
		{"asleep, nothing to boot", stalled, nothing, slept, ErrGuestNotBooted},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, filenames.SerialLog), []byte(c.console), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := guestVerdict(c.err, dir, serialStart{}, time.Now().Add(-time.Second), c.end); got != c.want {
				t.Fatalf("%v, want %v", got, c.want)
			}
		})
	}
}

func TestSleepGaugeCountsOnlySleep(t *testing.T) {
	now := time.Now()
	saved := sleepClock
	sleepClock = func() time.Time { return now }
	t.Cleanup(func() { sleepClock = saved })
	g := &sleepGauge{last: now}
	for range 600 {
		now = now.Add(time.Second)
		g.read()
	}
	if got := g.read(); got != 0 {
		t.Fatalf("a wait of ten minutes awake counts as %v asleep", got)
	}
	// The host wakes, and the start's own timer ends it before the next tick.
	now = now.Add(20 * time.Minute)
	if got := g.read(); got != 20*time.Minute {
		t.Fatalf("slept %v, want 20m", got)
	}
}

func TestGuestErrorKeepsTheStartsWords(t *testing.T) {
	cause := errors.New("QEMU 启动失败：x")
	err := error(&guestError{verdict: ErrGuestNotBooted, err: cause})
	if err.Error() != cause.Error() || !errors.Is(err, cause) || !errors.Is(err, ErrGuestNotBooted) || errors.Is(err, ErrGuestNotUsable) {
		t.Fatalf("%v", err)
	}
}
