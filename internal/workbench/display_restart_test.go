package workbench

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// The stop before the display parts' second boot fails: with the virtual
// machine still running, the job shows the stop's own failure in three
// lines under a lead that says so; with it down, or canceled, the stop's
// result is returned as it is.
func TestDisplayRestartStopFailureSaysTheEnvironmentRuns(t *testing.T) {
	s := testServer(t)
	stop := usererror.Fail("停止环境", "原因是无法确认虚拟机已停止", "重试停止，不要手动删除环境目录", errors.New("exit status 1"), usererror.ToolStop, usererror.ToolDiagnostics)
	if got := s.displayRestartStopFailure(stop); got != error(stop) {
		t.Fatalf("stopped environment: %v", got)
	}
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	if !s.vmRunning() {
		t.Fatal("the running record is not read")
	}
	if got := s.displayRestartStopFailure(context.Canceled); got != context.Canceled {
		t.Fatalf("canceled stop: %v", got)
	}
	got := s.displayRestartStopFailure(stop)
	f, ok := usererror.AsFailure(got)
	if !ok || got.Error() != f.Error() || f.Lead != displayRestartStopLead || f.Reason != stop.Reason || f.Next != stop.Next || !slices.Equal(f.Tools, stop.Tools) {
		t.Fatalf("running environment: %#v", got)
	}
	if stop.Lead != "停止环境失败" || !errors.Is(got, stop.Unwrap()) {
		t.Fatalf("the stop's failure changed or lost its cause: %#v", stop)
	}
	if _, err := s.submitJob("start", func() error { return s.displayRestartStopFailure(stop) }); err != nil {
		t.Fatal(err)
	}
	job := awaitJobIdle(t, &s.jobs)
	if job.Failure == nil || job.Failure.Lead != displayRestartStopLead || job.Failure.Reason != stop.Reason || !slices.Equal(job.Failure.Tools, stop.Tools) {
		t.Fatalf("no three-line failure: %+v", job)
	}
}
