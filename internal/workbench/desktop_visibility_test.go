package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBrowserVisibilityUsesGuestControllerAndIndependentDemand(t *testing.T) {
	s := testServer(t)
	s.ready = true
	changes := make(chan bool, 4)
	s.browserControl = browserClientForTest(t, s, browserTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost || r.URL.Path != "/visibility" {
			t.Errorf("unexpected browser visibility request: %s %s", r.Method, r.URL.Path)
		}
		var input struct {
			Visible bool `json:"visible"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
		}
		changes <- input.Visible
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
	}))
	desktop, err := s.desktopViews.acquire(func(bool) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer desktop()
	first, err := s.browserViews.acquire(s.changeBrowserVisibility)
	if err != nil {
		t.Fatal(err)
	}
	if !<-changes {
		t.Fatal("browser was not restored before viewing")
	}
	second, err := s.browserViews.acquire(s.changeBrowserVisibility)
	if err != nil {
		t.Fatal(err)
	}
	first()
	select {
	case <-changes:
		t.Fatal("one browser viewer hid another viewer's window")
	case <-time.After(600 * time.Millisecond):
	}
	second()
	select {
	case visible := <-changes:
		if visible {
			t.Fatal("browser stayed visible without its viewers")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Desktop viewing prevented the browser from hiding")
	}
}

func TestPhoneDesktopCloseReleasesOnlyPhoneDisplay(t *testing.T) {
	s := testServer(t)
	changes := make(chan bool, 4)
	update := func(show bool) error { changes <- show; return nil }
	computer, err := s.desktopViews.acquire(update)
	if err != nil {
		t.Fatal(err)
	}
	if !<-changes {
		t.Fatal("computer not shown")
	}
	phone, err := s.desktopViews.acquire(update)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	s.browserControl = browserClientForTest(t, s, browserTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/phone-desktop/close" {
			t.Fatalf("unexpected guest operation: %s", r.URL.Path)
		}
		closed = true
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	}))
	ctx, cancel := context.WithCancel(t.Context())
	b := &phoneSurfaceSession{id: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", ctx: ctx, cancel: cancel, stopEpoch: func() bool { return false },
		releaseDisplay: func() {
			if !closed {
				t.Error("display released before phone layout restored")
			}
			phone()
		}}
	s.phones.desktop.session = b
	s.phones.desktop.op.Lock()
	s.retirePhoneSurface(phoneDesktop, b)
	s.retirePhoneSurface(phoneDesktop, b)
	s.phones.desktop.op.Unlock()
	if !closed || b.releaseDisplay != nil || s.phones.desktop.session != nil {
		t.Fatal("phone display not retired")
	}
	select {
	case show := <-changes:
		t.Fatalf("phone close changed computer display to %t", show)
	case <-time.After(600 * time.Millisecond):
	}
	computer()
	select {
	case show := <-changes:
		if show {
			t.Fatal("last computer close did not hide")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("phone lease leaked")
	}
}

func TestDesktopViewsKeepAnotherViewerVisible(t *testing.T) {
	var demand displayViewDemand
	changes := make(chan bool, 4)
	update := func(show bool) error { changes <- show; return nil }
	first, err := demand.acquire(update)
	if err != nil {
		t.Fatal(err)
	}
	if !<-changes {
		t.Fatal("first viewer did not restore window")
	}
	second, err := demand.acquire(update)
	if err != nil {
		t.Fatal(err)
	}
	first()
	first()
	select {
	case show := <-changes:
		t.Fatalf("closing one viewer changed display to %t", show)
	case <-time.After(600 * time.Millisecond):
	}
	second()
	select {
	case show := <-changes:
		if show {
			t.Fatal("last viewer did not hide window")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("last viewer left display running")
	}
}

func TestDesktopNewViewerWaitsForPendingHide(t *testing.T) {
	var demand displayViewDemand
	hiding, finishHide := make(chan struct{}), make(chan struct{})
	cleanup := make(chan struct{})
	hides := 0
	update := func(show bool) error {
		if !show {
			hides++
			if hides == 1 {
				close(hiding)
				<-finishHide
			} else {
				close(cleanup)
			}
		}
		return nil
	}
	release, err := demand.acquire(update)
	if err != nil {
		t.Fatal(err)
	}
	release()
	<-hiding
	resumed := make(chan func(), 1)
	go func() { release, _ := demand.acquire(update); resumed <- release }()
	select {
	case <-resumed:
		close(finishHide)
		t.Fatal("new viewer resumed before old hide completed")
	case <-time.After(100 * time.Millisecond):
	}
	close(finishHide)
	release = <-resumed
	release()
	<-cleanup
}

func TestDesktopFailedRestoreReleasesItsViewer(t *testing.T) {
	var demand displayViewDemand
	if _, err := demand.acquire(func(bool) error { return errors.New("guest unavailable") }); err == nil {
		t.Fatal("failed restore accepted")
	}
	changes := make(chan bool, 4)
	release, err := demand.acquire(func(show bool) error { changes <- show; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if !<-changes {
		t.Fatal("restore was not retried")
	}
	release()
	select {
	case show := <-changes:
		if show {
			t.Fatal("failed restore retained a display lease")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("viewer leaked after failure")
	}
}

func TestAccountBrowserBackgroundWithTwoViewersAndOtherAccounts(t *testing.T) {
	s := testServer(t)
	firstID, secondID := strings.Repeat("a", 24), strings.Repeat("b", 24)
	type change struct {
		id    string
		shown bool
	}
	changes := make(chan change, 16)
	s.accountBrowserUpdate = func(id string, show bool) error {
		changes <- change{id, show}
		return nil
	}
	want := func(id string, show bool) {
		t.Helper()
		select {
		case got := <-changes:
			if got != (change{id, show}) {
				t.Fatalf("unexpected visibility change %+v", got)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("missing visibility change for %s, show=%v", id, show)
		}
	}
	view := func(id string) func() {
		release, err := s.acquireAccountBrowser(id)
		if err != nil {
			t.Fatal(err)
		}
		return release
	}
	one := view(firstID)
	want(firstID, true)
	two := view(firstID)
	one()
	s.observeAccountBrowser(secondID, 1)
	want(secondID, false)
	two()
	again := view(firstID)
	other := view(secondID)
	want(secondID, true)
	other()
	want(secondID, false)
	again()
	want(firstID, false)
}

// The script only touches a display that runs the browser without Desktop,
// restores only what it minimized, and reaches the display inside the unit.
func TestAccountBrowserVisibilityScriptRunsInsideTheUnit(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	id := strings.Repeat("c", 24)
	run := filepath.ToSlash(t.TempDir())
	// Functions in place of the guest's programs: sudo prints what it runs.
	stubs := "systemctl() { cat " + run + "/main-pid; }\nsudo() { cat >/dev/null; printf '%s\\n' \"$*\"; }\n"
	visibility := func(show bool) string {
		t.Helper()
		script := strings.ReplaceAll(accountBrowserVisibilityScript(id, show), "/run/desktop-"+id, run)
		// On standard input: the script is too long for a Windows argument.
		cmd := exec.Command(bash, "--noprofile", "--norc", "-s")
		cmd.Stdin = strings.NewReader(stubs + "main() {\n" + script + "}\nmain\n")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("show=%v: %v %s", show, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(run, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("main-pid", "4242\n")
	if got := visibility(false); got != "" {
		t.Fatalf("a display with Desktop was changed: %s", got)
	}
	write("browser-only", "")
	enter := "-n nsenter --target 4242 --mount --net --setuid "
	if got := visibility(false); !strings.HasPrefix(got, enter) || !strings.HasSuffix(got, "/usr/bin/python3 -I - false "+run) {
		t.Fatalf("hide: %s", got)
	}
	if got := visibility(true); got != "" {
		t.Fatalf("restored with nothing minimized: %s", got)
	}
	write("hidden-windows.json", "{}")
	if got := visibility(true); !strings.HasPrefix(got, enter) || !strings.HasSuffix(got, "/usr/bin/python3 -I - true "+run) {
		t.Fatalf("show: %s", got)
	}
	write("main-pid", "0\n")
	if got := visibility(true); got != "" {
		t.Fatalf("ran without the unit: %s", got)
	}
}

func TestAccountBrowserMemoryPressureSkipsActiveAndRecentlyHidden(t *testing.T) {
	s := testServer(t)
	id := strings.Repeat("a", 24)
	s.accountBrowserUpdate = func(string, bool) error { return nil }
	release, err := s.acquireAccountBrowser(id)
	if err != nil {
		t.Fatal(err)
	}
	v := s.accountBrowserView(id)
	future := time.Now().Add(10 * time.Minute)
	if v.takeIdle(future) {
		t.Fatal("active display selected for reclaim")
	}
	release()
	if err := v.apply(s.accountVisibility(id, v)); err != nil {
		t.Fatal(err)
	}
	if v.takeIdle(time.Now()) {
		t.Fatal("short switch evicted the warm working set")
	}
	if !v.takeIdle(future) || v.takeIdle(future.Add(time.Hour)) {
		t.Fatal("an idle account should be trimmed once per hidden period")
	}
}

// Only a minimized browser-only display with at least 32 MiB of file cache
// beyond shared memory is asked to drop cache, and never to swap.
func TestIdleBrowserReclaimAsksOnlyForColdCache(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	id := strings.Repeat("d", 24)
	run, group := filepath.ToSlash(t.TempDir()), filepath.ToSlash(t.TempDir())
	script := strings.NewReplacer("/run/desktop-"+id, run, "/sys/fs/cgroup/system.slice/desktop-"+id+".service", group).Replace(idleBrowserReclaim(id))
	// sudo records what it would write.
	written := filepath.Join(t.TempDir(), "written")
	stubs := "sudo() { { printf '%s: ' \"$*\"; cat; } > '" + filepath.ToSlash(written) + "'; }\n"
	reclaim := func() string {
		t.Helper()
		os.Remove(written)
		out, err := exec.Command(bash, "--noprofile", "--norc", "-c", stubs+script).CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
		data, _ := os.ReadFile(written)
		return strings.TrimSpace(string(data))
	}
	write := func(dir, name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(group, "memory.reclaim", "")
	write(group, "memory.stat", "anon 1000\nfile 50331648\nshmem 16777216\n")
	write(run, "hidden-windows.json", "{}")
	if got := reclaim(); got != "" {
		t.Fatalf("a display with Desktop was trimmed: %s", got)
	}
	write(run, "browser-only", "")
	if got := reclaim(); got != "-n /usr/bin/tee "+group+"/memory.reclaim: 32M swappiness=0" {
		t.Fatalf("cold cache not trimmed: %q", got)
	}
	write(group, "memory.stat", "anon 1000\nfile 50331648\nshmem 16777217\n")
	if got := reclaim(); got != "" {
		t.Fatalf("trimmed under 32 MiB of cache: %s", got)
	}
}
