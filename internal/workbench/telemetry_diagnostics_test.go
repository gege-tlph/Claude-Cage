package workbench

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// A job says how it ended and why, without what the reason names; only one on
// Cage's own parts says so when it went well.
func TestJobEventsNameNoNames(t *testing.T) {
	now := time.Now()
	started := now.Add(-92 * time.Second)
	failure := usererror.Unrecognized("启动环境", `open C:\Users\ann\secret-project\a.txt: denied by files.corp.example for ann@corp.example`, "重试", nil)
	failure.Reason = "原因是经「香港 01」连不上 https://files.corp.example/x"
	event, ok := jobEvent(Job{Kind: "start", Error: failure.Error(), Failure: failure, started: started}, "启动虚拟机", now)
	if !ok || event.Kind != "job" || event.Result != jobResultFailed || event.Secs != 92 || event.Stage != "启动虚拟机" || event.Lead != "启动环境失败" {
		t.Fatalf("%+v", event)
	}
	for _, name := range []string{"香港", "ann", "secret-project", "corp.example"} {
		if strings.Contains(event.Reason+event.Detail, name) {
			t.Fatalf("%q is told: %q %q", name, event.Reason, event.Detail)
		}
	}
	if !strings.HasPrefix(event.Reason, "原因是经「…」连不上") || event.Detail == "" {
		t.Fatalf("%q %q", event.Reason, event.Detail)
	}

	event, ok = jobEvent(Job{Kind: "project", Error: failure.Error(), Failure: failure}, "", now)
	if !ok || event.Detail != "" {
		t.Fatal("a job on the user's own files quotes its error:", event.Detail)
	}
	notice := usererror.Notice("启动环境前需要代理节点", "", "选择节点", nil)
	if event, _ = jobEvent(Job{Kind: "start", Error: notice.Error(), Failure: notice}, "", now); event.Result != jobResultBlocked {
		t.Fatal(event.Result)
	}
	if event, ok = jobEvent(Job{Kind: "start"}, "x", now); !ok || event.Result != jobResultOK || event.Stage != "" {
		t.Fatalf("%+v", event)
	}
	if _, ok = jobEvent(Job{Kind: "proxy"}, "", now); ok {
		t.Fatal("a node that was applied is told")
	}
	if _, ok = jobEvent(Job{Kind: "proxy", Canceled: true}, "", now); ok {
		t.Fatal("a cancelled one is told")
	}
	if event, _ = jobEvent(Job{Kind: "start", Error: strings.Repeat("长", 500)}, "", now); len([]rune(event.Detail)) != 160 || event.Lead != "启动环境失败" {
		t.Fatalf("%+v", event)
	}
}

// The job manager tells of its own jobs, with the step they were at.
func TestTelemetryHearsOfJobs(t *testing.T) {
	newTelemetryHost(t)
	s := telemetryServer(t, nil, &ferryTelemetryPolicy{})
	s.jobs.ended = s.ferryNoteJob
	now := time.Now()
	s.ferryTelemetryLook(now)
	takePending(s)
	run := func(kind string, err error) {
		t.Helper()
		if _, submitErr := s.submitJob(kind, func() error { return err }); submitErr != nil {
			t.Fatal(submitErr)
		}
		s.jobs.workers.Wait()
	}
	run("start", usererror.Fail("启动环境", "原因是虚拟机没有启动", "重试", nil))
	run("proxy", nil)
	run("setup", context.Canceled)
	run("proxy", errors.New("x"))
	s.ferryTelemetryLook(now.Add(ferryTelemetryEvery))
	wantTold(t, "jobs", takePending(s), "job start failed", "job setup canceled", "job proxy failed")
}

// A start that Cage did not live to end is told when it starts again; one the
// user ended by quitting is not told twice.
func TestTelemetryTellsAnInterruptedStart(t *testing.T) {
	newTelemetryHost(t)
	s := telemetryServer(t, nil, &ferryTelemetryPolicy{})
	started := time.Now().Add(-time.Minute)
	running := Job{ID: "1", Kind: "start", Running: true, Stage: "等待系统启动", started: started}
	s.jobs.state = running
	s.ferryTelemetryLook(started.Add(30 * time.Second))
	s.ferryTelemetryLook(started.Add(60 * time.Second))

	restarted := &Server{profile: s.profile}
	restarted.ferryTelemetryLook(started.Add(time.Hour))
	events := takePending(restarted)
	wantTold(t, "cut short", events, "system", "job start interrupted")
	if e := events[1]; e.Secs != 60 || e.Stage != "等待系统启动" || e.T != started.Unix()+60 {
		t.Fatalf("%+v", e)
	}
	restarted.ferryTelemetryLook(started.Add(2 * time.Hour))
	wantTold(t, "once", takePending(restarted))

	restarted.jobs.state = running
	restarted.ferryTelemetryLook(started.Add(3 * time.Hour))
	restarted.jobs.state = Job{}
	restarted.ferryNoteJob(Job{Kind: "start", Canceled: true, started: started}, "")
	restarted.ferryTelemetryClose(started.Add(3 * time.Hour))
	again := &Server{profile: s.profile}
	again.ferryTelemetryLook(started.Add(4 * time.Hour))
	wantTold(t, "quit during a start", takePending(again), "job start canceled")
}

// The computer is told once, and again when it changed; the display stays the
// last one while the environment is stopped.
func TestTelemetryTellsTheComputerOnce(t *testing.T) {
	q := newTelemetryQueue("x")
	now := time.Now()
	system := telemetrySystem{Version: "0.3.6", OS: "windows", Display: "zink"}
	q.diagnose(system, Job{}, "", true, now)
	system.Display = ""
	if q.diagnose(system, Job{}, "", false, now) || len(q.Pending) != 1 {
		t.Fatalf("%+v", q.Pending)
	}
	system.Version = "0.3.7"
	if !q.diagnose(system, Job{}, "", false, now) || len(q.Pending) != 2 || q.Pending[1].Version != "0.3.7" || q.Pending[1].Display != "zink" {
		t.Fatalf("%+v", q.Pending)
	}
}
