package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// simulateBoot stands in for "cage vm-start" (TestMain): it runs until the
// file at gate names how it ends, "ok" or the output of a failure.
func simulateBoot(gate string) int {
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if b, err := os.ReadFile(gate); err == nil && len(b) > 0 {
			if string(b) == "ok" {
				return 0
			}
			fmt.Fprintln(os.Stderr, string(b))
			return 1
		}
	}
	return 2
}

// bootServer is a server whose vm-start is simulateBoot, ended by the
// returned function. Its network is paused, so a start ends once the browser
// answers.
func bootServer(t *testing.T, running bool) (*Server, func(string)) {
	t.Helper()
	healthyHost(t)
	s := transferMountServer(t, running, "current")
	gate := filepath.Join(t.TempDir(), "boot")
	t.Setenv("CAGE_TEST_BOOT_GATE", gate)
	s.exe = os.Args[0]
	s.networkPaused = true
	return s, func(result string) {
		if err := os.WriteFile(gate+".tmp", []byte(result), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(gate+".tmp", gate); err != nil {
			t.Fatal(err)
		}
	}
}

// A start says what it does: the virtual machine while it boots, then the
// browser's connection. One that already runs only gets its browser back.
func TestStartNamesTheMachineThenTheBrowser(t *testing.T) {
	for _, tc := range []struct {
		name          string
		running       bool
		during, stage string
	}{
		{"stopped", false, "正在启动虚拟机…", "启动环境"},
		{"running", true, "正在连接浏览器…", "启动浏览器"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, end := bootServer(t, tc.running)
			attached := make(chan struct{})
			s.attachGuest = func() error { <-attached; return nil }
			if _, err := s.submitJobKeepingPause(jobInitiatorDesktop, "start", func() error { return s.bootEnvironment(false) }); err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool { return s.jobs.snapshot().Message != "正在准备…" })
			time.Sleep(200 * time.Millisecond)
			if job := s.jobs.snapshot(); job.Message != tc.during || job.Stage != tc.stage {
				t.Errorf("while vm-start runs: %q (%q)", job.Message, job.Stage)
			}
			end("ok")
			waitFor(t, func() bool { return s.jobs.snapshot().Message == "正在连接浏览器…" })
			if job := s.jobs.snapshot(); job.Stage != "启动浏览器" {
				t.Errorf("while the browser connects: %q (%q)", job.Message, job.Stage)
			}
			close(attached)
			if job := awaitJobIdle(t, &s.jobs); job.Error != "" {
				t.Fatalf("job: %+v", job)
			}
		})
	}
}

// A boot that fails for a reason Cage does not know says it was the virtual
// machine that did not start, not the browser.
func TestFailedBootIsStuckAtTheMachine(t *testing.T) {
	s, end := bootServer(t, false)
	end("something nobody has seen before")
	if _, err := s.submitJobKeepingPause(jobInitiatorDesktop, "start", func() error { return s.bootEnvironment(false) }); err != nil {
		t.Fatal(err)
	}
	job := awaitJobIdle(t, &s.jobs)
	if job.Failure == nil || !strings.HasPrefix(job.Failure.Reason, "卡在启动虚拟机，") {
		t.Fatalf("failure: %+v (%s)", job.Failure, job.Error)
	}
	if job.Stage != "启动环境失败" {
		t.Fatalf("stage %q", job.Stage)
	}
}

// stage_ms counts the step under way, not the job: it starts again with each
// new message, and goes on through the same one said again.
func TestStageTimeStartsAgainWithEachStep(t *testing.T) {
	var m jobManager
	var operation sync.Mutex
	step, stepped := make(chan func()), make(chan struct{})
	if _, err := m.submit(&operation, "start", 0, nil, nil, func() error {
		for do := range step {
			do()
			stepped <- struct{}{}
		}
		return usererror.Unrecognized("启动环境", "x", "重试启动", nil)
	}); err != nil {
		t.Fatal(err)
	}
	do := func(action func()) Job {
		step <- action
		<-stepped
		return m.snapshot()
	}
	// The job and its step began two minutes ago.
	older := func() {
		m.mu.Lock()
		m.state.started = m.state.started.Add(-2 * time.Minute)
		m.state.stageAt = m.state.stageAt.Add(-2 * time.Minute)
		m.mu.Unlock()
	}
	if job := do(func() { m.execution().message("正在验证代理出口…"); older() }); job.StageMs < 120000 || job.ElapsedMs < 120000 {
		t.Fatalf("a step of two minutes: %d of %d ms", job.StageMs, job.ElapsedMs)
	}
	if job := do(func() { m.execution().message("正在验证代理出口…") }); job.StageMs < 120000 {
		t.Fatalf("the same step said again: %d ms", job.StageMs)
	}
	if job := do(func() { m.execution().message("正在启动虚拟机…") }); job.StageMs > 60000 || job.ElapsedMs < 120000 {
		t.Fatalf("the next step: %d of %d ms", job.StageMs, job.ElapsedMs)
	}
	// The steps a guest script names set the message too.
	if job := do(func() { older(); _, _ = m.execution().Write([]byte("CAGE_STEP gpu-packages\n")) }); job.Message != gpuStepsMessage || job.StageMs > 60000 {
		t.Fatalf("the display components: %q %d ms", job.Message, job.StageMs)
	}
	close(step)
	if job := awaitJobIdle(t, &m); job.StageMs != 0 {
		t.Fatalf("an ended job has no step under way: %d ms", job.StageMs)
	}
}
