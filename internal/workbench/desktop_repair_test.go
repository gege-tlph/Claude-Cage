package workbench

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// 修复 Claude Desktop is a job of its own: every open instance, an
// account's as well as the default, closes before the package is installed
// again and opens after, as for an update.
func TestClaudeDesktopRepairClosesAndReopensInstances(t *testing.T) {
	account := strings.Repeat("a", 24)
	s := testServer(t)
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{{ID: account, Label: "工作", DesktopInstanceID: account}}}); err != nil {
		t.Fatal(err)
	}
	var trace []string
	s.desktopAction = func(_ context.Context, instance string, _ claudeAccount, action string) error {
		trace = append(trace, action+":"+instance)
		return nil
	}
	maintenanceErr := error(nil)
	s.claudeDesktopHooks = &claudeDesktopTestHooks{
		inspect: func(context.Context) (map[string]desktopObservation, error) {
			return map[string]desktopObservation{"default": {Running: true}, account: {Running: true}}, nil
		},
		stopDefault:  func(context.Context) error { trace = append(trace, "stop:default"); return nil },
		startDefault: func() error { trace = append(trace, "start:default"); return nil },
		maintenance: func(_ context.Context, script string) error {
			if !strings.HasPrefix(script, "CAGE_DESKTOP_REINSTALL=1\n") {
				t.Fatalf("the repair does not reinstall: %.80q", script)
			}
			trace = append(trace, "maintenance")
			return maintenanceErr
		},
	}
	if err := s.repairClaudeDesktop(); err != nil {
		t.Fatal(err)
	}
	want := []string{"stop:" + account, "stop:default", "maintenance", "start:default", "start:" + account}
	if !reflect.DeepEqual(trace, want) {
		t.Fatalf("trace %v, want %v", trace, want)
	}

	// A failed reinstall names its own step and offers 修复 again.
	trace = nil
	maintenanceErr = errors.New("exit status 1")
	f, ok := usererror.AsFailure(s.repairClaudeDesktop())
	if !ok || !strings.Contains(f.Reason, "重新安装 Claude Desktop") || len(f.Tools) == 0 || f.Tools[0] != usererror.ToolRepairDesktop {
		t.Fatalf("failure %+v", f)
	}
	if jobName("claude-desktop-repair") != "修复 Claude Desktop" || retryTools["claude-desktop-repair"] != usererror.ToolRepairDesktop {
		t.Fatalf("job name %q, retry tool %q", jobName("claude-desktop-repair"), retryTools["claude-desktop-repair"])
	}
}

// A repair downloads as an install does: the egress lease is renewed while
// it runs, and other applications open and close beside it.
func TestRepairJobsRenewTheLeaseAndLeaveOtherApps(t *testing.T) {
	for _, kind := range []string{"desktop-app-repair", "claude-desktop-repair"} {
		if !installRenewsLease(kind) {
			t.Errorf("%s does not renew the lease", kind)
		}
	}
	repair := Job{Running: true, Kind: "desktop-app-repair", Target: "plugin/app"}
	if desktopAppSessionAllowedDuringJob(repair, "plugin/app") || !desktopAppSessionAllowedDuringJob(repair, "plugin/other") {
		t.Fatal("an application's repair must hold that application alone")
	}
	if !desktopAppSessionAllowedDuringJob(Job{Running: true, Kind: "claude-desktop-repair"}, "plugin/app") {
		t.Fatal("the Desktop's repair must leave plugin applications usable")
	}
}

// The guest has one check unit on one port: checks of different
// applications wait for each other.
func TestDesktopAppChecksRunOneAtATime(t *testing.T) {
	var u desktopAppUpdates
	var running, most atomic.Int32
	run := func() (string, string, error) {
		n := running.Add(1)
		for {
			m := most.Load()
			if n <= m || most.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		running.Add(-1)
		return "1", "1", nil
	}
	var wg sync.WaitGroup
	for _, key := range []string{"a/one", "b/two", "claude-desktop"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := u.check(key, run); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if most.Load() != 1 {
		t.Fatalf("%d checks ran at once", most.Load())
	}
}

// An update finished while the vendor was asked: the answer from before it
// is not kept, the check asks again.
func TestDesktopAppCheckAsksAgainAfterAChange(t *testing.T) {
	var u desktopAppUpdates
	calls := 0
	reply, err := u.check("plugin/app", func() (string, string, error) {
		calls++
		if calls == 1 {
			u.forget("plugin/app") // The update's end, during the first check.
			return "1.0", "2.0", nil
		}
		return "2.0", "2.0", nil
	})
	if err != nil || calls != 2 || reply.Update || reply.Version != "2.0" {
		t.Fatalf("calls %d, reply %+v, err %v", calls, reply, err)
	}
	if kept := u.items["plugin/app"].reply; kept.Update || kept.Version != "2.0" {
		t.Fatalf("kept %+v", kept)
	}
	// Changed under both: given, not kept.
	reply, _ = u.check("plugin/app", func() (string, string, error) {
		u.forget("plugin/app")
		return "2.0", "3.0", nil
	})
	if _, kept := u.items["plugin/app"]; kept || !reply.Update {
		t.Fatalf("kept %v, reply %+v", kept, reply)
	}
}
