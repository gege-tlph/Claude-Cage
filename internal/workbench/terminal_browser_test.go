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
		return request(s, "POST", "/api/browser/account-link", s.origin, `{"id":"0f0e0d0c-0b0a-4908-8706-050403020100"}`, true)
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
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &entry) != nil || entry.ID != card || entry.Label != "工作" || entry.ProxyNodeID != node {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := open(`{"url":"https://claude.ai/login","route":"` + card + `"}`); w.Code != http.StatusOK || (*sent)[len(*sent)-1] != card+" exit" {
		t.Fatalf("a page of the card's terminal on its exit: %d %s in %v", w.Code, w.Body.String(), *sent)
	}
	row("普通终端", "")
	// Without the exit again: one row, and the browser on the exit keeps its
	// display for the next one.
	change(func(l *claudeAccountList) { l.Accounts[0].ProxyNodeID = "" })
	row("工作", card)
	if list, _ = s.loadClaudeAccounts(); list.Accounts[0].BrowserProfile || list.Accounts[0].BrowserInstanceID != card {
		t.Fatalf("%+v", list.Accounts[0])
	}
	if list.migrateDesktopInstances(map[string]desktopObservation{card: {}}) {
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
