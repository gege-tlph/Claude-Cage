package vm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lima-vm/lima/v2/pkg/driver/qemu/cpuchoice"
)

func TestHostCPUBootFailure(t *testing.T) {
	for _, c := range []struct {
		console        string
		kernel, failed bool
	}{
		{"BdsDxe: loading Boot0002\n", false, false},
		{"[    0.000000] Linux version 6.12.121+deb13-cloud-amd64\n", true, false},
		{"Linux version 6.12\n...\nKernel panic - not syncing: Attempted to kill init!\n", true, true},
		{"Linux version 6.12\nreboot: Restarting system\nBdsDxe\nLinux version 6.12\n", true, true},
	} {
		kernel, failed := hostCPUBootFailure([]byte(c.console))
		if kernel != c.kernel || failed != c.failed {
			t.Errorf("%q: kernel %v failed %v", c.console, kernel, failed)
		}
	}
}

// A start whose guest panics with the host's processor is ended; one with
// the compatible model is left alone.
func TestWatchHostCPUBoot(t *testing.T) {
	for _, compatible := range []bool{false, true} {
		dir := t.TempDir()
		serial := filepath.Join(dir, "serial.log")
		if err := os.WriteFile(serial, []byte("Linux version old boot\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		offset := serialOffset(dir)
		since := time.Now().Add(-time.Second)
		if compatible {
			cpuchoice.Choose(dir, "a", "host", "qemu64")
			_ = cpuchoice.UseCompatibleCPU(dir)
		}
		cpuchoice.Choose(dir, "a", "host", "qemu64")
		f, _ := os.OpenFile(serial, os.O_APPEND|os.O_WRONLY, 0)
		_, _ = f.WriteString("Linux version new boot\nKernel panic - not syncing\n")
		_ = f.Close()
		ctx, cancel := context.WithCancelCause(context.Background())
		done := make(chan struct{})
		go func() { watchHostCPUBoot(ctx, cancel, dir, since, offset); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("the watch did not end")
		}
		if got := errors.Is(context.Cause(ctx), errHostCPUBoot); got == compatible {
			t.Fatalf("compatible=%v: ended %v", compatible, got)
		}
		cancel(nil)
	}
}
