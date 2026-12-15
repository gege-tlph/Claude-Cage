package workbench

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

// maxGuestRefresh limits the rate a GPU output runs at while attended: each
// frame costs the host CPU, about 1.7 times per second at 120 Hz what it
// costs at 60 Hz for an animated page.
const maxGuestRefresh = 144

// guestRefresh is the rate for a GPU output shown on a screen refreshing hz
// times a second: hz, or past maxGuestRefresh its largest whole fraction
// within it, so that each of the guest's frames stays on the screen for the
// same number of refreshes.
func guestRefresh(hz int) int {
	n := 1
	for hz/n > maxGuestRefresh {
		n++
	}
	return hz / n
}

// displayRefreshScript names the rate to the guest's display governor
// (display-governor.py), which applies it to the GPU outputs the host's GPU
// draws. Fixed commands and a validated number only.
func displayRefreshScript(rate int) string {
	return fmt.Sprintf(`set -e
sudo -n install -d -m 0755 /run/gpu-display
printf '%%d\n' %d | sudo -n tee /run/gpu-display/refresh.new >/dev/null
sudo -n chmod 0644 /run/gpu-display/refresh.new
sudo -n mv -f /run/gpu-display/refresh.new /run/gpu-display/refresh
`, rate)
}

// displayRefresh: the viewer's screen refresh rate, {"hz": n}. The reply
// names the rate the GPU outputs take.
func (s *Server) displayRefresh(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Hz int `json:"hz"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	if input.Hz < 24 || input.Hz > 1000 {
		http.Error(w, "屏幕刷新率无效", 400)
		return
	}
	rate := guestRefresh(input.Hz)
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	if _, err := s.guestQuick(ctx, displayRefreshScript(rate)); err != nil {
		http.Error(w, fmt.Sprintf("未能把屏幕刷新率 %d Hz 告诉环境（GPU 输出应为 %d Hz）：%v", input.Hz, rate, err), 502)
		return
	}
	s.displayRate.Store(int64(rate))
	jsonReply(w, map[string]any{"ok": true, "rate": rate})
}
