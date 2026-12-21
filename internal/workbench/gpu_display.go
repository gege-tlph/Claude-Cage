package workbench

import (
	"net/http"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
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
	next, err := s.updatePreferences(func(p *Preferences) (bool, error) {
		p.GPUDisplay = input.On
		p.settleDisplay()
		return true, nil
	})
	if err != nil {
		requestError(w, err)
		return
	}
	running := s.vmRunning()
	saved := s.savedRestartSettings()
	s.mu.Lock()
	pending := s.restartPendingLocked(running, saved)
	s.mu.Unlock()
	jsonReply(w, map[string]any{"gpu_display": next.GPUDisplay, "balanced_display": next.BalancedDisplay, "restart_pending": pending})
}

// restoreGPUDisplay turns GPU 加速 on once for a profile saved before
// GPUDisplayRestored, where it may have been turned off after a start whose
// display mode could not run: integrated GPUs have Direct3D 12 only since,
// and a mode whose firmware never runs is left out on that computer
// (vm.gpuRetry). Turned off after this, it stays off. Runs as the profile is
// read, before any request.
func (s *Server) restoreGPUDisplay() {
	if s.preferences.GPUDisplayRestored {
		return
	}
	s.preferences.GPUDisplayRestored = true
	if !s.preferences.GPUDisplay && defaultGPUDisplay() {
		s.preferences.GPUDisplay = true
		s.preferences.settleDisplay()
		diagnostics.Log("info", "settings", "GPU 加速 turned on once for a profile saved by an earlier version")
	}
	if err := writePrivate(filepath.Join(s.profile, "workbench.json"), s.preferences); err != nil {
		diagnostics.Log("warn", "settings", "GPU 加速 could not be saved turned on again; the next start of Cage turns it on again: "+err.Error())
		s.preferences.GPUDisplayRestored = false
	}
}
