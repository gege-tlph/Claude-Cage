package workbench

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// The vendor's naming against a record that kept the package's version.
func TestSameRelease(t *testing.T) {
	for _, c := range []struct {
		installed, latest string
		same              bool
	}{
		{"1.2.3", "1.2.3", true},
		{"1.2.3-1", "1.2.3", true},
		{"2:1.2.3-1", "1.2.3", true},
		{"1.2.3+deb13", "1.2.3", true},
		{"1.2.3", "1.2.4", false},
		{"1.2.30", "1.2.3", false},
		{"", "1.2.3", false},
	} {
		if got := sameRelease(c.installed, c.latest); got != c.same {
			t.Errorf("sameRelease(%q, %q) = %v", c.installed, c.latest, got)
		}
	}
}

// 检查更新 asks at once; a second ask while one runs gets its answer; an
// install forgets it.
func TestDesktopAppUpdateCheck(t *testing.T) {
	target := desktopAppTarget{plugin: "codex-app", app: hostbridge.DesktopApp{ID: "codex", Title: "Codex"}, id: desktopAppInstance("codex-app", "codex")}
	var calls atomic.Int32
	release := make(chan struct{})
	u := &desktopAppUpdates{}
	run := func() (string, string, error) {
		calls.Add(1)
		<-release
		return "1.0", "1.1", nil
	}
	s := &Server{}
	results := make(chan desktopAppUpdate, 2)
	for range 2 {
		go func() {
			reply, err := u.check(target.key(), run)
			if err != nil {
				t.Error(err)
			}
			results <- reply
		}()
	}
	for i := 0; i < 50 && func() bool { u.mu.Lock(); defer u.mu.Unlock(); return len(u.running) == 0 }(); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	close(release)
	for range 2 {
		if reply := <-results; !reply.Update || reply.Latest != "1.1" || reply.Version != "1.0" {
			t.Fatalf("reply %+v", reply)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("%d checks for one question", calls.Load())
	}
	if reply := u.read(s, target.key(), run); !reply.Update || reply.Checking {
		t.Fatalf("a fresh answer is read as it is: %+v", reply)
	}
	u.forget(target.key())
	u.mu.Lock()
	_, known := u.items[target.key()]
	u.mu.Unlock()
	if known {
		t.Fatal("the answer outlived an install")
	}
	// A failed check keeps the cause and no versions.
	reply, err := u.check(target.key(), func() (string, string, error) { return "", "", errors.New("检查 Codex 的更新失败") })
	if err == nil || reply.Update || reply.Latest != "" || !strings.Contains(reply.Error, "检查 Codex 的更新失败") {
		t.Fatalf("failed check: %+v %v", reply, err)
	}
}

// Each stop the check script makes is named.
func TestDesktopAppCheckFailure(t *testing.T) {
	cause := errors.New("exit status 1")
	for marker, want := range map[string]string{
		"desktop-app-not-installed":  "原因是 Codex 未安装",
		"desktop-app-source-missing": "官方安装源",
		"desktop-app-check-missing":  "官方安装源里没有 Codex",
		"desktop-app-release-json":   "版本解析程序",
	} {
		err := desktopAppCheckFailure("Codex", cause, marker+"\n", false)
		if !strings.Contains(err.Error(), "检查 Codex 的更新") || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", marker, err)
		}
	}
	if err := desktopAppCheckFailure("Codex", cause, "", true); !strings.Contains(err.Error(), "超时（3 分钟）") {
		t.Errorf("timeout: %v", err)
	}
}

// The repair reinstalls: the variable reaches each source's install step.
func TestDesktopAppRepairReinstalls(t *testing.T) {
	if strings.Count(linuxAppInstall, "${app_reinstall:+--reinstall}") != 2 || !strings.Contains(linuxAppInstall, "-z ${app_reinstall:-} && $current") {
		t.Fatal("修复 does not put the files in place again")
	}
	if !strings.Contains(linuxAptLatest, "Dir::State::Lists=$temporary/lists") || !strings.Contains(linuxAppCheck, "apt_latest ") {
		t.Fatal("the check reads APT into the system's lists")
	}
}
