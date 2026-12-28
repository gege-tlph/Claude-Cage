package workbench

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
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

// The application changing twice during one check: the answer is not kept,
// and whoever waited on that check gets it all the same, not an empty one.
func TestDesktopAppUpdateCheckWaiterGetsTheCheckAnswer(t *testing.T) {
	const key = "codex-app/codex"
	u := &desktopAppUpdates{}
	entered := make(chan int, 3)
	release := []chan struct{}{make(chan struct{}), make(chan struct{})}
	var calls atomic.Int32
	run := func() (string, string, error) {
		call := int(calls.Add(1))
		entered <- call
		if call <= len(release) {
			<-release[call-1]
		}
		return "1.0", "1.1", nil
	}
	type answer struct {
		reply desktopAppUpdate
		err   error
	}
	asked, waited := make(chan answer, 1), make(chan answer, 1)
	go func() {
		reply, err := u.check(key, run)
		asked <- answer{reply, err}
	}()
	if call := <-entered; call != 1 {
		t.Fatalf("call %d", call)
	}
	go func() {
		reply, err := u.check(key, run)
		waited <- answer{reply, err}
	}()
	// The second ask finds the first under way and waits on it.
	time.Sleep(50 * time.Millisecond)
	u.forget(key)
	close(release[0])
	if call := <-entered; call != 2 {
		t.Fatalf("call %d: the check did not ask again", call)
	}
	u.forget(key)
	close(release[1])
	for name, got := range map[string]answer{"asker": <-asked, "waiter": <-waited} {
		if got.err != nil || got.reply.Latest != "1.1" || got.reply.Version != "1.0" || !got.reply.Update {
			t.Fatalf("%s got %+v %v", name, got.reply, got.err)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("%d checks", calls.Load())
	}
	u.mu.Lock()
	_, kept := u.items[key]
	u.mu.Unlock()
	if kept {
		t.Fatal("an answer the application changed under twice was kept")
	}
}

// Each stop the check script makes is named.
func TestDesktopAppCheckFailure(t *testing.T) {
	cause := errors.New("exit status 1")
	for marker, want := range map[string]string{
		"desktop-app-not-installed":                                  "原因是 Codex 未安装",
		"desktop-app-source-missing":                                 "官方安装源",
		"desktop-app-check-missing":                                  "官方安装源里没有 Codex",
		"desktop-app-release-json":                                   "版本解析程序",
		"Error: remote port forwarding failed for listen port 18963": "环境里的端口 18963 被占用",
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

// The check's forward may not ask for a port the environment already holds: the
// host's tools keep theirs while it runs, and an install may run beside. SSH
// would end (ExitOnForwardFailure) and no check could ever answer.
func TestUpdateCheckForwardsAPortOfItsOwn(t *testing.T) {
	connect := maintenanceSSH
	t.Cleanup(func() { maintenanceSSH = connect })
	var forward, limit string
	maintenanceSSH = func(_ *Server, ctx context.Context, args ...string) *exec.Cmd {
		forward, limit = args[slices.Index(args, "-R")+1], args[len(args)-1]
		cmd := exec.CommandContext(ctx, os.Args[0])
		cmd.Env = append(os.Environ(), "TEST_MAINTENANCE_COMMAND=done")
		return cmd
	}
	s := testServer(t)
	cfg, err := cage.Load(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := runMaintenanceScriptWith(context.Background(), s.configPath, cfg, ":", maintenanceOptions{desktopApp: true, check: true}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(limit, "desktop-app-check") {
		t.Fatalf("not the check's unit: %s", limit)
	}
	for _, held := range []int{hostToolsPort, maintenancePort} {
		if strings.HasPrefix(forward, fmt.Sprintf("127.0.0.1:%d:", held)) {
			t.Fatalf("the check asks for port %d, which the environment holds: %s", held, forward)
		}
	}
}

// The versions come from the check's standard output alone; its
// diagnostics, written from several goroutines, are kept whole beside them
// for the failure.
func TestUpdateCheckKeepsTheTwoStreamsApart(t *testing.T) {
	installed, latest, text := readUpdateCheck("CAGE_INSTALLED 1.0\nCAGE_LATEST 1.1", "CAGE_LATEST 9.9\nE: Failed to fetch\n")
	if installed != "1.0" || latest != "1.1" {
		t.Fatalf("versions %q %q", installed, latest)
	}
	if text != "CAGE_INSTALLED 1.0\nCAGE_LATEST 1.1\nCAGE_LATEST 9.9\nE: Failed to fetch\n" || lastErrorLine(text) != "E: Failed to fetch" {
		t.Fatalf("failure text %q", text)
	}
	var diagnostics checkDiagnostics
	var wg sync.WaitGroup
	for writer := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for line := range 200 {
				_, _ = fmt.Fprintf(&diagnostics, "writer %d line %d\n", writer, line)
			}
		}()
	}
	wg.Wait()
	lines := strings.Split(strings.TrimSuffix(diagnostics.String(), "\n"), "\n")
	if len(lines) != 8*200 {
		t.Fatalf("%d lines of %d", len(lines), 8*200)
	}
	for _, line := range lines {
		if !strings.HasPrefix(line, "writer ") || strings.Count(line, "line") != 1 {
			t.Fatalf("mixed line %q", line)
		}
	}
}

// The repair reinstalls: the variable reaches each source's install step.
func TestDesktopAppRepairReinstalls(t *testing.T) {
	if strings.Count(linuxAppInstall, "${app_reinstall:+--reinstall}") != 2 || !strings.Contains(linuxAppInstall, "-z ${app_reinstall:-} && -n $release_in_use") {
		t.Fatal("修复 does not put the files in place again")
	}
	if !strings.Contains(linuxAptLatest, "Dir::State::Lists=$temporary/lists") || !strings.Contains(linuxAppCheck, "apt_latest ") {
		t.Fatal("the check reads APT into the system's lists")
	}
}
