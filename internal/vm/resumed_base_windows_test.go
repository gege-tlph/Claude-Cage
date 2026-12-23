package vm

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/lima-vm/lima/v2/pkg/driver/qemu/cpuchoice"
	"github.com/lima-vm/lima/v2/pkg/limatype"
)

func shortKernelWaits(t *testing.T) {
	t.Helper()
	wait, last := resumedKernelWait, resumedLastKernelWait
	resumedKernelWait, resumedLastKernelWait = time.Second, 2*time.Second
	t.Cleanup(func() { resumedKernelWait, resumedLastKernelWait = wait, last })
}

// The start of an unfinished base tells a disk without a system in a few
// tries, and takes no other failure for one.
func TestStartOfAnUnfinishedBase(t *testing.T) {
	for _, c := range []struct {
		name         string
		gpu, plain   bool
		compatible   bool // this host is known to need the compatible processor
		boots        string
		starts       string
		firmwareOnly int
		want         error
	}{
		{"the firmware finds nothing to boot", true, false, false, "zink-blob=nothing", "zink-blob", 0, ErrGuestNotBooted},
		{"only the firmware", true, false, true, "zink-blob+compatible=firmware none+compatible=firmware", "zink-blob+compatible none+compatible", 2, ErrGuestNotBooted},
		{"only the firmware, without a display", false, true, true, "none+compatible=firmware", "none+compatible", 1, ErrGuestNotBooted},
		{"the display held the firmware", false, false, true, "2d+compatible=firmware none+compatible=run", "2d+compatible none+compatible", 1, nil},
		{"the kernel stops with a display", false, false, false, "2d=stuck", "2d", 0, ErrGuestNotUsable},
		{"it does not without one", false, true, false, "none=run", "none", 0, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			shortKernelWaits(t)
			l, dir := displayStart(t, c.gpu, c.boots)
			if c.compatible {
				cpuchoice.Choose(dir, "host", "host", "compatible")
				if err := cpuchoice.UseCompatibleCPU(dir); err != nil {
					t.Fatal(err)
				}
			}
			noted := 0
			ctx := WithResumedBase(WithFirstBoot(t.Context()), ResumedBase{Plain: c.plain, FirmwareOnly: func() { noted++ }})
			err := l.Start(ctx, "v", io.Discard)
			if c.want == nil && err != nil || !errors.Is(err, c.want) {
				t.Errorf("Start: %v, want %v", err, c.want)
			}
			if got := startsMade(dir); got != c.starts {
				t.Errorf("starts: %s, want %s", got, c.starts)
			}
			if got := recordedModes(dir); got != "" {
				t.Errorf("kept off this host: %s", got)
			}
			if noted != c.firmwareOnly {
				t.Errorf("firmware without a kernel reported %d times, want %d", noted, c.firmwareOnly)
			}
		})
	}
}

// The host's processor may be why no kernel comes: the disk is judged by a
// try with the compatible one, without a display as well.
func TestUnfinishedBaseIsNotJudgedByTheHostProcessor(t *testing.T) {
	for boots, want := range map[string]error{
		"none+compatible=firmware": ErrGuestNotBooted,
		"none+compatible=run":      nil,
	} {
		shortKernelWaits(t)
		l, dir := displayStart(t, false, "2d=firmware "+boots)
		boot := startWithPaths
		startWithPaths = func(ctx context.Context, inst *limatype.Instance, a, b bool, c, d string) error {
			if startsMade(dir) != "" {
				return boot(ctx, inst, a, b, c, d)
			}
			// watchHostCPUBoot's end of the first try, whose wait is long.
			short, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			return errors.Join(errHostCPUBoot, boot(short, inst, a, b, c, d))
		}
		noted := 0
		err := l.Start(WithResumedBase(WithFirstBoot(t.Context()), ResumedBase{FirmwareOnly: func() { noted++ }}), "v", io.Discard)
		if want == nil && err != nil || !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", boots, err, want)
		}
		if got := startsMade(dir); got != "2d none+compatible" {
			t.Errorf("%s: starts: %s", boots, got)
		}
		if noted == 0 {
			t.Errorf("%s: the first try was not reported", boots)
		}
	}
}

// A first installation and the user's environment keep waiting, and trying
// each display, as before.
func TestOtherStartsKeepTheirWaits(t *testing.T) {
	shortKernelWaits(t)
	l, dir := displayStart(t, false, "2d=nothing")
	ctx, cancel := context.WithTimeout(WithFirstBoot(t.Context()), 4*time.Second)
	defer cancel()
	err := l.Start(ctx, "v", io.Discard)
	if !errors.Is(err, context.DeadlineExceeded) || startsMade(dir) != "2d" {
		t.Fatalf("%v after %s", err, startsMade(dir))
	}
}
