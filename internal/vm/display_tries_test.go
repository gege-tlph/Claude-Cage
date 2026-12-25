package vm

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Which later stage puts which mode on record, whatever the order of the
// tries; earlier records of the host stay.
func TestDisplayTries(t *testing.T) {
	const host = "GPU A|windows 1|cage 1"
	failed := errors.New("qemu exited")
	choice := func(mode string) gpuChoice { return gpuChoice{fingerprint: host, mode: mode} }
	dir := t.TempDir()
	if err := recordGPUFallback(dir, choice(gpuModeSoftware)); err != nil {
		t.Fatal(err)
	}
	tries := &displayTries{dir: dir}
	tries.giveUp(choice(gpuModeZinkBlob), failed, startEnd{kernel: true, qemuEnded: true})
	tries.giveUp(choice(gpuModeZink), errors.Join(errNoFirmware, failed), startEnd{})
	tries.giveUp(choice(gpuModeD3D12), failed, startEnd{qemuEnded: true})
	if want := []string{gpuModeZinkBlob, gpuModeZink, gpuModeD3D12}; !slices.Equal(tries.modes, want) {
		t.Fatalf("modes given up: %v", tries.modes)
	}
	want := []string{gpuModeSoftware}
	for _, c := range []struct {
		stage startStage
		adds  []string
	}{
		{0, nil},
		{stageFirmware, []string{gpuModeZink}},
		{stageFirmware, nil},
		{stageKernel, []string{gpuModeD3D12}},
		{stageStarted, []string{gpuModeZinkBlob}},
	} {
		tries.reached(c.stage, gpuChoice{})
		want = append(want, c.adds...)
		if got := failedGPUModes(dir, host); !slices.Equal(got, want) {
			t.Fatalf("at %v: %v, want %v", c.stage, got, want)
		}
	}
	// Dropped: what comes later says nothing about them.
	tries = &displayTries{dir: t.TempDir()}
	tries.giveUp(choice(gpuModeZink), failed, startEnd{})
	tries.drop()
	tries.reached(stageStarted, gpuChoice{})
	if _, err := os.Stat(filepath.Join(tries.dir, gpuFallbackFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a dropped mode went on record: %v", err)
	}
}

// A record that cannot be written now is written when a later stage is
// reached.
func TestDisplayTriesWriteAgain(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "v")
	tries := &displayTries{dir: dir}
	choice := gpuChoice{fingerprint: "host", mode: gpuModeZink}
	tries.giveUp(choice, errNoFirmware, startEnd{})
	tries.reached(stageFirmware, gpuChoice{}) // no directory yet
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	tries.reached(stageStarted, gpuChoice{})
	if got := failedGPUModes(dir, "host"); !slices.Equal(got, []string{gpuModeZink}) {
		t.Fatalf("on record: %v", got)
	}
}
