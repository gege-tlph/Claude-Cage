package vm

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/lima-vm/lima/v2/pkg/driver/qemu/cpuchoice"
	"github.com/lima-vm/lima/v2/pkg/limatype"
)

// ResumedBase makes a start one of an unfinished base that a setup goes on
// with. Its disk may hold no system at all (an image that was cut short), and
// a first boot's waits and retries take up to an hour to tell: such a start
// ends as soon as the guest's console says so, and one that shows the
// firmware and no kernel is made once more, without a direct display and with
// the compatible processor, rather than with each display in turn.
type ResumedBase struct {
	// Plain starts it without a direct display from the beginning: an
	// earlier start failed, and a display that hangs must not count twice.
	Plain bool
	// FirmwareOnly, when set, is called as soon as a try showed the firmware
	// and no kernel, before the next one: the process may not live to
	// return.
	FirmwareOnly func()
}

type resumedBaseKey struct{}

// WithResumedBase makes the start under ctx one of an unfinished base.
func WithResumedBase(ctx context.Context, base ResumedBase) context.Context {
	return context.WithValue(ctx, resumedBaseKey{}, base)
}

// ResumedBaseOf returns what WithResumedBase put in ctx.
func ResumedBaseOf(ctx context.Context) (ResumedBase, bool) {
	base, ok := ctx.Value(resumedBaseKey{}).(ResumedBase)
	return base, ok
}

// How watchResumedBase ends a start.
var (
	// errBootEnded: the console says that the boot is over.
	errBootEnded = errors.New("the guest's boot ended without a system")
	// errNoKernel: the firmware ran, and no kernel came in time.
	errNoKernel = errors.New("the guest's firmware ran and no kernel came")
)

var (
	// resumedKernelWait bounds the time from the firmware's first output to
	// the kernel's first line, as hostCPUKernelWait does. A try that has
	// another one after it gets no more than that.
	resumedKernelWait = hostCPUKernelWait
	// resumedLastKernelWait is the last try's, whose end gives the disk up.
	resumedLastKernelWait = 5 * time.Minute
	// resumedRootWait: how long after the kernel's first line its early
	// userland can still say that the root file system is not there (it looks
	// for it for 30 s).
	resumedRootWait = 3 * time.Minute
)

// watchResumedBase ends a start of an unfinished base (cancel with
// errBootEnded or errNoKernel) whose console says that nothing comes up, or
// shows no kernel within wait of the firmware's first output, and ends its
// QEMU (hold): neither the firmware, the boot loader nor a kernel that gave up
// answers the power button. Time the host spends asleep does not count. With the host's processor, a kernel that is
// late or panics is watchHostCPUBoot's to judge: the processor may be the
// cause. It returns when the start ends or the root file system is there.
func watchResumedBase(ctx context.Context, cancel context.CancelCauseFunc, inst *limatype.Instance, since time.Time, start serialStart, wait time.Duration, hold func(*limatype.Instance) (qemuEnder, error)) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var firmware, kernel time.Time
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if gap := now.Sub(last); gap > hostSleepGap {
				firmware, kernel = shifted(firmware, gap), shifted(kernel, gap)
			}
			last = now
			console := readConsole(inst.Dir, start)
			if len(console) == 0 {
				continue
			}
			if firmware.IsZero() {
				firmware = now
			}
			hostCPU := cpuchoice.HostCPUAttempted(inst.Dir, since)
			if !bytes.Contains(console, kernelBanner) {
				switch {
				case diskWithoutSystem(console):
					endStart(cancel, errBootEnded, inst, hold)
					return
				case !hostCPU && now.Sub(firmware) > wait:
					endStart(cancel, errNoKernel, inst, hold)
					return
				}
				continue
			}
			if !hostCPU && (diskWithoutSystem(console) || kernelPanicked(console)) {
				endStart(cancel, errBootEnded, inst, hold)
				return
			}
			if kernel.IsZero() {
				kernel = now
			}
			if now.Sub(kernel) > resumedRootWait {
				return
			}
		}
	}
}

func shifted(t time.Time, by time.Duration) time.Time {
	if t.IsZero() {
		return t
	}
	return t.Add(by)
}

// firmwareOnly: a watch ended a start whose console showed the firmware and
// no kernel in time.
func firmwareOnly(err error, end startEnd) bool {
	return !end.kernel && (errors.Is(err, errNoKernel) || errors.Is(err, errHostCPUBoot))
}
