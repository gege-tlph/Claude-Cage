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
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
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

// With account browsers every sign-in page opens in the one on its terminal's
// network: 普通终端's for a plain terminal, with no account at all too, and
// the account's own for a terminal of an account. The workbench browser is
// never asked, and a page that cannot open there opens nowhere else.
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
	s.accountBrowserSend = func(_ context.Context, a claudeAccount, page string, _ bool) error {
		if page != address {
			t.Errorf("lost authorization parameters: %s", page)
		}
		sent = append(sent, a.BrowserInstanceID)
		return nil
	}
	terminal := newTerminalSession(nil)
	terminal.id = "1234567890abcdef"
	s.terminals.sessions = map[string]*terminalSession{terminal.id: terminal}
	link := func() *httptest.ResponseRecorder {
		w := request(s, "POST", "/api/terminals/"+terminal.id+"/login-link", s.origin, `{"url":"`+address+`"}`, true)
		// The page opens in a job, which the reply names and does not wait for.
		awaitJobIdle(t, &s.jobs)
		return w
	}

	var reply accountPageReply
	// No account yet.
	if w := link(); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.AccountID != "" || !validClaudeID(reply.DesktopInstanceID) ||
		reply.Job.ID == "" || reply.Job.Target != reply.DesktopInstanceID || strings.Contains(w.Body.String(), "oauth") {
		t.Fatalf("a terminal without any account: %d %s", w.Code, w.Body.String())
	}
	plain := reply.DesktopInstanceID
	list, err := s.loadClaudeAccounts()
	if err != nil || list.TerminalBrowser != plain || len(list.Accounts) != 0 {
		t.Fatalf("%+v %v", list, err)
	}
	// Accounts appear: a plain terminal keeps its browser, and none of them
	// gets one for its page.
	other, def := strings.Repeat("a", 24), strings.Repeat("d", 24)
	list.Accounts = []claudeAccount{
		{ID: other, Source: "managed", ProfileID: other, Email: "a@example.org", Status: "ready"},
		{ID: def, Source: "default", Email: "d@example.org", Status: "ready"},
	}
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	if w := link(); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.AccountID != def || reply.DesktopInstanceID != plain {
		t.Fatalf("a terminal without an account: %d %s", w.Code, w.Body.String())
	}
	// So does a terminal that runs an account in the default directory.
	terminal.claudeAccountID, terminal.physicalProfile = other, "default"
	if w := link(); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.DesktopInstanceID != plain {
		t.Fatalf("a launch in the default directory: %d %s", w.Code, w.Body.String())
	}
	if list, err = s.loadClaudeAccounts(); err != nil || list.find(def).BrowserProfile || list.find(other).BrowserProfile {
		t.Fatalf("a plain terminal's page registered a browser: %+v %v", list.Accounts, err)
	}
	// A terminal of the account, in its own directory.
	terminal.physicalProfile = other
	if w := link(); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.AccountID != other || reply.DesktopInstanceID != other {
		t.Fatalf("the terminal's account: %d %s", w.Code, w.Body.String())
	}
	if !slices.Equal(sent, []string{plain, plain, plain, other}) || !slices.Equal(started, sent) {
		t.Fatalf("opened %v in %v", sent, started)
	}
	// It does not open: the failure is the account browser's, in three parts,
	// and nothing else opens it.
	s.desktopAction = func(context.Context, string, claudeAccount, string) error { return errAccountBrowserExit }
	w := link()
	if f := openFailure(t, s, w); f.Reason != errAccountBrowserExit.Reason || len(sent) != 4 || f.Target != other || !slices.Contains(f.Tools, usererror.ToolAccountExit) || f.Account == nil || f.Account.Number == 0 {
		t.Fatalf("%+v, sent %v", f, sent)
	}
	// Another operation runs: that is why, nothing else.
	s.op.Lock()
	w = link()
	s.op.Unlock()
	if f := replyFailure(t, w); f.Reason != errAccountBrowserBusy.Reason {
		t.Fatalf("%+v", f)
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
	s.accountBrowserSend = func(_ context.Context, a claudeAccount, address string, _ bool) error {
		sent = append(sent, a.ID+" "+address)
		return nil
	}
	if w := request(s, "POST", "/api/browser/account-link", s.origin, `{"id":"../tabs"}`, true); w.Code != http.StatusNotFound {
		t.Fatal(w.Code, w.Body.String())
	}
	w := request(s, "POST", "/api/browser/account-link", s.origin, `{"id":"`+link+`"}`, true)
	list, err := s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"desktop_instance_id":"`+list.Accounts[0].BrowserInstanceID+`"`) || !strings.Contains(w.Body.String(), id) {
		t.Fatal(w.Code, w.Body.String())
	}
	// Another window took it first.
	if w := request(s, "POST", "/api/browser/account-link", s.origin, `{"id":"`+link+`"}`, true); w.Code != http.StatusNotFound {
		t.Fatal(w.Code, w.Body.String())
	}
	if job := awaitJobIdle(t, &s.jobs); job.Error != "" || !slices.Equal(sent, []string{id + " " + page}) {
		t.Fatal(job.Error, sent)
	}
}

// Every window of the workbench asks for the same page. The one that gets it
// waits for a running operation and opens it; the others have nothing to say,
// whatever runs.
func TestBrowserAccountLinkGoesToOneWindow(t *testing.T) {
	const page = `{"url":"https://claude.ai/login"}`
	s, _, sent := linkTestServer(t)
	var mu sync.Mutex
	taken := 0
	guest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if taken++; taken > 1 {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(page))
	}))
	defer guest.Close()
	s.browserControl = localBrowserClient(t, s.lifetimeContext(), guest)
	defer s.browserControl.close()
	ask := func() *httptest.ResponseRecorder {
		return request(s, "POST", "/api/browser/account-link", s.origin, `{"id":"0f0e0d0c-0b0a-4908-8706-050403020100"}`, true)
	}
	// An operation runs, such as the start of another browser.
	s.op.Lock()
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- ask() }()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		mu.Lock()
		done := taken == 1
		mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the page was not taken while an operation ran")
		}
	}
	if w := ask(); w.Code != http.StatusNotFound || w.Header().Get("X-Cage-Failure") != "" {
		t.Fatalf("the other window: %d %s", w.Code, w.Body.String())
	}
	select {
	case w := <-first:
		t.Fatalf("the page was given up while an operation ran: %d %s", w.Code, w.Body.String())
	default:
	}
	s.op.Unlock()
	if w := <-first; w.Code != http.StatusOK {
		t.Fatalf("the window that took the page: %d %s", w.Code, w.Body.String())
	}
	if job := awaitJobIdle(t, &s.jobs); job.Error != "" || len(*sent) != 1 {
		t.Fatalf("%s, sent %v", job.Error, *sent)
	}
	// An operation that does not end: that window says so.
	wait := accountLinkLockWait
	accountLinkLockWait = 50 * time.Millisecond
	defer func() { accountLinkLockWait = wait }()
	mu.Lock()
	taken = 0
	mu.Unlock()
	s.op.Lock()
	defer s.op.Unlock()
	if f := replyFailure(t, ask()); f.Reason != errAccountBrowserBusy.Reason || f.Account == nil || f.Account.Label != "普通终端" {
		t.Fatalf("%+v", f)
	}
	if w := ask(); w.Code != http.StatusNotFound {
		t.Fatalf("the other window: %d %s", w.Code, w.Body.String())
	}
	// The page went with the environment.
	s.ready = false
	if w := ask(); w.Code != http.StatusNotFound {
		t.Fatalf("without an environment: %d %s", w.Code, w.Body.String())
	}
}

// The reply says in whose browser the page opens before that browser runs, so
// the workbench can show its page and wait there.
func TestAccountPageAnswersBeforeItsBrowserRuns(t *testing.T) {
	s, _, sent := linkTestServer(t)
	guest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"url":"https://claude.ai/login"}`))
	}))
	defer guest.Close()
	s.browserControl = localBrowserClient(t, s.lifetimeContext(), guest)
	defer s.browserControl.close()
	release := make(chan struct{})
	s.desktopAction = func(context.Context, string, claudeAccount, string) error { <-release; return nil }
	w := request(s, "POST", "/api/browser/account-link", s.origin, `{"id":"0f0e0d0c-0b0a-4908-8706-050403020100"}`, true)
	var reply accountPageReply
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil || !validClaudeID(reply.DesktopInstanceID) || !reply.Job.Running || len(*sent) != 0 {
		t.Fatalf("%d %s, sent %v", w.Code, w.Body.String(), *sent)
	}
	close(release)
	if job := awaitJobIdle(t, &s.jobs); job.ID != reply.Job.ID || job.Error != "" || len(*sent) != 1 {
		t.Fatalf("%+v, sent %v", job, *sent)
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
