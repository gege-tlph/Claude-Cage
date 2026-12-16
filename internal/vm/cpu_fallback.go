package vm

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/lima-vm/lima/v2/pkg/driver/qemu/cpuchoice"
	"github.com/lima-vm/lima/v2/pkg/instance"
	"github.com/lima-vm/lima/v2/pkg/limatype/filenames"
)

// A start under WHPX gives the guest the host's processor first (the QEMU
// driver's cpuchoice). Some hosts cannot run a guest with it, nested
// ones above all; such a start is ended early, by what the guest's serial
// console shows, and made again with the compatible processor model, which
// is kept for this host until its QEMU, WHPX features or Windows build
// change.
var errHostCPUBoot = errors.New("the guest did not boot with the host processor")

// hostCPURetry: whether a start that gave the guest the host's processor
// and failed with err is made again with the compatible model, and whether
// that model is kept for this host. Only the watch's verdict (a panic, a
// reset, no kernel in time) blames the processor and keeps the model. A
// start that ended before its kernel for another reason (QEMU exited, a
// port was taken) is made again once with it, not kept: the next start
// tries the host's processor again. A start that failed after its kernel
// was not the processor's doing, unless that kernel oopsed in its
// processor-cache lookup (cacheDivideError, #1102) and the boot then made
// no progress until the wait ran out: that lookup divides by what the
// processor model reports. It is made again with the compatible model and,
// when that boots, the model is kept. The watch does not end a start at
// such an oops: a kernel can boot on after one, and the compatible model is
// the one #1102 saw it with.
func hostCPURetry(err error, kernel, cacheDivide bool) (retry, keep bool) {
	if errors.Is(err, errHostCPUBoot) || cacheDivide && errors.Is(err, instance.ErrBootProgressTimeout) {
		return true, true
	}
	return !kernel, false
}

const (
	// hostCPUKernelWait bounds the time from QEMU's start to the kernel's
	// first line; firmware takes seconds.
	hostCPUKernelWait = 2 * time.Minute
	// hostCPUWatch: how long after the kernel's first line a panic or a
	// second boot still counts against the processor.
	hostCPUWatch = 90 * time.Second
)

// serialOffset: where the serial console of a start begins, the log being
// kept across starts or not.
func serialOffset(instanceDir string) int64 {
	if info, err := os.Stat(filepath.Join(instanceDir, filenames.SerialLog)); err == nil {
		return info.Size()
	}
	return 0
}

// hostCPUBootFailure reads the console of a start: a kernel panic, or a
// second kernel (the guest reset), fails it.
func hostCPUBootFailure(console []byte) (kernel, failed bool) {
	boots := bytes.Count(console, []byte("Linux version "))
	return boots > 0, boots > 1 || bytes.Contains(console, []byte("Kernel panic"))
}

// watchHostCPUBoot ends a start (cancel with errHostCPUBoot) that gave the
// guest the host's processor and whose console shows no kernel in time, a
// panic or a reset; kernel is set once its console shows the kernel. It
// returns when the start ends or the boot is past.
func watchHostCPUBoot(ctx context.Context, cancel context.CancelCauseFunc, instanceDir string, since time.Time, offset int64, kernel *atomic.Bool) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var chosen, kernelAt time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if chosen.IsZero() {
				// The processor is chosen as QEMU starts, after this start began.
				if !cpuchoice.Chosen(instanceDir, since) {
					if now.Sub(since) > hostCPUKernelWait+time.Minute {
						return
					}
					continue
				}
				if !cpuchoice.HostCPUAttempted(instanceDir, since) {
					return
				}
				chosen = now
			}
			booted, failed := hostCPUBootFailure(readConsole(instanceDir, offset))
			if booted {
				kernel.Store(true)
			}
			if failed {
				cancel(errHostCPUBoot)
				return
			}
			if booted && kernelAt.IsZero() {
				kernelAt = now
			}
			if kernelAt.IsZero() && now.Sub(chosen) > hostCPUKernelWait {
				cancel(errHostCPUBoot)
				return
			}
			if !kernelAt.IsZero() && now.Sub(kernelAt) > hostCPUWatch {
				return
			}
		}
	}
}

// readConsole: the serial console written since offset (all of it when the
// log was started again), at most its last 4 MiB.
func readConsole(instanceDir string, offset int64) []byte {
	f, err := os.Open(filepath.Join(instanceDir, filenames.SerialLog))
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil
	}
	if info.Size() < offset {
		offset = 0
	}
	if info.Size()-offset > 4<<20 {
		offset = info.Size() - 4<<20
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil
	}
	data, _ := io.ReadAll(io.LimitReader(f, 4<<20))
	return data
}
