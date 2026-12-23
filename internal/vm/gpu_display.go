package vm

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/lima-vm/lima/v2/pkg/driver/qemu/gpuchoice"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

// GPU display: on a Windows host with a Direct3D 12 GPU, a start gives the
// guest a virtio-gpu-gl device whose outputs the desktop window shows
// directly (gpuchoice), rendered through Vulkan or Direct3D 12 in the
// order chosen by gpuRenderers. The software display gives the same outputs on the
// 2D device instead, to every start on Windows without the GPU display: the
// guest draws in software and the window shows its pictures without the VNC
// path. A guest without the display stack keeps its VNC displays.
// gpuRetry decides which startup failures have the start try the next mode,
// displayTries which modes later starts skip on this host.
const (
	// GPUDisplayEnv set to 1 turns the GPU display on (the workbench sets
	// it for a start when the setting is on).
	GPUDisplayEnv = "CAGE_GPU_DISPLAY"
	// SoftwareDisplayEnv set to 0 turns the software display off: starts
	// without the GPU display then keep the VNC displays only.
	SoftwareDisplayEnv = "CAGE_SOFTWARE_DISPLAY"
	gpuHeads           = 8
	gpuOutputWidth     = 1280
	gpuOutputHeight    = 800
	gpuFallbackFile    = "cage-gpu-fallback.json"
)

const intelVendorID = 0x8086

// HostGPU describes the first eligible DXGI adapter. Integrated: DXCore
// reads it as the processor's own graphics, of any vendor (gpuRenderers).
type HostGPU struct {
	Name         string
	VendorID     uint32
	DedicatedMiB uint64
	Integrated   bool
}

// GPURendererEnv set to zink or d3d12 keeps the GPU display to that
// renderer.
const GPURendererEnv = "CAGE_GPU_RENDERER"

// GPUBlobEnv set to 0 turns blob memory off: starts then go without the zink
// renderer with it (gpuchoice.Request.Blob: OpenGL 4.6 in the guest), which is
// tried before the zink renderer otherwise, except on Intel GPUs
// (withZinkBlob).
const GPUBlobEnv = "CAGE_GPU_BLOB"

// mesaRuntime: the Mesa files QEMU loads from its own directory for OpenGL
// on Vulkan and Direct3D 12 (dxil.dll is Direct3D 12's). Without libEGL.dll
// and libGLESv2.dll QEMU's GL display ends at its start (0xc0000005).
var mesaRuntime = []string{"opengl32.dll", "libgallium_wgl.dll", "libEGL.dll", "libGLESv2.dll", "dxil.dll"}

// The displays a start can be given, each a device and how QEMU shows it.
const (
	// gpuModeZink: virtio-gpu-gl, rendered by Mesa's zink driver on the
	// first Vulkan device.
	gpuModeZink = "zink"
	// gpuModeZinkBlob: gpuModeZink with blob memory, tried before it
	// (withZinkBlob). A mode of its own, so that a failure of it leaves the
	// zink display as it was.
	gpuModeZinkBlob = "zink-blob"
	// gpuModeD3D12: virtio-gpu-gl, rendered by Mesa's D3D12 driver.
	gpuModeD3D12 = "d3d12"
	// gpuModeSoftware: the 2D device, the software display.
	gpuModeSoftware = "2d"
)

// gpuModes lists every mode; a start tries at most this many.
var gpuModes = []string{gpuModeZinkBlob, gpuModeZink, gpuModeD3D12, gpuModeSoftware}

// gpuFallback names the modes that failed on the host of Fingerprint.
type gpuFallback struct {
	Fingerprint string   `json:"fingerprint"`
	Failed      []string `json:"failed,omitempty"`
}

// gpuChoice is the display a start was given: its mode and the host it is
// kept off after a failure. Zero without a display.
type gpuChoice struct {
	fingerprint string
	mode        string
}

func (c gpuChoice) name() string {
	switch c.mode {
	case "":
		return "no direct display"
	case gpuModeSoftware:
		return "the software display"
	}
	return "the GPU display (" + c.mode + ")"
}

// prepareGPUDisplay sets or clears the display request of the next start of
// the instance in dir, whose guest has guestMemory bytes, and returns what it
// chose. Modes in skip, those this start already gave up, are left out.
func prepareGPUDisplay(dir string, guestMemory int64, skip ...string) (gpuChoice, error) {
	countBlobCrash(dir)
	request, choice, reason := gpuDisplayFor(dir, skip...)
	if choice.mode == gpuModeZinkBlob {
		if shortage := blobMemoryShortage(guestMemory); shortage != "" {
			diagnostics.Log("info", "vm/gpu", "start without "+choice.name()+": "+shortage)
			request, choice, reason = gpuDisplayFor(dir, append(slices.Clone(skip), gpuModeZinkBlob)...)
		}
	}
	if reason != "" {
		if reason != "off" {
			diagnostics.Log("info", "vm/gpu", "start without a direct display: "+reason)
		}
		return gpuChoice{}, gpuchoice.Clear(dir)
	}
	request.Host = choice.fingerprint
	return choice, gpuchoice.Set(dir, request)
}

// blobMemoryShortage: why Windows has too little commit headroom for a start
// with blob memory, "" when it has enough or cannot tell. QEMU takes the
// guest's memory at once and a start leaves HostMemoryReserveBytes to the
// host; with blob memory guest programs can have QEMU take as much more as
// their window is large. A shortage passes: it is no failure of the display
// and the next start looks again.
func blobMemoryShortage(guestMemory int64) string {
	headroom, known := host.WindowsCommitAvailable()
	need := uint64(max(guestMemory, 0)) + cage.HostMemoryReserveBytes + gpuchoice.BlobHostMemMiB<<20
	if !known || headroom >= need {
		return ""
	}
	return fmt.Sprintf("Windows can commit %d MiB more, the guest with blob memory needs %d MiB", headroom>>20, need>>20)
}

// countBlobCrash keeps gpuModeZinkBlob off the host where QEMU crashed in a
// run with it (gpuchoice.RecordCrash), as after a start that failed with it:
// such a crash can come hours after the start, which went well.
func countBlobCrash(dir string) {
	crash, ok := gpuchoice.LastCrash(dir)
	if !ok {
		return
	}
	choice := gpuChoice{fingerprint: crash.Request.Host, mode: gpuModeZinkBlob}
	diagnostics.Log("warn", "vm/gpu", fmt.Sprintf("QEMU crashed with code 0x%08x at %s in a run with %s; not used again on this host (%s)",
		crash.Code, crash.Time.UTC().Format(time.RFC3339), choice.name(), choice.fingerprint))
	err := recordGPUFallback(dir, choice)
	if err == nil {
		err = gpuchoice.ForgetCrash(dir)
	}
	if err != nil {
		diagnostics.Log("warn", "vm/gpu", "the crash could not be kept: "+err.Error())
	}
}

// takeBlobCrash takes the crash of a failed start off the record: whether it
// keeps gpuModeZinkBlob off this host is judged with the rest of that start
// (displayTries), not by the next one (countBlobCrash).
func takeBlobCrash(dir string) {
	crash, ok := gpuchoice.LastCrash(dir)
	if !ok {
		return
	}
	diagnostics.Log("warn", "vm/gpu", fmt.Sprintf("QEMU crashed with code 0x%08x in a start with %s", crash.Code, gpuChoice{mode: gpuModeZinkBlob}.name()))
	if err := gpuchoice.ForgetCrash(dir); err != nil {
		diagnostics.Log("warn", "vm/gpu", "the crash stays on record: "+diagnostics.Redact(err.Error()))
	}
}

// GPUDisplayUse is the GPU display a start was given: the host GPU's name
// and Mesa's driver, gpuModeZink or gpuModeD3D12.
type GPUDisplayUse struct {
	Adapter  string
	Renderer string
}

// GPUDisplayInUse reports the GPU display the instance in dir started with,
// false when it has none. A start that fell back to the software display or
// to none rewrote its request (prepareGPUDisplay), so this is what the last
// start runs, not what the setting asked for.
func GPUDisplayInUse(dir string) (GPUDisplayUse, bool) {
	request, ok := gpuchoice.Get(dir)
	if !ok || request.Software {
		return GPUDisplayUse{}, false
	}
	renderer := gpuModeD3D12
	if request.Renderer == gpuchoice.RendererZink {
		renderer = gpuModeZink
	}
	return GPUDisplayUse{Adapter: request.Adapter, Renderer: renderer}, true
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

// gpuDisplayFor: the first mode that has not failed on this host among
// those that are on: the GPU display's when it is on and this host can give
// it (in gpuRenderers order, withZinkBlob), then the software display's
// unless it is turned off. Modes in skip are left out. Else the reason for
// none ("off" when none is on).
func gpuDisplayFor(dir string, skip ...string) (gpuchoice.Request, gpuChoice, string) {
	if runtime.GOOS != "windows" {
		return gpuchoice.Request{}, gpuChoice{}, "off"
	}
	gpu, unavailable := gpuDisplayHost()
	if unavailable != "" && os.Getenv(SoftwareDisplayEnv) != "0" {
		gpu, _ = ProbeHostGPU()
	}
	return selectGPUDisplay(dir, gpu, unavailable, gpuFingerprint(gpu), skip...)
}

func selectGPUDisplay(dir string, gpu HostGPU, unavailable, fingerprint string, skip ...string) (gpuchoice.Request, gpuChoice, string) {
	var candidates []string
	reason := "off"
	if os.Getenv(GPUDisplayEnv) == "1" {
		if unavailable != "" {
			reason = unavailable
		} else {
			candidates = append(candidates, withZinkBlob(gpuRenderers(gpu), gpu)...)
		}
	}
	if os.Getenv(SoftwareDisplayEnv) != "0" {
		candidates = append(candidates, gpuModeSoftware)
	}
	if len(candidates) == 0 {
		return gpuchoice.Request{}, gpuChoice{}, reason
	}
	failed := failedGPUModes(dir, fingerprint)
	for _, mode := range candidates {
		if slices.Contains(failed, mode) || slices.Contains(skip, mode) {
			continue
		}
		request := gpuchoice.Request{Heads: gpuHeads, Width: gpuOutputWidth, Height: gpuOutputHeight}
		switch mode {
		case gpuModeSoftware:
			request.Software = true
		case gpuModeZink, gpuModeZinkBlob:
			request.Adapter, request.Renderer = gpu.Name, gpuchoice.RendererZink
			request.Blob = mode == gpuModeZinkBlob
		default:
			request.Adapter = gpu.Name
		}
		return request, gpuChoice{fingerprint: fingerprint, mode: mode}, ""
	}
	var reasons []string
	if reason != "off" {
		reasons = append(reasons, reason)
	}
	if len(failed) > 0 {
		reasons = append(reasons, "failed on this host ("+fingerprint+"): "+strings.Join(failed, ", "))
	}
	if len(skip) > 0 {
		reasons = append(reasons, "left out of this start: "+strings.Join(skip, ", "))
	}
	return gpuchoice.Request{}, gpuChoice{}, strings.Join(reasons, "; ")
}

// gpuRenderers: the renderers an automatic start tries, in order. An
// integrated GPU, Intel's or AMD's, has Direct3D 12 only: their Vulkan
// drivers can hold QEMU in zink's set-up for good, before the guest runs,
// where their Direct3D 12 drivers start. An explicit override
// (GPURendererEnv) pins the renderer on any GPU.
func gpuRenderers(gpu HostGPU) []string {
	switch os.Getenv(GPURendererEnv) {
	case gpuModeZink:
		return []string{gpuModeZink}
	case gpuModeD3D12:
		return []string{gpuModeD3D12}
	default:
		if gpu.Integrated {
			return []string{gpuModeD3D12}
		}
		return []string{gpuModeZink, gpuModeD3D12}
	}
}

// withZinkBlob puts gpuModeZinkBlob before gpuModeZink unless it is turned
// off (GPUBlobEnv) or gpu may not have it. Intel GPUs never do, wherever zink stands in their order
// and also with GPURendererEnv=zink: they keep OpenGL 4.3.
func withZinkBlob(renderers []string, gpu HostGPU) []string {
	at := slices.Index(renderers, gpuModeZink)
	if at < 0 || os.Getenv(GPUBlobEnv) == "0" || gpu.VendorID == intelVendorID {
		return renderers
	}
	return slices.Insert(slices.Clone(renderers), at, gpuModeZinkBlob)
}

// failedGPUModes: the modes that failed on the host of fingerprint. A
// record of another host goes. One written before records named modes
// stands for the GPU display's only mode then.
func failedGPUModes(dir, fingerprint string) []string {
	fallback, ok := readGPUFallback(dir)
	if !ok {
		return nil
	}
	if fallback.Fingerprint != fingerprint {
		_ = forgetGPUFallback(dir)
		return nil
	}
	if len(fallback.Failed) == 0 {
		return []string{gpuModeD3D12}
	}
	return fallback.Failed
}

func readGPUFallback(dir string) (gpuFallback, bool) {
	var fallback gpuFallback
	data, err := os.ReadFile(filepath.Join(dir, gpuFallbackFile))
	if err != nil || json.Unmarshal(data, &fallback) != nil || fallback.Fingerprint == "" {
		return gpuFallback{}, false
	}
	return fallback, true
}

// recordGPUFallback keeps the mode of choice off its host; the other modes
// that failed there stay recorded.
func recordGPUFallback(dir string, choice gpuChoice) error {
	failed := failedGPUModes(dir, choice.fingerprint)
	if !slices.Contains(failed, choice.mode) {
		failed = append(slices.Clip(failed), choice.mode)
	}
	data, err := json.Marshal(gpuFallback{Fingerprint: choice.fingerprint, Failed: failed})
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

// gpuRetry: whether a failed start that had a direct display is made again
// without it; whether the mode is kept off this host is known later
// (displayTries). A start whose firmware never ran (watchFirmware) is: a
// display whose driver holds QEMU in its set-up stops it before the guest
// runs. The processor watch's verdict, given once the firmware ran, never
// counts against the display, nor does a boot that the guest's console says is
// over (errBootEnded). Nor does a cause that the start names itself
// (startCause: WHPX, guest memory), before its kernel or after it: no other
// display changes that. A QEMU that crashed with blob memory is the exception,
// whatever it named: WHPX ends it so when it cannot map the window of that
// memory, which no other display has. Otherwise a start that ended before its
// kernel is made again: QEMU that cannot set up OpenGL or SDL exits at once.
// After the kernel, only one whose QEMU ended by itself is: a renderer that
// fails at the guest's first drawing, or a GPU that resets, ends QEMU then. A
// start that failed otherwise after its kernel (SSH, provisioning, a wait that
// ran out) was not the display's.
func gpuRetry(err error, used bool, end startEnd) bool {
	if err == nil || !used {
		return false
	}
	if errors.Is(err, errNoFirmware) {
		return true
	}
	if errors.Is(err, errHostCPUBoot) || errors.Is(err, errBootEnded) {
		return false
	}
	if end.named {
		return end.blobCrash
	}
	return !end.kernel || end.qemuEnded
}
