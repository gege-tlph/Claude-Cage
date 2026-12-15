package workbench

import (
	"context"
	"encoding/json"
	"fmt"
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

func TestGPUDisplayInstallUsesTheGuestScript(t *testing.T) {
	s := testServer(t)
	var got string
	s.gpuDisplayInstall = func(_ context.Context, script string) error {
		got = script
		return nil
	}
	if err := s.installGPUDisplay(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "GPU_DISPLAY_INSTALL=1") || !strings.Contains(got, "gpu_display_setup") {
		t.Fatalf("not the GPU display install: %.200q", got)
	}
}

func TestGPUDisplaySettingRoundTrips(t *testing.T) {
	b, err := json.Marshal(Preferences{})
	if err != nil || strings.Contains(string(b), "gpu_display") {
		t.Fatalf("off is not omitted: %s", b)
	}
	var p Preferences
	if err := json.Unmarshal([]byte(`{"gpu_display":true}`), &p); err != nil || !p.GPUDisplay {
		t.Fatalf("on not read: %+v %v", p, err)
	}
}
