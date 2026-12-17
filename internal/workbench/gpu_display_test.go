package workbench

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/vm"
)

// The child the workbench starts: prints whether it got the GPU display.
func TestRunCageGivesTheGPUDisplaySettingAlone(t *testing.T) {
	if os.Getenv("CAGE_TEST_GPU_ENV_HELPER") == "1" {
		fmt.Printf("GPU=%q\n", os.Getenv(vm.GPUDisplayEnv))
		os.Exit(7)
	}
	t.Setenv("CAGE_TEST_GPU_ENV_HELPER", "1")
	// Inherited by the workbench: the setting decides, not this.
	t.Setenv(vm.GPUDisplayEnv, "1")
	s := testServer(t)
	if err := writePrivate(filepath.Join(s.profile, "environment.json"), map[string]string{"directory": t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s.exe = exe
	for _, on := range []bool{false, true} {
		s.mu.Lock()
		s.preferences.GPUDisplay = on
		s.mu.Unlock()
		if _, err := s.submitJob("setup", func() error { return s.runCage("-test.run=^TestRunCageGivesTheGPUDisplaySettingAlone$") }); err != nil {
			t.Fatal(err)
		}
		job := awaitJobIdle(t, &s.jobs)
		want := `GPU=""`
		if on {
			want = `GPU="1"`
		}
		if !strings.Contains(job.Log, want) {
			t.Fatalf("setting %v: child got %q", on, job.Log)
		}
	}
}

func TestGPUDisplayWaitsForARestart(t *testing.T) {
	s := testServer(t)
	pending := func() []string {
		saved := s.savedRestartSettings()
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.restartPendingLocked(true, saved)
	}
	if got := pending(); len(got) != 0 {
		t.Fatalf("nothing changed yet: %v", got)
	}
	s.preferences.GPUDisplay = true
	if got := pending(); !slices.Equal(got, []string{"gpu_display"}) {
		t.Fatalf("turned on while running: %v", got)
	}
	if left, err := s.restoreAppliedSettings(true); err != nil || len(left) != 0 {
		t.Fatalf("discard: %v %v", left, err)
	}
	if s.preferences.GPUDisplay {
		t.Fatal("discard kept the setting on")
	}
	var stored Preferences
	if b, err := os.ReadFile(filepath.Join(s.profile, "workbench.json")); err != nil || json.Unmarshal(b, &stored) != nil || stored.GPUDisplay {
		t.Fatalf("discard did not save the setting off: %s %v", b, err)
	}
	if got := pending(); len(got) != 0 {
		t.Fatalf("still pending after discard: %v", got)
	}
}

func TestGPUDisplaySettingRoundTrips(t *testing.T) {
	// Off is saved: a profile without the key takes the default.
	b, err := json.Marshal(Preferences{})
	if err != nil || !strings.Contains(string(b), `"gpu_display":false`) {
		t.Fatalf("off is not saved: %s", b)
	}
	var p Preferences
	if err := json.Unmarshal([]byte(`{"gpu_display":true}`), &p); err != nil || !p.GPUDisplay {
		t.Fatalf("on not read: %+v %v", p, err)
	}
}

// A boot whose guest installed the display's parts under the cloud kernel
// asks for one more (gpuRestartMarker): the line reaches the job's own code
// once, and not its log; another job does not hear it.
func TestGPURestartMarkerReachesTheJobOnce(t *testing.T) {
	if os.Getenv("CAGE_TEST_GPU_RESTART_HELPER") == "1" {
		fmt.Println("CAGE_STEP gpu-done")
		fmt.Println("CAGE_GPU_DISPLAY restart")
		fmt.Println("CAGE_GPU_DISPLAY on")
		fmt.Println("CAGE_GPU_DISPLAY off")
		os.Exit(0)
	}
	t.Setenv("CAGE_TEST_GPU_RESTART_HELPER", "1")
	s := testServer(t)
	if err := writePrivate(filepath.Join(s.profile, "environment.json"), map[string]string{"directory": t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s.exe = exe
	asked := make(chan []bool, 1)
	state := make(chan string, 1)
	if _, err := s.submitJob("setup", func() error {
		err := s.runCage("-test.run=^TestGPURestartMarkerReachesTheJobOnce$")
		asked <- []bool{s.jobs.execution().takeGPURestart(), s.jobs.execution().takeGPURestart()}
		state <- s.jobs.execution().gpuDisplayState()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	job := awaitJobIdle(t, &s.jobs)
	if got := <-asked; !slices.Equal(got, []bool{true, false}) || job.Error != "" || strings.Contains(job.Log, "CAGE_GPU_DISPLAY") {
		t.Fatalf("restart asked %v, job %+v", got, job)
	}
	// The outputs' service: the last state told counts.
	if got := <-state; got != "off" {
		t.Fatalf("outputs' service state %q", got)
	}
	if _, err := s.submitJob("setup", func() error {
		asked <- []bool{s.jobs.execution().takeGPURestart()}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	awaitJobIdle(t, &s.jobs)
	if got := <-asked; got[0] {
		t.Fatal("the next job heard the restart")
	}
}

// The status bar's GPU 加速 turns the setting off as 设置 does: saved, and
// 优先流畅 settled when it is turned on again.
func TestGPUDisplaySwitch(t *testing.T) {
	setGPUDisplayHost(t, "ready")
	s := testServer(t)
	s.preferences.BalancedDisplay, s.preferences.GPUDisplay = true, false
	post := func(body string) map[string]any {
		t.Helper()
		response := httptest.NewRecorder()
		request := httptest.NewRequest("POST", "/api/display/gpu", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		s.gpuDisplaySwitch(response, request)
		var reply map[string]any
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &reply) != nil {
			t.Fatalf("%s: %d %s", body, response.Code, response.Body.String())
		}
		var stored Preferences
		if b, err := os.ReadFile(filepath.Join(s.profile, "workbench.json")); err != nil || json.Unmarshal(b, &stored) != nil {
			t.Fatalf("not saved: %s %v", b, err)
		} else if stored.GPUDisplay != s.preferences.GPUDisplay || stored.BalancedDisplay != s.preferences.BalancedDisplay {
			t.Fatalf("saved %+v, kept %+v", stored, s.preferences)
		}
		return reply
	}
	if reply := post(`{"on":true}`); reply["gpu_display"] != true || reply["balanced_display"] != false || !s.preferences.GPUDisplay || s.preferences.BalancedDisplay {
		t.Fatalf("on: %v %+v", reply, s.preferences)
	}
	if reply := post(`{"on":false}`); reply["gpu_display"] != false || s.preferences.GPUDisplay {
		t.Fatalf("off: %v %+v", reply, s.preferences)
	}
}

// The status names GPU 加速 only while the running environment uses it.
func TestStatusGPUAccelerationNeedsARunningEnvironment(t *testing.T) {
	previous := gpuDisplayInUse
	gpuDisplayInUse = func(string) (vm.GPUDisplayUse, bool) {
		return vm.GPUDisplayUse{Adapter: "GPU A", Renderer: "zink"}, true
	}
	t.Cleanup(func() { gpuDisplayInUse = previous })
	s := testServer(t)
	s.preferences.GPUDisplay, s.ready = true, true
	response := httptest.NewRecorder()
	s.status(response, httptest.NewRequest("GET", "/api/status", nil))
	var status map[string]json.RawMessage
	if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil || string(status["gpu_acceleration"]) != "null" {
		t.Fatalf("stopped environment: %s", status["gpu_acceleration"])
	}
}

// What the status bar's GPU 加速 shows: the GPU, the driver and the rate the
// outputs run at, 60 until the screen's was given.
func TestGPUAccelerationFacts(t *testing.T) {
	s := testServer(t)
	use := vm.GPUDisplayUse{Adapter: "GPU A", Renderer: "zink"}
	s.preferences.GPUDisplay, s.ready = true, true
	if got := s.gpuAccelerationLocked(use, false); got != nil {
		t.Fatalf("not in use: %v", got)
	}
	if got := s.gpuAccelerationLocked(use, true); got["adapter"] != "GPU A" || got["renderer"] != "zink" || got["refresh"] != int64(defaultDisplayRate) {
		t.Fatalf("in use: %v", got)
	}
	s.displayRate.Store(120)
	if got := s.gpuAccelerationLocked(use, true); got["refresh"] != int64(120) {
		t.Fatalf("rate given: %v", got)
	}
	s.preferences.GPUDisplay = false
	if got := s.gpuAccelerationLocked(use, true); got != nil {
		t.Fatalf("turned off: %v", got)
	}
	s.preferences.GPUDisplay, s.ready = true, false
	if got := s.gpuAccelerationLocked(use, true); got != nil {
		t.Fatalf("not ready: %v", got)
	}
	// The guest's outputs' service did not start: the displays are VNC's.
	s.ready = true
	s.gpuDisplayOff.Store(true)
	if got := s.gpuAccelerationLocked(use, true); got != nil {
		t.Fatalf("outputs' service off: %v", got)
	}
}
