package vm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lima-vm/lima/v2/pkg/driver/qemu/cpuchoice"
	"github.com/lima-vm/lima/v2/pkg/driver/qemu/gpuchoice"
	"github.com/lima-vm/lima/v2/pkg/instance"
	"github.com/lima-vm/lima/v2/pkg/limatype"
	"github.com/lima-vm/lima/v2/pkg/limatype/filenames"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/limaembed"
)

// These tests run Lima.Start for real, with a stand-in for what Lima itself
// does with one boot (startWithPaths): it leaves in the instance directory
// what the hostagent and QEMU would, then ends, hangs or succeeds as told.

// What a stand-in's boot does.
const (
	bootMemory    = "memory"     // QEMU cannot take the guest's memory
	bootPinned    = "pinned"     // the memory cannot be kept resident
	bootWHPX      = "whpx"       // WHPX fails QEMU's set-up
	bootWHPXCrash = "whpx-crash" // QEMU aborts at an error it names
	bootExit      = "exit"       // QEMU ends before the firmware, naming nothing
	bootHang      = "hang"       // QEMU runs, the firmware does not
	bootFirmware  = "firmware"   // the firmware runs and no more comes
	bootNothing   = "nothing"    // the firmware finds nothing to boot
	bootKernelEnd = "kernel-end" // QEMU ends after the kernel's first line
	bootStuck     = "stuck"      // the kernel stops, and the wait runs out
	bootRun       = "run"        // the guest starts
)

// bootLog lists the boots of an instance, a line each: the display mode,
// "none" without one, and "+compatible" with the compatible processor.
const bootLog = "test-boots.log"

// standInBoot returns a startWithPaths whose boots do what boots, a list of
// "boot=what" with the boot as bootLog names it, says; bootExit by default.
func standInBoot(boots string) func(context.Context, *limatype.Instance, bool, bool, string, string) error {
	does := map[string]string{}
	for _, pair := range strings.Fields(boots) {
		name, what, _ := strings.Cut(pair, "=")
		does[name] = what
	}
	return func(ctx context.Context, inst *limatype.Instance, _, _ bool, _, _ string) error {
		// File times on Windows come from a clock up to 16 ms behind.
		time.Sleep(50 * time.Millisecond)
		dir := inst.Dir
		name := "none"
		request, display := gpuchoice.Get(dir)
		if display {
			switch {
			case request.Software:
				name = gpuModeSoftware
			case request.Blob:
				name = gpuModeZinkBlob
			case request.Renderer == gpuchoice.RendererZink:
				name = gpuModeZink
			default:
				name = gpuModeD3D12
			}
			if err := gpuchoice.Attempted(dir, request); err != nil {
				return err
			}
		}
		if cpuchoice.Choose(dir, "host", "host", "compatible") == "compatible" {
			name += "+compatible"
		}
		log, err := os.OpenFile(filepath.Join(dir, bootLog), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, err = io.WriteString(log, name+"\n")
		if err = errors.Join(err, log.Close()); err != nil {
			return err
		}
		write := func(file, text string) {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o600); err != nil {
				panic(err)
			}
		}
		// QEMU's driver writes a new serial log for each start.
		_ = os.Remove(filepath.Join(dir, filenames.SerialLog))
		write(filenames.SerialLog, "")
		write(filenames.HostAgentStderrLog, "")
		const (
			driverEnd = `{"level":"info","msg":"` + cage.HostAgentDriverEnd + `: \"exit status 1\""}` + "\n"
			named     = `{"level":"error","msg":"qemu[stderr]: `
			firmware  = "BdsDxe: loading Boot0002\n"
			kernel    = firmware + "Linux version 6.12\n"
		)
		ended := errors.New("hostagent process exited")
		switch does[name] {
		case bootMemory:
			write(filenames.HostAgentStderrLog, named+cage.QEMUGuestMemoryFailure+`"}`+"\n"+driverEnd)
		case bootPinned:
			write(filenames.HostAgentStderrLog, cage.MemoryReserveRecord(errors.New(cage.StartupMemoryNotPinned+": Access is denied.")))
		case bootWHPX:
			write(filenames.HostAgentStderrLog, named+`WHPX: Failed to setup partition, hr=80070057"}`+"\n"+driverEnd)
		case bootWHPXCrash:
			if err := gpuchoice.RecordCrash(dir, request, 0xc0000409, time.Now()); err != nil {
				return err
			}
			write(filenames.HostAgentStderrLog, named+`WHPX: failed to map GPA range"}`+"\n"+driverEnd)
		case bootKernelEnd:
			write(filenames.SerialLog, kernel)
			write(filenames.HostAgentStderrLog, driverEnd)
		case bootStuck:
			write(filenames.SerialLog, kernel)
			return fmt.Errorf("%w for %v", instance.ErrBootProgressTimeout, FirstBootIdleWait)
		case bootHang, bootFirmware, bootNothing:
			write("qemu.pid", "0\n")
			switch does[name] {
			case bootFirmware:
				write(filenames.SerialLog, firmware)
			case bootNothing:
				write(filenames.SerialLog, firmware+"BdsDxe: No bootable option or device was found.\n")
			}
			<-ctx.Done()
			return ctx.Err()
		case bootRun:
			write(filenames.SerialLog, kernel)
			return nil
		default:
			write(filenames.HostAgentStderrLog, driverEnd)
		}
		return ended
	}
}

// displayStart makes an instance "v" whose starts boot as boots says, with
// the software display on and, when gpu is set, the GPU display.
func displayStart(t *testing.T, gpu bool, boots ...string) (*Lima, string) {
	t.Helper()
	if gpu {
		if found, err := ProbeHostGPU(); err != nil {
			t.Skip("no host GPU: ", err)
		} else if found.VendorID == intelVendorID || found.Integrated {
			t.Skip("this GPU has no display with blob memory")
		}
	}
	// Lima wants a home with a short path, for its sockets.
	home, err := os.MkdirTemp("", "vm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	qemu := t.TempDir()
	for _, name := range append([]string{"qemu-system-x86_64.exe"}, mesaRuntime...) {
		if err := os.WriteFile(filepath.Join(qemu, name), nil, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	savedWait := firmwareWait
	firmwareWait = 2 * time.Second
	t.Cleanup(func() { firmwareWait = savedWait })
	savedStart := startWithPaths
	startWithPaths = standInBoot(strings.Join(boots, " "))
	t.Cleanup(func() { startWithPaths = savedStart })
	for name, value := range map[string]string{
		"AGENT_VM_QEMU_DIR": qemu, "QEMU_SYSTEM_X86_64": filepath.Join(qemu, "qemu-system-x86_64.exe"),
		GPUDisplayEnv: map[bool]string{true: "1"}[gpu], SoftwareDisplayEnv: "", GPURendererEnv: "", GPUBlobEnv: "",
		cage.ConfigEnv: "", "LIMA_HOME": home, "LIMA_TEMPLATES_PATH": "",
	} {
		t.Setenv(name, value)
	}
	savedCommit := host.WindowsCommitAvailable
	host.WindowsCommitAvailable = func() (uint64, bool) { return 64 << 30, true }
	t.Cleanup(func() { host.WindowsCommitAvailable = savedCommit })
	l, err := NewLima(home, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// A plain instance needs nothing of the embedded share.
	l.once.Do(func() { l.share = &limaembed.Share{} })
	dir := filepath.Join(home, "v")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const config = "vmType: qemu\narch: x86_64\nplain: true\nmemory: 1GiB\ndisk: 1GiB\nmounts: []\nmountType: reverse-sshfs\n" +
		"video:\n  display: none\ncontainerd:\n  system: false\n  user: false\nimages:\n- location: C:\\none.img\n  arch: x86_64\n"
	for name, data := range map[string]string{filenames.LimaYAML: config, filenames.LimaVersion: "2.0.0"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	disk, err := os.Create(filepath.Join(dir, filenames.Disk))
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	if err := disk.Truncate(1 << 30); err != nil {
		t.Fatal(err)
	}
	return l, dir
}

// startsMade: the boots of the instance in dir (bootLog).
func startsMade(dir string) string {
	log, _ := os.ReadFile(filepath.Join(dir, bootLog))
	return strings.Join(strings.Fields(string(log)), " ")
}

func recordedModes(dir string) string {
	fallback, _ := readGPUFallback(dir)
	return strings.Join(fallback.Failed, " ")
}

// A start that fails for a cause it names, before the kernel, keeps every
// display mode in use and tries no other one for it; without the memory it
// asks for, no other processor either.
func TestStartFailureWithItsOwnCause(t *testing.T) {
	for _, c := range []struct {
		name, boot string
		gpu        bool
		starts     string
	}{
		{"guest memory", bootMemory, false, "2d"},
		{"memory not resident", bootPinned, false, "2d"},
		{"WHPX", bootWHPX, false, "2d 2d+compatible"},
		{"guest memory, GPU display", bootMemory, true, "zink-blob"},
		{"WHPX, GPU display", bootWHPX, true, "zink-blob zink-blob+compatible"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var boots []string
			for _, start := range append([]string{"none"}, gpuModes...) {
				boots = append(boots, start+"="+c.boot, start+"+compatible="+c.boot)
			}
			l, dir := displayStart(t, c.gpu, boots...)
			if err := l.Start(context.Background(), "v", io.Discard); err == nil {
				t.Fatal("the start succeeded")
			}
			if got := startsMade(dir); got != c.starts {
				t.Errorf("starts: %s, want %s", got, c.starts)
			}
			if got := recordedModes(dir); got != "" {
				t.Errorf("kept off this host: %s", got)
			}
		})
	}
}

// QEMU that crashes with blob memory at an error it names is started again
// without that memory.
func TestStartAfterBlobCrash(t *testing.T) {
	l, dir := displayStart(t, true, "zink-blob="+bootWHPXCrash, "zink="+bootRun)
	if err := l.Start(context.Background(), "v", io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := startsMade(dir); got != "zink-blob zink" {
		t.Errorf("starts: %s", got)
	}
	if got := recordedModes(dir); got != gpuModeZinkBlob {
		t.Errorf("kept off this host: %q", got)
	}
}

// A display mode goes on record only for a start in which a later try came
// further than it did.
func TestStartRecordsDisplaysThatFailed(t *testing.T) {
	for _, c := range []struct {
		name   string
		gpu    bool
		boots  string
		starts string
		record string
		fails  bool
	}{
		{"the firmware runs without the display", false, "2d=hang none=run", "2d none", "2d", false},
		{"QEMU ends with the display only", false, "2d=exit none=run", "2d none", "2d", false},
		{"QEMU ends after the kernel with the display only", false, "2d=kernel-end none=run", "2d none", "2d", false},
		{"the processor was the cause", false, "2d=hang none=hang none+compatible=run", "2d none none+compatible", "", false},
		{"the processor ended QEMU", false, "2d=exit none=exit none+compatible=run", "2d none none+compatible", "", false},
		{"QEMU ends with everything", false, "", "2d none none+compatible", "", true},
		{"QEMU ends after the kernel with everything", false, "2d=kernel-end none=kernel-end", "2d none", "", true},
		{"the kernel runs, then QEMU ends", false, "2d=exit none=kernel-end", "2d none", "2d", true},
		{"the driver holds Vulkan", true, "zink-blob=hang zink=hang d3d12=run", "zink-blob zink d3d12", "zink-blob zink", false},
		{"a crash with everything", true, "zink-blob=whpx-crash zink=whpx zink+compatible=whpx", "zink-blob zink zink+compatible", "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			l, dir := displayStart(t, c.gpu, c.boots)
			err := l.Start(context.Background(), "v", io.Discard)
			if (err != nil) != c.fails {
				t.Errorf("Start: %v", err)
			}
			if got := startsMade(dir); got != c.starts {
				t.Errorf("starts: %s, want %s", got, c.starts)
			}
			if got := recordedModes(dir); got != c.record {
				t.Errorf("kept off this host: %q, want %q", got, c.record)
			}
			if _, ok := gpuchoice.LastCrash(dir); ok {
				t.Error("the crash is left for the next start to count")
			}
		})
	}
}

// The process of a start can be ended at any moment: the record has to be
// right while the start still waits. Nothing stands there before a later try
// shows the display to be the cause, and it does as soon as the firmware runs.
func TestStartEndedWhileItTriesDisplays(t *testing.T) {
	for _, c := range []struct{ name, none, record string }{
		{"the firmware does not run without the display either", bootHang, ""},
		{"the firmware runs without the display", bootFirmware, "2d"},
	} {
		t.Run(c.name, func(t *testing.T) {
			l, dir := displayStart(t, false, "2d="+bootHang, "none="+c.none)
			// The second try waits until the test ends it.
			firmwareWait = 3 * time.Second
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ended := make(chan error, 1)
			go func() { ended <- l.Start(ctx, "v", io.Discard) }()
			waitFor := func(what string, done func() bool) {
				t.Helper()
				for deadline := time.Now().Add(30 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
					select {
					case err := <-ended:
						t.Fatalf("%s: the start ended: %v", what, err)
					default:
					}
					if time.Now().After(deadline) {
						t.Fatalf("%s: not in time", what)
					}
				}
			}
			waitFor("the second try", func() bool { return startsMade(dir) == "2d none" })
			if c.record != "" {
				waitFor("the record", func() bool { return recordedModes(dir) != "" })
			}
			if got := recordedModes(dir); got != c.record {
				t.Errorf("while the start waits, kept off this host: %q, want %q", got, c.record)
			}
			cancel()
			if err := <-ended; err == nil {
				t.Error("the ended start succeeded")
			}
			if got := recordedModes(dir); got != c.record {
				t.Errorf("after it, kept off this host: %q, want %q", got, c.record)
			}
		})
	}
}

// A computer that slept through the wait has not waited: nothing is said of
// the disk.
func TestSleepingThroughAStartSaysNothing(t *testing.T) {
	saved := sleepClock
	t.Cleanup(func() { sleepClock = saved })
	for _, slept := range []time.Duration{0, 20 * time.Minute} {
		l, _ := displayStart(t, false, "none=stuck")
		boot := startWithPaths
		startWithPaths = func(ctx context.Context, inst *limatype.Instance, a, b bool, c, d string) error {
			err := boot(ctx, inst, a, b, c, d)
			sleepClock = func() time.Time { return time.Now().Add(slept) }
			return err
		}
		t.Setenv(SoftwareDisplayEnv, "0")
		sleepClock = time.Now
		err := l.Start(WithFirstBoot(t.Context()), "v", io.Discard)
		if err == nil || errors.Is(err, ErrGuestNotUsable) != (slept == 0) || errors.Is(err, ErrGuestNotBooted) {
			t.Errorf("slept %v: %v", slept, err)
		}
	}
}
