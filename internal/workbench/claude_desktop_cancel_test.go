package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"testing"
)

// 停止安装 on the Claude Desktop page cancels the Desktop's install and
// nothing else: the job ends canceled without a failure, the install's
// context (and with it the guest unit, runMaintenanceScript) is stopped, and
// a request naming another job changes nothing.
func TestClaudeDesktopCancelStopsOnlyTheInstall(t *testing.T) {
	s := testServer(t)
	t.Cleanup(s.jobs.close)
	if w := request(s, "POST", "/api/claude-desktop/cancel", s.origin, "{}", false); w.Code != 401 {
		t.Fatalf("cancel without session: %d", w.Code)
	}
	if w := request(s, "POST", "/api/claude-desktop/cancel", "https://claude.ai", "{}", true); w.Code != 403 {
		t.Fatalf("cancel cross-origin: %d", w.Code)
	}
	if w := request(s, "POST", "/api/claude-desktop/cancel", s.origin, `{"command":"x"}`, true); w.Code != 400 {
		t.Fatalf("cancel accepted an unknown field: %d", w.Code)
	}
	if w := request(s, "POST", "/api/claude-desktop/cancel", s.origin, "{}", true); w.Code != 409 {
		t.Fatalf("cancel without a job: %d", w.Code)
	}

	started := make(chan struct{})
	var maintenance context.Context
	s.claudeDesktopHooks = &claudeDesktopTestHooks{maintenance: func(ctx context.Context, script string) error {
		maintenance = ctx
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}}
	job, err := s.submitJobWithInitiator(jobInitiatorDesktop, "claude-desktop-install", func() error { return s.installClaudeDesktop(false) })
	if err != nil {
		t.Fatal(err)
	}
	awaitJobSignal(t, started)
	if w := request(s, "POST", "/api/claude-desktop/cancel", s.origin, `{"id":"another-job"}`, true); w.Code != 409 {
		t.Fatalf("cancel naming another job: %d", w.Code)
	}
	if maintenance.Err() != nil || !s.jobs.snapshot().Running {
		t.Fatal("a cancel naming another job stopped the install")
	}
	w := request(s, "POST", "/api/claude-desktop/cancel", s.origin, `{"id":"`+job.ID+`"}`, true)
	if w.Code != 200 {
		t.Fatalf("cancel the install: %d %s", w.Code, w.Body)
	}
	var reply Job
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || reply.ID != job.ID {
		t.Fatalf("cancel reply: %v %s", err, w.Body)
	}
	state := awaitJobIdle(t, &s.jobs)
	if !errors.Is(maintenance.Err(), context.Canceled) {
		t.Fatal("the install's maintenance kept running")
	}
	if state.ID != job.ID || !state.Canceled || state.CanceledBy != jobInitiatorDesktop || state.Error != "" || state.Failure != nil || state.Message != "已取消" {
		t.Fatalf("canceled install: %+v", state)
	}
	if w := request(s, "POST", "/api/claude-desktop/cancel", s.origin, "{}", true); w.Code != 409 {
		t.Fatalf("cancel after the install ended: %d", w.Code)
	}
}

// An update (its windows would stay closed), opening the app or any other job
// is not the install: 409, and the job runs on to its end.
func TestClaudeDesktopCancelRefusesOtherJobs(t *testing.T) {
	for _, kind := range []string{"claude-desktop-update", "claude-desktop-start", "settings", "stop"} {
		t.Run(kind, func(t *testing.T) {
			s := testServer(t)
			t.Cleanup(s.jobs.close)
			started, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			finish := func() { once.Do(func() { close(release) }) }
			t.Cleanup(finish)
			var jobContext context.Context
			job, err := s.submitJobWithInitiator(jobInitiatorDesktop, kind, func() error {
				jobContext = s.operationContext()
				close(started)
				select {
				case <-jobContext.Done():
					return jobContext.Err()
				case <-release:
					return nil
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			awaitJobSignal(t, started)
			for _, body := range []string{"{}", `{"id":"` + job.ID + `"}`} {
				if w := request(s, "POST", "/api/claude-desktop/cancel", s.origin, body, true); w.Code != 409 {
					t.Fatalf("%s %s: %d", kind, body, w.Code)
				}
			}
			if jobContext.Err() != nil {
				t.Fatalf("%s was canceled", kind)
			}
			finish()
			if state := awaitJobIdle(t, &s.jobs); state.Canceled || state.Error != "" {
				t.Fatalf("%s did not run to its end: %+v", kind, state)
			}
		})
	}
}

// A canceled maintenance run asks the guest to stop its unit: the SSH
// session ends with the context, apt and dpkg in the unit would not.
func TestMaintenanceCancelStopsTheGuestUnit(t *testing.T) {
	s := testServer(t)
	var stopped []string
	original := stopMaintenanceUnit
	stopMaintenanceUnit = func(profile string) { stopped = append(stopped, profile) }
	t.Cleanup(func() { stopMaintenanceUnit = original })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := RunMaintenanceScript(ctx, s.configPath, "true", io.Discard, io.Discard)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled maintenance: %v", err)
	}
	if len(stopped) != 1 || stopped[0] != s.profile {
		t.Fatalf("guest unit stops requested: %v", stopped)
	}
}
