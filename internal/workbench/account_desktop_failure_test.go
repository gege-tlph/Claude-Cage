package workbench

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// A numbered Desktop that does not open says why in three parts, under the
// name of its row, whatever stopped it.
func TestAccountDesktopFailureNamesTheRow(t *testing.T) {
	s, _, _ := linkTestServer(t)
	id, pending := strings.Repeat("a", 24), strings.Repeat("b", 24)
	if err := s.saveClaudeAccounts(claudeAccountList{PendingDesktop: pending, Accounts: []claudeAccount{
		{ID: id, Number: 2, Source: "managed", Label: "工作", Email: "work@example.test", Status: "ready", BrowserProfile: true, BrowserInstanceID: id, DesktopInstanceID: id},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	var cause error
	s.desktopAction = func(context.Context, string, claudeAccount, string) error { return cause }
	start := func(id string) usererror.Failure {
		t.Helper()
		if w := request(s, "POST", "/api/desktop-instances/"+id+"/start", s.origin, "{}", true); w.Code != http.StatusOK && w.Code != http.StatusAccepted {
			t.Fatal(w.Code, w.Body.String())
		}
		job := awaitJobIdle(t, &s.jobs)
		if job.Failure == nil || job.Failure.Lead == "" || job.Failure.Next == "" || strings.Contains(job.Error, "工作") {
			t.Fatalf("%+v", job)
		}
		return *job.Failure
	}
	for _, tc := range []struct {
		cause        error
		lead, reason string
		exit         bool
	}{
		{errAccountBrowserExit, "打开 Claude Desktop 失败", "原因是账号出口没有通过出口检查", true},
		{errManualNetworkMissing, "打开 Claude Desktop 失败", "原因是此账号的手动网络不存在", true},
		{managedproxy.ErrAccountExitGone, "打开 Claude Desktop 失败", "原因是此账号的代理节点已移除", true},
		{errAccountDesktopRoute, "打开 Claude Desktop 失败", "原因是此账号的线路网络还没有准备好", false},
		{accountDesktopStartFailure(errors.New("exit 1"), "请先安装 Claude Desktop\n"), "打开 Claude Desktop 前需要先安装", "", false},
		{accountDesktopStartFailure(errors.New("exit 1"), "display server exited with status 1 before giving a display number\n"), "打开 Claude Desktop 失败", "原因是环境的桌面会话没有启动", false},
		{accountDesktopStartFailure(context.DeadlineExceeded, ""), "打开 Claude Desktop 失败", "原因是打开 Claude Desktop 超时（55 秒）", false},
		{accountDesktopStartFailure(errors.New("exit 1"), "Job for desktop failed\n"), "打开 Claude Desktop 失败", "原因未识别", false},
		{errors.New("disk"), "打开 Claude Desktop 失败", "原因未识别", false},
	} {
		cause = tc.cause
		f := start(id)
		if f.Lead != tc.lead || f.Reason != tc.reason || f.Account == nil || *f.Account != (usererror.Account{Number: 2, Label: "工作"}) ||
			slices.Contains(f.Tools, usererror.ToolAccountExit) != tc.exit || tc.exit && f.Target != id {
			t.Errorf("%v: %+v", tc.cause, f)
		}
	}
	// One nobody signed in to yet has no card to open.
	cause = errManualNetworkMissing
	if f := start(pending); f.Account == nil || f.Account.Label != "待登录 Desktop" || slices.Contains(f.Tools, usererror.ToolAccountExit) {
		t.Fatalf("%+v", f)
	}
	// A busy workbench; the same start asked for twice is one.
	release := make(chan struct{})
	s.desktopAction = func(context.Context, string, claudeAccount, string) error { <-release; return nil }
	first := request(s, "POST", "/api/desktop-instances/"+id+"/start", s.origin, "{}", true)
	again := request(s, "POST", "/api/desktop-instances/"+id+"/start", s.origin, "{}", true)
	other := request(s, "POST", "/api/desktop-instances/"+pending+"/start", s.origin, "{}", true)
	close(release)
	if again.Code != first.Code || other.Code != http.StatusConflict {
		t.Fatal(first.Code, again.Code, other.Code)
	}
	if f := replyFailure(t, other); f.Reason != errAccountDesktopBusy.Reason || f.Account == nil {
		t.Fatalf("%+v", f)
	}
	awaitJobIdle(t, &s.jobs)
}
