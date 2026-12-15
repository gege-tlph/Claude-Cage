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
		name         string
		err          error
		used, kernel bool
		want         bool
	}{
		{"succeeded", nil, true, false, false},
		{"without the GPU display", failed, false, false, false},
		{"QEMU ended before the kernel", failed, true, false, true},
		{"after the kernel", failed, true, true, false},
		{"the processor watch's verdict", errors.Join(errHostCPUBoot, failed), true, false, false},
	} {
		if got := gpuRetry(c.err, c.used, c.kernel); got != c.want {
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
	t.Setenv(SoftwareDisplayEnv, "")
	choice, err := prepareGPUDisplay(dir)
	if err != nil || choice != (gpuChoice{}) {
		t.Fatalf("prepareGPUDisplay = %+v, %v", choice, err)
	}
	if _, ok := gpuchoice.Get(dir); ok {
		t.Fatal("request kept with the GPU display off")
	}
}

func TestGPUDisplayNeedsMesa(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows hosts only")
	}
	dir := t.TempDir()
	t.Setenv(GPUDisplayEnv, "1")
	t.Setenv(SoftwareDisplayEnv, "")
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
	if _, err := ProbeHostGPU(); err != nil {
		if reason == "" {
			t.Fatal("GPU display chosen without a GPU")
		}
		return
	}
	if reason != "" || request.Heads != gpuHeads || request.Software || choice.fingerprint == "" || choice.mode != gpuModeD3D12 {
		t.Fatalf("gpuDisplayFor = %+v, %+v, %q", request, choice, reason)
	}
	if err := recordGPUFallback(dir, choice); err != nil {
		t.Fatal(err)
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
	// The software display follows a failed GPU display when it is on.
	if err := recordGPUFallback(dir, choice); err != nil {
		t.Fatal(err)
	}
	t.Setenv(SoftwareDisplayEnv, "1")
	if request, next, reason := gpuDisplayFor(dir); reason != "" || !request.Software || next.mode != gpuModeSoftware || next.fingerprint != choice.fingerprint {
		t.Fatalf("after the GPU display failed: %+v, %+v, %q", request, next, reason)
	}
}

func TestSoftwareDisplay(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows hosts only")
	}
	dir := t.TempDir()
	t.Setenv(SoftwareDisplayEnv, "1")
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
	t.Setenv(SoftwareDisplayEnv, "")
	if _, _, reason := gpuDisplayFor(dir); reason != "off" {
		t.Fatalf("software display without the variable: %q", reason)
	}
}
