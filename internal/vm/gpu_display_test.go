package vm

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lima-vm/lima/v2/pkg/driver/qemu/gpuchoice"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

func TestGPURetry(t *testing.T) {
	failed := errors.New("qemu exited")
	for _, c := range []struct {
		name string
		err  error
		used bool
		end  startEnd
		want bool
	}{
		{"succeeded", nil, true, startEnd{}, false},
		{"without the GPU display", failed, false, startEnd{}, false},
		{"QEMU ended before the kernel", failed, true, startEnd{qemuEnded: true}, true},
		{"before the kernel, QEMU still running", failed, true, startEnd{}, true},
		{"after the kernel, QEMU still running (SSH, a wait)", failed, true, startEnd{kernel: true}, false},
		{"QEMU ended after the kernel", failed, true, startEnd{kernel: true, qemuEnded: true}, true},
		{"a cause named before the kernel", failed, true, startEnd{named: true}, false},
		{"a cause named after the kernel", failed, true, startEnd{kernel: true, named: true}, false},
		{"guest memory", failed, true, startEnd{named: true, memory: true}, false},
		{"a crash with blob memory, a cause named", failed, true, startEnd{named: true, blobCrash: true}, true},
		{"the same after the kernel", failed, true, startEnd{kernel: true, named: true, blobCrash: true}, true},
		{"the firmware never ran, a cause named", errors.Join(errNoFirmware, failed), true, startEnd{named: true}, true},
		{"the processor watch's verdict", errors.Join(errHostCPUBoot, failed), true, startEnd{qemuEnded: true}, false},
		{"the firmware never ran", errors.Join(errNoFirmware, failed), true, startEnd{}, true},
		{"the firmware never ran, no direct display", errors.Join(errNoFirmware, failed), false, startEnd{}, false},
	} {
		if got := gpuRetry(c.err, c.used, c.end); got != c.want {
			t.Errorf("%s: gpuRetry = %v", c.name, got)
		}
	}
}

func TestGPUFallbackRecord(t *testing.T) {
	dir := t.TempDir()
	host := "gpu|10de|windows 26300|cage 1"
	if got := failedGPUModes(dir, host); got != nil {
		t.Fatalf("failed modes without a record: %v", got)
	}
	for _, mode := range []string{gpuModeD3D12, gpuModeSoftware, gpuModeD3D12} {
		if err := recordGPUFallback(dir, gpuChoice{fingerprint: host, mode: mode}); err != nil {
			t.Fatal(err)
		}
	}
	if got := failedGPUModes(dir, host); !slices.Equal(got, []string{gpuModeD3D12, gpuModeSoftware}) {
		t.Fatalf("failed modes = %v", got)
	}
	// Another host: the record goes.
	if got := failedGPUModes(dir, "gpu|10de|windows 26400|cage 1"); got != nil {
		t.Fatalf("another host's modes: %v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, gpuFallbackFile)); !os.IsNotExist(err) {
		t.Fatalf("another host's record kept: %v", err)
	}
	// A record from before the modes had names: the GPU display's.
	if err := os.WriteFile(filepath.Join(dir, gpuFallbackFile), []byte(`{"fingerprint":"old"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := failedGPUModes(dir, "old"); !slices.Equal(got, []string{gpuModeD3D12}) {
		t.Fatalf("old record = %v", got)
	}
	if err := recordGPUFallback(dir, gpuChoice{fingerprint: "old", mode: gpuModeSoftware}); err != nil {
		t.Fatal(err)
	}
	if got := failedGPUModes(dir, "old"); !slices.Equal(got, []string{gpuModeD3D12, gpuModeSoftware}) {
		t.Fatalf("old record and a new failure = %v", got)
	}
	if err := forgetGPUFallback(dir); err != nil {
		t.Fatal(err)
	}
	if err := forgetGPUFallback(dir); err != nil {
		t.Fatalf("second forget: %v", err)
	}
}

func TestGPUDisplayOffClearsRequest(t *testing.T) {
	dir := t.TempDir()
	if err := gpuchoice.Set(dir, gpuchoice.Request{Heads: 2, Width: 800, Height: 600}); err != nil {
		t.Fatal(err)
	}
	t.Setenv(GPUDisplayEnv, "")
	t.Setenv(SoftwareDisplayEnv, "0")
	choice, err := prepareGPUDisplay(dir, 4<<30)
	if err != nil || choice != (gpuChoice{}) {
		t.Fatalf("prepareGPUDisplay = %+v, %v", choice, err)
	}
	if _, ok := gpuchoice.Get(dir); ok {
		t.Fatal("request kept with both displays off")
	}
}

func TestGPUDisplayNeedsMesa(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows hosts only")
	}
	dir := t.TempDir()
	t.Setenv(GPUDisplayEnv, "1")
	t.Setenv(SoftwareDisplayEnv, "0")
	t.Setenv(GPURendererEnv, "")
	t.Setenv(GPUBlobEnv, "0") // TestGPUBlob has the display with blob memory
	t.Setenv("AGENT_VM_QEMU_DIR", t.TempDir())
	if _, _, reason := gpuDisplayFor(dir); reason == "" {
		t.Fatal("GPU display chosen without Mesa next to QEMU")
	}
	qemu := t.TempDir()
	for _, name := range mesaRuntime {
		if err := os.WriteFile(filepath.Join(qemu, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("AGENT_VM_QEMU_DIR", qemu)
	request, choice, reason := gpuDisplayFor(dir)
	gpu, err := ProbeHostGPU()
	if err != nil {
		if reason == "" {
			t.Fatal("GPU display chosen without a GPU")
		}
		return
	}
	renderers := gpuRenderers(gpu)
	if reason != "" || request.Heads != gpuHeads || request.Software || choice.fingerprint == "" || choice.mode != renderers[0] {
		t.Fatalf("gpuDisplayFor = %+v, %+v, %q", request, choice, reason)
	}
	// Each renderer that fails gives way to the next one.
	for i, mode := range renderers {
		request, next, reason := gpuDisplayFor(dir)
		if reason != "" || next.mode != mode || request.Software || request.Adapter == "" || (request.Renderer == gpuchoice.RendererZink) != (mode == gpuModeZink) {
			t.Fatalf("renderer %d: %+v, %+v, %q", i, request, next, reason)
		}
		if err := recordGPUFallback(dir, next); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, reason := gpuDisplayFor(dir); reason == "" {
		t.Fatal("GPU display chosen despite this host's fallback")
	}
	if err := recordGPUFallback(dir, gpuChoice{fingerprint: "another host", mode: gpuModeD3D12}); err != nil {
		t.Fatal(err)
	}
	if _, _, reason := gpuDisplayFor(dir); reason != "" {
		t.Fatalf("another host's fallback applied: %s", reason)
	}
	if _, ok := readGPUFallback(dir); ok {
		t.Fatal("another host's fallback was kept")
	}
	// The software display follows a failed GPU display unless it is off.
	for _, mode := range renderers {
		if err := recordGPUFallback(dir, gpuChoice{fingerprint: choice.fingerprint, mode: mode}); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(SoftwareDisplayEnv, "")
	if request, next, reason := gpuDisplayFor(dir); reason != "" || !request.Software || next.mode != gpuModeSoftware || next.fingerprint != choice.fingerprint {
		t.Fatalf("after the GPU display failed: %+v, %+v, %q", request, next, reason)
	}
}

func TestSoftwareDisplay(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows hosts only")
	}
	dir := t.TempDir()
	t.Setenv(SoftwareDisplayEnv, "")
	// The GPU display, when on and possible, comes first; without Mesa it
	// is not possible.
	t.Setenv(GPUDisplayEnv, "1")
	t.Setenv("AGENT_VM_QEMU_DIR", t.TempDir())
	request, choice, reason := gpuDisplayFor(dir)
	if reason != "" || !request.Software || request.Heads != gpuHeads || request.Adapter != "" || choice.mode != gpuModeSoftware || choice.fingerprint == "" {
		t.Fatalf("gpuDisplayFor = %+v, %+v, %q", request, choice, reason)
	}
	t.Setenv(GPUDisplayEnv, "")
	if request, again, reason := gpuDisplayFor(dir); reason != "" || !request.Software || again != choice {
		t.Fatalf("with the GPU display off: %+v, %+v, %q", request, again, reason)
	}
	if err := recordGPUFallback(dir, choice); err != nil {
		t.Fatal(err)
	}
	if _, _, reason := gpuDisplayFor(dir); reason == "" {
		t.Fatal("software display chosen despite this host's fallback")
	}
	choice, err := prepareGPUDisplay(dir, 4<<30)
	if err != nil || choice != (gpuChoice{}) {
		t.Fatalf("prepareGPUDisplay = %+v, %v", choice, err)
	}
	if err := recordGPUFallback(dir, gpuChoice{fingerprint: "windows 1|cage 0", mode: gpuModeSoftware}); err != nil {
		t.Fatal(err)
	}
	if request, _, reason := gpuDisplayFor(dir); reason != "" || !request.Software {
		t.Fatalf("another host's fallback applied: %+v %s", request, reason)
	}
	if _, ok := readGPUFallback(dir); ok {
		t.Fatal("another host's fallback was kept")
	}
	t.Setenv(SoftwareDisplayEnv, "0")
	if _, _, reason := gpuDisplayFor(dir); reason != "off" {
		t.Fatalf("software display turned off: %q", reason)
	}
}

func TestGPURenderers(t *testing.T) {
	for _, c := range []struct {
		name     string
		gpu      HostGPU
		override string
		want     []string
	}{
		{"Intel integrated", HostGPU{VendorID: 0x8086, Integrated: true}, "", []string{"d3d12"}},
		{"Intel discrete or unknown", HostGPU{VendorID: 0x8086}, "", []string{"zink", "d3d12"}},
		{"AMD integrated", HostGPU{VendorID: 0x1002, Integrated: true}, "", []string{"d3d12"}},
		{"AMD discrete", HostGPU{VendorID: 0x1002}, "", []string{"zink", "d3d12"}},
		{"NVIDIA", HostGPU{VendorID: 0x10de}, "", []string{"zink", "d3d12"}},
		{"force D3D12", HostGPU{VendorID: 0x10de}, "d3d12", []string{"d3d12"}},
		{"force Zink", HostGPU{VendorID: 0x8086, Integrated: true}, "zink", []string{"zink"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv(GPURendererEnv, c.override)
			if got := gpuRenderers(c.gpu); !slices.Equal(got, c.want) {
				t.Fatalf("gpuRenderers = %v, want %v", got, c.want)
			}
		})
	}
	if len(gpuModes) != 4 || !slices.Contains(gpuModes, gpuModeZink) || !slices.Contains(gpuModes, gpuModeZinkBlob) {
		t.Fatalf("gpuModes = %v", gpuModes)
	}
}

func TestGPUDisplayInUse(t *testing.T) {
	dir := t.TempDir()
	if _, ok := GPUDisplayInUse(dir); ok {
		t.Fatal("in use without a request")
	}
	for _, c := range []struct {
		request gpuchoice.Request
		want    GPUDisplayUse
		ok      bool
	}{
		{gpuchoice.Request{Heads: gpuHeads, Width: gpuOutputWidth, Height: gpuOutputHeight, Adapter: "GPU A", Renderer: gpuchoice.RendererZink}, GPUDisplayUse{"GPU A", gpuModeZink}, true},
		{gpuchoice.Request{Heads: gpuHeads, Width: gpuOutputWidth, Height: gpuOutputHeight, Adapter: "GPU A"}, GPUDisplayUse{"GPU A", gpuModeD3D12}, true},
		{gpuchoice.Request{Heads: gpuHeads, Width: gpuOutputWidth, Height: gpuOutputHeight, Software: true}, GPUDisplayUse{}, false},
	} {
		if err := gpuchoice.Set(dir, c.request); err != nil {
			t.Fatal(err)
		}
		if got, ok := GPUDisplayInUse(dir); got != c.want || ok != c.ok {
			t.Errorf("%+v: GPUDisplayInUse = %+v %v", c.request, got, ok)
		}
	}
	if err := gpuchoice.Clear(dir); err != nil {
		t.Fatal(err)
	}
	if _, ok := GPUDisplayInUse(dir); ok {
		t.Fatal("in use after the request was cleared")
	}
}

// The blob display goes right before zink wherever that stands, never on an
// Intel GPU and never without zink.
func TestZinkBlobByGPU(t *testing.T) {
	intel, amd, nvidia := HostGPU{VendorID: 0x8086}, HostGPU{VendorID: 0x1002}, HostGPU{VendorID: 0x10de}
	for _, c := range []struct {
		name      string
		gpu       HostGPU
		blob      string
		renderers string
		want      string
	}{
		{"NVIDIA", nvidia, "", "zink d3d12", "zink-blob zink d3d12"},
		{"NVIDIA, asked for", nvidia, "1", "zink d3d12", "zink-blob zink d3d12"},
		{"AMD", amd, "", "zink d3d12", "zink-blob zink d3d12"},
		{"NVIDIA, D3D12 first", nvidia, "1", "d3d12 zink", "d3d12 zink-blob zink"},
		{"NVIDIA, kept to zink", nvidia, "1", "zink", "zink-blob zink"},
		{"NVIDIA, kept to D3D12", nvidia, "1", "d3d12", "d3d12"},
		{"NVIDIA, blob off", nvidia, "0", "zink d3d12", "zink d3d12"},
		{"Intel, zink first", intel, "", "zink d3d12", "zink d3d12"},
		{"Intel, D3D12 first", intel, "1", "d3d12 zink", "d3d12 zink"},
		{"Intel, kept to zink", intel, "1", "zink", "zink"},
	} {
		t.Setenv(GPUBlobEnv, c.blob)
		renderers := strings.Fields(c.renderers)
		if got := strings.Join(withZinkBlob(renderers, c.gpu), " "); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
		if got := strings.Join(renderers, " "); got != c.renderers {
			t.Errorf("%s: the given order became %s", c.name, got)
		}
	}
}

// A crash in a run with blob memory keeps that display, and only it, off the
// host it crashed on; what else ended such a run does not.
func TestBlobCrash(t *testing.T) {
	const host = "GPU A|windows 1|cage 1"
	request := gpuchoice.Request{Heads: gpuHeads, Width: gpuOutputWidth, Height: gpuOutputHeight, Renderer: gpuchoice.RendererZink, Blob: true, Host: host}
	dir := t.TempDir()
	for _, code := range []uint32{0, 1, 0xffffffff, 0xc000013a} {
		if err := gpuchoice.RecordCrash(dir, request, code, time.Now()); err != nil {
			t.Fatal(err)
		}
		countBlobCrash(dir)
		if failed := failedGPUModes(dir, host); len(failed) != 0 {
			t.Fatalf("after exit code 0x%x: %v", code, failed)
		}
	}
	if err := recordGPUFallback(dir, gpuChoice{fingerprint: host, mode: gpuModeD3D12}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := gpuchoice.RecordCrash(dir, request, 0xc0000409, time.Now()); err != nil {
			t.Fatal(err)
		}
		countBlobCrash(dir)
		if failed := failedGPUModes(dir, host); !slices.Equal(failed, []string{gpuModeD3D12, gpuModeZinkBlob}) {
			t.Fatalf("after a crash: %v", failed)
		}
		if _, ok := gpuchoice.LastCrash(dir); ok {
			t.Fatal("the crash was not counted once")
		}
	}
	// A crash before an update says nothing of the new version.
	if err := gpuchoice.RecordCrash(dir, request, 0xc0000409, time.Now()); err != nil {
		t.Fatal(err)
	}
	countBlobCrash(dir)
	if failed := failedGPUModes(dir, "GPU A|windows 1|cage 2"); len(failed) != 0 {
		t.Fatalf("on the next version: %v", failed)
	}
}

// Blob memory needs commit headroom for the guest's memory, the host's
// reserve and the whole window; what cannot be read asks for nothing.
func TestBlobMemoryShortage(t *testing.T) {
	defer func(read func() (uint64, bool)) { host.WindowsCommitAvailable = read }(host.WindowsCommitAvailable)
	const need = 4<<30 + cage.HostMemoryReserveBytes + gpuchoice.BlobHostMemMiB<<20
	for _, c := range []struct {
		headroom uint64
		known    bool
		short    bool
	}{{need, true, false}, {need - 1, true, true}, {0, true, true}, {0, false, false}} {
		host.WindowsCommitAvailable = func() (uint64, bool) { return c.headroom, c.known }
		if got := blobMemoryShortage(4 << 30); (got != "") != c.short {
			t.Errorf("headroom %d (known %v): %q", c.headroom, c.known, got)
		}
	}
}

// A start tries zink with blob memory unless GPUBlobEnv is 0, and after that
// failed, zink without it; D3D12 and the software display never get it.
func TestGPUBlob(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows hosts only")
	}
	if gpu, err := ProbeHostGPU(); err != nil {
		t.Skip("no host GPU: ", err)
	} else if gpu.VendorID == intelVendorID {
		t.Skip("an Intel GPU has no blob display")
	}
	qemu := t.TempDir()
	for _, name := range mesaRuntime {
		if err := os.WriteFile(filepath.Join(qemu, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("AGENT_VM_QEMU_DIR", qemu)
	t.Setenv(GPUDisplayEnv, "1")
	t.Setenv(SoftwareDisplayEnv, "0")
	for _, c := range []struct {
		renderer, blob string
		want           bool
	}{
		{"zink", "", true},
		{"zink", "0", false},
		{"zink", "1", true},
		{"d3d12", "1", false},
	} {
		t.Setenv(GPURendererEnv, c.renderer)
		t.Setenv(GPUBlobEnv, c.blob)
		request, _, reason := gpuDisplayFor(t.TempDir())
		if reason != "" || request.Blob != c.want {
			t.Fatalf("%s with %s=%q: %+v, %q", c.renderer, GPUBlobEnv, c.blob, request, reason)
		}
	}
	t.Setenv(GPURendererEnv, "")
	t.Setenv(GPUBlobEnv, "")
	dir := t.TempDir()
	request, choice, _ := gpuDisplayFor(dir)
	if !request.Blob || choice.mode != gpuModeZinkBlob {
		t.Fatalf("first try: %+v, %+v", request, choice)
	}
	if err := recordGPUFallback(dir, choice); err != nil {
		t.Fatal(err)
	}
	if request, next, reason := gpuDisplayFor(dir); reason != "" || request.Blob || request.Renderer != gpuchoice.RendererZink || next.mode != gpuModeZink {
		t.Fatalf("after blob failed: %+v, %+v, %q", request, next, reason)
	}
	if err := forgetGPUFallback(dir); err != nil {
		t.Fatal(err)
	}
	headroom := uint64(0)
	defer func(read func() (uint64, bool)) { host.WindowsCommitAvailable = read }(host.WindowsCommitAvailable)
	host.WindowsCommitAvailable = func() (uint64, bool) { return headroom, true }
	short, err := prepareGPUDisplay(dir, 4<<30)
	if next, _ := gpuchoice.Get(dir); err != nil || short.mode != gpuModeZink || next.Blob || next.Renderer != gpuchoice.RendererZink {
		t.Fatalf("with little commit headroom: %+v, %+v, %v", short, next, err)
	}
	// The next mode when this start gave up the plain one as well.
	if next, err := prepareGPUDisplay(dir, 4<<30, gpuModeZink); err != nil || next.mode != gpuModeD3D12 {
		t.Fatalf("with little commit headroom and zink given up: %+v, %v", next, err)
	}
	if _, ok := readGPUFallback(dir); ok {
		t.Fatal("little commit headroom was kept as a failure")
	}
	headroom = 64 << 30
	prepared, err := prepareGPUDisplay(dir, 4<<30)
	if err != nil || prepared.mode != gpuModeZinkBlob {
		t.Fatalf("prepared = %+v, %v", prepared, err)
	}
	ran, _ := gpuchoice.Get(dir)
	if err := gpuchoice.RecordCrash(dir, ran, 0xc0000005, time.Now()); err != nil {
		t.Fatal(err)
	}
	prepared, err = prepareGPUDisplay(dir, 4<<30)
	if next, _ := gpuchoice.Get(dir); err != nil || prepared.mode != gpuModeZink || next.Blob {
		t.Fatalf("after a crash: %+v, %+v, %v", prepared, next, err)
	}
	if err := forgetGPUFallback(dir); err != nil {
		t.Fatal(err)
	}
	t.Setenv(GPUBlobEnv, "0")
	if request, next, reason := gpuDisplayFor(dir); reason != "" || request.Blob || next.mode != gpuModeZink {
		t.Fatalf("switched off: %+v, %+v, %q", request, next, reason)
	}
	t.Setenv(GPUBlobEnv, "1")
	t.Setenv(GPUDisplayEnv, "")
	t.Setenv(SoftwareDisplayEnv, "")
	if request, _, reason := gpuDisplayFor(t.TempDir()); reason != "" || !request.Software || request.Blob {
		t.Fatalf("software display with %s=1: %+v, %q", GPUBlobEnv, request, reason)
	}
}

// The order each GPU's displays are tried in, every one failing: selected
// the way a start and its retries do.
func TestDisplayOrderByGPU(t *testing.T) {
	intelIntegrated := HostGPU{Name: "Intel(R) Iris(R) Xe Graphics", VendorID: 0x8086, Integrated: true}
	intelDiscrete := HostGPU{Name: "Intel(R) Arc(TM) A770 Graphics", VendorID: 0x8086}
	nvidia := HostGPU{Name: "NVIDIA GeForce RTX 4070 Laptop GPU", VendorID: 0x10de}
	amd := HostGPU{Name: "AMD Radeon RX 7800 XT", VendorID: 0x1002}
	amdIntegrated := HostGPU{Name: "AMD Radeon(TM) 780M", VendorID: 0x1002, Integrated: true}
	for _, c := range []struct {
		name     string
		gpu      HostGPU
		override string
		blob     string
		failed   []string
		want     string
	}{
		{"Intel integrated", intelIntegrated, "", "", nil, "d3d12 2d"},
		{"AMD integrated", amdIntegrated, "", "1", nil, "d3d12 2d"},
		{"Intel discrete", intelDiscrete, "", "", nil, "zink d3d12 2d"},
		{"NVIDIA", nvidia, "", "", nil, "zink-blob zink d3d12 2d"},
		{"AMD", amd, "", "", nil, "zink-blob zink d3d12 2d"},
		{"NVIDIA kept to zink", nvidia, "zink", "1", nil, "zink-blob zink 2d"},
		{"NVIDIA kept to D3D12", nvidia, "d3d12", "1", nil, "d3d12 2d"},
		{"Intel integrated kept to zink", intelIntegrated, "zink", "1", nil, "zink 2d"},
		{"Intel discrete kept to zink", intelDiscrete, "zink", "1", nil, "zink 2d"},
		{"NVIDIA after blob memory failed", nvidia, "", "1", []string{gpuModeZinkBlob}, "zink d3d12 2d"},
		{"NVIDIA with blob memory off", nvidia, "", "0", nil, "zink d3d12 2d"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv(GPUDisplayEnv, "1")
			t.Setenv(SoftwareDisplayEnv, "")
			t.Setenv(GPURendererEnv, c.override)
			t.Setenv(GPUBlobEnv, c.blob)
			dir := t.TempDir()
			for _, mode := range c.failed {
				if err := recordGPUFallback(dir, gpuChoice{fingerprint: "host", mode: mode}); err != nil {
					t.Fatal(err)
				}
			}
			var got []string
			for range gpuModes {
				request, choice, reason := selectGPUDisplay(dir, c.gpu, "", "host")
				if reason != "" {
					break
				}
				if request.Blob != (choice.mode == gpuModeZinkBlob) {
					t.Fatalf("%s: %+v", choice.mode, request)
				}
				got = append(got, choice.mode)
				if err := recordGPUFallback(dir, choice); err != nil {
					t.Fatal(err)
				}
			}
			if strings.Join(got, " ") != c.want {
				t.Fatalf("order %v, want %s", got, c.want)
			}
		})
	}
}

func TestIntegratedFallback(t *testing.T) {
	t.Setenv(GPUDisplayEnv, "1")
	t.Setenv(SoftwareDisplayEnv, "")
	t.Setenv(GPURendererEnv, "")
	dir := t.TempDir()
	gpu := HostGPU{Name: "Intel(R) Iris(R) Xe Graphics", VendorID: 0x8086, Integrated: true}
	for _, want := range []string{gpuModeD3D12, gpuModeSoftware} {
		request, choice, reason := selectGPUDisplay(dir, gpu, "", "intel")
		if reason != "" || choice.mode != want || request.Software != (want == gpuModeSoftware) ||
			(request.Renderer == gpuchoice.RendererZink) != (want == gpuModeZink) ||
			(!request.Software && request.Adapter != gpu.Name) {
			t.Fatalf("want %s, got %+v, %+v, %q", want, request, choice, reason)
		}
		if err := recordGPUFallback(dir, choice); err != nil {
			t.Fatal(err)
		}
	}
	if _, choice, reason := selectGPUDisplay(dir, gpu, "", "intel"); reason == "" || choice != (gpuChoice{}) {
		t.Fatalf("expected no direct display, got %+v, %q", choice, reason)
	}
	if _, choice, _ := selectGPUDisplay(dir, gpu, "", "new version"); choice.mode != gpuModeD3D12 {
		t.Fatalf("new version did not retry D3D12: %+v", choice)
	}
}
