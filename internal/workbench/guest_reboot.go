package workbench

import (
	"fmt"
	"sync"
	"time"

	"github.com/lima-vm/lima/v2/pkg/driver/qemu/vmend"

	"github.com/Lee-xeo/Claude-Cage/internal/containerenv"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

// The QEMU of the environment leaves a record when it ends without being
// stopped (vmend). On Windows a reboot inside the environment ends QEMU too
// (driver/qemu machine.go): Cage starts the environment again. Every other
// end is named on the stopped page.

const (
	// guestRebootWindow: a reboot older than this, or the reboots past
	// guestRebootsAtMost in it, are left to the user.
	guestRebootWindow  = 10 * time.Minute
	guestRebootsAtMost = 3
)

type guestRebootState struct {
	mu sync.Mutex
	// handled is the time of the last record acted on.
	handled time.Time
	// restarts are the starts after a reboot in the last guestRebootWindow.
	restarts []time.Time
	// left is the time of the reboot that was not followed by a start, the
	// leftReboots-th within guestRebootWindow.
	left        time.Time
	leftReboots int
}

// vmEndView is the end of the stopped environment as the status shows it.
type vmEndView struct {
	// Kind: reboot, poweroff, panic, crash (an exception, Code its
	// NTSTATUS), exit, or host (hostEnded).
	Kind string `json:"kind"`
	Code int64  `json:"code"`
	// Time tells this end from another one of the same kind.
	Time time.Time `json:"time"`
	// Reboots: how many reboots came within guestRebootWindow, when that
	// many leave the environment stopped; 0 while Cage starts it again.
	Reboots int `json:"reboots,omitempty"`
}

// hostEnded reports an end that came from the host system, not from the
// virtual machine: QEMU was told to quit (its console closes, SIGTERM), or
// Windows ended the process as the session signed out or shut down. Those
// are the exit codes DBG_TERMINATE_PROCESS, STATUS_CONTROL_C_EXIT,
// STATUS_DLL_INIT_FAILED and STATUS_DLL_INIT_FAILED_LOGOFF. A computer shut
// down with the environment running is no fault to report the next morning.
func hostEnded(r vmend.Record) bool {
	switch r.Reason {
	case "host-signal", "host-ui":
		return true
	}
	switch r.Code {
	case 0x40010004, 0xC000013A, 0xC0000142, 0xC000026B:
		return true
	}
	return false
}

func vmEndKind(r vmend.Record) string {
	switch r.Reason {
	case vmend.GuestReset:
		return "reboot"
	case vmend.GuestShutdown:
		return "poweroff"
	case vmend.GuestPanic:
		return "panic"
	}
	if hostEnded(r) {
		return "host"
	}
	// An exception's NTSTATUS has its top bit set; 0xffffffff is an exit
	// code of -1, not an exception.
	if r.Code >= 0x80000000 && r.Code <= 0xfffffffe {
		return "crash"
	}
	return "exit"
}

// lastVMEnd is the record of the environment's QEMU, false without one.
func (s *Server) lastVMEnd() (vmend.Record, bool) {
	if containerenv.Configured(s.profile) || s.environmentDir() == "" {
		return vmend.Record{}, false
	}
	return vmend.Read(s.instanceDir())
}

// vmEnd is the status's vm_end: nil while the environment runs or when it
// was stopped on request.
func (s *Server) vmEnd(running bool) *vmEndView {
	if running {
		return nil
	}
	record, ok := s.lastVMEnd()
	if !ok {
		return nil
	}
	view := &vmEndView{Kind: vmEndKind(record), Code: record.Code, Time: record.Time}
	state := &s.guestReboot
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.left.Equal(record.Time) {
		view.Reboots = state.leftReboots
	}
	return view
}

// restartAfterGuestReboot starts the stopped environment again once after
// each reboot inside it. A pause of the network stays: the reboot does not
// ask for the network back.
func (s *Server) restartAfterGuestReboot() {
	s.mu.Lock()
	closing, ready := s.closing, s.ready
	s.mu.Unlock()
	if closing || ready {
		return
	}
	record, ok := s.lastVMEnd()
	now := time.Now()
	if !ok || record.Reason != vmend.GuestReset || now.Sub(record.Time) > guestRebootWindow {
		return
	}
	state := &s.guestReboot
	state.mu.Lock()
	defer state.mu.Unlock()
	if !record.Time.After(state.handled) || s.busy() || s.vmRunning() {
		return
	}
	state.handled = record.Time
	recent := state.restarts[:0]
	for _, at := range state.restarts {
		if now.Sub(at) < guestRebootWindow {
			recent = append(recent, at)
		}
	}
	state.restarts = recent
	if len(recent) >= guestRebootsAtMost {
		state.left, state.leftReboots = record.Time, len(recent)+1
		diagnostics.Log("warn", "guest-reboot", fmt.Sprintf("not started again: %d reboots in %v", len(recent), guestRebootWindow))
		return
	}
	_, err := s.submitJobKeepingPause(jobInitiatorDesktop, "start", func() error {
		if err := s.prepareEnvironment(); err != nil {
			return err
		}
		return s.hookStartEnv(true)
	})
	if err != nil {
		diagnostics.Log("warn", "guest-reboot", "start after a reboot: "+err.Error())
		return
	}
	state.restarts = append(state.restarts, now)
	diagnostics.Log("info", "guest-reboot", "the environment rebooted itself; starting it again")
}
