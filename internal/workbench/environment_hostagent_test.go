package workbench

import (
	"errors"
	"reflect"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/vm"
)

// 「Lima cannot say」 is a stop's answer; a start that shows it is not a
// stop failure.
func TestCannotSayIsAStopFailureOnly(t *testing.T) {
	healthyHost(t)
	output := "Error: VM 'work' is still running, or Lima cannot say. See 'cage list'."
	stop := environmentFailure("down", "停止环境", errors.New("exit status 1"), output, failureFacts{})
	if stop == nil || stop.Lead != "停止环境失败" || stop.Reason != "原因是无法确认虚拟机已停止" || !reflect.DeepEqual(stop.Tools, []string{"stop", "diagnostics"}) {
		t.Fatalf("stop: %+v", stop)
	}
	start := environmentFailure("up", "启动环境", errors.New("exit status 1"), output, failureFacts{})
	if start == nil || start.Lead != "启动环境失败" || start.Reason == "原因是无法确认虚拟机已停止" {
		t.Fatalf("start: %+v", start)
	}
}

// A start refused because the last run's hostagent still runs offers the
// restart, which stops that hostagent before starting.
func TestHostagentStillRunningOffersRestart(t *testing.T) {
	healthyHost(t)
	f := environmentFailure("up", "启动环境", errors.New("exit status 1"), "Error: "+vm.ErrHostAgentRunning.Error(), failureFacts{})
	if f == nil || f.Error() != "启动环境失败，原因是上次的环境后台仍在运行。解决建议：重启环境。" || !reflect.DeepEqual(f.Tools, []string{"restart", "diagnostics"}) {
		t.Fatalf("%+v", f)
	}
}

// A start whose hostagent has not registered yet is left running in the
// background; a stop then waits for it too.
func TestPendingStartAsksToWait(t *testing.T) {
	healthyHost(t)
	for op, want := range map[string]string{
		"up":   "启动环境失败，原因是环境后台还在启动。解决建议：稍候再启动。",
		"stop": "停止环境失败，原因是环境后台还在启动。解决建议：稍候再停止。",
	} {
		action := map[string]string{"up": "启动环境", "stop": "停止环境"}[op]
		f := environmentFailure(op, action, errors.New("exit status 1"), "Error: "+vm.ErrStartPending.Error()+": proj (PID 42)", failureFacts{})
		if f == nil || f.Error() != want {
			t.Fatalf("%s: %+v", op, f)
		}
	}
}

// A running environment whose project share came off is left running by the
// start (no terminal, no --repair): the user restarts it (#1636, D34).
func TestLostShareOffersRestart(t *testing.T) {
	healthyHost(t)
	output := "Warning: the project share is not mounted in VM 'proj'\nError: the project share is not mounted in VM 'proj'. " + vm.LostShareKept + " to stop it and remount the share, or stop the VM and start it again."
	f := environmentFailure("up", "启动环境", errors.New("exit status 1"), output, failureFacts{})
	if f == nil || f.Error() != "启动环境失败，原因是环境里的项目共享目录已断开。解决建议：保存工作后重启环境。" || !reflect.DeepEqual(f.Tools, []string{"restart", "diagnostics"}) {
		t.Fatalf("%+v", f)
	}
}

// An incomplete shared-folder check keeps the VM; the start can be retried.
func TestDirectoryProbeFailureOffersRetry(t *testing.T) {
	healthyHost(t)
	output := "Error: " + vm.DirectoryProbeFailure + " 'proj': guest probe exited with status 255. Check the guest connection and retry."
	f := environmentFailure("up", "启动环境", errors.New("exit status 1"), output, failureFacts{})
	if f == nil || f.Error() != "启动环境失败，原因是多次检查后仍无法确认环境里的共享目录。解决建议：重试启动。" {
		t.Fatalf("%+v", f)
	}
}
