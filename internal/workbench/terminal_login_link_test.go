package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A server container has no account browsers: the sign-in keeps its cookies
// with its account in the environment's browser (upstream b1b9c671), in no
// private tab.
func TestTerminalLoginLinkUsesRegularGuestBrowser(t *testing.T) {
	const address = "https://claude.com/cai/oauth/authorize?state=fixture&redirect_uri=https%3A%2F%2Fplatform.claude.com%2Foauth%2Fcode%2Fcallback"
	s := testServer(t)
	if err := os.WriteFile(filepath.Join(s.profile, "container.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.ready = true
	terminal := newTerminalSession(nil)
	terminal.id = "1234567890abcdef"
	s.terminals.sessions = map[string]*terminalSession{terminal.id: terminal}
	finished := make(chan struct{})
	guest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			URL, Login string
			Private    bool
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Login != terminal.id || in.Private {
			t.Error("incorrect login request")
		}
		switch r.URL.Path {
		case "/login-open":
			if in.URL != address {
				t.Error("lost authorization parameters")
			}
			_, _ = w.Write([]byte(`{"id":"tab","url":"private"}`))
		case "/login-finish":
			if in.URL != "" {
				t.Error("cleanup exposed URL")
			}
			_, _ = w.Write([]byte(`{"ok":true}`))
			close(finished)
		default:
			t.Error("unexpected browser route")
		}
	}))
	defer guest.Close()
	s.browserControl = localBrowserClient(t, s.lifetimeContext(), guest)
	defer s.browserControl.close()
	w := request(s, "POST", "/api/terminals/"+terminal.id+"/login-link", s.origin, `{"url":"`+address+`"}`, true)
	if w.Code != 200 || w.Body.String() != "{\"id\":\"tab\",\"incognito\":false}\n" {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	close(terminal.done)
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("closing the terminal retained its login tab")
	}
}

// With account browsers every sign-in page opens in one: the terminal's
// account's, or for a terminal without one the environment's default login's,
// made for it if needed. The workbench browser is never asked, and a page
// that cannot open there opens nowhere else.
func TestTerminalLoginLinkOpensInTheAccountBrowser(t *testing.T) {
	const address = "https://claude.com/cai/oauth/authorize?state=fixture&redirect_uri=https%3A%2F%2Fplatform.claude.com%2Foauth%2Fcode%2Fcallback"
	s := testServer(t)
	s.ready = true
	guest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the workbench browser opened %s", r.URL.Path)
		http.Error(w, "unexpected", 400)
	}))
	defer guest.Close()
	s.browserControl = localBrowserClient(t, s.lifetimeContext(), guest)
	defer s.browserControl.close()
	var started []string
	s.desktopAction = func(_ context.Context, instance string, a claudeAccount, action string) error {
		if action != "browser" || instance != a.BrowserInstanceID || !a.BrowserProfile {
			t.Errorf("%s %s with %+v", action, instance, a)
		}
		started = append(started, instance)
		return nil
	}
	var sent []string
	s.accountBrowserSend = func(_ context.Context, a claudeAccount, page string) error {
		if page != address {
			t.Errorf("lost authorization parameters: %s", page)
		}
		sent = append(sent, a.ID)
		return nil
	}
	terminal := newTerminalSession(nil)
	terminal.id = "1234567890abcdef"
	s.terminals.sessions = map[string]*terminalSession{terminal.id: terminal}
	link := func() *httptest.ResponseRecorder {
		return request(s, "POST", "/api/terminals/"+terminal.id+"/login-link", s.origin, `{"url":"`+address+`"}`, true)
	}

	// No account yet: nothing opens.
	if w := link(); w.Code == http.StatusOK || !strings.Contains(w.Body.String(), errAccountBrowserNoDefault.Error()) || len(sent) != 0 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	other, def := strings.Repeat("a", 24), strings.Repeat("d", 24)
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{
		{ID: other, Source: "managed", ProfileID: other, Email: "a@example.org", Status: "ready"},
		{ID: def, Source: "default", Email: "d@example.org", Status: "ready"},
	}}); err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Desktop string `json:"desktop_instance_id"`
		Account string `json:"account_id"`
	}
	w := link()
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Account != def || reply.Desktop != def {
		t.Fatalf("a terminal without an account: %d %s", w.Code, w.Body.String())
	}
	list, err := s.loadClaudeAccounts()
	if err != nil || !list.find(def).BrowserProfile || list.find(def).Source != "default" || list.find(other).BrowserProfile {
		t.Fatalf("the default login's browser was not recorded: %+v %v", list.Accounts, err)
	}
	// The terminal's own account, on its own exit.
	terminal.claudeAccountID = other
	if w := link(); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Account != other {
		t.Fatalf("the terminal's account: %d %s", w.Code, w.Body.String())
	}
	if !slices.Equal(sent, []string{def, other}) || len(started) != 2 {
		t.Fatalf("opened %v in %v", sent, started)
	}
	// It does not open: the failure is the account browser's, nothing else
	// opens it.
	s.desktopAction = func(context.Context, string, claudeAccount, string) error { return errAccountBrowserStart }
	if w := link(); w.Code == http.StatusOK || !strings.Contains(w.Body.String(), errAccountBrowserStart.Error()) || len(sent) != 2 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

// A page a program opened is taken from the browser controller once, by its
// ID, and opens in the browser of the account the controller named.
func TestBrowserAccountLinkOpensTheHeldPage(t *testing.T) {
	const page = "https://claude.ai/login?returnTo=%2F"
	s := testServer(t)
	s.ready = true
	id := strings.Repeat("a", 24)
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{{ID: id, Source: "managed", ProfileID: id, Email: "a@example.org", Status: "ready"}}}); err != nil {
		t.Fatal(err)
	}
	const link = "0f0e0d0c-0b0a-4908-8706-050403020100"
	taken := 0
	guest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ ID string }
		if r.URL.Path != "/take-link" || json.NewDecoder(r.Body).Decode(&in) != nil || in.ID != link {
			t.Errorf("unexpected %s", r.URL.Path)
		}
		if taken++; taken > 1 {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"url":"` + page + `","account":"` + id + `"}`))
	}))
	defer guest.Close()
	s.browserControl = localBrowserClient(t, s.lifetimeContext(), guest)
	defer s.browserControl.close()
	s.desktopAction = func(context.Context, string, claudeAccount, string) error { return nil }
	var sent []string
	s.accountBrowserSend = func(_ context.Context, a claudeAccount, address string) error {
		sent = append(sent, a.ID+" "+address)
		return nil
	}
	if w := request(s, "POST", "/api/browser/account-link", s.origin, `{"id":"../tabs"}`, true); w.Code != http.StatusNotFound {
		t.Fatal(w.Code, w.Body.String())
	}
	w := request(s, "POST", "/api/browser/account-link", s.origin, `{"id":"`+link+`"}`, true)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"desktop_instance_id":"`+id+`"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	// Another window took it first.
	if w := request(s, "POST", "/api/browser/account-link", s.origin, `{"id":"`+link+`"}`, true); w.Code != http.StatusNotFound {
		t.Fatal(w.Code, w.Body.String())
	}
	if !slices.Equal(sent, []string{id + " " + page}) {
		t.Fatal(sent)
	}
}

func TestClaudeAuthorizationURL(t *testing.T) {
	for _, valid := range []string{
		"https://claude.ai/oauth/authorize?x=1",
		"https://claude.com/cai/oauth/authorize/?x=1",
	} {
		if !claudeAuthorizationURL(valid) {
			t.Fatalf("rejected %q", valid)
		}
	}
	for _, invalid := range []string{
		"https://example.org/cai/oauth/authorize?x=1",
		"https://claude.com/extra/cai/oauth/authorize?x=1",
		"https://claude.com/cai/oauth/authorize/next?x=1",
		"http://claude.ai/oauth/authorize?x=1",
		"https://claude.ai:90/oauth/authorize?x=1",
		"https://claude.ai@elsewhere.test/oauth/authorize?x=1",
		"https://claude.ai/redirect?x=1",
		"https://claude.ai/oauth/authorize",
	} {
		if claudeAuthorizationURL(invalid) {
			t.Fatalf("accepted %q", invalid)
		}
	}
}
