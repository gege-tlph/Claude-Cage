package workbench

import (
	"encoding/json"
	"math"
	"net/http"
	"path/filepath"
)

// displayDensity turns "balanced display" (优先流畅) off once for a
// high-density screen. Balanced display renders the guest at most at 1.25x
// (remote-display.mjs FLUENT_DENSITY), so on a screen at 150% or above the
// remote display is upscaled and softer. Screens below 150% keep it on: at
// 125% it costs no sharpness. Turning it back on afterwards is kept. It
// applies from the next environment start, when the guest display is
// configured.
// highDensityRatio is the device pixel ratio from which balanced display is
// turned off once: Windows display scaling 150% and above.
const highDensityRatio = 1.5

func (s *Server) displayDensity(w http.ResponseWriter, r *http.Request) {
	var input struct {
		DevicePixelRatio *float64 `json:"device_pixel_ratio"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	if input.DevicePixelRatio == nil || *input.DevicePixelRatio <= 0 || math.IsInf(*input.DevicePixelRatio, 0) || math.IsNaN(*input.DevicePixelRatio) {
		http.Error(w, "屏幕像素比无效", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	next := s.preferences
	changed := *input.DevicePixelRatio >= highDensityRatio && !next.DisplayDensityChecked
	if changed {
		next.DisplayDensityChecked = true
		next.BalancedDisplay = false
	}
	s.mu.Unlock()
	if changed {
		if err := writePrivate(filepath.Join(s.profile, "workbench.json"), next); err != nil {
			requestError(w, err)
			return
		}
		s.mu.Lock()
		s.preferences.DisplayDensityChecked = true
		s.preferences.BalancedDisplay = false
		s.mu.Unlock()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"changed": changed, "balanced_display": next.BalancedDisplay})
}
