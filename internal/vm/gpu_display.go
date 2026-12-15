package vm

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/lima-vm/lima/v2/pkg/driver/qemu/gpuchoice"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

// GPU display: on a Windows host with a Direct3D 12 GPU, a start gives the
// guest a virtio-gpu-gl device whose outputs the desktop window shows
// directly (gpuchoice). A guest without the GPU stack ignores the device
// and keeps its VNC displays. A start that fails before the guest's kernel
// with it is made again without it, and that is kept for this host until
// its GPU, its Windows build or Cage changes.
const (
	// GPUDisplayEnv set to 1 turns the GPU display on (the workbench sets
	// it for a start when the setting is on).
	GPUDisplayEnv   = "CAGE_GPU_DISPLAY"
	gpuHeads        = 8
	gpuOutputWidth  = 1280
	gpuOutputHeight = 800
	gpuFallbackFile = "cage-gpu-fallback.json"
)

// mesaRuntime: the Mesa files QEMU loads from its own directory for OpenGL
// on Direct3D 12. Without libEGL.dll and libGLESv2.dll QEMU's GL display
// ends at its start (0xc0000005).
var mesaRuntime = []string{"opengl32.dll", "libgallium_wgl.dll", "libEGL.dll", "libGLESv2.dll", "dxil.dll"}

type gpuFallback struct {
	Fingerprint string `json:"fingerprint"`
}

// prepareGPUDisplay sets or clears the GPU request of the next start of the
// instance in dir, and returns the host fingerprint a fallback is recorded
// under ("" without a request).
func prepareGPUDisplay(dir string) (string, error) {
	request, fingerprint, reason := gpuDisplayFor(dir)
	if reason != "" {
		if os.Getenv(GPUDisplayEnv) == "1" {
			diagnostics.Log("info", "vm/gpu", "start without the GPU display: "+reason)
		}
		return "", gpuchoice.Clear(dir)
	}
	return fingerprint, gpuchoice.Set(dir, request)
}

// GPUDisplayHost says whether this host can give the guest the GPU
// display: "" off Windows, else "ready" or "unavailable" (no Direct3D 12
// GPU, or Mesa's files missing beside QEMU).
func GPUDisplayHost() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	if _, reason := gpuDisplayHost(); reason != "" {
		return "unavailable"
	}
	return "ready"
}

func gpuDisplayHost() (HostGPU, string) {
	qemuDir := os.Getenv("AGENT_VM_QEMU_DIR")
	for _, name := range mesaRuntime {
		if _, err := os.Stat(filepath.Join(qemuDir, name)); err != nil {
			return HostGPU{}, fmt.Sprintf("%s is missing from the QEMU directory %q", name, qemuDir)
		}
	}
	gpu, err := ProbeHostGPU()
	if err != nil {
		return HostGPU{}, "no usable GPU: " + err.Error()
	}
	return gpu, ""
}

func gpuDisplayFor(dir string) (gpuchoice.Request, string, string) {
	if runtime.GOOS != "windows" || os.Getenv(GPUDisplayEnv) != "1" {
		return gpuchoice.Request{}, "", "off"
	}
	gpu, reason := gpuDisplayHost()
	if reason != "" {
		return gpuchoice.Request{}, "", reason
	}
	fingerprint := gpuFingerprint(gpu)
	if fallback, ok := readGPUFallback(dir); ok {
		if fallback.Fingerprint == fingerprint {
			return gpuchoice.Request{}, "", "a start with it failed on this host (" + fingerprint + ")"
		}
		_ = forgetGPUFallback(dir)
	}
	return gpuchoice.Request{Heads: gpuHeads, Width: gpuOutputWidth, Height: gpuOutputHeight, Adapter: gpu.Name}, fingerprint, ""
}

func readGPUFallback(dir string) (gpuFallback, bool) {
	var fallback gpuFallback
	data, err := os.ReadFile(filepath.Join(dir, gpuFallbackFile))
	if err != nil || json.Unmarshal(data, &fallback) != nil || fallback.Fingerprint == "" {
		return gpuFallback{}, false
	}
	return fallback, true
}

func recordGPUFallback(dir, fingerprint string) error {
	data, err := json.Marshal(gpuFallback{Fingerprint: fingerprint})
	if err != nil {
		return err
	}
	path := filepath.Join(dir, gpuFallbackFile)
	if err := os.WriteFile(path+".tmp", data, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func forgetGPUFallback(dir string) error {
	if err := os.Remove(filepath.Join(dir, gpuFallbackFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// gpuRetry: whether a failed start that had the GPU display is made again
// without it. Only a start that ended before its kernel for a reason other
// than the processor watch's verdict counts against the GPU: QEMU that
// cannot set up OpenGL exits at once.
func gpuRetry(err error, used, kernel bool) bool {
	return err != nil && used && !kernel && !errors.Is(err, errHostCPUBoot)
}
