package workbench

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// #1102: a first boot whose kernel oopsed in its processor-cache lookup and
// then stalled names that error and the wait, for a start and for an install,
// and does not read as a VM that exited at once.
func TestCacheDivideErrorNamesTheKernelFault(t *testing.T) {
	healthyHost(t)
	output := "Starting the selected base system...\n" +
		"Error: QEMU 启动失败：Linux 内核读取 CPU 缓存信息时发生除零错误（cpuid4_cache_lookup_regs）；did not receive an event with the `running` status: no boot progress for 10m0s\n" +
		"Error: Failed to start base VM. Full log: C:\\x\\setup.log\n"
	cause := errors.New("exit status 1")
	const reason = "原因是 Linux 内核读取 CPU 缓存信息时发生除零错误，之后没有启动进展（10 分钟）"
	start := environmentFailure("up", "启动环境", cause, output, failureFacts{})
	if start == nil || start.Reason != reason || start.Next != "导出诊断包反馈；重试会停在同一处" ||
		!slices.Contains(start.Tools, usererror.ToolDiagnostics) || slices.Contains(start.Tools, usererror.ToolStart) ||
		!strings.Contains(start.Raw, "cpuid4_cache_lookup_regs") {
		t.Fatalf("start: %+v", start)
	}
	if f := installFailure("启动 Linux 基础环境", cause, output, failureFacts{}); f == nil || f.Reason != reason {
		t.Fatalf("install: %+v", f)
	}
	bare := strings.Replace(output, " for 10m0s", "", 1)
	if f := environmentFailure("up", "启动环境", cause, bare, failureFacts{}); f == nil || f.Reason != "原因是 Linux 内核读取 CPU 缓存信息时发生除零错误，之后没有启动进展" {
		t.Fatalf("without the wait: %+v", f)
	}
}
