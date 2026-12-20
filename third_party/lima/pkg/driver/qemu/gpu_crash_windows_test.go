// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"github.com/lima-vm/lima/v2/pkg/driver/qemu/gpuchoice"
)

// The exit code a real process leaves is the one that is judged and kept; a
// process that was killed leaves none.
func TestRecordQEMUCrash(t *testing.T) {
	const variable = "GPU_CRASH_TEST_EXIT"
	if value := os.Getenv(variable); value == "wait" {
		time.Sleep(time.Minute)
	} else if code, err := strconv.ParseUint(value, 0, 32); err == nil {
		os.Exit(int(code))
	}
	display := gpuchoice.Request{Heads: 8, Width: 1280, Height: 800, Renderer: gpuchoice.RendererZink, Blob: true}
	for _, c := range []struct {
		exit string
		want uint32
	}{{"0xc0000409", 0xc0000409}, {"0", 0}, {"1", 0}, {"wait", 0}} {
		dir := t.TempDir()
		cmd := exec.Command(os.Args[0], "-test.run=^TestRecordQEMUCrash$")
		cmd.Env = append(os.Environ(), variable+"="+c.exit)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if c.exit == "wait" {
			if err := cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
		}
		_ = cmd.Wait()
		recordQEMUCrash(dir, display, cmd.ProcessState)
		if crash, ok := gpuchoice.LastCrash(dir); crash.Code != c.want || ok != (c.want != 0) {
			t.Errorf("exit %s: %+v, %v", c.exit, crash, ok)
		}
	}
	recordQEMUCrash(t.TempDir(), display, nil)
}
