package workbench

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// Desktop and its account's browser fill one display. What runs there already
// only comes to the front: nothing starts, no route is checked and the
// account's record stays. What does not run opens as before.
func TestRunningAccountWindowsComeToTheFront(t *testing.T) {
	s := testServer(t)
	id := strings.Repeat("a", 24)
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{
		{ID: id, Number: 2, Source: "managed", Label: "工作", Email: "work@example.test", Status: "ready", BrowserProfile: true, BrowserInstanceID: id, DesktopInstanceID: id},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	var opened []string
	s.desktopAction = func(_ context.Context, _ string, _ claudeAccount, action string) error {
		opened = append(opened, action)
		return nil
	}
	s.accountBrowserSend = func(_ context.Context, _ claudeAccount, address string, _ bool) error {
		opened = append(opened, "send "+address)
		return nil
	}
	said, asked := "", ""
	var broken error
	s.accountWindowRun = func(_ context.Context, script string) ([]byte, error) {
		asked = script
		return []byte(said), broken
	}
	for _, tc := range []struct {
		name, action, said string
		broken             error
		reason, raw        string // of the failure
		opens              string
	}{
		{name: "Desktop behind the browser", action: "start", said: "front\n"},
		{name: "browser behind Desktop", action: "browser", said: "front\n"},
		{name: "Desktop does not run", action: "start", opens: "start"},
		{name: "browser is not open", action: "browser", opens: "browser,send "},
		{name: "browser closed meanwhile", action: "browser", said: "absent\n", opens: "browser,send "},
		{name: "the environment did not answer", action: "start", broken: errors.New("connection lost"), opens: "start"},
		{name: "Desktop shows no window", action: "start", said: "absent\n", reason: errAccountDesktopNoWindow.Reason},
		{name: "Desktop stays behind", action: "start", said: "behind\n", reason: errAccountDesktopBehind.Reason},
		{name: "browser stays behind", action: "browser", said: "behind\n", reason: errAccountBrowserBehind.Reason},
		{name: "the display cannot be reached", action: "start", said: "Traceback (most recent call last):\nXlib.error.DisplayConnectionError: Can't connect to display \":101\"\nfailed\n",
			reason: "原因未识别", raw: "Can't connect to display"},
		// A page of its own always opens.
		{name: "exit IP", action: "browser-ip", said: "front\n", opens: "browser,send " + accountBrowserIPPage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opened, asked, said, broken = nil, "", tc.said, tc.broken
			if w := request(s, "POST", "/api/desktop-instances/"+id+"/"+tc.action, s.origin, "{}", true); w.Code != http.StatusOK && w.Code != http.StatusAccepted {
				t.Fatal(w.Code, w.Body.String())
			}
			job := awaitJobIdle(t, &s.jobs)
			if got := strings.Join(opened, ","); got != tc.opens {
				t.Fatalf("opened %q, want %q", got, tc.opens)
			}
			window := map[string]string{"start": "desktop", "browser": "browser"}[tc.action]
			if window == "" != (asked == "") || window != "" && asked != accountWindowScript(id, window) {
				t.Fatalf("asked the environment for %q", asked)
			}
			if tc.reason == "" {
				if job.Error != "" {
					t.Fatal(job.Error)
				}
				return
			}
			lead := "打开 Claude Desktop 失败"
			if window == "browser" {
				lead = "打开账号浏览器失败"
			}
			f := job.Failure
			if f == nil || f.Lead != lead || f.Reason != tc.reason || !strings.Contains(f.Raw, tc.raw) || f.Next == "" ||
				f.Account == nil || *f.Account != (usererror.Account{Number: 2, Label: "工作"}) {
				t.Fatalf("%+v", f)
			}
		})
	}
}

// A Desktop that runs without a browser keeps its record: its browser is
// registered where it starts.
func TestBringingDesktopForwardRegistersNoBrowser(t *testing.T) {
	s := testServer(t)
	id, other := strings.Repeat("a", 24), strings.Repeat("b", 24)
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{
		{ID: id, Source: "managed", Status: "ready", DesktopInstanceID: id}, {ID: other, Source: "managed", Status: "ready"},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	s.desktopAction = func(context.Context, string, claudeAccount, string) error { return nil }
	for _, said := range []string{"front\n", ""} {
		s.accountWindowRun = func(context.Context, string) ([]byte, error) { return []byte(said), nil }
		if w := request(s, "POST", "/api/desktop-instances/"+id+"/start", s.origin, "{}", true); w.Code != http.StatusOK && w.Code != http.StatusAccepted {
			t.Fatal(w.Code, w.Body.String())
		}
		if job := awaitJobIdle(t, &s.jobs); job.Error != "" {
			t.Fatal(job.Error)
		}
		list, err := s.loadClaudeAccounts()
		if a := list.find(id); err != nil || a == nil || a.BrowserProfile != (said == "") {
			t.Fatalf("after %q: %+v %v", said, a, err)
		}
	}
}

// The script looks at a display that runs Desktop only, for the browser's
// window only where one is open, and enters the unit as the workspace user.
func TestAccountWindowScriptRunsInsideTheUnit(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	id := strings.Repeat("c", 24)
	run := filepath.ToSlash(t.TempDir())
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(run, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Functions in place of the guest's programs: sudo prints what it runs.
	stubs := "HOME=/guest\nsystemctl() { if [ \"$1\" = is-active ]; then test -f " + run + "/active; else cat " + run + "/main-pid; fi; }\n" +
		"sudo() { cat >/dev/null; printf '%s\\n' \"$*\"; test ! -f " + run + "/broken; }\n"
	bring := func(window string) string {
		t.Helper()
		script := strings.ReplaceAll(accountWindowScript(id, window), "/run/desktop-"+id, run)
		cmd := exec.Command(bash, "--noprofile", "--norc", "-s")
		cmd.Stdin = strings.NewReader(stubs + "main() {\n" + script + "}\nmain\n")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v %s", window, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	nothing := func(what string, windows ...string) {
		t.Helper()
		for _, window := range windows {
			if got := bring(window); got != "" {
				t.Fatalf("%s: %s asked for: %s", what, window, got)
			}
		}
	}
	write("main-pid", "4242\n")
	nothing("not running", "desktop", "browser")
	write("active", "")
	nothing("no window of the browser", "browser")
	enter := func(window string) {
		t.Helper()
		got := bring(window)
		if !strings.HasPrefix(got, "-n nsenter --target 4242 --mount --net --setuid ") ||
			!strings.HasSuffix(got, "/usr/bin/python3 -I - "+window+" "+run+" /guest/.local/share/desktop-profiles/"+id) {
			t.Fatalf("%s: %s", window, got)
		}
	}
	enter("desktop")
	write("browser-window", "")
	enter("browser")
	write("browser-only", "")
	nothing("the browser alone", "desktop", "browser")
	if err := os.Remove(filepath.Join(run, "browser-only")); err != nil {
		t.Fatal(err)
	}
	// A failure in there is told by the last word, not by the exit status.
	write("broken", "")
	if got := bring("desktop"); !strings.HasSuffix(got, "\nfailed") {
		t.Fatal(got)
	}
	write("main-pid", "0\n")
	nothing("no process", "desktop", "browser")
}

// Desktop hides its window when it is closed there (Ctrl+W) and runs on. The
// environment is asked whether it did, and an opening of the running default
// Desktop brings the window back: it reads no key and prepares nothing.
func TestRunningDefaultDesktopShowsItsWindowAgain(t *testing.T) {
	s := testServer(t)
	id := strings.Repeat("a", 24)
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{{ID: id, Number: 2, Source: "managed", Status: "ready", DesktopInstanceID: id}}}); err != nil {
		t.Fatal(err)
	}
	s.desktopDisplayUpdate = func(bool) error { return nil }
	said, asked := "", ""
	var broken error
	s.accountWindowRun = func(_ context.Context, script string) ([]byte, error) {
		asked = script
		return []byte(said), broken
	}
	window := func(path string, code int) string {
		t.Helper()
		asked = ""
		w := request(s, "GET", path, s.origin, "", true)
		if w.Code != code {
			t.Fatal(path, w.Code, w.Body.String())
		}
		return strings.TrimSpace(w.Body.String())
	}
	window("/api/claude-desktop/window", http.StatusConflict)
	if asked != "" {
		t.Fatal("a stopped environment was asked")
	}
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	for path, display := range map[string]string{"/api/claude-desktop/window": "default", "/api/desktop-instances/" + id + "/window": id} {
		for _, tc := range []struct {
			said   string
			broken error
			want   string
		}{{"hidden\n", nil, `{"hidden":true}`}, {"shown\n", nil, `{"hidden":false}`}, {"", nil, `{"hidden":false}`},
			{"Traceback\nfailed\n", nil, `{"hidden":false}`}, {"", errors.New("connection lost"), `{"hidden":false}`}} {
			said, broken = tc.said, tc.broken
			if got := window(path, http.StatusOK); got != tc.want || asked != accountWindowScript(display, "hidden") {
				t.Fatalf("%s said %q: %s", path, tc.said, got)
			}
		}
	}
	broken = nil
	start := func() *usererror.Failure {
		t.Helper()
		asked = ""
		if w := request(s, "POST", "/api/claude-desktop/start", s.origin, "{}", true); w.Code != http.StatusOK && w.Code != http.StatusAccepted {
			t.Fatal(w.Code, w.Body.String())
		}
		job := awaitJobIdle(t, &s.jobs)
		if asked != accountWindowScript("default", "desktop") {
			t.Fatalf("asked the environment for %q", asked)
		}
		if (job.Error == "") != (job.Failure == nil) {
			t.Fatalf("%+v", job)
		}
		return job.Failure
	}
	said = "front\n"
	if f := start(); f != nil {
		t.Fatalf("%+v", f)
	}
	for word, want := range map[string]*usererror.Failure{"absent": errAccountDesktopNoWindow, "behind": errAccountDesktopBehind} {
		said = word + "\n"
		if f := start(); f == nil || f.Lead != want.Lead || f.Reason != want.Reason || f.Next == "" || f.Account != nil {
			t.Fatalf("%s: %+v", word, f)
		}
	}
	// Another operation: in three parts, as for a numbered Desktop.
	release := make(chan struct{})
	if _, err := s.submitJob("settings", func() error { <-release; return nil }); err != nil {
		t.Fatal(err)
	}
	busy := request(s, "POST", "/api/claude-desktop/start", s.origin, "{}", true)
	close(release)
	if f := replyFailure(t, busy); busy.Code != http.StatusConflict || f.Reason != errAccountDesktopBusy.Reason || f.Account != nil {
		t.Fatalf("%d %+v", busy.Code, f)
	}
	awaitJobIdle(t, &s.jobs)
}

// Only a Desktop that runs and unlocked its login is looked at.
func TestDefaultDesktopWindowScript(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	run := filepath.ToSlash(t.TempDir())
	ask := func(states string, ready bool) string {
		t.Helper()
		_ = os.Remove(filepath.Join(run, "keyring-ready"))
		if ready {
			if err := os.WriteFile(filepath.Join(run, "keyring-ready"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		script := strings.NewReplacer("/run/desktop-session", run, "/usr/bin/python3", "python").Replace(accountWindowScript("default", "desktop"))
		cmd := exec.Command(bash, "--noprofile", "--norc", "-s")
		cmd.Stdin = strings.NewReader("systemctl() { [ \"$3\" = desktop-session.service ] && " + states + "; }\n" +
			"python() { cat >/dev/null; printf 'python %s\\n' \"$*\"; test ! -f " + run + "/broken; }\nmain() {\n" + script + "}\nmain\n")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if got := ask("false", true); got != "" {
		t.Fatal("not running: " + got)
	}
	if got := ask("true", false); got != "" {
		t.Fatal("login not unlocked: " + got)
	}
	if got := ask("true", true); got != "python -I - desktop" {
		t.Fatal(got)
	}
	if err := os.WriteFile(filepath.Join(run, "broken"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ask("true", true); got != "python -I - desktop\nfailed" {
		t.Fatal(got)
	}
}

// linux-desktop-visibility.py on a stand-in display, whose window manager
// answers as each case says. Time stands still but for what the script waits.
func TestBringForwardOnASharedDisplay(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	probe := `
import contextlib, json, os, subprocess, sys, tempfile, types, unittest
from pathlib import Path, PurePosixPath
from unittest import mock

class XError(Exception): pass
X = types.SimpleNamespace(AnyPropertyType=0, CurrentTime=0, PropertyChangeMask=1, SubstructureRedirectMask=2, SubstructureNotifyMask=4, IsViewable=2)
class Message:
    def __init__(self, window, client_type, data): self.window, self.client_type, self.data = window, client_type, data

class Screen:
    """The X server and the window manager. windows: id -> (program, the id it
    is a dialog of). answers: what the active window becomes, one entry for
    each wait after a request."""
    def __init__(self, windows, stacking, active=0, answers=()):
        self.windows, self.stacking, self.active, self.answers = windows, stacking, active, list(answers)
        self.asked, self.subscribed, self.now, self.closed = [], False, 0.0, False
        self.on_sleep, self.minimized = lambda: None, []
    def sleep(self, seconds):
        self.now += seconds
        self.on_sleep()
    def select(self, readers, _write, _error, timeout):
        if self.asked and self.answers:
            assert self.subscribed, 'the change would be missed'
            self.active = self.answers.pop(0)
            return readers, [], []
        self.now += timeout
        return [], [], []

class Window:
    def __init__(self, screen, wid): self.screen, self.id = screen, wid
    def get_full_property(self, name, _type):
        if self.id == 0:
            value = {'_NET_CLIENT_LIST_STACKING': self.screen.stacking, '_NET_ACTIVE_WINDOW': [self.screen.active]}.get(name)
            return None if value is None else types.SimpleNamespace(value=value)
        if self.id not in self.screen.windows: raise XError()
        return types.SimpleNamespace(value=[self.id])
    def get_wm_transient_for(self):
        parent = self.screen.windows[self.id][1]
        return Window(self.screen, parent) if parent else None
    def get_attributes(self): return types.SimpleNamespace(map_state=0 if self.id in self.screen.minimized else X.IsViewable)
    def map(self): self.screen.stacking = [*self.screen.stacking, self.id]
    def change_attributes(self, event_mask): self.screen.subscribed = event_mask == X.PropertyChangeMask
    def send_event(self, event, event_mask):
        assert event.client_type == '_NET_ACTIVE_WINDOW' and event_mask == 6
        self.screen.asked.append(getattr(event.window, 'id', event.window))

class Connection:
    def __init__(self, screen): self.s = screen
    def screen(self): return types.SimpleNamespace(root=Window(self.s, 0))
    def intern_atom(self, name): return name
    def create_resource_object(self, _kind, wid): return Window(self.s, wid)
    def pending_events(self): return 0
    def sync(self): pass
    def close(self): self.s.closed = True

xlib = types.ModuleType('Xlib')
xlib.X, xlib.error = X, types.SimpleNamespace(XError=XError)
xlib.protocol = types.SimpleNamespace(event=types.SimpleNamespace(ClientMessage=Message))
xlib.display = types.SimpleNamespace()
fcntl = types.SimpleNamespace(flock=lambda *_: None, LOCK_EX=2)
sys.modules.update({'Xlib': xlib, 'fcntl': fcntl})
# The default Desktop's folders, in a place of the test's.
default = tempfile.TemporaryDirectory()
SESSION, HOME = Path(default.name, 'run').as_posix(), Path(default.name, 'home')
ns = {'__name__': 'bring_forward_test'}
exec(compile(sys.stdin.read().replace('/run/desktop-session', SESSION), 'linux-desktop-visibility.py', 'exec'), ns)
DESKTOP, CHROMIUM = '/usr/lib/claude-desktop/claude-desktop', '/usr/lib/chromium/chromium'

class BringForward(unittest.TestCase):
    def run_on(self, screen, name, lock='guest-77', second=None, exe=DESKTOP, numbered=True, saved=None):
        """second(): the second start, once it is asked for. saved: the
        windows put away while nobody viewed the default Desktop's display."""
        self.started, self.ended = [], []
        def popen(argv, **how):
            self.started.append((argv, how))
            return second()
        def killpg(pid, sig): self.ended.append((pid, sig))
        def readlink(path):
            self.assertEqual(Path(path), self.data / 'SingletonLock')
            if lock is None: raise FileNotFoundError(path)
            return lock
        class Proc(type(Path())):
            def resolve(self, strict=False):
                return PurePosixPath(exe) if self.as_posix() == '/proc/77/exe' else self
        def owner(window, _pid, program):
            if window.id not in screen.windows: raise XError()
            return [1, '1'] if program(screen.windows[window.id][0]) else None
        xlib.display.Display = lambda: Connection(screen)
        with tempfile.TemporaryDirectory() as folder, contextlib.ExitStack() as stack:
            self.runtime, self.profile = Path(folder, 'run'), Path(folder, 'profile')
            self.data, place = self.profile / 'data', (self.runtime, self.profile)
            if not numbered:
                self.runtime, self.data, place = Path(SESSION), HOME / '.config/Claude', ()
            self.runtime.mkdir(exist_ok=True)
            if numbered:
                (self.runtime / 'display').write_text('101\n')
            else:
                (self.runtime / 'keyring-ready').touch()
            if saved is not None:
                (self.runtime / 'hidden-windows.json').write_text(json.dumps(saved))
            (self.runtime / 'bus-address').write_text('unix:path=/tmp/dbus-1')
            stack.enter_context(mock.patch.dict(os.environ, {'CLAUDE_CONFIG_DIR': 'x', 'HOME': str(HOME), 'USERPROFILE': str(HOME)}))
            stack.enter_context(mock.patch.object(os, 'readlink', readlink))
            stack.enter_context(mock.patch.object(os, 'killpg', killpg, create=True))
            stack.enter_context(mock.patch.dict(ns, {
                'owner': owner, 'Path': Proc, 'signal': types.SimpleNamespace(SIGKILL=9), 'select': types.SimpleNamespace(select=screen.select),
                'time': types.SimpleNamespace(monotonic=lambda: screen.now, sleep=screen.sleep),
                'subprocess': types.SimpleNamespace(Popen=popen, DEVNULL=subprocess.DEVNULL, TimeoutExpired=subprocess.TimeoutExpired)}))
            said = ns['window_hidden'](*place) if name == 'hidden' else ns['bring_forward'](name, *place)
            self.assertTrue(screen.closed)
            return said

    def test_either_window_comes_before_the_other(self):
        windows = {1: (DESKTOP, 0), 2: (CHROMIUM, 0), 3: (CHROMIUM, 0)}
        # The window manager clears the active window between the two.
        screen = Screen(windows, [1, 2, 3], active=3, answers=[0, 1])
        self.assertEqual(self.run_on(screen, 'desktop'), 'front')
        self.assertEqual(screen.asked, [1])
        screen = Screen(windows, [3, 2, 1], active=1, answers=[0, 2])
        self.assertEqual(self.run_on(screen, 'browser'), 'front')
        self.assertEqual(screen.asked, [2], 'not the topmost window of the browser')
        self.assertEqual(self.started, [])

    def test_a_window_the_manager_leaves_behind_is_no_success(self):
        screen = Screen({1: (DESKTOP, 0), 2: (CHROMIUM, 0)}, [1, 2], active=2, answers=[0, 2])
        self.assertEqual(self.run_on(screen, 'desktop'), 'behind')
        self.assertEqual(screen.now, 3)

    def test_a_dialog_of_the_window_has_the_focus(self):
        for program in (DESKTOP, '/usr/libexec/xdg-desktop-portal-gtk'):
            screen = Screen({1: (DESKTOP, 0), 2: (CHROMIUM, 0), 4: (program, 1)}, [1, 4, 2], active=2, answers=[4])
            self.assertEqual(self.run_on(screen, 'desktop'), 'front')
        screen = Screen({1: (DESKTOP, 0), 2: (CHROMIUM, 0), 4: ('/usr/bin/other', 2)}, [1, 2, 4], active=4, answers=[4])
        self.assertEqual(self.run_on(screen, 'desktop'), 'behind')

    def test_a_window_that_went_meanwhile_is_passed_over(self):
        screen = Screen({1: (DESKTOP, 0), 2: (CHROMIUM, 0)}, [1, 2, 9], active=9, answers=[1])
        self.assertEqual(self.run_on(screen, 'desktop'), 'front')

    def test_a_hidden_desktop_is_asked_to_show_its_window(self):
        screen = Screen({2: (CHROMIUM, 0)}, [2], active=2, answers=[1])
        def show():
            screen.windows[1] = (DESKTOP, 0)
            screen.stacking = [2, 1]
        def second():
            screen.on_sleep = show
            return mock.Mock(pid=88)
        self.assertEqual(self.run_on(screen, 'desktop', second=second), 'front')
        (argv, how), = self.started
        self.assertEqual(argv, [DESKTOP, f'--user-data-dir={self.profile / "data"}'])
        self.assertEqual({key: how['env'][key] for key in ('DISPLAY', 'HOME', 'XDG_RUNTIME_DIR', 'DBUS_SESSION_BUS_ADDRESS')},
                         {'DISPLAY': ':101', 'HOME': str(self.profile / 'home'), 'XDG_RUNTIME_DIR': str(self.runtime), 'DBUS_SESSION_BUS_ADDRESS': 'unix:path=/tmp/dbus-1'})
        self.assertNotIn('CLAUDE_CONFIG_DIR', how['env'])
        self.assertTrue(how['start_new_session'])
        self.assertEqual(self.ended, [])

    def test_a_second_start_that_hangs_ends(self):
        child = mock.Mock(pid=88)
        child.wait.side_effect = [subprocess.TimeoutExpired('second', 3), None]
        screen = Screen({2: (CHROMIUM, 0)}, [2], active=2)
        self.assertEqual(self.run_on(screen, 'desktop', second=lambda: child), 'absent')
        self.assertEqual(self.ended, [(88, 9)])
        # With the wait for it, well before the 20 s after which Chromium's
        # lock would pass to the second start.
        self.assertAlmostEqual(screen.now, 10, delta=.2)

    def test_only_a_running_desktop_is_started_again(self):
        for how in ({'lock': None}, {'lock': 'guest-77', 'exe': '/usr/bin/other'}, {'lock': 'guest-'}):
            screen = Screen({2: (CHROMIUM, 0)}, [2], active=2)
            self.assertEqual(self.run_on(screen, 'desktop', **how), 'absent')
            self.assertEqual(self.started, [])

    def test_the_browser_is_never_started_here(self):
        screen = Screen({1: (DESKTOP, 0)}, [1], active=1)
        self.assertEqual(self.run_on(screen, 'browser'), 'absent')
        self.assertEqual((self.started, screen.now), ([], 0))

    def test_the_default_desktop_shows_its_window_again(self):
        screen = Screen({}, [], answers=[1])
        def show():
            screen.windows[1] = (DESKTOP, 0)
            screen.stacking = [1]
        def second():
            screen.on_sleep = show
            return mock.Mock(pid=88)
        self.assertEqual(self.run_on(screen, 'desktop', second=second, numbered=False), 'front')
        (argv, how), = self.started
        self.assertEqual(argv, [DESKTOP, f'--user-data-dir={HOME / ".config/Claude"}'])
        self.assertEqual({key: how['env'][key] for key in ('DISPLAY', 'HOME', 'XDG_RUNTIME_DIR', 'DBUS_SESSION_BUS_ADDRESS')},
                         {'DISPLAY': ':78', 'HOME': str(HOME), 'XDG_RUNTIME_DIR': str(Path(SESSION)), 'DBUS_SESSION_BUS_ADDRESS': 'unix:path=/tmp/dbus-1'})

    def test_a_window_put_away_without_a_viewer_needs_no_second_start(self):
        screen = Screen({1: (DESKTOP, 0)}, [], answers=[1])
        self.assertEqual(self.run_on(screen, 'desktop', numbered=False, saved={'windows': {'1': [1, '1']}, 'active': 1}), 'front')
        self.assertEqual(self.started, [])
        self.assertFalse(Path(SESSION, 'hidden-windows.json').exists())

    def test_only_a_running_desktop_without_a_window_is_hidden(self):
        for numbered in (True, False):
            for name, screen, how, hidden in (
                ('its window shows', Screen({1: (DESKTOP, 0)}, [1]), {}, False),
                ('it closed its window', Screen({}, []), {}, True),
                ('only another program shows', Screen({2: (CHROMIUM, 0)}, [2]), {}, True),
                ('it runs no longer', Screen({}, []), {'lock': None}, False),
                ('another program holds its data', Screen({}, []), {'exe': '/usr/bin/other'}, False),
            ):
                with self.subTest(name, numbered=numbered):
                    self.assertEqual(self.run_on(screen, 'hidden', numbered=numbered, **how), hidden)
                    self.assertEqual((self.started, screen.asked), ([], []), 'it only looks')
        minimized = Screen({1: (DESKTOP, 0)}, [1])
        minimized.minimized = [1]
        self.assertTrue(self.run_on(minimized, 'hidden'))
        # A window on its way, and one nobody views.
        late = Screen({1: (DESKTOP, 0)}, [])
        late.on_sleep = lambda: late.stacking.append(1)
        self.assertFalse(self.run_on(late, 'hidden'))
        away = Screen({1: (DESKTOP, 0)}, [])
        self.assertFalse(self.run_on(away, 'hidden', numbered=False, saved={'windows': {'1': [1, '1']}, 'active': 1}))
        os.unlink(Path(SESSION, 'hidden-windows.json'))

unittest.main(argv=['bring-forward'])
`
	cmd := exec.Command(python, "-I", "-c", probe)
	cmd.Stdin = strings.NewReader(linuxDesktopVisibility)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
}
