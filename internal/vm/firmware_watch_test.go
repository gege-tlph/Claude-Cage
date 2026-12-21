package vm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lima-vm/lima/v2/pkg/driver/qemu/cpuchoice"
	"github.com/lima-vm/lima/v2/pkg/limatype"
)

type fakeQEMU struct {
	ended *atomic.Int64 // the grace it was given, +1 so that 0 means not ended
}

func (q fakeQEMU) end(grace time.Duration) error { q.ended.Store(int64(grace) + 1); return nil }

func TestWatchFirmware(t *testing.T) {
	savedWait, savedGrace := firmwareWait, qemuEndGrace
	firmwareWait, qemuEndGrace = 2*time.Second, 3*time.Second
	t.Cleanup(func() { firmwareWait, qemuEndGrace = savedWait, savedGrace })
	for _, c := range []struct {
		name     string
		console  string
		chosen   bool
		pid      string // "new", "old" or "" for none
		ended    bool
		giveUpBy time.Duration
	}{
		{"QEMU started, the console stays empty", "", true, "new", true, 10 * time.Second},
		{"the firmware writes", "\x1b[2J\x1b[01;01HBdsDxe: loading Boot0002\n", true, "new", false, 10 * time.Second},
		{"QEMU never started", "", false, "", false, 0},
		{"processor chosen, QEMU not running yet", "", true, "", false, 0},
		{"only an earlier start's PID file", "", true, "old", false, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			serial := filepath.Join(dir, "serial.log")
			if err := os.WriteFile(serial, []byte("BdsDxe: an earlier start\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			pidFile := filepath.Join(dir, "qemu.pid")
			if c.pid == "old" {
				if err := os.WriteFile(pidFile, []byte("1234\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				old := time.Now().Add(-time.Hour)
				if err := os.Chtimes(pidFile, old, old); err != nil {
					t.Fatal(err)
				}
			}
			start := serialOffset(dir)
			since := time.Now().Add(-time.Second)
			if c.chosen {
				cpuchoice.Choose(dir, "a", "host", "qemu64")
			}
			if c.pid == "new" {
				if err := os.WriteFile(pidFile, []byte("1234\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				// QEMU's driver writes a new log for each start.
				if err := os.WriteFile(serial, []byte(c.console), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancelCause(context.Background())
			var ended atomic.Int64
			hold := func(*limatype.Instance) (qemuEnder, error) { return fakeQEMU{&ended}, nil }
			done := make(chan struct{})
			go func() {
				watchFirmware(ctx, cancel, &limatype.Instance{Dir: dir}, since, start, hold)
				close(done)
			}()
			if c.giveUpBy > 0 {
				select {
				case <-done:
				case <-time.After(c.giveUpBy):
					t.Fatal("the watch did not end")
				}
			} else {
				// Without its QEMU the watch keeps waiting, ending nothing.
				time.Sleep(firmwareWait + 2*time.Second)
			}
			cancel(nil)
			<-done
			if got := errors.Is(context.Cause(ctx), errNoFirmware); got != c.ended {
				t.Fatalf("ended with errNoFirmware: %v, want %v", got, c.ended)
			}
			if got := ended.Load(); (got != 0) != c.ended || c.ended && time.Duration(got-1) != qemuEndGrace {
				t.Fatalf("QEMU ended with grace %v, want ended %v", time.Duration(got-1), c.ended)
			}
		})
	}
}

func TestNoFirmwareFailure(t *testing.T) {
	bare := errors.Join(errNoFirmware, errors.New("did not receive an event with the `running` status"))
	if got := noFirmwareFailure(bare); got != "虚拟机固件没有运行（QEMU 启动后 90 秒内串口没有输出）" {
		t.Fatalf("without modes: %q", got)
	}
	tried := &noFirmwareError{modes: []string{gpuModeZinkBlob, gpuModeZink, gpuModeD3D12, gpuModeSoftware}, err: bare}
	if got := noFirmwareFailure(tried); got != "虚拟机固件没有运行（QEMU 启动后 90 秒内串口没有输出；尝试过的显示方式：zink-blob, zink, d3d12, 2d）" {
		t.Fatalf("with modes: %q", got)
	}
	err := vmStartError(tried, &limatype.Instance{Dir: t.TempDir()}, time.Now())
	if !errors.Is(err, errNoFirmware) || !strings.HasPrefix(err.Error(), "QEMU 启动失败：虚拟机固件没有运行（QEMU 启动后 90 秒内串口没有输出；尝试过的显示方式：zink-blob, zink, d3d12, 2d）；") {
		t.Fatalf("vmStartError = %q", err)
	}
	if errors.Is(fmt.Errorf("%w", tried), errHostCPUBoot) {
		t.Fatal("the firmware's error reads as the processor watch's")
	}
}

// The modes a start left out for a firmware that then did not run without a
// direct display either go off the record; what was there before stays.
func TestForgetGPUModes(t *testing.T) {
	dir := t.TempDir()
	host := "gpu|10de|windows 26300|cage 1"
	for _, mode := range []string{gpuModeZinkBlob, gpuModeZink, gpuModeD3D12} {
		if err := recordGPUFallback(dir, gpuChoice{fingerprint: host, mode: mode}); err != nil {
			t.Fatal(err)
		}
	}
	if err := forgetGPUModes(dir, []string{gpuModeZink, gpuModeD3D12}); err != nil {
		t.Fatal(err)
	}
	if got := failedGPUModes(dir, host); !slices.Equal(got, []string{gpuModeZinkBlob}) {
		t.Fatalf("left %v", got)
	}
	if err := forgetGPUModes(dir, []string{gpuModeZinkBlob}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, gpuFallbackFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an empty record stays (it reads as Direct3D 12's): %v", err)
	}
	if got := failedGPUModes(dir, host); got != nil {
		t.Fatalf("after all are forgotten: %v", got)
	}
	if err := forgetGPUModes(dir, []string{gpuModeZink}); err != nil {
		t.Fatalf("without a record: %v", err)
	}
}
