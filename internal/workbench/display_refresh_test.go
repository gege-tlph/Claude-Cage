package workbench

import (
	"strings"
	"testing"
)

func TestGuestRefresh(t *testing.T) {
	for hz, want := range map[int]int{60: 60, 75: 75, 120: 120, 144: 144, 165: 82, 240: 120, 360: 120, 30: 30, 24: 24} {
		if got := guestRefresh(hz); got != want {
			t.Errorf("guestRefresh(%d) = %d, want %d", hz, got, want)
		}
	}
}

func TestDisplayRefreshScript(t *testing.T) {
	script := displayRefreshScript(120)
	for _, want := range []string{"printf '%d\\n' 120 |", "/run/gpu-display/refresh.new", "mv -f /run/gpu-display/refresh.new /run/gpu-display/refresh"} {
		if !strings.Contains(script, want) {
			t.Fatalf("script lacks %q:\n%s", want, script)
		}
	}
}

func TestDisplayRefreshValidates(t *testing.T) {
	s := testServer(t)
	if w := request(s, "POST", "/api/display/refresh", s.origin, `{"hz":120}`, false); w.Code != 401 {
		t.Fatalf("without session: %d", w.Code)
	}
	if w := request(s, "POST", "/api/display/refresh", "https://example.com", `{"hz":120}`, true); w.Code != 403 {
		t.Fatalf("cross-origin: %d", w.Code)
	}
	for _, body := range []string{`{}`, `{"hz":0}`, `{"hz":23}`, `{"hz":1001}`, `{"hz":"240;reboot"}`, `{"hz":120.5}`} {
		if w := request(s, "POST", "/api/display/refresh", s.origin, body, true); w.Code != 400 {
			t.Fatalf("%s accepted: %d", body, w.Code)
		}
	}
}
