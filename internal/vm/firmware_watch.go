package vm

import (
	"context"
	"errors"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/lima-vm/lima/v2/pkg/driver/qemu/cpuchoice"
	"github.com/lima-vm/lima/v2/pkg/limatype"
)

// A start whose QEMU never runs the guest's firmware fails without a word of
// its own: the hostagent waits for SSH until its time runs out, then for the
// power button of a guest that never ran. OVMF writes to the serial console
// within seconds of QEMU's start, before any processor feature matters to a
// kernel, so a start whose console stays empty is ended early, and its
// direct display is the first suspect (gpuRetry): a host's Vulkan or OpenGL
// driver can hold QEMU in its display's set-up for good.
var errNoFirmware = errors.New("the guest's firmware did not run")

// firmwareWait bounds the time from QEMU's start to the firmware's first
// output, which comes in seconds even on a host short of memory.
var firmwareWait = 60 * time.Second

// watchFirmware ends a start (cancel with errNoFirmware) whose QEMU, under
// WHPX (cpuchoice), wrote nothing to the serial console within firmwareWait,
// and ends that QEMU: a guest that never ran has nothing to save. It returns
// when the console shows output or the start ends.
func watchFirmware(ctx context.Context, cancel context.CancelCauseFunc, inst *limatype.Instance, since time.Time, start serialStart, end func(*limatype.Instance) error) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var chosen time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if chosen.IsZero() {
				// The processor is chosen as QEMU starts, after this start began.
				if !cpuchoice.Chosen(inst.Dir, since) {
					if now.Sub(since) > firmwareWait+time.Minute {
						return
					}
					continue
				}
				chosen = now
			}
			if len(readConsole(inst.Dir, start)) > 0 {
				return
			}
			if now.Sub(chosen) <= firmwareWait {
				continue
			}
			// The cause first: the start's error then names it, whichever
			// of the two the hostagent reports first.
			cancel(errNoFirmware)
			if err := end(inst); err != nil {
				diagnostics.Log("warn", "vm/start", "QEMU, whose guest's firmware did not run, was left to the hostagent to stop: "+diagnostics.Redact(err.Error()))
			}
			return
		}
	}
}
