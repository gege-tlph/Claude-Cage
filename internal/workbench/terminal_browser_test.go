package workbench

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// replyFailure is the failure a refused request carries in three parts.
func replyFailure(t *testing.T, w *httptest.ResponseRecorder) usererror.Failure {
	t.Helper()
	var f usererror.Failure
	data, err := base64.RawURLEncoding.DecodeString(w.Header().Get("X-Cage-Failure"))
	if err != nil || json.Unmarshal(data, &f) != nil || f.Lead == "" || f.Reason == "" || f.Next == "" {
		t.Fatalf("no failure in three parts: %d %q %s", w.Code, w.Header().Get("X-Cage-Failure"), w.Body.String())
	}
	return f
}

// openFailure is why a sign-in page did not open: the request was refused, or
// the job it started failed.
func openFailure(t *testing.T, s *Server, w *httptest.ResponseRecorder) usererror.Failure {
	t.Helper()
	if w.Code != http.StatusOK {
		return replyFailure(t, w)
	}
	job := awaitJobIdle(t, &s.jobs)
	if job.Kind != "desktop-instance-browser" || job.Failure == nil || job.Failure.Lead == "" || job.Failure.Reason == "" || job.Failure.Next == "" {
		t.Fatalf("no failure in three parts: %+v", job)
	}
	return *job.Failure
}

// linkTestServer answers /take-link with the pages in links, each once, and
// records the display every page opens in.
func linkTestServer(t *testing.T) (s *Server, open func(link string) *httptest.ResponseRecorder, sent *[]string) {
	t.Helper()
	s = testServer(t)
	s.ready = true
	var link string
	guest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/take-link" {
			t.Errorf("the workbench browser was asked for %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(link))
	}))
	t.Cleanup(guest.Close)
	s.browserControl = localBrowserClient(t, s.lifetimeContext(), guest)
	t.Cleanup(s.browserControl.close)
	s.desktopAction = func(_ context.Context, instance string, a claudeAccount, action string) error {
		if action != "browser" || instance != a.BrowserInstanceID || !a.BrowserProfile {
			t.Errorf("%s %s with %+v", action, instance, a)
		}
		return nil
	}
	sent = &[]string{}
	s.accountBrowserSend = func(_ context.Context, a claudeAccount, _ string, desktop bool) error {
		to := a.BrowserInstanceID
		if a.ProxyNodeID != "" {
			to += " exit"
		}
		if a.DesktopDedicatedNetwork {
			to += " manual"
		}
		if desktop {
			to += " desktop"
		}
		*sent = append(*sent, to)
		return nil
	}
	return s, func(page string) *httptest.ResponseRecorder {
		link = page
		w := request(s, "POST", "/api/browser/account-link", s.origin, `{"id":"0f0e0d0c-0b0a-4908-8706-050403020100"}`, true)
		// The page opens in a job, which the reply does not wait for.
		awaitJobIdle(t, &s.jobs)
		return w
	}, sent
}

// 普通终端's browser opens without any account and keeps its display, and so
// its sign-ins, whatever happens to the 普通终端账号 card: it appears, gets an
// exit, loses it, is archived into an account of its own, or goes. Its row has
// the card's name as long as the card has no network of its own.
func TestTerminalBrowserOutlivesTheDefaultCard(t *testing.T) {
	s, open, sent := linkTestServer(t)
	plain := `{"url":"https://claude.ai/login"}`
	if w := open(plain); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body.String())
	}
	list, err := s.loadClaudeAccounts()
	if err != nil || !validClaudeID(list.TerminalBrowser) || len(list.Accounts) != 0 {
		t.Fatalf("%+v %v", list, err)
	}
	id, card, node := list.TerminalBrowser, strings.Repeat("d", 24), strings.Repeat("e", 24)
	row := func(label, account string) {
		t.Helper()
		list, err := s.loadClaudeAccounts()
		if err != nil {
			t.Fatal(err)
		}
		e := list.desktopEntry(id)
		if e.Label != label || e.AccountID != account || !e.TerminalBrowser || !e.BrowserProfile || !e.BrowserStandalone || e.Dedicated || e.ProxyNodeID != "" || list.TerminalBrowser != id {
			t.Fatalf("row %+v", e)
		}
		if w := open(plain); w.Code != http.StatusOK || (*sent)[len(*sent)-1] != id {
			t.Fatalf("a plain terminal's page: %d %s in %v", w.Code, w.Body.String(), *sent)
		}
	}
	row("普通终端", "")
	change := func(edit func(*claudeAccountList)) {
		t.Helper()
		list, err := s.loadClaudeAccounts()
		if err == nil {
			edit(&list)
			err = s.saveClaudeAccounts(list)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	change(func(l *claudeAccountList) {
		l.Accounts = []claudeAccount{{ID: card, Source: "default", Label: "工作", Email: "d@example.org", Status: "ready"}}
	})
	row("工作", card)
	// The card's 账号浏览器 button opens the same one.
	w := request(s, "POST", "/api/claude-account-browsers", s.origin, `{"account_id":"`+card+`"}`, true)
	var entry desktopEntry
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &entry) != nil || entry.ID != id {
		t.Fatal(w.Code, w.Body.String())
	}
	// With an exit the card has a browser on it, beside 普通终端's.
	change(func(l *claudeAccountList) { l.Accounts[0].ProxyNodeID = node })
	row("普通终端", "")
	w = request(s, "POST", "/api/claude-account-browsers", s.origin, `{"account_id":"`+card+`"}`, true)
	// On a display not named after the account: v0.3.3 takes a profile
	// folder of that name for the account's numbered Desktop.
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &entry) != nil || !validClaudeID(entry.ID) || entry.ID == card || entry.ID == id || entry.Label != "工作" || entry.ProxyNodeID != node {
		t.Fatal(w.Code, w.Body.String())
	}
	display := entry.ID
	if w := open(`{"url":"https://claude.ai/login","route":"` + card + `"}`); w.Code != http.StatusOK || (*sent)[len(*sent)-1] != display+" exit" {
		t.Fatalf("a page of the card's terminal on its exit: %d %s in %v", w.Code, w.Body.String(), *sent)
	}
	row("普通终端", "")
	// Without the exit again: one row, and the browser on the exit keeps its
	// display for the next one.
	change(func(l *claudeAccountList) { l.Accounts[0].ProxyNodeID = "" })
	row("工作", card)
	if list, _ = s.loadClaudeAccounts(); list.Accounts[0].BrowserProfile || list.Accounts[0].BrowserInstanceID != display {
		t.Fatalf("%+v", list.Accounts[0])
	}
	if list.migrateDesktopInstances(map[string]desktopObservation{display: {}}) {
		t.Fatal("the browser's profile was taken for a Desktop")
	}
	change(func(l *claudeAccountList) {
		l.Accounts[0].Source, l.Accounts[0].ProfileID = "managed", strings.Repeat("b", 24)
	})
	row("普通终端", "")
	change(func(l *claudeAccountList) { l.Accounts = l.Accounts[:0] })
	row("普通终端", "")
}

// The sidebar's list carries 普通终端's browser; no Desktop opens on its
// display, and its page takes the actions of an account browser.
func TestTerminalBrowserServesItsDisplay(t *testing.T) {
	s, open, _ := linkTestServer(t)
	if w := open(`{"url":"https://claude.ai/login"}`); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body.String())
	}
	list, err := s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	id := list.TerminalBrowser
	var catalog struct{ Instances []desktopEntry }
	if w := request(s, "GET", "/api/desktop-instances", s.origin, "", true); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &catalog) != nil ||
		!slices.ContainsFunc(catalog.Instances, func(e desktopEntry) bool { return e.ID == id && e.TerminalBrowser && e.Label == "普通终端" }) {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if list.desktopCount() != 1 {
		t.Fatal("普通终端's browser counts as a Desktop")
	}
	// The environment does not run: the page says so and offers the start.
	act := func(action string) *httptest.ResponseRecorder {
		return request(s, "POST", "/api/desktop-instances/"+id+"/"+action, s.origin, "{}", true)
	}
	if f := replyFailure(t, act("browser")); f.Reason != errAccountBrowserStopped.Reason || !slices.Equal(f.Tools, []string{usererror.ToolStart}) {
		t.Fatalf("%+v", f)
	}
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	var acted []string
	s.desktopAction = func(_ context.Context, instance string, a claudeAccount, action string) error {
		acted = append(acted, action)
		if instance != id || a.ProxyNodeID != "" || a.DesktopDedicatedNetwork || a.guestID() != "default" {
			t.Errorf("%s %s with %+v", action, instance, a)
		}
		return nil
	}
	for _, action := range []string{"browser", "browser-ip", "browser-claude", "stop"} {
		if w := act(action); w.Code != http.StatusAccepted && w.Code != http.StatusOK {
			t.Fatal(action, w.Code, w.Body.String())
		}
		if done := awaitJobIdle(t, &s.jobs); done.Error != "" {
			t.Fatal(action, done.Error)
		}
	}
	if w := act("start"); w.Code != http.StatusAccepted && w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body.String())
	}
	if done := awaitJobIdle(t, &s.jobs); done.Error == "" {
		t.Fatal("Claude Desktop opened on 普通终端's display")
	}
	if !slices.Equal(acted, []string{"browser", "browser", "browser", "stop"}) {
		t.Fatal(acted)
	}
	// A failure of the job keeps its three parts, without the 账号出口 button:
	// there is no card to open.
	s.desktopAction = func(context.Context, string, claudeAccount, string) error { return errAccountRouteFailed }
	act("browser")
	if done := awaitJobIdle(t, &s.jobs); done.Failure == nil || done.Failure.Reason == "" || done.Failure.Next == "" || slices.Contains(done.Failure.Tools, usererror.ToolAccountExit) {
		t.Fatalf("%+v", done.Failure)
	}
}

// A sign-in page goes to the browser on the network of the program that
// opened it (browser-agent.mjs): its route, its account, or 普通终端.
func TestAccountLinkFollowsTheNetworkItCameFrom(t *testing.T) {
	plain, exit, manual, card := strings.Repeat("a", 24), strings.Repeat("b", 24), strings.Repeat("c", 24), strings.Repeat("d", 24)
	terminal, node := strings.Repeat("f", 24), strings.Repeat("e", 24)
	for _, tc := range []struct{ name, link, want string }{
		{"plain terminal", `{}`, terminal},
		{"its display's own ID", `{"account":"` + terminal + `"}`, terminal},
		{"default login", `{"account":"` + card + `"}`, terminal},
		{"account without an exit", `{"account":"` + plain + `"}`, plain},
		{"account on its exit", `{"route":"` + exit + `"}`, exit + " exit"},
		{"account on its exit, named", `{"route":"` + exit + `","account":"` + exit + `"}`, exit + " exit"},
		{"account on a manual network", `{"account":"` + manual + `"}`, manual + " manual"},
		{"default Desktop as an account on its exit", `{"route":"` + exit + `","account":"` + exit + `","desktop":true}`, exit + " exit desktop"},
		{"default Desktop", `{"desktop":true}`, terminal + " desktop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, open, sent := linkTestServer(t)
			if err := s.saveClaudeAccounts(claudeAccountList{TerminalBrowser: terminal, Accounts: []claudeAccount{
				{ID: plain, Source: "managed", Email: "a@example.org", Status: "ready"},
				{ID: exit, Source: "managed", Email: "b@example.org", Status: "ready", ProxyNodeID: node},
				{ID: manual, Source: "managed", Email: "c@example.org", Status: "ready", DesktopDedicatedNetwork: true},
				{ID: card, Source: "default", Email: "d@example.org", Status: "ready"},
			}}); err != nil {
				t.Fatal(err)
			}
			link := `{"url":"https://claude.ai/login"` + strings.TrimPrefix(strings.Replace(tc.link, "{", ",", 1), ",}")
			if tc.link == "{}" {
				link = `{"url":"https://claude.ai/login"}`
			}
			if w := open(link); w.Code != http.StatusOK || !slices.Equal(*sent, []string{tc.want}) {
				t.Fatalf("%d %s opened in %v, want %s", w.Code, w.Body.String(), *sent, tc.want)
			}
			if list, _ := s.loadClaudeAccounts(); strings.HasPrefix(tc.want, terminal) &&
				slices.ContainsFunc(list.Accounts, func(a claudeAccount) bool { return a.BrowserProfile }) {
				t.Fatalf("an account got a browser: %+v", list.Accounts)
			}
		})
	}
}

// The browser marked as the default Desktop's is the one its pages open in, for
// the account that Desktop runs for. A browser of another account never is. The
// mark also names a Desktop that waits for its first sign-in.
func TestDefaultDesktopBrowserIsWhereItsPagesOpen(t *testing.T) {
	a, b, card := strings.Repeat("a", 24), strings.Repeat("b", 24), strings.Repeat("d", 24)
	own, other, terminal, node, unsigned := strings.Repeat("1", 24), strings.Repeat("2", 24), strings.Repeat("f", 24), strings.Repeat("e", 24), strings.Repeat("9", 24)
	account := func(id, email, desktop, browser, exit string) claudeAccount {
		return claudeAccount{ID: id, Source: "managed", Email: email, Organization: "home", Status: "ready", DesktopInstanceID: desktop, BrowserProfile: browser != "", BrowserInstanceID: browser, ProxyNodeID: exit}
	}
	defaultCard := claudeAccount{ID: card, Source: "default", Email: "d@example.org", Organization: "home", Status: "ready", DesktopInstanceID: "default"}
	for _, tc := range []struct {
		name           string
		list           claudeAccountList
		display, names string
	}{
		{"no account", claudeAccountList{TerminalBrowser: terminal, Accounts: []claudeAccount{account(b, "b@example.org", "", other, "")}}, terminal, "environment"},
		{"no account, no browser yet", claudeAccountList{Accounts: []claudeAccount{}}, "", "environment"},
		{"restored without an account", claudeAccountList{TerminalBrowser: terminal, RestoredDefault: &restoredDefaultDesktop{}, Accounts: []claudeAccount{account(a, "a@example.org", "", own, "")}}, terminal, "environment"},
		{"default login", claudeAccountList{TerminalBrowser: terminal, Accounts: []claudeAccount{defaultCard, account(b, "b@example.org", "", other, "")}}, terminal, card},
		{"the only account", claudeAccountList{TerminalBrowser: terminal, Accounts: []claudeAccount{account(a, "a@example.org", "default", "", "")}}, terminal, a},
		{"an account with a browser", claudeAccountList{TerminalBrowser: terminal, Accounts: []claudeAccount{account(a, "a@example.org", "default", own, ""), account(b, "b@example.org", "", other, "")}}, own, a},
		{"an account with an exit", claudeAccountList{TerminalBrowser: terminal, Accounts: []claudeAccount{account(a, "a@example.org", "default", own, node), account(b, "b@example.org", "", other, "")}}, own, a},
		{"restored for an account", claudeAccountList{TerminalBrowser: terminal, RestoredDefault: &restoredDefaultDesktop{AccountID: b}, Accounts: []claudeAccount{account(a, "a@example.org", own, own, ""), account(b, "b@example.org", "", other, "")}}, other, b},
		{"another Desktop without an account", claudeAccountList{TerminalBrowser: terminal, PendingDesktop: unsigned, Accounts: []claudeAccount{account(a, "a@example.org", "default", own, ""), account(b, "b@example.org", "", other, "")}}, own, a + " " + unsigned},
		{"no Desktop has an account", claudeAccountList{TerminalBrowser: terminal, PendingDesktop: unsigned, Accounts: []claudeAccount{}}, terminal, "environment " + unsigned},
		// The default login changed; 普通终端's browser is the new one's.
		{"an earlier default login", claudeAccountList{TerminalBrowser: terminal, Accounts: []claudeAccount{
			{ID: a, Source: "default", Email: "a@example.org", Organization: "home", Status: "changed", DesktopInstanceID: "default"},
			{ID: card, Source: "default", Email: "d@example.org", Organization: "home", Status: "ready"}}}, "", ""},
		// Its pages would get a browser of its own, which is not made yet.
		{"one of several, without a browser", claudeAccountList{TerminalBrowser: terminal, Accounts: []claudeAccount{account(a, "a@example.org", "default", "", ""), account(b, "b@example.org", "", other, "")}}, "", ""},
		{"the only account, with an exit", claudeAccountList{TerminalBrowser: terminal, Accounts: []claudeAccount{account(a, "a@example.org", "default", "", node)}}, "", ""},
		{"no default Desktop", claudeAccountList{TerminalBrowser: terminal, DefaultDesktopRemoved: true, Accounts: []claudeAccount{account(a, "a@example.org", own, own, "")}}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testServer(t)
			if err := s.saveClaudeAccounts(tc.list); err != nil {
				t.Fatal(err)
			}
			display, names := s.defaultDesktopBrowser()
			if display != tc.display || names != tc.names {
				t.Fatalf("%q for %q, want %q for %q", display, names, tc.display, tc.names)
			}
			if tc.list.DefaultDesktopRemoved {
				return
			}
			page, _, _ := strings.Cut(names, " ")
			if page == "environment" {
				page = ""
			} else if page == "" {
				page = a
			}
			opened, err := s.accountBrowserForLink(page, true)
			if err != nil || display != "" && opened.BrowserInstanceID != display {
				t.Fatalf("its pages open in %q (%v), marked is %q", opened.BrowserInstanceID, err, display)
			}
		})
	}
}

// `cage claude` of the only account stays in the environment's default
// directory, with its settings, whatever sign-in page opens: its own terminal's
// (in the default directory, on the environment's network or on the account's
// exit), a program's, the default Desktop's and `cage login`'s. Before account
// browsers those pages registered nothing.
func TestSignInPagesKeepTheOnlyAccountInTheDefaultDirectory(t *testing.T) {
	id, profile, node := strings.Repeat("a", 24), strings.Repeat("b", 24), strings.Repeat("e", 24)
	for _, tc := range []struct {
		name, exit, link string
		registers        bool
	}{
		{"plain terminal", "", `{"url":"https://claude.ai/login"}`, false},
		{"default Desktop", "", `{"url":"https://claude.ai/login","account":"` + id + `","desktop":true}`, false},
		{"terminal of the account", "", `{"url":"https://claude.ai/login","account":"` + id + `"}`, true},
		{"terminal on its exit", node, `{"url":"https://claude.ai/login","route":"` + id + `"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, open, _ := linkTestServer(t)
			a := claudeAccount{ID: id, ProfileID: profile, Source: "managed", Email: "owner@example.org", Organization: "home", Status: "ready", ProxyNodeID: tc.exit}
			if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{a}}); err != nil {
				t.Fatal(err)
			}
			s.claudeAccounts.probe = func(context.Context, string) (claudeGuestSnapshot, error) {
				return claudeGuestSnapshot{LoggedIn: true, Email: a.Email, Organization: a.Organization}, nil
			}
			want := claudeSelection{ID: id, GuestID: "default", Subject: a.subject()}
			if got, err := s.cliDefaultAccount(t.Context(), ""); err != nil || got != want {
				t.Fatalf("before: %+v %v", got, err)
			}
			if w := open(tc.link); w.Code != http.StatusOK {
				t.Fatal(w.Code, w.Body.String())
			}
			list, err := s.loadClaudeAccounts()
			if err != nil || list.Accounts[0].BrowserProfile != tc.registers {
				t.Fatalf("%+v %v", list.Accounts, err)
			}
			if got, err := s.cliDefaultAccount(t.Context(), ""); err != nil || got != want {
				t.Fatalf("the page moved `cage claude` to %+v (%v)", got, err)
			}
			// 重新授权 on the card signs in to the account's own directory:
			// that moves it, as before.
			if _, err := s.prepareAccountBrowser(id, profile); err != nil {
				t.Fatal(err)
			}
			if got, err := s.cliDefaultAccount(t.Context(), ""); err != nil || got.GuestID != profile {
				t.Fatalf("after a sign-in of its own: %+v %v", got, err)
			}
		})
	}
}

// A launch in the default directory names no account to the pages it opens,
// unless it runs on the account's exit; an account's terminal in a directory of
// its own does.
func TestPlainLaunchNamesNoAccount(t *testing.T) {
	s := testServer(t)
	id, card := strings.Repeat("a", 24), strings.Repeat("d", 24)
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{
		{ID: id, Source: "managed", Email: "a@example.org", Status: "ready"},
		{ID: card, Source: "default", Email: "d@example.org", Status: "ready"},
	}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		selection claudeSelection
		want      string
	}{
		{claudeSelection{ID: id, GuestID: "default"}, "true"},
		{claudeSelection{ID: card, GuestID: "default"}, "true"},
		{claudeSelection{ID: id, GuestID: id}, "export LOGIN_OWNER=" + id + "; true"},
	} {
		if got, err := s.routeLaunchCommand(t.Context(), tc.selection, "true"); err != nil || got != tc.want {
			t.Fatalf("%+v: %q %v", tc.selection, got, err)
		}
	}
	if s.plainLaunch(id, id) || !s.plainLaunch(id, "default") || !s.plainLaunch("", "") {
		t.Fatal("which launches are a plain terminal's")
	}
	list, err := s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	list.Accounts[0].ProxyNodeID = strings.Repeat("e", 24)
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	if s.plainLaunch(id, "default") {
		t.Fatal("a launch on the account's exit was taken for a plain terminal's")
	}
}

// What stops an account browser before it opens is said in the failure's three
// parts, and its 账号出口 button names the account's card.
func TestAccountBrowserFailureNamesTheStep(t *testing.T) {
	a := claudeAccount{ID: strings.Repeat("a", 24)}
	for _, cause := range []error{
		managedproxy.ErrAccountViaNotApplied, managedproxy.ErrAccountExitGone, managedproxy.ErrAccountViaGone, errFerryExitStopped,
		&accountRouteError{message: "账号节点尚未就绪，请更新环境并应用代理配置", cause: errors.New("dial")},
	} {
		f, ok := usererror.AsFailure(accountBrowserFailure(cause, a))
		if !ok || f.Lead != "打开账号浏览器失败" || !strings.HasPrefix(f.Reason, "原因是") || f.Next == "" || f.Target != a.ID ||
			f.Tools[0] != usererror.ToolAccountExit || !errors.Is(f, cause) {
			t.Errorf("%v: %+v", cause, f)
		}
	}
	f, ok := usererror.AsFailure(accountBrowserFailure(errors.New("something else"), a))
	if !ok || !f.Unknown || f.Raw != "something else" || slices.Contains(f.Tools, usererror.ToolAccountExit) {
		t.Fatalf("%+v", f)
	}
	if err := accountBrowserFailure(context.Canceled, a); err != context.Canceled {
		t.Fatal(err)
	}
	if errAccountBrowserExit.Target != "" || !slices.Contains(errAccountBrowserExit.Tools, usererror.ToolAccountExit) {
		t.Fatal("the shared failure was changed")
	}
}

// Every window of the workbench hears that a browser is wanted and asks for
// it: they follow one start. Another browser, or another page, is another
// operation.
func TestWindowsShareTheStartOfABrowser(t *testing.T) {
	s, _, _ := linkTestServer(t)
	a, b := strings.Repeat("a", 24), strings.Repeat("b", 24)
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{
		{ID: a, Number: 1, Source: "managed", Label: "一", Status: "ready", BrowserProfile: true, BrowserInstanceID: a},
		{ID: b, Number: 2, Source: "managed", Label: "二", Status: "ready", BrowserProfile: true, BrowserInstanceID: b},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	release, starts := make(chan struct{}), 0
	s.desktopAction = func(context.Context, string, claudeAccount, string) error { starts++; <-release; return nil }
	act := func(id, action string) (*httptest.ResponseRecorder, Job) {
		w := request(s, "POST", "/api/desktop-instances/"+id+"/"+action, s.origin, "{}", true)
		var job Job
		_ = json.Unmarshal(w.Body.Bytes(), &job)
		return w, job
	}
	first, job := act(a, "browser")
	second, same := act(a, "browser")
	if first.Code != http.StatusOK && first.Code != http.StatusAccepted || second.Code != first.Code || job.ID == "" || same.ID != job.ID || !same.Running {
		t.Fatalf("%d %s, then %d %s", first.Code, first.Body.String(), second.Code, second.Body.String())
	}
	for _, other := range []struct {
		id, action string
		number     uint32
	}{{b, "browser", 2}, {a, "browser-ip", 1}} {
		w, _ := act(other.id, other.action)
		if f := replyFailure(t, w); w.Code != http.StatusConflict || f.Reason != errAccountBrowserBusy.Reason || f.Account == nil || f.Account.Number != other.number {
			t.Fatalf("%+v: %d %+v", other, w.Code, f)
		}
	}
	close(release)
	if done := awaitJobIdle(t, &s.jobs); done.Error != "" || starts != 1 {
		t.Fatalf("%d starts: %s", starts, done.Error)
	}
}

// A failure names the account as its row in the sidebar does, whichever way
// the browser was asked for, and only in the fields the interface masks.
func TestBrowserFailureNamesTheRow(t *testing.T) {
	s, open, _ := linkTestServer(t)
	work, home, plain, fresh := strings.Repeat("a", 24), strings.Repeat("b", 24), strings.Repeat("c", 24), strings.Repeat("d", 24)
	terminal, node := strings.Repeat("f", 24), strings.Repeat("e", 24)
	save := func(card bool) {
		t.Helper()
		list := claudeAccountList{TerminalBrowser: terminal, DesktopLabels: map[string]string{work: "办公"}, Accounts: []claudeAccount{
			{ID: work, Number: 1, Source: "managed", Label: "work@example.test", Email: "work@example.test", Status: "ready", BrowserProfile: true, BrowserInstanceID: work, DesktopInstanceID: work},
			{ID: home, Number: 2, Source: "managed", Label: "home@example.test", Email: "home@example.test", Status: "ready", BrowserProfile: true, BrowserInstanceID: home, ProxyNodeID: node},
			{ID: fresh, Number: 4, Source: "managed", Email: "fresh@example.test", Status: "ready"},
		}}
		if card {
			list.Accounts = append(list.Accounts, claudeAccount{ID: plain, Number: 3, Source: "default", Label: "终端账号", Email: "d@example.test", Status: "ready"})
		}
		if err := s.saveClaudeAccounts(list); err != nil {
			t.Fatal(err)
		}
	}
	save(false)
	s.desktopAction = func(context.Context, string, claudeAccount, string) error { return errAccountBrowserStart }
	for _, tc := range []struct {
		name, link string
		card       bool
		want       usererror.Account
	}{
		{"an account", `,"route":"` + home + `"`, false, usererror.Account{Number: 2, Label: "home@example.test"}},
		{"a renamed row", `,"account":"` + work + `"`, false, usererror.Account{Number: 1, Label: "办公"}},
		{"普通终端", ``, false, usererror.Account{Label: "普通终端"}},
		{"普通终端 under its card's name", ``, true, usererror.Account{Number: 3, Label: "终端账号"}},
	} {
		save(tc.card)
		w := open(`{"url":"https://claude.ai/login"` + tc.link + `}`)
		if f := openFailure(t, s, w); f.Account == nil || *f.Account != tc.want || f.Lead != "打开账号浏览器失败" {
			t.Errorf("%s: %+v", tc.name, f)
		}
		// The text goes to the log.
		if text := s.jobs.snapshot().Error; text == "" || strings.Contains(text, tc.want.Label) {
			t.Errorf("%s: the text names the account: %s", tc.name, text)
		}
	}
	list, err := s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	for owner, want := range map[string]string{fresh: "fresh@example.test", home: "home@example.test", terminal: "终端账号", plain: "终端账号", "": "终端账号", node: ""} {
		if got, ok := list.browserRow(owner); got.Label != want || ok != (want != "") {
			t.Errorf("%q: %+v %v", owner, got, ok)
		}
	}
	// The buttons of the sidebar and the card, and a busy workbench.
	if f := replyFailure(t, request(s, "POST", "/api/desktop-instances/"+home+"/browser", s.origin, "{}", true)); f.Account == nil || f.Account.Number != 2 {
		t.Fatalf("%+v", f)
	}
	s.op.Lock()
	defer s.op.Unlock()
	if f := replyFailure(t, request(s, "POST", "/api/claude-account-browsers", s.origin, `{"account_id":"`+fresh+`"}`, true)); f.Account == nil || f.Account.Number != 4 {
		t.Fatalf("%+v", f)
	}
}

// An exit that did not pass its check is named, with the cause when the gate
// knows it; one that was not checked is not blamed.
func TestAccountExitFailureNamesTheNode(t *testing.T) {
	refused := func(reason, next string) error {
		return &cage.AccountNodeError{Failure: &cage.NodeFailure{Reason: reason, Next: next}}
	}
	const advice = "在「网络与代理」查看该节点，或在账号设置里换一个出口"
	for _, tc := range []struct {
		name, node          string
		cause               error
		reason, named, next string
	}{
		{"no cause", "日本 01", &cage.AccountNodeError{}, "原因是所选节点没有通过出口检查", "原因是「日本 01」没有通过出口检查", advice},
		{"the controller is gone", "日本 01", errors.New("dial"), "原因是所选节点没有通过出口检查", "原因是「日本 01」没有通过出口检查", advice},
		{"a policy", "日本 01", refused("出口位于中国大陆", ""), "原因是所选节点没有通过出口检查：出口位于中国大陆", "原因是「日本 01」没有通过出口检查：出口位于中国大陆", advice},
		{"the node", "日本 01", refused("经所选节点访问 3 个出口检测服务都超时（每个 8 秒）", ""), "原因是经所选节点访问 3 个出口检测服务都超时（每个 8 秒）", "原因是经「日本 01」访问 3 个出口检测服务都超时（每个 8 秒）", advice},
		{"this computer", "日本 01", refused("连不上本机代理核心", "重新应用节点"), "原因是所选节点没有通过出口检查：连不上本机代理核心", "原因是「日本 01」没有通过出口检查：连不上本机代理核心", "重新应用节点"},
		{"a node removed meanwhile", "", refused("经所选节点访问 3 个出口检测服务都超时（每个 8 秒）", ""), "原因是账号出口没有通过出口检查", "原因是账号出口没有通过出口检查", advice},
	} {
		f := accountExitFailure(tc.node, tc.cause)
		if f.Reason != tc.reason || f.NamedReason() != tc.named || f.Next != tc.next || !errors.Is(f, errAccountBrowserExit) || f.Tools[0] != usererror.ToolAccountExit {
			t.Errorf("%s: %+v", tc.name, f)
		}
	}
	if f := accountExitFailure("日本 01", &cage.AccountNodeError{GateClosed: true}); f.Reason != "原因是环境的外网未放行" || errors.Is(f, errAccountBrowserExit) {
		t.Errorf("%+v", f)
	}
}
