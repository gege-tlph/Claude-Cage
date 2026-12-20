package vm

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/lima-vm/lima/v2/pkg/driver/qemu/gpuchoice"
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
		{"the processor watch's verdict", errors.Join(errHostCPUBoot, failed), true, startEnd{qemuEnded: true}, false},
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
	choice, err := prepareGPUDisplay(dir)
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
	choice, err := prepareGPUDisplay(dir)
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
		{"Intel integrated", HostGPU{VendorID: 0x8086, Integrated: true}, "", []string{"d3d12", "zink"}},
		{"Intel discrete or unknown", HostGPU{VendorID: 0x8086}, "", []string{"zink", "d3d12"}},
		{"AMD integrated", HostGPU{VendorID: 0x1002, Integrated: true}, "", []string{"zink", "d3d12"}},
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
	if len(gpuModes) != 3 || !slices.Contains(gpuModes, gpuModeZink) {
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

func TestIntelIntegratedFallback(t *testing.T) {
	t.Setenv(GPUDisplayEnv, "1")
	t.Setenv(SoftwareDisplayEnv, "")
	t.Setenv(GPURendererEnv, "")
	dir := t.TempDir()
	gpu := HostGPU{Name: "Intel(R) Iris(R) Xe Graphics", VendorID: 0x8086, Integrated: true}
	for _, want := range []string{gpuModeD3D12, gpuModeZink, gpuModeSoftware} {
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
