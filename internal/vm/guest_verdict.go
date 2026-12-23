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
	// ErrGuestNotBooted: the machine ran, but no system came up from the
	// disk, or QEMU found the disk's content damaged.
	ErrGuestNotBooted = errors.New("no system came up from the VM's disk")
	// ErrGuestNotUsable: the system came up and did not become usable, for
	// no cause that this start shows. One such start proves little.
	ErrGuestNotUsable = errors.New("the VM's system came up but did not become usable")
)

// guestError is a start's error with its verdict, for errors.Is; the message
// stays the start's.
type guestError struct{ verdict, err error }

func (e *guestError) Error() string   { return e.err.Error() }
func (e *guestError) Unwrap() []error { return []error{e.err, e.verdict} }

// guestVerdict reads from a start that failed with err which of the above it
// shows, nil for neither. Apart from a disk that QEMU found damaged and a
// kernel that panicked, that takes a guest that ran and a wait for it that ran
// out: a start that ended otherwise was stopped (the hostagent goes first when
// a stop is asked for, or Windows shuts down), or the host ended it. Once the
// hostagent read the guest's cloud-init log, over SSH, the disk boots, and a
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
	if bytes.Contains(console, []byte("Kernel panic")) {
		return ErrGuestNotBooted
	}
	// The hostagent gave up waiting for a requirement, and reports the VM as
	// running without it.
	degraded := strings.Contains(err.Error(), "degraded, status=")
	switch {
	case cloudInitRead(recentBootLog(filepath.Join(instanceDir, filenames.HostAgentStdoutLog), since)):
		if degraded {
			return ErrGuestNotUsable
		}
	case !degraded && !errors.Is(err, instance.ErrBootProgressTimeout) && !errors.Is(err, errHostCPUBoot):
	case bytes.Contains(console, []byte(" login: ")):
		return ErrGuestNotUsable
	default:
		return ErrGuestNotBooted
	}
	return nil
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
