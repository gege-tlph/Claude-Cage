package workbench

import (
	"errors"
	"slices"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// A profile saved before GPUDisplayRestored has GPU 加速 turned on once;
// turned off afterwards it stays off.
func TestRestoreGPUDisplayOnce(t *testing.T) {
	setGPUDisplayHost(t, "ready")
	s := &Server{profile: t.TempDir()}
	s.preferences.GPUDisplay = false
	s.restoreGPUDisplay()
	stored := storedPreferences(t, s)
	if !stored.GPUDisplayRestored || stored != s.preferences {
		t.Fatalf("not saved: stored %+v, in force %+v", stored, s.preferences)
	}
	if stored.GPUDisplay != defaultGPUDisplay() {
		t.Fatalf("GPU 加速 %v, default %v", stored.GPUDisplay, defaultGPUDisplay())
	}
	s.preferences.GPUDisplay = false
	s.restoreGPUDisplay()
	if s.preferences.GPUDisplay {
		t.Fatal("turned on a second time")
	}
}

func TestNoFirmwareNamesTheSkippedModes(t *testing.T) {
	healthyHost(t)
	output := "Error: QEMU 启动失败：虚拟机固件没有运行（QEMU 启动后 60 秒内串口没有输出；已跳过的显示方式：d3d12, 2d）；the guest's firmware did not run\n" +
		"did not receive an event with the `running` status\n"
	f := environmentFailure("up", "启动环境", errors.New("exit status 1"), output, failureFacts{})
	if f == nil || f.Reason != "原因是虚拟机固件没有运行（QEMU 启动后 60 秒内串口没有输出；已跳过的显示方式：d3d12, 2d）" ||
		f.Next != "导出诊断包反馈" || !slices.Contains(f.Tools, usererror.ToolDiagnostics) {
		t.Fatalf("%+v", f)
	}
}
