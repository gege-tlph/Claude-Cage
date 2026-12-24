//go:build !windows

package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// claudeOpenScript is the claude:// handler the launcher writes in a display.
func claudeOpenScript(t *testing.T) string {
	t.Helper()
	_, rest, ok := strings.Cut(linuxAccountDesktop, "cat > \"$opener/claude-open\" <<'OPEN'\n")
	script, _, end := strings.Cut(rest, "\nOPEN\n")
	if !ok || !end {
		t.Fatal("linux-account-desktop.sh installs no claude-open")
	}
	return script
}

// The default Desktop's sign-in page opens in an account browser's display;
// its callback goes back to that Desktop, once, and only while the mark of
// that page is fresh. Any other callback is for the display's own Desktop.
func TestClaudeOpenReturnsTheDefaultDesktopSignIn(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh unavailable")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	for name, body := range map[string]string{
		"claude-open": claudeOpenScript(t),
		"sudo":        "#!/bin/sh\nprintf 'default %s %s\\n' \"$(cat)\" \"$*\" >> \"$LOG\"\nexit \"${HANDOFF:-0}\"\n",
		"desktop":     "#!/bin/sh\nprintf 'own %s\\n' \"$*\" >> \"$LOG\"\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mark := filepath.Join(dir, "desktop-return")
	const callback = "claude://login?code=1"
	for _, tc := range []struct {
		name, url, handoff, want string
		age                      time.Duration // of the mark; negative: none
		kept                     bool
	}{
		{"marked", callback, "0", "default " + callback, time.Minute, false},
		{"not marked", callback, "0", "own --user-data-dir=x " + callback, -1, false},
		{"an old mark", callback, "0", "own --user-data-dir=x " + callback, time.Hour, true},
		{"the default Desktop is gone", callback, "1", "own --user-data-dir=x " + callback, time.Minute, true},
		{"not a callback", "https://example.org/", "0", "own --user-data-dir=x https://example.org/", time.Minute, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_ = os.Remove(log)
			_ = os.Remove(mark)
			if tc.age >= 0 {
				if err := os.WriteFile(mark, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				then := time.Now().Add(-tc.age)
				if err := os.Chtimes(mark, then, then); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(sh, filepath.Join(dir, "claude-open"), filepath.Join(dir, "desktop"), "--user-data-dir=x", tc.url)
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "LOG="+log, "HANDOFF="+tc.handoff, "XDG_RUNTIME_DIR="+dir)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			data, err := os.ReadFile(log)
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if err != nil || !strings.HasPrefix(lines[len(lines)-1], tc.want) {
				t.Fatalf("%v: %q, want %q", err, data, tc.want)
			}
			// The address is never an argument sudo records.
			if strings.HasPrefix(lines[0], "default") && strings.Count(lines[0], callback) != 1 {
				t.Fatalf("%q", lines[0])
			}
			if _, err := os.Stat(mark); (err == nil) != tc.kept {
				t.Fatalf("mark kept: %v", err == nil)
			}
		})
	}
}

// Desktop sends a sign-in email without opening a page. The link in it, opened
// in the browser of the account the default Desktop runs for, signs in there;
// the same link in any other browser, while that Desktop is signed in or
// another one that was opened waits for its first sign-in, and any other
// claude:// address never reach it.
func TestClaudeOpenReturnsTheEmailSignIn(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash unavailable")
	}
	const link = "claude://claude.ai/magic-link#code:dXNlcg=="
	a, b, card := strings.Repeat("a", 24), strings.Repeat("b", 24), strings.Repeat("d", 24)
	own, other, terminal, unsigned := strings.Repeat("1", 24), strings.Repeat("2", 24), strings.Repeat("f", 24), strings.Repeat("9", 24)
	account := func(id, desktop, browser string) claudeAccount {
		return claudeAccount{ID: id, Source: "managed", Email: id[:1] + "@example.org", Organization: "home", Status: "ready", DesktopInstanceID: desktop, BrowserProfile: browser != "", BrowserInstanceID: browser}
	}
	// Two accounts, each with a browser; the default Desktop is a's or b's.
	forA := claudeAccountList{TerminalBrowser: terminal, Accounts: []claudeAccount{account(a, "default", own), account(b, "", other)}}
	forB := claudeAccountList{TerminalBrowser: terminal, Accounts: []claudeAccount{account(a, "", own), account(b, "default", other)}}
	unbound := claudeAccountList{TerminalBrowser: terminal, Accounts: []claudeAccount{account(b, "", other)}}
	sole := claudeAccountList{TerminalBrowser: terminal, Accounts: []claudeAccount{account(a, "default", "")}}
	// The environment's default login is b's now, and its browser with it.
	joined := claudeAccountList{TerminalBrowser: terminal, Accounts: []claudeAccount{account(a, "default", ""), {ID: card, Source: "default", Email: "d@example.org", Organization: "home", Status: "ready"}}}
	// The same with the default Desktop of an earlier default login.
	replaced := claudeAccountList{TerminalBrowser: terminal, Accounts: []claudeAccount{
		{ID: a, Source: "default", Email: "a@example.org", Organization: "home", Status: "changed", DesktopInstanceID: "default"},
		{ID: card, Source: "default", Email: "d@example.org", Organization: "home", Status: "ready"}}}
	// A Desktop of no account yet, beside the default one.
	waiting := func(list claudeAccountList) claudeAccountList {
		list.PendingDesktop = unsigned
		return list
	}
	forAWaiting := waiting(forA)
	for _, tc := range []struct {
		name     string
		list     claudeAccountList  // when a page was last sent to the browser
		later    *claudeAccountList // when the instances were read after that
		browser  string             // the display the link opens in
		scope    string             // the account the default Desktop was started for
		url      string
		identity string // that Desktop's account.json
		desktop  bool   // the display runs a Desktop of its own
		opened   bool   // the Desktop of no account yet was opened
		gone     bool   // the default Desktop does not take the link
		returned bool
	}{
		{name: "the account's browser", list: forA, browser: own, scope: a, returned: true},
		{name: "the only account, in 普通终端's browser", list: sole, browser: terminal, scope: a, returned: true},
		{name: "no account yet, in 普通终端's browser", list: unbound, browser: terminal, returned: true},
		{name: "a query", list: forA, browser: own, scope: a, url: "claude://claude.ai/magic-link?code=1", returned: true},
		{name: "a final slash", list: forA, browser: own, scope: a, url: "claude://claude.ai/magic-link/#code", returned: true},
		{name: "signed out", list: forA, browser: own, scope: a, identity: `{"logged_in": false}`, returned: true},
		{name: "read again meanwhile", list: forA, later: &forA, browser: own, scope: a, returned: true},
		{name: "another Desktop was never opened", list: forAWaiting, later: &forAWaiting, browser: own, scope: a, returned: true},
		{name: "another Desktop has signed in", list: forA, later: &forA, browser: own, scope: a, opened: true, returned: true},

		{name: "another account's browser", list: forA, browser: other, scope: a},
		{name: "another account's browser, no account yet", list: unbound, browser: other},
		{name: "普通终端's browser of several accounts", list: forA, browser: terminal, scope: a},
		{name: "Desktop now runs for another account", list: forA, browser: own, scope: b},
		{name: "Desktop now runs for no account", list: forA, browser: own},
		{name: "Desktop now runs for an account", list: unbound, browser: terminal, scope: a},
		{name: "Desktop moved to another account", list: forA, later: &forB, browser: own, scope: a},
		{name: "the browser became another account's", list: sole, later: &joined, browser: terminal, scope: a},
		{name: "the browser is another default login's", list: replaced, browser: terminal, scope: a},
		{name: "another Desktop waits for its sign-in", list: forAWaiting, browser: own, scope: a, opened: true},
		{name: "another Desktop waits for its sign-in, no account yet", list: waiting(unbound), browser: terminal, opened: true},
		{name: "another Desktop was made and opened meanwhile", list: forA, later: &forAWaiting, browser: own, scope: a, opened: true},
		{name: "Desktop is signed in", list: unbound, browser: terminal, identity: `{"logged_in": true, "email": "a@example.org", "organization": "home"}`},
		{name: "the display's own Desktop", list: forA, browser: own, scope: a, desktop: true},
		{name: "Desktop is closed", list: forA, browser: own, scope: a, gone: true},
		{name: "another host", list: forA, browser: own, scope: a, url: "claude://claude.ai.example.org/magic-link#code"},
		{name: "a user name before the host", list: forA, browser: own, scope: a, url: "claude://claude.ai@example.org/magic-link#code"},
		{name: "another path", list: forA, browser: own, scope: a, url: "claude://claude.ai/chat/magic-link#code"},
		{name: "a longer path", list: forA, browser: own, scope: a, url: "claude://claude.ai/magic-link/../chat"},
		{name: "a longer name", list: forA, browser: own, scope: a, url: "claude://claude.ai/magic-links#code"},
		{name: "another sign-in", list: forA, browser: own, scope: a, url: "claude://login?code=1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.ToSlash(t.TempDir())
			write := func(path, body string, mode os.FileMode) {
				t.Helper()
				path = filepath.Join(dir, path)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), mode); err != nil {
					t.Fatal(err)
				}
			}
			here := strings.NewReplacer("/run/", dir+"/run/", accountBrowserOpener, dir+"/bin/opener").Replace
			write("bin/claude-open", here(claudeOpenScript(t))+"\n", 0o755)
			write("bin/opener", "#!/bin/sh\nprintf 'page %s %s\\n' \"$*\" \"$(cat)\" >> \"$LOG\"\n", 0o755)
			write("bin/sudo", "#!/bin/sh\nprintf 'default %s %s\\n' \"$(cat)\" \"$*\" >> \"$LOG\"\nexit \"$HANDOFF\"\n", 0o755)
			write("bin/desktop", "#!/bin/sh\nprintf 'own %s\\n' \"$*\" >> \"$LOG\"\n", 0o755)
			for _, id := range []string{own, other, terminal} {
				write("run/desktop-"+id+"/app-pid", "1\n", 0o600)
			}
			home := "profiles/" + tc.browser + "/home"
			write(home+"/.config/mimeapps.list", "", 0o600)
			if tc.opened {
				write("profiles/"+unsigned+"/launch.lock", "", 0o600)
			}
			run := "run/desktop-" + tc.browser
			if !tc.desktop {
				write(run+"/browser-only", "", 0o600)
			}
			if tc.scope != "" {
				write("run/systemd/system/desktop-session.service.d/account-scope", tc.scope+" shared default "+strings.Repeat("c", 64)+"\n", 0o644)
			}
			if tc.identity != "" {
				write("run/desktop-session/account.json", tc.identity, 0o600)
			}
			handoff := "0"
			if tc.gone {
				handoff = "1"
			}
			env := append(os.Environ(), "PATH="+dir+"/bin"+string(os.PathListSeparator)+os.Getenv("PATH"), "LOG="+dir+"/log", "HANDOFF="+handoff, "HOME="+dir+"/"+home, "XDG_RUNTIME_DIR="+dir+"/"+run)
			execute := func(input string, args ...string) {
				t.Helper()
				cmd := exec.Command(bash, args...)
				cmd.Env, cmd.Stdin = env, strings.NewReader(input)
				if out, err := cmd.CombinedOutput(); err != nil || len(out) != 0 {
					t.Fatalf("%v: %s", err, out)
				}
			}
			// A page opened in every browser, the one tested last.
			for _, id := range []string{own, other, terminal, tc.browser} {
				display, names := tc.list.defaultDesktopBrowser()
				execute("https://example.org/", "-c", here(accountBrowserCommand(id, false, display, names)))
			}
			if tc.later != nil {
				execute("", "-c", here(dropDesktopMarks(tc.later.defaultDesktopBrowser())))
			}
			url := tc.url
			if url == "" {
				url = link
			}
			execute("", dir+"/bin/claude-open", dir+"/bin/desktop", "--user-data-dir=x", url)
			data, err := os.ReadFile(filepath.Join(dir, "log"))
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) < 5 || lines[3] != "page --account-id "+tc.browser+" --stdin https://example.org/" {
				t.Fatalf("the pages: %q", lines)
			}
			switch lines = lines[4:]; {
			case tc.returned:
				if len(lines) != 1 || !strings.HasPrefix(lines[0], "default "+url+" ") || strings.Count(lines[0], url) != 1 {
					t.Fatalf("%q, want it in the default Desktop, on standard input", lines)
				}
			case tc.gone:
				if len(lines) != 2 || lines[1] != "own --user-data-dir=x "+url {
					t.Fatalf("%q, want it here when the default Desktop does not take it", lines)
				}
			case len(lines) != 1 || lines[0] != "own --user-data-dir=x "+url:
				t.Fatalf("%q, want it to stay here", lines)
			}
		})
	}
}
