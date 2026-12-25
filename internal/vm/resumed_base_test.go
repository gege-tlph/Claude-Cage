package vm

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/lima-vm/lima/v2/pkg/limatype"
	"github.com/lima-vm/lima/v2/pkg/limatype/filenames"
)

// endedQEMU is a held QEMU that calls it when it is ended.
type endedQEMU func()

func (f endedQEMU) end(time.Duration) error { f(); return nil }

func TestWatchOfAnUnfinishedBase(t *testing.T) {
	const (
		// One entry that does not load is no verdict: the system's can follow.
		firmware = "BdsDxe: failed to load Boot0001 \"UEFI Misc Device\" from PciRoot(0x0): Not Found\n"
		kernel   = firmware + "BdsDxe: starting Boot0002 \"debian\" from HD(15)\n[    0.000000] Linux version 6.12\n"
	)
	for _, c := range []struct {
		name, console string
		wait          time.Duration
		want          error
	}{
		{"the firmware finds nothing", firmware + "BdsDxe: No bootable option or device was found.\n", time.Hour, errBootEnded},
		{"the boot loader finds nothing", firmware + "grub rescue> ", time.Hour, errBootEnded},
		{"half an image", cutImageConsole, time.Hour, errBootEnded},
		{"an image without its end", cutInitrdConsole, time.Hour, errBootEnded},
		{"a whole image", wholeImageConsole, time.Second, nil},
		{"the kernel finds no root", kernel + "Kernel panic - not syncing: VFS: Unable to mount root fs\n", time.Hour, errBootEnded},
		{"only the firmware", firmware, time.Second, errNoKernel},
		{"the firmware goes on", firmware, time.Hour, nil},
		{"the kernel runs", kernel, time.Second, nil},
		{"a program of the guest names the shell", kernel + "Boot0003* \"EFI Internal Shell\"\n", time.Second, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, filenames.SerialLog), []byte(c.console), 0o600); err != nil {
				t.Fatal(err)
			}
			limit, stop := context.WithTimeoutCause(t.Context(), 4*time.Second, nil)
			defer stop()
			ctx, cancel := context.WithCancelCause(limit)
			defer cancel(nil)
			// The guest that is given up answers no power button: its QEMU is
			// ended, once the start has its cause.
			var ended []error
			hold := func(*limatype.Instance) (qemuEnder, error) {
				return endedQEMU(func() { ended = append(ended, context.Cause(ctx)) }), nil
			}
			watchResumedBase(ctx, cancel, &limatype.Instance{Dir: dir}, time.Now(), serialStart{}, c.wait, hold)
			got := context.Cause(ctx)
			if c.want == nil && len(ended) != 0 || c.want != nil && !slices.Equal(ended, []error{c.want}) {
				t.Errorf("QEMU ended at %v, want %v", ended, c.want)
			}
			if c.want == nil && limit.Err() != nil {
				return
			}
			if got != c.want {
				t.Fatalf("ended with %v, want %v", got, c.want)
			}
		})
	}
}
