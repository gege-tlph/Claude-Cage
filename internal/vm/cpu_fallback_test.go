package vm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lima-vm/lima/v2/pkg/driver/qemu/cpuchoice"
	"github.com/lima-vm/lima/v2/pkg/driver/qemu/gpuchoice"
	"github.com/lima-vm/lima/v2/pkg/instance"
	"github.com/lima-vm/lima/v2/pkg/limatype/filenames"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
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
		var kernel atomic.Bool
		go func() { watchHostCPUBoot(ctx, cancel, dir, since, offset, &kernel); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("the watch did not end")
		}
		if got := errors.Is(context.Cause(ctx), errHostCPUBoot); got == compatible {
			t.Fatalf("compatible=%v: ended %v", compatible, got)
		}
		// The kernel is seen only where the host's processor is watched.
		if kernel.Load() == compatible {
			t.Fatalf("compatible=%v: kernel seen %v", compatible, kernel.Load())
		}
		cancel(nil)
	}
}

// What a failed start shows, in any processor mode: the kernel on this
// start's console, and QEMU ending under the hostagent for no cause its
// error output names.
func TestEndOfStart(t *testing.T) {
	for _, c := range []struct {
		name, console, agent string
		want                 startEnd
	}{
		{"nothing yet", "", "", startEnd{}},
		{"kernel, a wait ran out", "Linux version 6.12\n", `{"msg":"Waiting for the essential requirement"}` + "\n", startEnd{kernel: true}},
		{"kernel, QEMU ended", "Linux version 6.12\n", `{"msg":"Driver stopped due to error: \"exit status 0xc0000005\""}` + "\n", startEnd{kernel: true, qemuEnded: true}},
		{"QEMU ended before the kernel", "", `{"msg":"Driver stopped due to error: \"exit status 1\""}` + "\n", startEnd{qemuEnded: true}},
		{"WHPX named", "Linux version 6.12\n", `{"msg":"qemu[stderr]: WHPX: Unexpected VP exit code 4"}` + "\n" + `{"msg":"Driver stopped due to error: \"exit status 1\""}` + "\n", startEnd{kernel: true, named: true}},
		{"WHPX warning only", "Linux version 6.12\n", `{"msg":"qemu[stderr]: warning: WHPX: no XSAVE"}` + "\n" + `{"msg":"Driver stopped due to error: \"exit status 1\""}` + "\n", startEnd{kernel: true, qemuEnded: true}},
		{"guest memory", "", `{"msg":"qemu[stderr]: cannot set up guest memory 'pc.ram'"}` + "\n" + `{"msg":"Driver stopped due to error"}` + "\n", startEnd{named: true, memory: true}},
		{"guest memory after WHPX", "", `{"msg":"qemu[stderr]: WHPX: no large pages"}` + "\n" + `{"msg":"qemu[stderr]: cannot set up guest memory 'pc.ram'"}` + "\n", startEnd{named: true, memory: true}},
		{"memory not resident", "", cage.MemoryReserveRecord(errors.New(cage.StartupMemoryNotPinned)), startEnd{named: true, memory: true}},
	} {
		dir := t.TempDir()
		serial := filepath.Join(dir, filenames.SerialLog)
		if err := os.WriteFile(serial, []byte("Linux version earlier start\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		start := serialOffset(dir)
		since := time.Now().Add(-time.Second)
		f, _ := os.OpenFile(serial, os.O_APPEND|os.O_WRONLY, 0)
		_, _ = f.WriteString(c.console)
		_ = f.Close()
		if err := os.WriteFile(filepath.Join(dir, filenames.HostAgentStderrLog), []byte(c.agent), 0o600); err != nil {
			t.Fatal(err)
		}
		// A crash of an earlier start is none of this one's; one of this
		// start's is.
		request := gpuchoice.Request{Heads: 1, Width: 800, Height: 600, Renderer: gpuchoice.RendererZink, Blob: true}
		for _, crashed := range []bool{false, true} {
			at := since.Add(-time.Minute)
			if crashed {
				at = time.Now()
			}
			if err := gpuchoice.RecordCrash(dir, request, 0xc0000005, at); err != nil {
				t.Fatal(err)
			}
			want := c.want
			want.blobCrash = crashed
			if got := endOfStart(dir, start, since); got != want {
				t.Errorf("%s: %+v, want %+v", c.name, got, want)
			}
		}
	}
}

// A start the watch did not end blames the processor only when it ended
// before its kernel, and then for this start alone.
func TestHostCPURetry(t *testing.T) {
	other := errors.New("hostagent: port 60022 is in use")
	for _, c := range []struct {
		name        string
		err         error
		end         startEnd
		retry, keep bool
	}{
		{"the watch's verdict", errors.Join(errHostCPUBoot, other), startEnd{}, true, true},
		{"the watch's verdict after the kernel", errors.Join(errHostCPUBoot, other), startEnd{kernel: true}, true, true},
		{"the firmware did not run without a direct display either", errors.Join(errNoFirmware, other), startEnd{}, true, true},
		{"ended before the kernel", other, startEnd{}, true, false},
		{"WHPX named before the kernel", other, startEnd{named: true}, true, false},
		{"no memory for the guest", other, startEnd{named: true, memory: true}, false, false},
		{"failed after the kernel", other, startEnd{kernel: true}, false, false},
		{"a cache divide error, then no boot progress", fmt.Errorf("%w for 10m0s", instance.ErrBootProgressTimeout), startEnd{kernel: true}, true, true},
		{"a cache divide error, then another failure", other, startEnd{kernel: true}, false, false},
		{"no boot progress without that error", fmt.Errorf("%w for 10m0s", instance.ErrBootProgressTimeout), startEnd{kernel: true}, false, false},
	} {
		retry, keep := hostCPURetry(c.err, c.end, strings.HasPrefix(c.name, "a cache divide error"))
		if retry != c.retry || keep != c.keep {
			t.Errorf("%s: retry %v keep %v, want %v %v", c.name, retry, keep, c.retry, c.keep)
		}
	}
}

// QEMU's driver replaces the serial log at each start: the new log is read
// from its beginning even once it is longer than the old one, so its kernel
// banner is seen. The HCS driver appends: only what this start wrote counts.
// The replacement is told by NTFS file IDs; a Linux file system can give the
// new log the old one's inode number, and the host-processor watch is WHPX's.
func TestReadConsoleFollowsAReplacedLog(t *testing.T) {
	filler := strings.Repeat("firmware line\n", 200)
	for _, replaced := range []bool{true, false} {
		if replaced && runtime.GOOS != "windows" {
			continue
		}
		dir := t.TempDir()
		serial := filepath.Join(dir, "serial.log")
		if err := os.WriteFile(serial, []byte("Linux version old boot\n"+filler), 0o600); err != nil {
			t.Fatal(err)
		}
		start := serialOffset(dir)
		if replaced {
			if err := os.Remove(serial); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(serial, []byte("Linux version new boot\n"+filler+filler), 0o600); err != nil {
				t.Fatal(err)
			}
		} else {
			f, err := os.OpenFile(serial, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = f.WriteString("Linux version new boot\n")
			_ = f.Close()
		}
		console := readConsole(dir, start)
		if !strings.HasPrefix(string(console), "Linux version new boot\n") {
			t.Fatalf("replaced=%v: console starts %q", replaced, console[:min(len(console), 40)])
		}
		if kernel, failed := hostCPUBootFailure(console); !kernel || failed {
			t.Fatalf("replaced=%v: kernel %v failed %v", replaced, kernel, failed)
		}
	}
}
