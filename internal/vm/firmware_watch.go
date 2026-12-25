package vm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/lima-vm/lima/v2/pkg/driver/qemu/cpuchoice"
	"github.com/lima-vm/lima/v2/pkg/limatype"
	"github.com/lima-vm/lima/v2/pkg/limatype/filenames"
)

// A start whose QEMU never runs the guest's firmware fails without a word of
// its own: the hostagent waits for SSH until its time runs out, then for the
// power button of a guest that never ran. OVMF writes to the serial console
// within seconds of QEMU's start, before any processor feature matters to a
// kernel, so a start whose console stays empty is ended early, and its
// direct display is the first suspect (gpuRetry): a host's Vulkan or OpenGL
// driver can hold QEMU in its display's set-up for good. When the firmware
// does not run without a direct display either, no display is kept off this
// host for it (displayTries) and the processor is the suspect (hostCPURetry).
var errNoFirmware = errors.New("the guest's firmware did not run")

// firmwareWait bounds the time from QEMU's start (its PID file) to the
// firmware's first output, which comes in seconds even on a host short of
// memory; it also covers memory taken whole at start (-mem-prealloc).
var firmwareWait = 90 * time.Second

// qemuEndGrace: how long the hostagent, told to stop, has to end QEMU before
// the watch ends it. By then the hostagent stops it as its own, and records
// no end of QEMU's own (vmend).
var qemuEndGrace = 5 * time.Second

// qemuEnder is a QEMU held to be ended (holdQEMU).
type qemuEnder interface {
	end(grace time.Duration) error
}

// noFirmwareError is a start whose firmware never ran, with the display
// modes it tried for that, in order (noFirmwareFailure).
type noFirmwareError struct {
	modes []string
	err   error
}

func (e *noFirmwareError) Error() string { return e.err.Error() }
func (e *noFirmwareError) Unwrap() error { return e.err }

// watchFirmware ends a start (cancel with errNoFirmware) whose QEMU, under
// WHPX (cpuchoice), wrote nothing to the serial console within wait
// of writing its PID file, and ends that QEMU (hold): a guest that never ran
// has nothing to save. Time the host spends asleep does not count. It
// returns when the console shows output or the start ends.
func watchFirmware(ctx context.Context, cancel context.CancelCauseFunc, inst *limatype.Instance, since time.Time, start serialStart, wait time.Duration, hold func(*limatype.Instance) (qemuEnder, error)) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	pidFile := filepath.Join(inst.Dir, filenames.PIDFile(string(limatype.QEMU)))
	var began time.Time
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			// A gap between ticks is time the host slept or stood still.
			if gap := now.Sub(last); gap > hostSleepGap && !began.IsZero() {
				began = began.Add(gap)
			}
			last = now
			if began.IsZero() {
				// The processor is chosen as QEMU's command line is made, and
				// QEMU writes its PID file once it runs, after this start began.
				if !cpuchoice.Chosen(inst.Dir, since) || !writtenSince(pidFile, since) {
					if now.Sub(since) > wait+time.Minute {
						return
					}
					continue
				}
				began = now
			}
			if len(readConsole(inst.Dir, start)) > 0 {
				return
			}
			if now.Sub(began) <= wait {
				continue
			}
			endStart(cancel, errNoFirmware, inst, hold)
			return
		}
	}
}

// endStart ends a start (cancel with cause) and its QEMU (hold), for a guest
// that has nothing to save and does not answer the power button: the
// hostagent would press that for three minutes.
func endStart(cancel context.CancelCauseFunc, cause error, inst *limatype.Instance, hold func(*limatype.Instance) (qemuEnder, error)) {
	// Held before the cause is given: what ends it then ends this start's
	// QEMU, whatever starts after it.
	held, err := hold(inst)
	// The cause first: the start's error then names it, whichever of the two
	// the hostagent reports first.
	cancel(cause)
	if err == nil && held != nil {
		err = held.end(qemuEndGrace)
	}
	if err != nil {
		diagnostics.Log("warn", "vm/start", "QEMU was left to the hostagent to stop ("+cause.Error()+"): "+diagnostics.Redact(err.Error()))
	}
}

// writtenSince: whether the file at path was written at since or later. A
// file system may keep times to two seconds (FAT).
func writtenSince(path string, since time.Time) bool {
	st, err := os.Stat(path)
	return err == nil && !st.ModTime().Before(since.Add(-2*time.Second))
}
