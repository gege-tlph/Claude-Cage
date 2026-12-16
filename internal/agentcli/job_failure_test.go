package agentcli

import (
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

// Issue #1448: a dpkg or APT lists lock still held by another package manager
// after the guest's bounded wait is retryable and names the operation to run
// again. Every other failed job, including interrupted or broken package
// state and permission errors, stays a non-retryable job_failed.
func TestJobFailureRetryableOnlyForBusyPackageManager(t *testing.T) {
	for _, tc := range []struct {
		job       workbench.Job
		code      string
		next      string
		retryable bool
	}{
		{workbench.Job{Kind: "start", Error: "启动环境失败：锁", Recovery: workbench.PackageManagerBusyRecovery}, "package_manager_busy", "environment.start", true},
		{workbench.Job{Kind: "environment-update", Error: "更新环境组件失败：锁", Recovery: workbench.PackageManagerBusyRecovery}, "package_manager_busy", "environment.update", true},
		{workbench.Job{Kind: "environment-tools", Error: "更新环境工具失败：锁", Recovery: workbench.PackageManagerBusyRecovery}, "package_manager_busy", "environment.tools", true},
		{workbench.Job{Kind: "claude-desktop-install", Error: "安装 Claude Desktop 失败：锁", Recovery: workbench.PackageManagerBusyRecovery}, "package_manager_busy", "status", true},
		{workbench.Job{Kind: "start", Error: "启动环境失败：上次中断的安装没能补完"}, "job_failed", "doctor", false},
		{workbench.Job{Kind: "start", Error: "启动环境失败：APT 没有取得 root 权限"}, "job_failed", "doctor", false},
		{workbench.Job{Kind: "start", Error: "x", Recovery: "environment-restart"}, "job_failed", "doctor", false},
	} {
		got := jobFailure(tc.job)
		if got.Code != tc.code || got.NextAction != tc.next || got.Retryable != tc.retryable || got.Message != tc.job.Error {
			t.Errorf("%+v: got %+v", tc.job, got)
		}
	}
}
