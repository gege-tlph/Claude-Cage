package workbench

import (
	"net/http"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/Lee-xeo/Claude-Cage/internal/vm"
)

// gpuDisplayHost is vm.GPUDisplayHost, probed once: the adapter and the
// files beside QEMU stay as they are while this workbench runs.
var gpuDisplayHost = sync.OnceValue(vm.GPUDisplayHost)

// gpuDisplayInUse is vm.GPUDisplayInUse. Tests replace it.
var gpuDisplayInUse = vm.GPUDisplayInUse

// defaultDisplayRate is the full rate of the guest's GPU outputs until it is
// given the screen's (display-governor.py ACTIVE_RATE). Server.displayRate
// holds the rate last given (displayRefresh), 0 from each start: the guest
// forgets it.
const defaultDisplayRate = 60

// runningGPUDisplay reads the GPU display the running environment started
// with.
func (s *Server) runningGPUDisplay(running bool) (vm.GPUDisplayUse, bool) {
	if !running {
		return vm.GPUDisplayUse{}, false
	}
	return gpuDisplayInUse(s.instanceDir())
}

// gpuAccelerationLocked is what the status bar's GPU 加速 shows: nil unless
// GPU 加速 is on and the running, ready environment started with it, not
// with the display it falls back to, and the guest's outputs' service runs
// (gpuDisplayOff). Else the GPU, Mesa's driver and the outputs' full rate.
func (s *Server) gpuAccelerationLocked(use vm.GPUDisplayUse, inUse bool) map[string]any {
	if !inUse || !s.ready || !s.preferences.GPUDisplay || s.gpuDisplayOff.Load() {
		return nil
	}
	rate := s.displayRate.Load()
	if rate == 0 {
		rate = defaultDisplayRate
	}
	return map[string]any{"adapter": use.Adapter, "renderer": use.Renderer, "refresh": rate}
}

// gpuDisplayReady reports whether this host can give GPU 加速.
func gpuDisplayReady() bool { return gpuDisplayHost() == "ready" }

// defaultGPUDisplay: GPU 加速 is on unless turned off where it exists
// (Windows, vm.GPUDisplayHost). A host without a usable GPU starts with the
// software display all the same.
func defaultGPUDisplay() bool { return runtime.GOOS == "windows" }

// gpuDisplaySwitch turns GPU 加速 on or off, {"on": bool}, as its switch in
// 设置 does: saved for the next start, with 优先流畅 settled
// (settleDisplay). Nothing restarts; the reply names what waits for one.
func (s *Server) gpuDisplaySwitch(w http.ResponseWriter, r *http.Request) {
	var input struct {
		On bool `json:"on"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	s.mu.Lock()
	next := s.preferences
	s.mu.Unlock()
	next.GPUDisplay = input.On
	next.settleDisplay()
	if err := writePrivate(filepath.Join(s.profile, "workbench.json"), next); err != nil {
		requestError(w, err)
		return
	}
	s.mu.Lock()
	s.preferences.GPUDisplay = next.GPUDisplay
	s.preferences.BalancedDisplay = next.BalancedDisplay
	s.mu.Unlock()
	running := s.vmRunning()
	saved := s.savedRestartSettings()
	s.mu.Lock()
	pending := s.restartPendingLocked(running, saved)
	s.mu.Unlock()
	jsonReply(w, map[string]any{"gpu_display": next.GPUDisplay, "balanced_display": next.BalancedDisplay, "restart_pending": pending})
}
