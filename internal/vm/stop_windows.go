package vm

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/lima-vm/lima/v2/pkg/limatype"
	"github.com/lima-vm/lima/v2/pkg/limatype/filenames"
	"github.com/lima-vm/lima/v2/pkg/store"
	"golang.org/x/sys/windows"
)

func stopInstance(ctx context.Context, inst *limatype.Instance) error {
	requested, err := host.RequestInstanceStop(inst.Dir)
	if err != nil {
		return err
	}
	if !requested {
		// The hostagent may have exited right before RequestInstanceStop opened
		// its stop event, leaving the VM already stopped or QEMU orphaned.
		if current, inspectErr := store.Inspect(ctx, inst.Name); inspectErr == nil {
			switch evaluateWindowsStopPoll(current.Status, current.HostAgentPID, current.DriverPID, fromLima(current).Orphaned) {
			case stopPollStopped:
				return nil
			case stopPollStopOrphan:
				return stopOrphanedInstance(ctx, current)
			}
		}
		return fmt.Errorf("环境的停止通知不可用；保留环境，请查看 hostagent 日志")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute+10*time.Second)
	defer cancel()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("等待环境保存并停止超时: %w", ctx.Err())
		case <-ticker.C:
			// Until the hostagent has exited, whatever its PID file says: it
			// is still shutting its QEMU down, which is no orphan to kill.
			if host.InstanceHostagentRunning(inst.Dir) {
				continue
			}
			current, err := store.Inspect(ctx, inst.Name)
			if err != nil {
				return err
			}
			switch evaluateWindowsStopPoll(current.Status, current.HostAgentPID, current.DriverPID, fromLima(current).Orphaned) {
			case stopPollStopped:
				return nil
			case stopPollStopOrphan:
				return stopOrphanedInstance(ctx, current)
			case stopPollBrokenFail:
				return fmt.Errorf("宿主代理已退出但环境处于异常状态（%s），无法确认安全停止；请查看 hostagent 日志", current.Status)
			}
		}
	}
}

func stopOrphanedInstance(ctx context.Context, inst *limatype.Instance) error {
	if inst.VMType != limatype.QEMU || inst.DriverPID <= 0 {
		return fmt.Errorf("unsupported orphaned VM driver")
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(inst.DriverPID))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	// An exited QEMU kept open by another handle no longer reports its image
	// name; it has already stopped.
	if state, err := windows.WaitForSingleObject(handle, 0); err == nil && state == windows.WAIT_OBJECT_0 {
		cleanupInstanceTmpFiles(inst.Dir)
		return nil
	}
	image := make([]uint16, 32768)
	size := uint32(len(image))
	if err := windows.QueryFullProcessImageName(handle, 0, &image[0], &size); err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Base(windows.UTF16ToString(image[:size])), "qemu-system-x86_64.exe") || !isQEMU(inst.DriverPID, inst.Dir, inst.Name) {
		return fmt.Errorf("orphaned VM process identity changed; no process was stopped")
	}
	waitExit := func(d time.Duration) (bool, error) {
		ms := uint32(0)
		if d > 0 {
			ms = uint32(d.Milliseconds())
			if ms == 0 {
				ms = 1
			}
		}
		state, err := windows.WaitForSingleObject(handle, ms)
		if err != nil {
			return false, err
		}
		return state == windows.WAIT_OBJECT_0, nil
	}
	forceStop := func() error {
		if err := windows.TerminateProcess(handle, 1); err != nil {
			if exited, waitErr := waitExit(0); waitErr == nil && exited {
				return nil
			}
			return err
		}
		state, err := windows.WaitForSingleObject(handle, 5000)
		if err != nil {
			return err
		}
		if state != windows.WAIT_OBJECT_0 {
			return fmt.Errorf("orphaned QEMU did not stop")
		}
		return nil
	}
	return stopOrphanedWithHooks(ctx, inst.Dir, qmpSocketCandidatesWindows(inst.Dir), waitExit, forceStop)
}

// holdQEMU holds the instance's running QEMU, when its PID file names it,
// so that ending it later ends that process and no QEMU started after it
// (watchFirmware). nil, nil without one.
func holdQEMU(inst *limatype.Instance) (qemuEnder, error) {
	pid, err := store.ReadPIDFile(filepath.Join(inst.Dir, filenames.PIDFile(string(limatype.QEMU))))
	if err != nil || pid <= 0 {
		return nil, err
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return nil, err
	}
	image := make([]uint16, 32768)
	size := uint32(len(image))
	if err := windows.QueryFullProcessImageName(handle, 0, &image[0], &size); err != nil {
		windows.CloseHandle(handle)
		return nil, err
	}
	if !strings.EqualFold(filepath.Base(windows.UTF16ToString(image[:size])), "qemu-system-x86_64.exe") || !isQEMU(pid, inst.Dir, inst.Name) {
		windows.CloseHandle(handle)
		return nil, fmt.Errorf("process %d is not the instance's QEMU", pid)
	}
	return heldQEMU{handle: handle, pid: pid}, nil
}

type heldQEMU struct {
	handle windows.Handle
	pid    int
}

// end waits up to grace for the held QEMU to end, then ends it, and lets it go.
func (q heldQEMU) end(grace time.Duration) error {
	defer windows.CloseHandle(q.handle)
	if state, err := windows.WaitForSingleObject(q.handle, uint32(grace.Milliseconds())); err == nil && state == windows.WAIT_OBJECT_0 {
		return nil
	}
	if err := windows.TerminateProcess(q.handle, 1); err != nil {
		// It may have ended in the meantime.
		if state, waitErr := windows.WaitForSingleObject(q.handle, 0); waitErr == nil && state == windows.WAIT_OBJECT_0 {
			return nil
		}
		return err
	}
	if state, err := windows.WaitForSingleObject(q.handle, 5000); err != nil || state != windows.WAIT_OBJECT_0 {
		return fmt.Errorf("QEMU %d did not end within 5 s", q.pid)
	}
	return nil
}
