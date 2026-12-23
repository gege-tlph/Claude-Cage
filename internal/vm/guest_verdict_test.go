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
func TestGuestVerdict(t *testing.T) {
	const (
		firmware = "BdsDxe: failed to load Boot0001\n"
		kernel   = "Linux version 6.12\n"
		panicked = kernel + "Kernel panic - not syncing: VFS: Unable to mount root fs\n"
		login    = kernel + "Debian GNU/Linux 13 debian ttyS0\n\ndebian login: "
		reading  = `{"status":{"sshLocalPort":60022,"cloudInitProgress":{"logLine":"Get:1 https://deb.debian.org/debian trixie InRelease","active":true}}}` + "\n"
		// What the hostagent says of a log it could never read.
		unread = `{"status":{"cloudInitProgress":{"active":true}}}` + "\n" +
			`{"status":{"cloudInitProgress":{"logLine":"Cloud-init monitoring stopped before cloud-init reported completion"}}}` + "\n"
		driverEnd = `{"msg":"` + cage.HostAgentDriverEnd + `: \"exit status 1\""}` + "\n"
	)
	stalled := fmt.Errorf("%w for 10m0s", instance.ErrBootProgressTimeout)
	processor := errors.Join(errHostCPUBoot, errors.New("context canceled"))
	exited := errors.New("hostagent process exited (see `ha.stderr.log`): exited before the instance was ready")
	degraded := errors.New("degraded, status={Running:true Degraded:true Errors:[failed to satisfy the essential requirement 1 of 3 `ssh`]}")
	download := errors.New("failed to download `https://cloud.debian.org/images/cloud/x.qcow2`: EOF")
	for _, c := range []struct {
		name                   string
		err                    error
		console, events, agent string
		want                   error
	}{
		{"no system on the disk", processor, firmware, "", "", ErrGuestNotBooted},
		{"the kernel stops", stalled, kernel, unread, "", ErrGuestNotBooted},
		{"the kernel finds no root", stalled, panicked, "", "", ErrGuestNotBooted},
		{"the kernel panics and QEMU ends", exited, panicked, "", driverEnd, ErrGuestNotBooted},
		{"SSH never answers", degraded, kernel, "", "", ErrGuestNotBooted},
		{"QEMU finds the disk damaged", exited, "", "", `{"msg":"qemu[stderr]: qcow2: Marking image as corrupt: L2 table offset 0x1 unaligned"}` + "\n" + driverEnd, ErrGuestNotBooted},
		{"qemu-img cannot read the disk", errors.New("failed to get info for disk: qemu-img: Could not open 'disk': Could not read L1 table: Input/output error"), "", "", "", ErrGuestNotBooted},

		{"a login prompt, no SSH", stalled, login, "", "", ErrGuestNotUsable},
		{"the boot scripts fail", degraded, login, reading, "", ErrGuestNotUsable},

		{"the packages of the first boot stall", stalled, login, reading, "", nil},
		{"cloud-init does not end", errors.New("cloud-init did not report completion: no boot progress for 10m0s"), login, reading, "", nil},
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

func TestGuestErrorKeepsTheStartsWords(t *testing.T) {
	cause := errors.New("QEMU 启动失败：x")
	err := error(&guestError{verdict: ErrGuestNotBooted, err: cause})
	if err.Error() != cause.Error() || !errors.Is(err, cause) || !errors.Is(err, ErrGuestNotBooted) || errors.Is(err, ErrGuestNotUsable) {
		t.Fatalf("%v", err)
	}
}
