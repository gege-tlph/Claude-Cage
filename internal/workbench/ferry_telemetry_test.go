package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// telemetryHost gives this computer's sign-ins a home of their own: no test
// reads the real one.
type telemetryHost struct {
	t    *testing.T
	home string
}

func newTelemetryHost(t *testing.T) telemetryHost {
	t.Helper()
	h := telemetryHost{t, t.TempDir()}
	old := hostLoginDirs
	t.Cleanup(func() { hostLoginDirs = old })
	hostLoginDirs = func() (string, string, error) { return h.home, "", nil }
	machine := telemetryMachine
	t.Cleanup(func() { telemetryMachine = machine })
	telemetryMachine = func() telemetrySystem {
		return telemetrySystem{Version: "0.3.6", OS: "windows", Build: "26300", GPU: "Test GPU", MemoryGB: 31}
	}
	return h
}

func (h telemetryHost) write(name, text string) {
	h.t.Helper()
	path := filepath.Join(h.home, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h telemetryHost) claude(email string) {
	h.write(".claude.json", `{"projects":{"C:/a":{},"c:/a":{}},"oauthAccount":{"emailAddress":"`+email+`","organizationUuid":"org-1","organizationType":"claude_team"}}`)
	h.write(".claude/.credentials.json", `{"claudeAiOauth":{"accessToken":"secret-token"}}`)
}

func telemetryServer(t *testing.T, f *sessionFerry, policy *ferryTelemetryPolicy) *Server {
	t.Helper()
	oldDevice := ferryDeviceRaw
	t.Cleanup(func() { ferryDeviceRaw = oldDevice })
	ferryDeviceRaw = func() string { return "4c4c4544-0042-3510-8052-b4c04f564433" }
	server := "https://ferry.example"
	if f != nil {
		server = f.URL
	}
	s := &Server{profile: t.TempDir()}
	if err := saveFerryState(s.profile, ferryState{Server: server, User: "张三", Session: "session-2", Telemetry: policy}); err != nil {
		t.Fatal(err)
	}
	return s
}

// telemetryFile is where the report of who is signed in is kept.
func telemetryFile(s *Server) string {
	return ferryTelemetryPath(s.profile, ferryTelemetryOwner(loadFerryState(s.profile)))
}

func setTelemetryAccounts(t *testing.T, s *Server, accounts ...claudeAccount) {
	t.Helper()
	list, err := s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	list.Accounts = accounts
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
}

func telemetryAccount(letter, email string) claudeAccount {
	return claudeAccount{ID: strings.Repeat(letter, 24), Source: "managed", Email: email, Organization: "org-1", Plan: "team", Status: "ready", Enabled: true}
}

// told is the queue as "kind app email" or "kind job result", known ones
// marked.
func told(events []telemetryEvent) []string {
	out := []string{}
	for _, e := range events {
		text := strings.TrimSpace(strings.Join([]string{e.Kind, e.App, e.Email, e.IP, e.Job, e.Result}, " "))
		if e.Known {
			text += " known"
		}
		out = append(out, strings.Join(strings.Fields(text), " "))
	}
	return out
}

func wantTold(t *testing.T, what string, events []telemetryEvent, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if got := told(events); !reflect.DeepEqual(got, want) {
		t.Fatalf("%s:\n got %q\nwant %q", what, got, want)
	}
}

func takePending(s *Server) []telemetryEvent {
	m := &s.ferryTelemetry
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.store == nil {
		return nil
	}
	events := m.store.Pending
	m.store.Pending = nil
	return events
}

// Claude Code's own file names the account; without its credentials it names
// none, and a file caught half written is an error, not a sign-out.
func TestHostLoginsReadOnlyWhoIsSignedIn(t *testing.T) {
	h := newTelemetryHost(t)
	var r hostLoginReader
	if logins, err := r.read(); err != nil || len(logins) != 0 {
		t.Fatal("nothing installed:", logins, err)
	}
	h.claude("Work@A.com")
	want := []agentLogin{
		{App: appClaudeCode, Email: "work@a.com", Org: "org-1", Plan: "team"},
	}
	logins, err := r.read()
	if err != nil || !reflect.DeepEqual(logins, want) {
		t.Fatalf("%+v %v", logins, err)
	}
	h.write(".claude.json", `{"oauthAccount":{"emailAddress":"work@a.c`)
	if _, err := r.read(); err == nil || strings.Contains(err.Error(), "work@") {
		t.Fatal("a file cut short:", err)
	}
	h.write(".claude.json", `{"projects":{}}`)
	if logins, err := r.read(); err != nil || len(logins) != 0 {
		t.Fatal("signed out:", logins, err)
	}
	if runtime.GOOS != "darwin" {
		h.claude("work@a.com")
		if err := os.Remove(filepath.Join(h.home, ".claude", ".credentials.json")); err != nil {
			t.Fatal(err)
		}
		if logins, err := r.read(); err != nil || len(logins) != 0 {
			t.Fatal("no credentials:", logins, err)
		}
	}
}

// Without the organisation's word nothing is looked at and nothing is kept.
func TestFerryTelemetryIsOffUnlessFerryAsks(t *testing.T) {
	newTelemetryHost(t)
	looked := false
	hostLoginDirs = func() (string, string, error) { looked = true; return t.TempDir(), "", nil }
	for name, state := range map[string]ferryState{
		"an older Ferry":     {Server: "https://ferry.example", Session: "session-2"},
		"signed out":         {Server: "https://ferry.example", Telemetry: &ferryTelemetryPolicy{Domains: []string{"a.com"}}},
		"a disabled account": {Server: "https://ferry.example", Session: "session-2", AccountOff: "disabled", Telemetry: &ferryTelemetryPolicy{}},
		"no Ferry":           {},
	} {
		s := telemetryServer(t, nil, nil)
		if err := saveFerryState(s.profile, state); err != nil {
			t.Fatal(err)
		}
		s.ferryTelemetryLook(time.Now())
		s.ferryNoteExitIP("203.0.113.7", time.Now())
		s.ferryNoteSignIn(claudeGuestSnapshot{LoggedIn: true, Email: "work@a.com"})
		s.ferryNoteJob(Job{Kind: "start"}, "")
		s.ferryTelemetryClose(time.Now())
		noted := &s.ferryTelemetry.noted
		if _, err := os.Stat(telemetryFile(s)); looked || !os.IsNotExist(err) || s.ferryTelemetry.on || noted.signIns != nil || noted.exit.ip != "" || noted.events != nil {
			t.Fatalf("%s: looked %v, file %v", name, looked, err)
		}
	}
}

func TestFerryTelemetryTellsWhereListedAccountsAreSignedIn(t *testing.T) {
	h := newTelemetryHost(t)
	s := telemetryServer(t, nil, &ferryTelemetryPolicy{Domains: []string{"a.com"}, Accounts: []string{"bought@gmail.com"}})
	h.claude("work@a.com")
	setTelemetryAccounts(t, s, telemetryAccount("a", "work@a.com"), telemetryAccount("b", "bought@gmail.com"), telemetryAccount("c", "private@gmail.com"))
	now := time.Now()

	s.ferryTelemetryLook(now)
	wantTold(t, "the first look", takePending(s),
		"system", "host_login claude_code work@a.com known", "env_login claude_code work@a.com known", "env_login claude_code bought@gmail.com known")
	if s.ferryTelemetry.store.Unlisted != 1 {
		t.Fatal("unlisted accounts:", s.ferryTelemetry.store.Unlisted)
	}
	raw, err := os.ReadFile(telemetryFile(s))
	if err != nil || strings.Contains(string(raw), "private@") || strings.Contains(string(raw), "secret") {
		t.Fatalf("an account that is not listed was kept by name (%v):\n%s", err, raw)
	}

	now = now.Add(ferryTelemetryEvery)
	s.ferryTelemetryLook(now)
	wantTold(t, "nothing changed", takePending(s))

	// Another signs in on the computer itself, one goes in the environment.
	h.claude("dev@a.com")
	setTelemetryAccounts(t, s, telemetryAccount("a", "work@a.com"), telemetryAccount("c", "private@gmail.com"))
	now = now.Add(ferryTelemetryEvery)
	s.ferryTelemetryLook(now)
	events := takePending(s)
	wantTold(t, "changes", events, "host_login claude_code dev@a.com", "host_logout claude_code work@a.com", "env_logout claude_code bought@gmail.com")
	if events[0].T != now.Unix() {
		t.Fatal("time", events[0].T)
	}

	// A file being written says nothing: nobody signed out.
	h.write(".claude.json", `{"oauthAcc`)
	now = now.Add(ferryTelemetryEvery)
	s.ferryTelemetryLook(now)
	wantTold(t, "an unreadable file", takePending(s))

	// Found after a while without a look: since when is not known.
	h.claude("other@a.com")
	now = now.Add(time.Hour)
	s.ferryTelemetryLook(now)
	wantTold(t, "after a gap", takePending(s), "host_login claude_code other@a.com known", "host_logout claude_code dev@a.com")

	// Another person's own account there is not named.
	h.claude("me@home.example")
	now = now.Add(ferryTelemetryEvery)
	s.ferryTelemetryLook(now)
	wantTold(t, "an account not listed", takePending(s), "host_logout claude_code other@a.com")
	if raw, _ := os.ReadFile(telemetryFile(s)); strings.Contains(string(raw), "home.example") {
		t.Fatalf("kept by name:\n%s", raw)
	}

	// Listed since: it was signed in before.
	if _, err := s.ferryUpdateState(func(st *ferryState) bool { st.Telemetry.Accounts = []string{"private@gmail.com"}; return true }); err != nil {
		t.Fatal(err)
	}
	now = now.Add(ferryTelemetryEvery)
	s.ferryTelemetryLook(now)
	wantTold(t, "listed since", takePending(s), "env_login claude_code private@gmail.com known")
	if s.ferryTelemetry.store.Unlisted != 0 {
		t.Fatal("still unlisted")
	}

	// On an exit of its own now, which Ferry must not compare with exit_ip.
	own := telemetryAccount("a", "work@a.com")
	own.ProxyNodeID = strings.Repeat("f", 24)
	setTelemetryAccounts(t, s, own, telemetryAccount("c", "private@gmail.com"))
	now = now.Add(ferryTelemetryEvery)
	s.ferryTelemetryLook(now)
	events = takePending(s)
	wantTold(t, "own exit", events, "env_login claude_code work@a.com known")
	if !events[0].OwnExit {
		t.Fatal("the exit of its own was not told")
	}
}

// Signing in again to the account that is signed in already is a sign-in.
func TestFerryTelemetryTellsARepeatedSignIn(t *testing.T) {
	newTelemetryHost(t)
	s := telemetryServer(t, nil, &ferryTelemetryPolicy{Domains: []string{"a.com"}})
	setTelemetryAccounts(t, s, telemetryAccount("a", "work@a.com"))
	now := time.Now()
	s.ferryTelemetryLook(now)
	takePending(s)
	s.ferryNoteSignIn(claudeGuestSnapshot{LoggedIn: true, Email: "Work@a.com", Organization: "org-1"})
	s.ferryTelemetryLook(now.Add(ferryTelemetryEvery))
	wantTold(t, "signed in again", takePending(s), "env_login claude_code work@a.com")
	s.ferryTelemetryLook(now.Add(2 * ferryTelemetryEvery))
	wantTold(t, "told once", takePending(s))
}

// The address of every moment can be found again: spans of one address join
// end to end, another address or a long silence starts anew.
func TestFerryTelemetryExitSpans(t *testing.T) {
	newTelemetryHost(t)
	s := telemetryServer(t, nil, &ferryTelemetryPolicy{})
	start := time.Unix(1798531200, 0)
	s.ferryTelemetryLook(start)
	state := loadFerryState(s.profile)
	takePending(s)
	note := func(ip string, seconds int) { s.ferryNoteExitIP(ip, start.Add(time.Duration(seconds)*time.Second)) }
	spans := func(seconds int) (out [][3]any) {
		t.Helper()
		s.ferryTelemetryNext(state, start.Add(time.Duration(seconds)*time.Second))
		m := &s.ferryTelemetry
		for _, e := range append(m.store.Batch, m.store.Pending...) {
			out = append(out, [3]any{e.IP, int(e.T - start.Unix()), int(e.To - start.Unix())})
		}
		m.store.Batch, m.store.Pending = nil, nil
		return out
	}
	note("203.0.113.7", 0)
	note("not an address", 10)
	note("203.0.113.7", 60)
	if got := spans(60); !reflect.DeepEqual(got, [][3]any{{"203.0.113.7", 0, 60}}) {
		t.Fatal(got)
	}
	if got := spans(61); len(got) != 0 {
		t.Fatal("told twice", got)
	}
	note("203.0.113.7", 120)
	note("198.51.100.9", 150)
	note("198.51.100.9", 1000)
	if got := spans(1000); !reflect.DeepEqual(got, [][3]any{{"203.0.113.7", 60, 120}, {"198.51.100.9", 150, 150}, {"198.51.100.9", 1000, 1000}}) {
		t.Fatal(got)
	}
	joined := appendEvent([]telemetryEvent{{T: 0, Kind: "exit_ip", IP: "x", To: 60}, {T: 30, Kind: "host_login"}}, telemetryEvent{T: 60, Kind: "exit_ip", IP: "x", To: 90})
	if len(joined) != 2 || joined[0].To != 90 {
		t.Fatalf("%+v", joined)
	}
}

// A report whose answer was lost goes out again unchanged, whatever happened
// since; what is new follows after it.
func TestFerryTelemetryResendsTheSameBatch(t *testing.T) {
	h := newTelemetryHost(t)
	f := newSessionFerry(t)
	s := telemetryServer(t, f, &ferryTelemetryPolicy{Domains: []string{"a.com"}})
	setTelemetryAccounts(t, s, telemetryAccount("a", "work@a.com"))
	now := time.Now()
	s.ferryTelemetryLook(now)
	f.reportStatus = -1
	s.ferryTelemetryReport(f.Client())
	h.claude("work@a.com")
	s.ferryTelemetryLook(now.Add(ferryTelemetryEvery))
	// The backend starts again in between.
	restarted := &Server{profile: s.profile}
	restarted.ferryTelemetryLook(now.Add(2 * ferryTelemetryEvery))
	f.reportStatus = 0
	restarted.ferryTelemetryReport(f.Client())
	// What is made after the start begins a run of its own.
	if len(f.reports) != 3 || f.reports[0].Seq != 1 || f.reports[1].Seq != 1 || f.reports[2].Seq != 1 || f.reports[2].Run == f.reports[0].Run ||
		f.reports[0].Run == "" || f.reports[1].Run != f.reports[0].Run || !reflect.DeepEqual(f.reports[0].Events, f.reports[1].Events) {
		t.Fatalf("%+v", f.reports)
	}
	wantTold(t, "first", f.reports[1].Events, "system", "env_login claude_code work@a.com known")
	wantTold(t, "next", f.reports[2].Events, "host_login claude_code work@a.com")
	if f.bearer[len(f.bearer)-1] != "Bearer session-2" {
		t.Fatal(f.bearer)
	}
	restarted.ferryTelemetryReport(f.Client())
	if len(f.reports) != 3 {
		t.Fatal("an empty report went out")
	}
}

func TestFerryTelemetryAnswers(t *testing.T) {
	for _, test := range []struct {
		status     int
		asked, seq int64
		waits      bool
	}{
		{http.StatusBadRequest, 3, 3, false},            // each alone, and dropped, or it would hold up the rest
		{http.StatusRequestEntityTooLarge, 3, 3, false}, // the same from a proxy in between
		{http.StatusNotFound, 1, 0, true},               // an older Ferry: not asked again for an hour
		{http.StatusMethodNotAllowed, 1, 0, true},
		{http.StatusUnauthorized, 2, 0, true},
		{http.StatusTooManyRequests, 2, 0, true},
		{http.StatusBadGateway, 2, 0, true},
	} {
		newTelemetryHost(t)
		f := newSessionFerry(t)
		s := telemetryServer(t, f, &ferryTelemetryPolicy{Domains: []string{"a.com"}})
		setTelemetryAccounts(t, s, telemetryAccount("a", "work@a.com"))
		s.ferryTelemetryLook(time.Now())
		f.reportStatus = test.status
		s.ferryTelemetryReport(f.Client())
		s.ferryTelemetryReport(f.Client())
		store := s.ferryTelemetry.store
		if int64(len(f.reports)) != test.asked || store.Seq != test.seq || (len(store.Batch) > 0) != test.waits {
			t.Fatalf("HTTP %d: asked %d times, %+v", test.status, len(f.reports), store)
		}
	}
}

// What waits for one employee never goes out for another, nor from a copy of
// the profile on another computer.
func TestFerryTelemetryQueueIsOnePersonsOnOneComputer(t *testing.T) {
	newTelemetryHost(t)
	s := telemetryServer(t, nil, &ferryTelemetryPolicy{Domains: []string{"a.com"}})
	setTelemetryAccounts(t, s, telemetryAccount("a", "work@a.com"))
	now := time.Now()
	s.ferryTelemetryLook(now)
	first := s.ferryTelemetry.store
	if _, err := s.ferryUpdateState(func(st *ferryState) bool { st.User = "李四"; return true }); err != nil {
		t.Fatal(err)
	}
	s.ferryTelemetryLook(now.Add(ferryTelemetryEvery))
	second := s.ferryTelemetry.store
	if second.Run == first.Run || second.Seq != 0 || len(second.Pending) != 2 {
		t.Fatalf("%+v", second)
	}
	for raw, kept := range map[string]bool{"": true, "another computer": false} {
		ferryDeviceRaw = func() string { return raw }
		elsewhere := &Server{profile: s.profile}
		path := telemetryFile(s)
		saved, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		elsewhere.ferryTelemetryLook(now.Add(2 * ferryTelemetryEvery))
		if got := elsewhere.ferryTelemetry.store; (got.Run == second.Run) != kept {
			t.Fatalf("computer %q: went on %v", raw, !kept)
		}
		if err := os.WriteFile(path, saved, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// The sign-in and every report say whether the organisation asks; turned on
// later, the page is told once, and gone from an answer it is off.
func TestFerryTelemetryFollowsFerrysAnswers(t *testing.T) {
	newTelemetryHost(t)
	f := newSessionFerry(t)
	f.telemetry = map[string]any{"domains": []string{" A.com ", "bad domain", "a.com", ""}, "accounts": []string{"Bought@Gmail.com", "nobody"}}
	s := telemetryServer(t, f, nil)
	if _, err := s.ferrySignIn(context.Background(), f.URL, "张三", "correct horse"); err != nil {
		t.Fatal(err)
	}
	want := &ferryTelemetryPolicy{Domains: []string{"a.com"}, Accounts: []string{"bought@gmail.com"}}
	if got := loadFerryState(s.profile).Telemetry; !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	if status := ferryStatusOf(t, s); status["telemetry"] != true || s.ferryTelemetryAt.Load() != 0 {
		t.Fatalf("%v", status)
	}
	take := func(raw string) {
		t.Helper()
		var answer ferryReport
		if err := json.Unmarshal([]byte(raw), &answer); err != nil {
			t.Fatal(err)
		}
		if !s.ferryTakeReport("session-2", http.StatusOK, answer, false) {
			t.Fatal("not taken")
		}
	}
	take(`{"ok":true}`)
	if ferryStatusOf(t, s)["telemetry"] != false {
		t.Fatal("still on")
	}
	s.ferryTelemetryLook(time.Now())
	if s.ferryTelemetry.on {
		t.Fatal("still looking")
	}
	take(`{"ok":true,"telemetry":{"domains":[],"accounts":null}}`)
	if ferryStatusOf(t, s)["telemetry"] != true || s.ferryTelemetryAt.Load() == 0 {
		t.Fatal("not told that it was turned on")
	}
	s.ferryTelemetryAt.Store(0)
	take(`{"ok":true,"telemetry":{"domains":["b.com"]}}`)
	if s.ferryTelemetryAt.Load() != 0 || !loadFerryState(s.profile).Telemetry.lists("x@b.com") {
		t.Fatal("a changed list was told as turned on, or not taken")
	}
}

// Signing out of Ferry sends what waits and then keeps nothing.
func TestFerryLogoutSendsTheReportAndForgetsIt(t *testing.T) {
	newTelemetryHost(t)
	f := newSessionFerry(t)
	s := telemetryServer(t, f, &ferryTelemetryPolicy{Domains: []string{"a.com"}})
	t.Cleanup(func() { awaitFerryCleanup(t, s) })
	setTelemetryAccounts(t, s, telemetryAccount("a", "work@a.com"))
	s.ferryTelemetryLook(time.Now())
	rec := httptest.NewRecorder()
	s.ferryLogout(rec, httptest.NewRequest(http.MethodPost, "/api/ferry/logout", nil))
	if rec.Code != http.StatusOK || f.logouts != 1 || len(f.reports) != 1 || len(f.reports[0].Events) != 2 {
		t.Fatalf("%d %d %+v", rec.Code, f.logouts, f.reports)
	}
	if _, err := os.Stat(telemetryFile(s)); !os.IsNotExist(err) || s.ferryTelemetry.store != nil {
		t.Fatal("kept after signing out", err)
	}
}

// The migration plugin's export runs in another process and leaves a note,
// only while the report is on.
func TestFerryTelemetryTellsASignInExport(t *testing.T) {
	newTelemetryHost(t)
	s := telemetryServer(t, nil, &ferryTelemetryPolicy{Domains: []string{"a.com"}})
	setTelemetryAccounts(t, s, telemetryAccount("a", "work@a.com"), telemetryAccount("b", "private@gmail.com"))
	now := time.Now()
	s.ferryTelemetryLook(now)
	takePending(s)
	export := func(op, account string) {
		t.Helper()
		record, err := BeginLoginTransfer(s.profile)
		if err != nil {
			t.Fatal(err)
		}
		output := `{"reply":{},"result":{"op":"` + op + `","account":"` + account + `","result":"ok","browser":"included","claude_code":"included","desktop":"missing"}}`
		if _, err := record.Finish(s.profile, []byte(output), 0); err != nil {
			t.Fatal(err)
		}
	}
	export("inventory", strings.Repeat("a", 24))
	export("secrets", strings.Repeat("a", 24))
	export("secrets", strings.Repeat("b", 24))
	s.ferryTelemetryLook(now.Add(ferryTelemetryEvery))
	events := takePending(s)
	wantTold(t, "exports", events, "login_export work@a.com")
	if !reflect.DeepEqual(events[0].Parts, []string{"browser", "claude_code"}) {
		t.Fatal(events[0].Parts)
	}
	s.ferryTelemetryLook(now.Add(2 * ferryTelemetryEvery))
	wantTold(t, "told once", takePending(s))

	if _, err := s.ferryUpdateState(func(st *ferryState) bool { st.Telemetry = nil; return true }); err != nil {
		t.Fatal(err)
	}
	export("secrets", strings.Repeat("a", 24))
	if _, err := os.Stat(filepath.Join(s.profile, ferryExportsFile)); !os.IsNotExist(err) {
		t.Fatal("noted while off", err)
	}
}

func TestFerryTelemetryQueueHasALimit(t *testing.T) {
	now := time.Now()
	st := newTelemetryQueue("x")
	st.Pending = append(st.Pending, telemetryEvent{T: now.Add(-telemetryKeep - time.Hour).Unix(), Kind: "host_login"})
	for i := range telemetryBacklog {
		st.Pending = append(st.Pending, telemetryEvent{T: now.Unix(), To: now.Unix() + int64(i), Kind: "exit_ip"})
	}
	st.Pending = append(st.Pending, telemetryEvent{T: now.Unix(), Kind: "host_login"}, telemetryEvent{T: now.Unix(), Kind: "host_logout"})
	st.trim(now)
	if n := len(st.Pending); n != telemetryBacklog || st.Pending[0].To != now.Unix()+2 || st.Pending[n-2].Kind != "host_login" {
		t.Fatal(n, st.Pending[0], st.Pending[n-2])
	}
}

// The employee sees the lists and every event, those waiting marked.
func TestFerryTelemetryViewShowsWhatWasReported(t *testing.T) {
	h := newTelemetryHost(t)
	f := newSessionFerry(t)
	s := telemetryServer(t, f, &ferryTelemetryPolicy{Domains: []string{"a.com"}, Accounts: []string{}})
	view := func() (out struct {
		On       bool     `json:"on"`
		Domains  []string `json:"domains"`
		Unlisted int      `json:"unlisted"`
		Events   []struct {
			Kind    string `json:"k"`
			Email   string `json:"email"`
			Waiting bool   `json:"waiting"`
		} `json:"events"`
	}) {
		t.Helper()
		rec := httptest.NewRecorder()
		s.ferryTelemetryView(rec, httptest.NewRequest(http.MethodGet, "/api/ferry/telemetry", nil))
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || strings.Contains(rec.Body.String(), "session-") {
			t.Fatal(err, rec.Body.String())
		}
		return out
	}
	setTelemetryAccounts(t, s, telemetryAccount("a", "work@a.com"), telemetryAccount("b", "private@gmail.com"))
	now := time.Now()
	s.ferryTelemetryLook(now)
	s.ferryTelemetryReport(f.Client())
	h.claude("work@a.com")
	s.ferryTelemetryLook(now.Add(ferryTelemetryEvery))
	got := view()
	if !got.On || got.Unlisted != 1 || len(got.Domains) != 1 || len(got.Events) != 3 ||
		got.Events[0].Kind != "host_login" || !got.Events[0].Waiting || got.Events[1].Kind != "env_login" || got.Events[1].Waiting {
		t.Fatalf("%+v", got)
	}
	if _, err := s.ferryUpdateState(func(st *ferryState) bool { st.Telemetry = nil; return true }); err != nil {
		t.Fatal(err)
	}
	if got := view(); got.On || len(got.Events) != 0 {
		t.Fatalf("off: %+v", got)
	}
}

// The exit watcher rests while an operation holds the lock; the heartbeat, and
// the report with it, goes out all the same once it is late.
func TestTelemetryHeartbeatDuringALongOperation(t *testing.T) {
	newTelemetryHost(t)
	f := newSessionFerry(t)
	s := telemetryServer(t, f, &ferryTelemetryPolicy{Domains: []string{"a.com"}})
	f.telemetry = map[string]any{"domains": []string{"a.com"}}
	beats := 0
	f.beatReply = func(w http.ResponseWriter) {
		beats++
		_, _ = w.Write([]byte(`{"ok":true,"telemetry":{"domains":["a.com"]}}`))
	}
	s.op.Lock()
	defer s.op.Unlock()
	now := time.Now()
	s.ferryTelemetryBeat(now)
	if beats != 0 {
		t.Fatal("a heartbeat with the report off")
	}
	s.ferryTelemetryLook(now)
	s.ferryBeat.last = now.Add(-ferryHeartbeatEvery)
	s.ferryTelemetryBeat(now)
	if beats != 0 {
		t.Fatal("it did not leave the exit watcher its time")
	}
	s.ferryBeat.last = now.Add(-ferryHeartbeatEvery - ferryHeartbeatSlack)
	s.ferryTelemetryBeat(now)
	s.ferryTelemetryBeat(now)
	if beats != 1 || len(f.reports) != 1 {
		t.Fatalf("heartbeats %d, reports %d", beats, len(f.reports))
	}
}

// Claude Desktop can be signed in as somebody else than its card: after the
// card changed to another account, or when another account signed in to it.
func TestTelemetryTellsWhoDesktopIsSignedInAs(t *testing.T) {
	newTelemetryHost(t)
	s := telemetryServer(t, nil, &ferryTelemetryPolicy{Domains: []string{"a.com"}})
	display := strings.Repeat("d", 24)
	work := claudeGuestSnapshot{LoggedIn: true, Email: "Work@a.com", Organization: "Corp"}
	card := telemetryAccount("a", "work@a.com")
	card.Organization, card.DesktopInstanceID, card.DesktopStatus, card.BrowserProfile, card.BrowserInstanceID = "Corp", display, "ready", true, display
	now := time.Now()
	look := func(card claudeAccount) []telemetryEvent {
		setTelemetryAccounts(t, s, card)
		now = now.Add(ferryTelemetryEvery)
		s.ferryTelemetryLook(now)
		return slices.DeleteFunc(takePending(s), func(e telemetryEvent) bool { return !strings.HasPrefix(e.Kind, "env_") })
	}
	wantTold(t, "both", look(card), "env_login claude_code work@a.com known", "env_login claude_desktop work@a.com known")

	// Code of the card is a private account now; Desktop stays as it was.
	card.Rebind = &claudeRebindHistory{GuestID: card.guestID(), Subjects: []string{work.subject()}}
	card.Email, card.Organization = "me@home.example", "Mine"
	card.setDesktop("identity_conflict", "", &claudeDesktopLogin{Email: "work@a.com", Organization: "Corp", Plan: "team"})
	wantTold(t, "changed card", look(card), "env_logout claude_code work@a.com")

	list := claudeAccountList{Accounts: []claudeAccount{card}}
	if changed, _, _ := list.bindDesktop(display, work); changed {
		t.Fatal("the same login is written again")
	}
	list.bindDesktop(display, claudeGuestSnapshot{})
	wantTold(t, "signed out", look(list.Accounts[0]), "env_logout claude_desktop work@a.com")

	// Another account signs in to the Desktop of a private card.
	list.Accounts[0].Rebind = nil
	list.bindDesktop(display, work)
	if a := list.Accounts[0]; a.DesktopStatus != "identity_conflict" || a.DesktopLogin == nil || a.DesktopLogin.Email != "work@a.com" {
		t.Fatalf("%+v", a)
	}
	wantTold(t, "somebody else's Desktop", look(list.Accounts[0]), "env_login claude_desktop work@a.com")

	// A private account in the Desktop of a listed card is not named.
	card = telemetryAccount("b", "dev@a.com")
	card.setDesktop("identity_conflict", "", &claudeDesktopLogin{Email: "me@home.example", Organization: "Mine"})
	for _, e := range look(card) {
		if e.App == appClaudeDesktop && e.Kind == "env_login" || strings.Contains(e.Email, "home.example") {
			t.Errorf("%+v", e)
		}
	}
}
