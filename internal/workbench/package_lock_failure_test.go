package workbench

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// Issue #1448: only a dpkg or APT lists lock held by another live process is
// recoverable by waiting. Interrupted or broken package state and missing
// permissions keep a non-retryable failure. Both the install steps
// (aptFailure) and the maintenance channel (packageInstallFailure) read the
// final error only. The wait is the one the guest reported (APT_LOCK_WAIT);
// a guest that did not report one is not said to have waited.
func TestPackageLockBusyIsRecoverable(t *testing.T) {
	const services = "APT_FAILED exit=100 command=apt-get install -y --no-install-recommends tigervnc-standalone-server xdg-utils\n"
	const update = "APT_FAILED exit=100 command=apt-get update\n"
	const replay = "APT_FAILED exit=2 command=dpkg --configure -a\n"
	for _, tc := range []struct {
		name, log, install, maintenance string
		busy                            bool
	}{
		{"lists-lock", "E: Could not get lock /var/lib/apt/lists/lock. It is held by process 812 (apt-get)\nN: Be aware that removing the lock file is not a solution and may break your system.\nE: Unable to lock directory /var/lib/apt/lists/\nAPT_LOCK_WAIT seconds=300\n" + update,
			"原因是配置桌面服务时进程 apt-get（进程号 812）占着软件包锁，共等了 300 秒", "原因是进程 apt-get（进程号 812）占着软件包锁，共等了 300 秒", true},
		{"lists-permission", "E: Could not open lock file /var/lib/apt/lists/lock - open (13: Permission denied)\nE: Unable to lock directory /var/lib/apt/lists/\n" + update,
			"原因是配置桌面服务时 APT 没有取得 root 权限，打不开软件包锁文件", "原因是 APT 没有取得 root 权限，打不开软件包锁文件", false},
		{"frontend-lock", "Waiting for another package manager to release the APT lock (0s of 41s)...\nE: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 812 (unattended-upgr)\nN: Be aware that removing the lock file is not a solution and may break your system.\nE: Unable to acquire the dpkg frontend lock (/var/lib/dpkg/lock-frontend), is another process using it?\nAPT_LOCK_WAIT seconds=300\nAPT_PARTIAL bytes=2048\n" + services,
			"原因是配置桌面服务时进程 unattended-upgr（进程号 812）占着软件包锁，共等了 300 秒", "原因是进程 unattended-upgr（进程号 812）占着软件包锁，共等了 300 秒", true},
		// The budget was spent by earlier calls: this call did not wait, the
		// script did.
		{"budget-spent", "E: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 812 (unattended-upgr)\nE: Unable to acquire the dpkg frontend lock (/var/lib/dpkg/lock-frontend), is another process using it?\nAPT_LOCK_WAIT seconds=41\n" + services,
			"原因是配置桌面服务时进程 unattended-upgr（进程号 812）占着软件包锁，共等了 41 秒", "原因是进程 unattended-upgr（进程号 812）占着软件包锁，共等了 41 秒", true},
		// An earlier call's report is not this call's.
		{"earlier-wait", "APT_LOCK_WAIT seconds=300\nAPT_FAILED exit=100 command=apt-get update\nE: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 812 (unattended-upgr)\nE: Unable to acquire the dpkg frontend lock (/var/lib/dpkg/lock-frontend), is another process using it?\n" + services,
			"原因是配置桌面服务时进程 unattended-upgr（进程号 812）占着软件包锁", "原因是进程 unattended-upgr（进程号 812）占着软件包锁", true},
		{"old-wait-then-missing", "Waiting for cache lock: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 812\nE: Unable to locate package fixture\n" + services,
			"软件源里找不到 fixture", "软件源中找不到", false},
		{"legacy-lock", "E: Could not get lock /var/lib/dpkg/lock-frontend - open (11: Resource temporarily unavailable)\n" + services,
			"原因是配置桌面服务时另一个软件包管理进程占着软件包锁", "原因是另一个软件包管理进程占着软件包锁", true},
		{"dpkg-replay-waited", "dpkg: error: dpkg frontend lock was locked by another process with pid 812\nAPT_LOCK_WAIT seconds=300\n" + replay,
			"原因是配置桌面服务时另一个软件包管理进程占着软件包锁，共等了 300 秒", "原因是另一个软件包管理进程占着软件包锁，共等了 300 秒", true},
		{"dpkg-replay-lock", "dpkg: error: dpkg frontend lock was locked by another process with pid 812\nNote: removing the lock file is always wrong, can damage the locked area\n" + replay,
			"原因是配置桌面服务时另一个软件包管理进程占着软件包锁", "原因是另一个软件包管理进程占着软件包锁", true},
		{"dpkg-named-holder", "dpkg: error: dpkg frontend lock was locked by /usr/bin/python3.13 process with pid 2\n" + replay,
			"原因是配置桌面服务时进程 python3.13（进程号 2）占着软件包锁", "原因是进程 python3.13（进程号 2）占着软件包锁", true},
		{"permission", "E: Could not open lock file /var/lib/dpkg/lock-frontend - open (13: Permission denied)\nE: Unable to acquire the dpkg frontend lock (/var/lib/dpkg/lock-frontend), are you root?\n" + services,
			"没有取得 root 权限", "没有取得 root 权限", false},
		{"interrupted", "E: dpkg was interrupted, you must manually run 'sudo dpkg --configure -a' to correct the problem.\n" + services,
			"上次中断的安装没能补完", "上次中断的软件安装未能自动补完", false},
		{"replay-fails", "dpkg: error processing package openbox (--configure):\n installed openbox package post-installation script subprocess returned error exit status 1\n" + replay,
			"原因未识别", "没有可识别的原因", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, path := range []struct {
				name, want string
				err        error
			}{
				{"install", tc.install, installFailure("配置桌面服务", errors.New("exit status 100"), tc.log, failureFacts{})},
				{"maintenance", tc.maintenance, packageInstallFailure("安装或更新环境软件", errors.New("exit status 100"), tc.log)},
			} {
				if path.err == nil || !strings.Contains(path.err.Error(), path.want) {
					t.Fatalf("%s: reason %q missing: %v", path.name, path.want, path.err)
				}
				var recovery *jobRecoveryError
				busy := errors.As(path.err, &recovery) && recovery.Recovery == PackageManagerBusyRecovery
				if busy != tc.busy {
					t.Fatalf("%s: busy = %t, want %t: %v", path.name, busy, tc.busy, path.err)
				}
				f, ok := usererror.AsFailure(path.err)
				if tc.busy && (!ok || !strings.Contains(f.Next, "锁文件和那个进程都没有动") || !strings.HasPrefix(f.Reason, "原因是")) {
					t.Fatalf("%s: busy failure lacks the three parts or the kept state: %v", path.name, path.err)
				}
				if tc.busy && (f.Reason != path.want || strings.Contains(f.Reason, "时限")) {
					t.Fatalf("%s: reason %q, want %q", path.name, f.Reason, path.want)
				}
			}
		})
	}
}

func TestPackageManagerBusyReachesJobRecovery(t *testing.T) {
	var manager jobManager
	defer manager.close()
	log := "E: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 812 (apt-get)\nAPT_FAILED exit=100 command=apt-get install -y xdg-utils\n"
	if _, err := manager.submit(&sync.Mutex{}, "start", 0, nil, nil, func() error {
		return installFailure("配置桌面服务", errors.New("exit status 100"), log, failureFacts{})
	}); err != nil {
		t.Fatal(err)
	}
	job := awaitJobIdle(t, &manager)
	if job.Recovery != PackageManagerBusyRecovery || job.Failure == nil || !strings.Contains(job.Failure.Reason, "占着软件包锁") {
		t.Fatalf("job = %+v", job)
	}
}
