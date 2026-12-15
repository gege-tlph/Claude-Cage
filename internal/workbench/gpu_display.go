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
