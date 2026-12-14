package workbench

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// startBlockingJob runs a job of kind until the returned release is called.
// The install runs its real run function with the maintenance stand-in, so
// its job holds the lock the way the real one does. Register
// t.Cleanup(s.jobs.close) first.
func startBlockingJob(t *testing.T, s *Server, kind string) (release func()) {
	t.Helper()
	started, done := make(chan struct{}), make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(done) }) }
	t.Cleanup(release)
	wait := func(ctx context.Context) error {
		close(started)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
			return nil
		}
	}
	run := func() error { return wait(s.operationContext()) }
	if kind == "claude-desktop-install" {
		s.claudeDesktopHooks = &claudeDesktopTestHooks{maintenance: func(ctx context.Context, _ string) error { return wait(ctx) }}
		run = func() error { return s.installClaudeDesktop(false) }
	}
	if _, err := s.submitJobWithInitiator(jobInitiatorDesktop, kind, run); err != nil {
		t.Fatal(err)
	}
	awaitJobSignal(t, started)
	return release
}

// During the Claude Desktop install the short operations of op_shared.go are
// admitted; during its update, the Desktop's opening and any other job they
// wait, as before. A sign-in stays exclusive during the install too.
func TestSharedOperationsRunBesideTheInstallOnly(t *testing.T) {
	for _, kind := range []string{"claude-desktop-install", "claude-desktop-update", "claude-desktop-start", "settings"} {
		t.Run(kind, func(t *testing.T) {
			install := kind == "claude-desktop-install"
			s, a, _ := groupFixture(t)
			saveGroupRequest(t, s, projectGroup{Name: "initial", Folders: []string{a}}, 200)
			account := strings.Repeat("c", 24)
			if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{{ID: account, Source: "managed", Label: "浏览器账号", Status: "pending", Enabled: true, BrowserProfile: true, DesktopInstanceID: account}}}); err != nil {
				t.Fatal(err)
			}
			missing := filepath.Join(t.TempDir(), "missing")
			other, _ := filepath.EvalSymlinks(t.TempDir())
			t.Cleanup(s.jobs.close)
			// With no job, such a sign-in is admitted (whatever it meets next).
			if w := request(s, "POST", "/api/terminals", s.origin, `{"kind":"claude","workspace":`+quoteJSON(a)+`,"claude_account_id":"`+account+`"}`, true); strings.TrimSpace(w.Body.String()) == errTerminalBusy.Error() {
				t.Fatalf("browser-profile sign-in refused with no job: %d %s", w.Code, w.Body)
			}
			startBlockingJob(t, s, kind)

			if got := s.tryLockShared(); got != install {
				t.Fatalf("tryLockShared = %v", got)
			} else if got {
				s.unlockShared()
			}
			if s.op.TryLock() {
				t.Fatal("an exclusive operation ran beside a job")
			}
			admitted := func(code int) int {
				if install {
					return code
				}
				return 409
			}
			// 重命名 (projects/save), 移除项目, 添加项目's open, 打开文件.
			saveGroupRequest(t, s, projectGroup{Workspace: a, Name: "renamed", Folders: []string{a}}, admitted(200))
			if w := request(s, "POST", "/api/projects/remove", s.origin, `{"workspace":`+quoteJSON(other)+`}`, true); w.Code != admitted(200) {
				t.Fatalf("remove: %d %s", w.Code, w.Body)
			}
			if w := request(s, "POST", "/api/projects/open", s.origin, `{"workspace":`+quoteJSON(missing)+`}`, true); w.Code != admitted(400) {
				t.Fatalf("open: %d %s", w.Code, w.Body)
			}
			if w := request(s, "POST", "/api/browser/editor", s.origin, `{"workspace":`+quoteJSON(missing)+`}`, true); w.Code != admitted(400) {
				t.Fatalf("editor: %d %s", w.Code, w.Body)
			}
			// 新建终端: past the lock it meets the stopped VM (not ready);
			// refused at the lock it is busy.
			terminal := func(body string) string {
				t.Helper()
				w := request(s, "POST", "/api/terminals", s.origin, body, true)
				if w.Code != 409 {
					t.Fatalf("terminal %s: %d %s", body, w.Code, w.Body)
				}
				return strings.TrimSpace(w.Body.String())
			}
			want := errTerminalBusy.Error()
			if install {
				want = errTerminalNotReady.Error()
			}
			if got := terminal(`{"kind":"shell","workspace":` + quoteJSON(a) + `}`); got != want {
				t.Fatalf("shell: %q, want %q", got, want)
			}
			// Sign-ins wait: 添加账号 (claude-login), and an account with its
			// own browser, whose sign-in rewrites the Desktop's files.
			if got := terminal(`{"kind":"claude-login","background_login":true}`); got != errTerminalBusy.Error() {
				t.Fatalf("claude-login: %q", got)
			}
			if got := terminal(`{"kind":"claude","workspace":` + quoteJSON(a) + `,"claude_account_id":"` + account + `"}`); got != errTerminalBusy.Error() {
				t.Fatalf("browser-profile sign-in: %q", got)
			}
			if s.jobs.snapshot().Kind != kind || !s.jobs.snapshot().Running {
				t.Fatalf("the job did not keep running: %+v", s.jobs.snapshot())
			}
		})
	}
}

func quoteJSON(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}

// A stop during the install cancels it, then waits for the install and for a
// shared operation in flight; while it waits no new shared operation starts.
func TestStopDuringTheInstallWaitsForSharedOperations(t *testing.T) {
	s := testServer(t)
	t.Cleanup(s.jobs.close)
	startBlockingJob(t, s, "claude-desktop-install")
	install := s.jobs.snapshot()
	if !s.tryLockShared() {
		t.Fatal("a shared operation could not start beside the install")
	}
	var mu sync.Mutex
	var order []string
	note := func(event string) {
		mu.Lock()
		order = append(order, event)
		mu.Unlock()
	}
	stopRan := make(chan struct{})
	if _, err := s.submitJob("stop", func() error {
		note("stop runs")
		close(stopRan)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// The install's context is canceled and its worker lets go; the stop's
	// worker then waits for the shared operation, as a writer.
	deadline := time.Now().Add(3 * time.Second)
	for s.op.TryRLock() {
		s.op.RUnlock()
		if time.Now().After(deadline) {
			t.Fatal("the stop never waited for the lock")
		}
		time.Sleep(time.Millisecond)
	}
	if !s.busyForShared() {
		t.Fatal("a pending stop let shared operations in")
	}
	select {
	case <-stopRan:
		t.Fatal("the stop ran beside a shared operation")
	case <-time.After(100 * time.Millisecond):
	}
	note("shared op ends")
	s.unlockShared()
	awaitJobSignal(t, stopRan)
	if state := awaitJobIdle(t, &s.jobs); state.Kind != "stop" || state.Error != "" {
		t.Fatalf("stop: %+v", state)
	}
	if previous, ok := s.jobs.find(install.ID); !ok || !previous.Canceled || previous.Error != "" {
		t.Fatalf("the install was not recorded canceled: %+v", previous)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(order, ",") != "shared op ends,stop runs" {
		t.Fatalf("order: %v", order)
	}
}

// What a shared operation reaches through operationContext, setMessage and
// jobs.execution() is not the install's: its context outlives the install,
// and its messages and output stay out of the install's progress and log.
// The install's own execution still reports.
func TestSharedOperationKeepsItsOwnContextAndLog(t *testing.T) {
	s := testServer(t)
	t.Cleanup(s.jobs.close)
	release := startBlockingJob(t, s, "claude-desktop-install")
	before := s.jobs.snapshot()
	if before.Message != "正在下载并安装 Claude Desktop…" || before.SetupProgress == nil || before.SetupProgress.Phase != desktopInstallPhase {
		t.Fatalf("the install's own execution did not report: %+v", before)
	}
	if !s.tryLockShared() {
		t.Fatal("no shared operation beside the install")
	}
	ctx := s.operationContext()
	s.setMessage("正在连接项目文件夹…")
	_, _ = s.jobs.execution().Write([]byte("shared operation output\n"))
	s.jobs.execution().setSetupProgress(&SetupProgress{Phase: "image", Label: "not the install's"})
	during := s.jobs.snapshot()
	if during.Message != before.Message || during.Stage != before.Stage || strings.Contains(during.Log, "shared operation output") ||
		during.SetupProgress == nil || during.SetupProgress.Phase != desktopInstallPhase {
		t.Fatalf("a shared operation wrote into the install: %+v", during)
	}
	release()
	if state := awaitJobIdle(t, &s.jobs); state.Canceled || state.Error != "" {
		t.Fatalf("install: %+v", state)
	}
	if ctx.Err() != nil {
		t.Fatal("the shared operation's context ended with the install")
	}
	s.unlockShared()
	// An exclusive job's execution is reached as before.
	release = startBlockingJob(t, s, "settings")
	if s.operationContext() == ctx || s.jobs.execution().id != s.jobs.snapshot().ID {
		t.Fatal("an exclusive job's execution is no longer reached")
	}
	release()
	awaitJobIdle(t, &s.jobs)
}

// What used to wait in a blocking Lock() polls (waitOpLock): issued during the
// install it waits for the install's end without shutting the shared
// operations out, which a queued writer would.
func TestPollingWaiterDoesNotShutSharedOperations(t *testing.T) {
	s := testServer(t)
	t.Cleanup(s.jobs.close)
	release := startBlockingJob(t, s, "claude-desktop-install")
	released := make(chan struct{})
	go func() {
		s.releaseCLIProcess(&hostCLIUse{}) // a host CLI process ended
		close(released)
	}()
	waited := make(chan error, 1)
	go func() {
		err := s.waitOpLock(context.Background(), false)
		if err == nil {
			s.op.Unlock()
		}
		waited <- err
	}()
	for range 8 {
		time.Sleep(25 * time.Millisecond)
		if !s.tryLockShared() {
			t.Fatal("a polling waiter shut the shared operations out")
		}
		s.unlockShared()
	}
	select {
	case <-released:
		t.Fatal("an exclusive operation ran beside the install")
	case <-waited:
		t.Fatal("an exclusive operation ran beside the install")
	default:
	}
	release()
	awaitJobSignal(t, released)
	if err := <-waited; err != nil {
		t.Fatal(err)
	}
	// Given up when its context ends, with the context's cause.
	s.op.Lock()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	if err := s.waitOpLock(ctx, true); err == nil {
		t.Fatal("waitOpLock took a held lock")
	}
	s.op.Unlock()
}

// Closing a Claude Code terminal archives its session beside the install; it
// waits for the update, as for any other job, and then archives.
func TestClosingClaudeTerminalRunsBesideTheInstall(t *testing.T) {
	for _, kind := range []string{"claude-desktop-install", "claude-desktop-update"} {
		t.Run(kind, func(t *testing.T) {
			s, id, _ := metadataFixture(t)
			t.Cleanup(s.jobs.close)
			release := startBlockingJob(t, s, kind)
			done := make(chan error, 1)
			go func() { done <- s.setSessionArchived(id, true, nil) }()
			select {
			case err := <-done:
				if kind != "claude-desktop-install" {
					t.Fatalf("archived during %s: %v", kind, err)
				}
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(300 * time.Millisecond):
				if kind == "claude-desktop-install" {
					t.Fatal("closing waited for the install")
				}
				release()
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			record, err := s.mobileCLI.record(s.profile, id)
			if err != nil || !record.Archived {
				t.Fatal("not archived", record, err)
			}
			if kind == "claude-desktop-install" && !s.jobs.snapshot().Running {
				t.Fatal("the install did not keep running")
			}
		})
	}
}

// A session's 置顶 and 重命名 run beside the install (button audit, cage-6d
// 12-12), wait for nothing else and are refused during any other job, and
// one at a time with the other shared operations.
func TestSessionMetadataRunsBesideTheInstallOnly(t *testing.T) {
	for _, kind := range []string{"claude-desktop-install", "claude-desktop-update", "settings"} {
		t.Run(kind, func(t *testing.T) {
			s, id, _ := metadataFixture(t)
			t.Cleanup(s.jobs.close)
			startBlockingJob(t, s, kind)
			title, pinned := "安装时改名", true
			got, err := s.updateSessionMetadata(id, sessionMetadataInput{Title: &title, Pinned: &pinned}, nil)
			if kind != "claude-desktop-install" {
				if err != errTerminalBusy {
					t.Fatalf("during %s: %v", kind, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !got.Pinned {
				t.Fatalf("not saved: %+v", got.mobileSummary)
			}
			record, err := s.mobileCLI.record(s.profile, id)
			if err != nil || record.CustomTitle != title || !record.Pinned {
				t.Fatal("the record was not saved", record, err)
			}
			if !s.jobs.snapshot().Running {
				t.Fatal("the install did not keep running")
			}
			// Another shared operation holds its turn: this one is refused.
			if !s.tryLockShared() {
				t.Fatal("no shared turn")
			}
			_, err = s.updateSessionMetadata(id, sessionMetadataInput{Title: &title}, nil)
			s.unlockShared()
			if err != errTerminalBusy {
				t.Fatalf("beside another shared operation: %v", err)
			}
		})
	}
}

// The network monitor's tick needs the lock alone and so waits out the
// install; the Ferry watcher, heartbeat and cleanup still run meanwhile
// (Ferry audit 12-12 L7), and not during any other job.
func TestFerryWatcherRunsBesideTheInstall(t *testing.T) {
	previous := physicalProxyInterface
	physicalProxyInterface = func(context.Context) (string, error) { return "en0", nil }
	t.Cleanup(func() { physicalProxyInterface = previous })
	watched := func(s *Server) bool {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			s.ferryWatch.mu.Lock()
			done := !s.ferryWatch.next.IsZero()
			s.ferryWatch.mu.Unlock()
			if done {
				return true
			}
			time.Sleep(10 * time.Millisecond)
		}
		return false
	}
	for _, kind := range []string{"claude-desktop-install", "settings"} {
		s := testServer(t)
		t.Cleanup(s.jobs.close)
		release := startBlockingJob(t, s, kind)
		var skipped int
		s.runNetworkMonitorTick(context.Background(), &skipped)
		if got, want := watched(s), kind == "claude-desktop-install"; got != want {
			t.Errorf("%s: the Ferry watcher ran %v, want %v", kind, got, want)
		}
		release()
	}
}
