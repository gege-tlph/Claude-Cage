package workbench

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// "Balanced display" (优先流畅) renders the guest at most at 1.25x, so on a
// screen at 150% or above the remote display is upscaled and softer. The first
// time the window reports such a screen it is turned off once; a later choice
// to turn it back on is kept. 125% and below keep it.
func TestBalancedDisplayOffOnceOnHighDensityScreens(t *testing.T) {
	s := testServer(t)
	s.preferences.BalancedDisplay = true
	report := func(ratio string) map[string]any {
		t.Helper()
		w := desktopRequestForTest(s, http.MethodPost, "/api/display-density", []byte(`{"device_pixel_ratio":`+ratio+`}`))
		var reply map[string]any
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil {
			t.Fatalf("display density %s: HTTP %d %s", ratio, w.Code, w.Body.String())
		}
		return reply
	}
	saved := func() Preferences {
		t.Helper()
		var p Preferences
		b, err := os.ReadFile(filepath.Join(s.profile, "workbench.json"))
		if err != nil || json.Unmarshal(b, &p) != nil {
			t.Fatal("workbench.json", err)
		}
		return p
	}

	for _, ratio := range []string{"1", "1.25", "1.4999"} {
		if reply := report(ratio); reply["changed"] != false || reply["balanced_display"] != true || s.preferences.DisplayDensityChecked {
			t.Fatalf("a screen at %s changed the preference: %v", ratio, reply)
		}
	}
	if reply := report("1.5"); reply["changed"] != true || reply["balanced_display"] != false {
		t.Fatalf("high-density screen kept balanced display: %v", reply)
	}
	if p := saved(); p.BalancedDisplay || !p.DisplayDensityChecked {
		t.Fatalf("change not saved: %+v", p)
	}

	// Saving settings keeps the server's record, whatever the client sends.
	w := desktopRequestForTest(s, http.MethodGet, "/api/settings", nil)
	var settings map[string]any
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &settings) != nil {
		t.Fatal("settings", w.Code)
	}
	settings["balanced_display"] = true
	settings["display_density_checked"] = false
	body, _ := json.Marshal(settings)
	r := httptest.NewRequest(http.MethodPost, s.origin+"/api/settings", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	p, ok := s.proposed(rec, r)
	if !ok {
		t.Fatal("settings proposal rejected", rec.Code, rec.Body.String())
	}
	if !p.Preferences.BalancedDisplay || !p.Preferences.DisplayDensityChecked {
		t.Fatalf("settings save lost the user's choice or the record: %+v", p.Preferences)
	}
	s.preferences = p.Preferences

	// The user turned it back on: later reports leave it.
	if reply := report("2"); reply["changed"] != false || reply["balanced_display"] != true {
		t.Fatalf("user's choice overridden: %v", reply)
	}
	for _, bad := range []string{`{}`, `{"device_pixel_ratio":-1}`, `{"device_pixel_ratio":"2"}`} {
		if w := desktopRequestForTest(s, http.MethodPost, "/api/display-density", []byte(bad)); w.Code != http.StatusBadRequest {
			t.Fatalf("%s accepted: %d", bad, w.Code)
		}
	}
	if !saved().DisplayDensityChecked {
		t.Fatal("record missing from workbench.json")
	}
}

func TestBalancedDisplayGivesWayToGPUDisplay(t *testing.T) {
	for _, tc := range []struct {
		host                string
		balanced, gpu, want bool
	}{
		{"ready", true, false, true}, {"ready", true, true, false}, {"ready", false, true, false}, {"ready", false, false, false},
		// Without a usable GPU the software display runs: 优先流畅 stays.
		{"unavailable", true, true, true}, {"", true, true, true},
	} {
		setGPUDisplayHost(t, tc.host)
		p := Preferences{BalancedDisplay: tc.balanced, GPUDisplay: tc.gpu}
		p.settleDisplay()
		if p.BalancedDisplay != tc.want || p.GPUDisplay != tc.gpu {
			t.Fatalf("host %q balanced=%t gpu=%t settled to balanced=%t gpu=%t", tc.host, tc.balanced, tc.gpu, p.BalancedDisplay, p.GPUDisplay)
		}
	}
}

// setGPUDisplayHost makes gpuDisplayHost answer host for the test.
func setGPUDisplayHost(t *testing.T, host string) {
	t.Helper()
	previous := gpuDisplayHost
	gpuDisplayHost = func() string { return host }
	t.Cleanup(func() { gpuDisplayHost = previous })
}
