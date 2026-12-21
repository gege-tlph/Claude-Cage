package vm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lima-vm/lima/v2/pkg/driver/qemu/cpuchoice"
	"github.com/lima-vm/lima/v2/pkg/limatype"
)

func TestWatchFirmware(t *testing.T) {
	saved := firmwareWait
	firmwareWait = 2 * time.Second
	t.Cleanup(func() { firmwareWait = saved })
	for _, c := range []struct {
		name    string
		console string
		started bool
		ended   bool
	}{
		{"QEMU started, the console stays empty", "", true, true},
		{"the firmware writes", "\x1b[2J\x1b[01;01HBdsDxe: loading Boot0002\n", true, false},
		{"QEMU never started", "", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			serial := filepath.Join(dir, "serial.log")
			if err := os.WriteFile(serial, []byte("BdsDxe: an earlier start\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			start := serialOffset(dir)
			since := time.Now().Add(-time.Second)
			if c.started {
				cpuchoice.Choose(dir, "a", "host", "qemu64")
				// QEMU's driver writes a new log for each start.
				if err := os.WriteFile(serial, []byte(c.console), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			var ended atomic.Bool
			end := func(*limatype.Instance) error { ended.Store(true); return nil }
			done := make(chan struct{})
			go func() {
				watchFirmware(ctx, cancel, &limatype.Instance{Dir: dir}, since, start, end)
				close(done)
			}()
			wait := 10 * time.Second
			if !c.started {
				// Without QEMU the watch gives up after firmwareWait and a minute.
				wait = 0
			}
			select {
			case <-done:
			case <-time.After(max(wait, 5*time.Second)):
				if c.started {
					t.Fatal("the watch did not end")
				}
			}
			if got := errors.Is(context.Cause(ctx), errNoFirmware); got != c.ended {
				t.Fatalf("ended with errNoFirmware: %v, want %v", got, c.ended)
			}
			if ended.Load() != c.ended {
				t.Fatalf("QEMU ended: %v, want %v", ended.Load(), c.ended)
			}
		})
	}
}

func TestNoFirmwareFailure(t *testing.T) {
	dir := t.TempDir()
	if got := noFirmwareFailure(dir); got != "虚拟机固件没有运行（QEMU 启动后 60 秒内串口没有输出）" {
		t.Fatalf("without skipped modes: %q", got)
	}
	for _, mode := range []string{gpuModeD3D12, gpuModeSoftware} {
		if err := recordGPUFallback(dir, gpuChoice{fingerprint: "host", mode: mode}); err != nil {
			t.Fatal(err)
		}
	}
	if got := noFirmwareFailure(dir); got != "虚拟机固件没有运行（QEMU 启动后 60 秒内串口没有输出；已跳过的显示方式：d3d12, 2d）" {
		t.Fatalf("with skipped modes: %q", got)
	}
	err := vmStartError(errors.Join(errNoFirmware, errors.New("did not receive an event with the `running` status")), &limatype.Instance{Dir: dir}, time.Now())
	if want := "QEMU 启动失败：虚拟机固件没有运行（"; len(err.Error()) < len(want) || err.Error()[:len(want)] != want {
		t.Fatalf("vmStartError = %q", err)
	}
}
