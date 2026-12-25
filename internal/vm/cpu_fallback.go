package vm

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/lima-vm/lima/v2/pkg/driver/qemu/cpuchoice"
	"github.com/lima-vm/lima/v2/pkg/driver/qemu/gpuchoice"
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
// tries the host's processor again. One that ended for want of memory is not
// made again: the processor model changes nothing about it. A start that
// failed after its kernel
// was not the processor's doing, unless that kernel oopsed in its
// processor-cache lookup (cacheDivideError, #1102) and the boot then made
// no progress until the wait ran out: that lookup divides by what the
// processor model reports. It is made again with the compatible model and,
// when that boots, the model is kept. The watch does not end a start at
// such an oops: a kernel can boot on after one, and the compatible model is
// the one #1102 saw it with.
func hostCPURetry(err error, end startEnd, cacheDivide bool) (retry, keep bool) {
	// A firmware that did not run without a direct display either
	// (watchFirmware) is the processor's as well.
	if errors.Is(err, errHostCPUBoot) || errors.Is(err, errNoFirmware) || cacheDivide && errors.Is(err, instance.ErrBootProgressTimeout) {
		return true, true
	}
	return !end.kernel && !end.memory, false
}

const (
	// hostCPUKernelWait bounds the time from QEMU's start to the kernel's
	// first line; firmware takes seconds.
	hostCPUKernelWait = 2 * time.Minute
	// hostCPUWatch: how long after the kernel's first line a panic or a
	// second boot still counts against the processor.
	hostCPUWatch = 90 * time.Second
)

// serialStart: where the serial console of a start begins. The HCS driver
// appends to the log across starts; QEMU's driver removes it and writes a new
// one, read then from its beginning whatever its size.
type serialStart struct {
	file   os.FileInfo
	offset int64
}

// serialOffset takes the log as it is before a start. The file's identity
// comes from its open handle: on Windows a FileInfo from a path reads it
// later, by then from the log that replaced it. An NTFS file ID carries a
// sequence number, so the new log never has the old one's; elsewhere a freed
// inode number can go to the next file at once, but the watch only runs for
// a start that gave the guest the host's processor, which is WHPX's
// (cpuchoice).
func serialOffset(instanceDir string) serialStart {
	f, err := openConsole(filepath.Join(instanceDir, filenames.SerialLog))
	if err != nil {
		return serialStart{}
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return serialStart{}
	}
	return serialStart{file: info, offset: info.Size()}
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
func watchHostCPUBoot(ctx context.Context, cancel context.CancelCauseFunc, instanceDir string, since time.Time, start serialStart, kernel *atomic.Bool) {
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
			booted, failed := hostCPUBootFailure(readConsole(instanceDir, start))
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

// startEnd: what a failed start's serial console and hostagent log show,
// whatever processor the guest had. kernel: the console shows this start's
// kernel. qemuEnded: QEMU ended by itself during the start (the hostagent
// logged its driver's end, which a stop asked for does not), and its error
// output names no cause of its own. named: the start names a cause of its own
// (startCause); memory: that cause is the guest's memory. blobCrash: QEMU
// crashed in this start with blob memory (gpuchoice.RecordCrash). display: the
// guest had a direct display. slept: the host slept through much of the start.
// guest: what it says about the guest's own system (guestVerdict).
type startEnd struct {
	kernel, qemuEnded, named, memory, blobCrash bool
	display, slept                              bool
	guest                                       error
}

func endOfStart(instanceDir string, start serialStart, since time.Time) startEnd {
	kernel, _ := hostCPUBootFailure(readConsole(instanceDir, start))
	agent := recentBootLog(filepath.Join(instanceDir, filenames.HostAgentStderrLog), since)
	named, memory := startCause(agent)
	crash, crashed := gpuchoice.LastCrash(instanceDir)
	return startEnd{
		kernel:    kernel,
		qemuEnded: bytes.Contains(agent, []byte(cage.HostAgentDriverEnd)) && !named,
		named:     named,
		memory:    memory,
		blobCrash: crashed && !crash.Time.Before(since),
		display:   gpuchoice.Used(instanceDir, since),
	}
}

// startCause: the hostagent log names the start's own cause for failing:
// QEMU's error output does (cage.QEMUNamesCause), or the hostagent could not
// keep the guest's memory resident (cage.MemoryReserveRecord). memory: it is
// the guest's memory, which QEMU takes before it makes any display device and
// which is as large with each of them.
func startCause(agent []byte) (named, memory bool) {
	for _, line := range strings.Split(string(agent), "\n") {
		switch {
		case strings.Contains(line, cage.MemoryReservePrefix), cage.QEMUNamesCause(line) && strings.Contains(line, cage.QEMUGuestMemoryFailure):
			return true, true
		case cage.QEMUNamesCause(line):
			named = true
		}
	}
	return named, false
}

// readConsole: the serial console written since start (all of it when the
// log is another file or was started again), at most its last 4 MiB.
func readConsole(instanceDir string, start serialStart) []byte {
	f, err := openConsole(filepath.Join(instanceDir, filenames.SerialLog))
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil
	}
	offset := start.offset
	if start.file == nil || !os.SameFile(start.file, info) || info.Size() < offset {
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
