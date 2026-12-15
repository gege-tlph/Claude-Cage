package workbench

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

// A long job's steps follow the CAGE_STEP lines of its output and the steps
// its own code begins; unplanned keys change nothing; the running step ends
// done or failed with the job.
func TestJobStepsFollowOutputAndEndWithTheJob(t *testing.T) {
	for _, fail := range []bool{false, true} {
		var m jobManager
		release := make(chan struct{})
		began := make(chan *jobExecution, 1)
		if _, err := m.submit(&sync.Mutex{}, "environment-tools", 0, nil, nil, func() error {
			execution := m.execution()
			execution.planSteps("sources", "chromium", "restart")
			began <- execution
			<-release
			if fail {
				return errors.New("下载失败")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		execution := <-began
		_, _ = execution.Write([]byte("CAGE_STEP sources\nHit:1 http://deb.debian.org trixie InRelease\nCAGE_STEP unknown\nCAGE_STEP chromium\n"))
		job := m.snapshot()
		states := []string{}
		for _, step := range job.Steps {
			states = append(states, step.Key+"="+step.State)
		}
		if got := strings.Join(states, " "); got != "sources=done chromium=running restart=" {
			t.Fatalf("steps after output: %s", got)
		}
		if job.Message != "正在更新 Chromium" || job.Steps[0].Label != "软件源" || job.ElapsedMs < 0 || strings.Contains(job.Log, "CAGE_STEP") || !strings.Contains(job.Log, "InRelease") {
			t.Fatalf("job while running: %+v", job)
		}
		// Going back to a step that began, or naming one again, changes nothing.
		execution.beginStep("sources")
		if job := m.snapshot(); job.Steps[0].State != "done" || job.Steps[1].State != "running" {
			t.Fatalf("a begun step began again: %+v", job.Steps)
		}
		execution.beginStep("restart")
		close(release)
		job = awaitJobIdle(t, &m)
		want := "done"
		if fail {
			want = "failed"
		}
		if job.Running || job.Steps[1].State != "done" || job.Steps[2].State != want || job.QuietMs != 0 {
			t.Fatalf("steps after the job (fail=%v): %+v", fail, job)
		}
	}
}

// A step planned but never begun (the network check while the network is
// paused) is left out of a job that succeeded, and kept, waiting, in one
// that failed: the finished list shows only what ran.
func TestJobStepsNeverBegunLeaveASucceededJob(t *testing.T) {
	for _, fail := range []bool{false, true} {
		var m jobManager
		if _, err := m.submit(&sync.Mutex{}, "environment-update", 0, nil, nil, func() error {
			execution := m.execution()
			execution.planSteps("restart", "network")
			execution.beginStep("restart")
			if fail {
				return errors.New("重启失败")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		job := awaitJobIdle(t, &m)
		states := []string{}
		for _, step := range job.Steps {
			states = append(states, step.Key+"="+step.State)
		}
		want := "restart=done"
		if fail {
			want = "restart=failed network="
		}
		if got := strings.Join(states, " "); got != want {
			t.Fatalf("fail=%v: steps %q, want %q", fail, got, want)
		}
	}
}

func TestToolsUpdateScriptNamesEveryPlannedGuestStep(t *testing.T) {
	script := cage.ToolsUpdateScript()
	for _, key := range []string{"sources", "chromium", "display", "devtools", "editor", "claude"} {
		if !strings.Contains(script, "echo '"+jobStepMarker+key+"'") {
			t.Errorf("update-tools script does not begin step %s", key)
		}
		if jobStepLabels[key] == "" || jobStepMessages[key] == "" {
			t.Errorf("step %s has no label or message", key)
		}
	}
}

// The direct display's parts are named by the guest script that installs them: a
// job without steps of its own gets the list with the first one and says
// so; the script's last line takes the list away and gives the job its
// message back. A job with its own steps hears none of it.
func TestGPUStepsBeginAndEndWithTheScript(t *testing.T) {
	var m jobManager
	release := make(chan struct{})
	began := make(chan *jobExecution, 1)
	if _, err := m.submit(&sync.Mutex{}, "start", 0, nil, nil, func() error {
		execution := m.execution()
		execution.message("正在启动环境…")
		began <- execution
		<-release
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	execution := <-began
	look := func() (string, Job) {
		job := m.snapshot()
		states := []string{}
		for _, step := range job.Steps {
			states = append(states, step.Key+"="+step.State)
		}
		return strings.Join(states, " "), job
	}
	before := m.snapshot()
	_, _ = execution.Write([]byte("CAGE_STEP gpu-done\nCAGE_STEP gpu-packages\nInstalling the GPU display packages: sway\n"))
	if got, job := look(); got != "gpu-packages=running gpu-kernel= gpu-service=" || job.Message != gpuStepsMessage || job.Stage != "安装显示组件" {
		t.Fatalf("after the first step: %q, message %q, stage %q", got, job.Message, job.Stage)
	}
	if job := m.snapshot(); strings.Contains(job.Log, "CAGE_STEP") {
		t.Fatalf("step lines in the log: %q", job.Log)
	}
	_, _ = execution.Write([]byte("CAGE_STEP gpu-kernel\nCAGE_STEP gpu-service\n"))
	if got, _ := look(); got != "gpu-packages=done gpu-kernel=done gpu-service=running" {
		t.Fatalf("after the last step: %q", got)
	}
	_, _ = execution.Write([]byte("CAGE_STEP gpu-done\n"))
	if got, job := look(); got != "" || job.Message != before.Message || job.Stage != before.Stage {
		t.Fatalf("after the script was through: %q, message %q, stage %q (before: %q, %q)", got, job.Message, job.Stage, before.Message, before.Stage)
	}
	close(release)
	awaitJobIdle(t, &m)

	if _, err := m.submit(&sync.Mutex{}, "environment-tools", 0, nil, nil, func() error {
		execution := m.execution()
		execution.planSteps("sources", "restart")
		_, _ = execution.Write([]byte("CAGE_STEP sources\nCAGE_STEP gpu-packages\nCAGE_STEP gpu-done\n"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	job := awaitJobIdle(t, &m)
	if len(job.Steps) != 1 || job.Steps[0].Key != "sources" || job.Steps[0].State != "done" {
		t.Fatalf("a job with its own steps took the script's: %+v", job.Steps)
	}
}
