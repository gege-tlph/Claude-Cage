package vm

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/lima-vm/lima/v2/pkg/hostagent/events"
	"github.com/lima-vm/lima/v2/pkg/instance"
	"github.com/lima-vm/lima/v2/pkg/limatype/filenames"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

// What a failed start of Lima.Start can say about the system on the VM's
// disk. An error that is neither says nothing about it: the host, QEMU, the
// network or a stop ended the start.
var (
	// ErrGuestNotBooted: the disk holds no system that can come up. The
	// machine's own output or QEMU says so.
	ErrGuestNotBooted = errors.New("no system came up from the VM's disk")
	// ErrGuestNotUsable: the machine ran and did not become usable, for no
	// cause that this start shows. One such start proves little.
	ErrGuestNotUsable = errors.New("the VM ran but its system did not become usable")
)

// guestError is a start's error with its verdict, for errors.Is; the message
// stays the start's.
type guestError struct{ verdict, err error }

func (e *guestError) Error() string   { return e.err.Error() }
func (e *guestError) Unwrap() []error { return []error{e.err, e.verdict} }

// guestVerdict reads from a start that failed with err which of the above it
// shows, nil for neither.
//
// The disk is to blame where QEMU found it damaged, and where the firmware,
// the boot loader or the kernel says that no system is on it
// (diskWithoutSystem). A wait that ran out with nothing but the firmware's
// output says the same only without a direct display, which can hold the
// machine as well.
//
// Everything else a machine that ran can show, a panic of another kind or a
// kernel that stops, has more than one possible cause, and is unusable at
// most. A start says nothing at all when it ended without a wait that ran out
// (it was stopped: the hostagent goes first when a stop is asked for, or
// Windows shuts down; or the host ended it), when its cause is known to be
// another (the processor's cache lookup, the host's sleep), and once the
// hostagent read the guest's cloud-init log, over SSH: the disk boots, and a
// wait that then runs out is a slow or broken network, which first boots
// install packages through.
func guestVerdict(err error, instanceDir string, start serialStart, since time.Time, end startEnd) error {
	agent := recentBootLog(filepath.Join(instanceDir, filenames.HostAgentStderrLog), since)
	if cage.QEMUDiskDamage(err.Error()) || cage.QEMUDiskDamage(string(agent)) {
		return ErrGuestNotBooted
	}
	console := readConsole(instanceDir, start)
	if len(console) == 0 || end.named {
		return nil
	}
	if diskWithoutSystem(console) {
		return ErrGuestNotBooted
	}
	login := bytes.Contains(console, []byte(" login: "))
	if !login && cacheDivideError(console) {
		return nil
	}
	if kernelPanicked(console) {
		return ErrGuestNotUsable
	}
	if errors.Is(err, errNoKernel) {
		// watchResumedBase leaves the host's sleep out.
		if end.display {
			return ErrGuestNotUsable
		}
		return ErrGuestNotBooted
	}
	if end.slept {
		return nil
	}
	// The hostagent gave up waiting for a requirement, and reports the VM as
	// running without it.
	degraded := strings.Contains(err.Error(), "degraded, status=")
	switch {
	case cloudInitRead(recentBootLog(filepath.Join(instanceDir, filenames.HostAgentStdoutLog), since)):
		if degraded {
			return ErrGuestNotUsable
		}
	case !degraded && !errors.Is(err, instance.ErrBootProgressTimeout):
	case end.display, login, bytes.Contains(console, kernelBanner):
		return ErrGuestNotUsable
	default:
		return ErrGuestNotBooted
	}
	return nil
}

// nothingToBoot: what the guest's firmware (EDK2) and boot loader write once
// they found nothing to boot on any disk. The firmware goes to its own shell
// only after every other entry failed, and names each entry in quotes. That a
// single entry failed to load says little: the next one may be the system's.
//
// The Debian image cut off anywhere in its first half still holds GRUB, which
// starts without its menu file and waits at its command line; cut off near its
// end, it holds a kernel or initial RAM disk that does not load.
var nothingToBoot = [][]byte{
	[]byte("BdsDxe: No bootable option"),
	[]byte(`"EFI Internal Shell"`),
	[]byte("UEFI Interactive Shell"),
	[]byte("grub rescue>"),
	[]byte("Minimal BASH-like line editing is supported"),
	[]byte("Failed to boot both default and fallback entries"),
}

// noRootFileSystem: the kernel or its early userland did not find the system
// on the disk.
var noRootFileSystem = [][]byte{
	[]byte("Gave up waiting for root file system device"),
	[]byte("VFS: Unable to mount root fs"),
	[]byte("No working init found"),
}

var kernelBanner = []byte("Linux version ")

// diskWithoutSystem: the console of a start says that the disk holds no
// system that can come up. Before the kernel only the firmware and the boot
// loader write there; after it, any program of the guest can.
func diskWithoutSystem(console []byte) bool {
	early, late, _ := bytes.Cut(console, kernelBanner)
	return containsAny(early, nothingToBoot) || containsAny(late, noRootFileSystem)
}

func containsAny(text []byte, any [][]byte) bool {
	for _, part := range any {
		if bytes.Contains(text, part) {
			return true
		}
	}
	return false
}

func kernelPanicked(console []byte) bool {
	return bytes.Contains(console, []byte("Kernel panic"))
}

// cloudInitRead: these hostagent events carry a line of the guest's
// cloud-init log. The hostagent's own last words about the log, which it
// writes without the guest too, come with neither state.
func cloudInitRead(log []byte) bool {
	for _, line := range bytes.Split(log, []byte("\n")) {
		var event events.Event
		if json.Unmarshal(line, &event) != nil {
			continue
		}
		if p := event.Status.CloudInitProgress; p != nil && (p.Completed || p.Active && p.LogLine != "") {
			return true
		}
	}
	return false
}
