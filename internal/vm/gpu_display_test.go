package vm

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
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
	if _, ok := readGPUFallback(dir); ok {
		t.Fatal("fallback without a record")
	}
	if err := recordGPUFallback(dir, "gpu|10de|windows 26300|cage 1"); err != nil {
		t.Fatal(err)
	}
	if f, ok := readGPUFallback(dir); !ok || f.Fingerprint != "gpu|10de|windows 26300|cage 1" {
		t.Fatalf("readGPUFallback = %+v, %v", f, ok)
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
	fingerprint, err := prepareGPUDisplay(dir)
	if err != nil || fingerprint != "" {
		t.Fatalf("prepareGPUDisplay = %q, %v", fingerprint, err)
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
	request, fingerprint, reason := gpuDisplayFor(dir)
	if _, err := ProbeHostGPU(); err != nil {
		if reason == "" {
			t.Fatal("GPU display chosen without a GPU")
		}
		return
	}
	if reason != "" || request.Heads != gpuHeads || fingerprint == "" {
		t.Fatalf("gpuDisplayFor = %+v, %q, %q", request, fingerprint, reason)
	}
	if err := recordGPUFallback(dir, fingerprint); err != nil {
		t.Fatal(err)
	}
	if _, _, reason := gpuDisplayFor(dir); reason == "" {
		t.Fatal("GPU display chosen despite this host's fallback")
	}
	if err := recordGPUFallback(dir, "another host"); err != nil {
		t.Fatal(err)
	}
	if _, _, reason := gpuDisplayFor(dir); reason != "" {
		t.Fatalf("another host's fallback applied: %s", reason)
	}
	if _, ok := readGPUFallback(dir); ok {
		t.Fatal("another host's fallback was kept")
	}
}
