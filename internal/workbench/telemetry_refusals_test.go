package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestClaudeRefusalsHelper(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		python, err = exec.LookPath("python")
	}
	if err != nil {
		t.Skip("Python unavailable")
	}
	if output, err := exec.Command(python, "-I", "claude_refusals_test.py").CombinedOutput(); err != nil {
		t.Fatalf("helper: %v\n%s", err, output)
	}
	// As the environment runs it, one program after the other.
	cmd := exec.Command(python, "-I", "-c", refusalsProgram)
	cmd.Stdin = strings.NewReader(`{"since":0}`)
	home := t.TempDir()
	cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home)
	output, err := cmd.Output()
	var answer refusalAnswer
	if err != nil || json.Unmarshal(output, &answer) != nil || answer.Version != 1 || answer.Now <= 0 {
		t.Fatalf("packed: %v %s", err, output)
	}
}

func refusalServer(t *testing.T, policy *ferryTelemetryPolicy, answers ...string) (*Server, *[]refusalRequest) {
	t.Helper()
	newTelemetryHost(t)
	s := telemetryServer(t, nil, policy)
	s.ready = true
	requests := &[]refusalRequest{}
	old := readRefusals
	t.Cleanup(func() { readRefusals = old })
	readRefusals = func(_ context.Context, _ Guest, request refusalRequest) (refusalAnswer, error) {
		*requests = append(*requests, request)
		var answer refusalAnswer
		if len(answers) == 0 {
			return answer, errors.New("not running")
		}
		if err := json.Unmarshal([]byte(answers[0]), &answer); err != nil {
			t.Fatal(err)
		}
		answers = answers[1:]
		return answer, nil
	}
	return s, requests
}

const refusedSession = "0f6b1c9e-7a55-4a3e-9f0a-1b2c3d4e5f60"

var refusedAt = time.Now().Add(-time.Hour).Unix()

func refused(id, source, session string) string {
	return `{"id":"` + id + `","t":` + strconv.FormatInt(refusedAt, 10) + `,"model":"claude-opus-5-6","category":"cyber","title":"Scan C:\\Users\\ann\\x for work@a.com","source":"` + source + `","session":"` + session + `","record":"` + programHash + `"}`
}

func TestTelemetryTellsRefusedAnswers(t *testing.T) {
	policy := &ferryTelemetryPolicy{Domains: []string{"a.com"}, Titles: true}
	s, requests := refusalServer(t, policy,
		`{"version":1,"now":100,"files":{}}`,
		`{"version":1,"now":200,"files":{"f":7},"refusals":[`+refused("a1a1a1a1a1a1a1a1", "default", refusedSession)+`]}`,
		`{"version":1,"now":300,"files":{"f":9},"pending":true,"refusals":[`+refused("a1a1a1a1a1a1a1a1", "default", refusedSession)+`,`+refused("b2b2b2b2b2b2b2b2", "default", refusedSession)+`]}`)
	setTelemetryAccounts(t, s, telemetryAccount("a", "work@a.com"))
	now := time.Now()
	ctx := context.Background()
	s.ferryTelemetryLook(now)
	takePending(s)
	s.telemetryRefusals(ctx, now)
	s.telemetryRefusals(ctx, now) // Not due yet.
	s.telemetryRefusals(ctx, now.Add(telemetryRefusalsEvery))
	events := takePending(s)
	wantTold(t, "refused", events, "refusal claude_code work@a.com")
	if e := events[0]; !e.Severe || e.ID != "a1a1a1a1a1a1a1a1" || e.Record != programHash || e.Model != "claude-opus-5-6" || e.Category != "cyber" || e.T != refusedAt || e.Title != "Scan [home path]" && !strings.HasPrefix(e.Title, "Scan [home path]") || strings.Contains(e.Title, "ann") {
		t.Fatalf("%+v", e)
	}
	s.telemetryRefusals(ctx, now.Add(2*telemetryRefusalsEvery))
	wantTold(t, "each once", takePending(s), "refusal claude_code work@a.com")
	s.telemetryRefusals(ctx, now.Add(3*telemetryRefusalsEvery))
	want := []refusalRequest{
		{Titles: true},
		{Start: 100, Since: 100, Files: map[string]int64{}, Titles: true},
		{Start: 100, Since: 200, Files: map[string]int64{"f": 7}, Titles: true},
		{Start: 100, Since: 200, Files: map[string]int64{"f": 9}, Titles: true}, // The look before did not get through.
	}
	if !reflect.DeepEqual(*requests, want) {
		t.Fatalf("%+v", *requests)
	}
}

// Without the organisation's word for it, the title stays; off, or with the
// environment stopped, nothing is read.
func TestTelemetryRefusalsKeepToWhatWasAsked(t *testing.T) {
	s, requests := refusalServer(t, &ferryTelemetryPolicy{Domains: []string{"a.com"}}, `{"version":1,"now":200,"files":{},"refusals":[`+refused("r1", "default", "")+`]}`)
	setTelemetryAccounts(t, s, telemetryAccount("a", "work@a.com"))
	now := time.Now()
	s.telemetryRefusals(context.Background(), now) // No look yet.
	s.ferryTelemetryLook(now)
	takePending(s)
	s.ready = false
	s.telemetryRefusals(context.Background(), now)
	if len(*requests) != 0 {
		t.Fatal("read all the same", *requests)
	}
	s.ready = true
	s.telemetryRefusals(context.Background(), now)
	if events := takePending(s); len(events) != 1 || events[0].Title != "" || (*requests)[0].Titles {
		t.Fatalf("%+v %+v", events, *requests)
	}
	if _, err := s.ferryUpdateState(func(st *ferryState) bool { st.Telemetry = nil; return true }); err != nil {
		t.Fatal(err)
	}
	s.telemetryRefusals(context.Background(), now.Add(time.Hour))
	if len(*requests) != 1 {
		t.Fatal("read while off")
	}
}

// Whose session it was: the directory, the session Cage opened, the only
// account there is. An account that is not listed is never told, nor is one
// that may be such an account.
func TestRefusedAccount(t *testing.T) {
	policy := &ferryTelemetryPolicy{Domains: []string{"a.com"}}
	work, other, private := telemetryAccount("a", "work@a.com"), telemetryAccount("b", "dev@a.com"), telemetryAccount("c", "private@gmail.com")
	second := telemetryAccount("d", "work@a.com") // The same address in another organisation.
	second.Organization, second.Plan = "org-2", "max"
	list := func(accounts ...claudeAccount) claudeAccountList { return claudeAccountList{Accounts: accounts} }
	// Changed to another account since the session was opened.
	changed := func(card, before claudeAccount) claudeAccount {
		card.Rebind = &claudeRebindHistory{GuestID: card.guestID(), Subjects: []string{before.subject()}}
		return card
	}
	sessions := map[string]claudeSelection{
		"s-dev":     {ID: other.ID, Subject: claudeIdentityHash(other.Email, other.Organization)},
		"s-private": {ID: private.ID, Subject: private.subject()},
	}
	for name, test := range map[string]struct {
		list            claudeAccountList
		source, session string
		email, org      string
		told            bool
	}{
		"its own directory":                {list(work, private), work.ID, "", "work@a.com", "org-1", true},
		"a private one's directory":        {list(work, private), private.ID, "", "", "", false},
		"a session Cage opened":            {list(work, other, private), "default", "s-dev", "dev@a.com", "org-1", true},
		"a private session":                {list(work, other, private), "default", "s-private", "", "", false},
		"the only account":                 {list(work), "default", "?", "work@a.com", "org-1", true},
		"the only account, private":        {list(private), "default", "?", "", "", false},
		"one of the organisation's":        {list(work, other), "default", "?", "", "", true},
		"one of several, a private among":  {list(work, private), "default", "?", "", "", false},
		"nobody signed in":                 {list(), "default", "?", "", "", false},
		"one address, two organisations":   {list(work, second), "default", "?", "work@a.com", "", true},
		"two addresses, one of them twice": {list(work, other, second), "default", "?", "", "", true},
		"one address twice and a private":  {list(work, second, private), "default", "?", "", "", false},
		"a card that was private then":     {list(changed(work, private)), "default", "s-private", "", "", false},
		"the same, its own directory":      {list(changed(work, private)), work.guestID(), "s-private", "", "", false},
		"a card that was another then":     {list(changed(private, other)), "default", "s-dev", "dev@a.com", "org-1", true},
	} {
		q := newTelemetryQueue("x")
		then := test.list
		if len(then.Accounts) == 1 && then.Accounts[0].Rebind != nil {
			then = list(map[string]claudeAccount{"s-private": private, "s-dev": other}[test.session])
		}
		q.present(environmentLogins(then), nil, policy, true, time.Now())
		login, ok := refusedAccount(test.list, sessions, test.source, test.session, policy, q.presentAt(refusedAt))
		if ok != test.told || ok && (login.Email != test.email || login.Org != test.org || (login.Plan == "") != (test.org == "")) {
			t.Errorf("%s: %+v %v", name, login, ok)
		}
	}

	profile := t.TempDir()
	if err := os.MkdirAll(filepath.Join(profile, "mobile-cli-sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	record, _ := json.Marshal(mobileRecord{CLIID: refusedSession, Account: claudeSelection{ID: work.ID, Subject: "x"}})
	for name, data := range map[string]string{"1.json": string(record), "2.json": "{", "3.txt": string(record)} {
		if err := os.WriteFile(filepath.Join(profile, "mobile-cli-sessions", name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := sessionAccounts(profile); len(got) != 1 || got[refusedSession].ID != work.ID {
		t.Fatalf("%+v", got)
	}
}

// signedIn is an answer of the look with a sign-in in the shared directory.
func signedIn(now, at int64, key string, refusals ...string) string {
	return fmt.Sprintf(`{"version":1,"now":%d,"files":{},"login":{"key":%q,"at":%d},"refusals":[%s]}`, now, key, at, strings.Join(refusals, ","))
}

// A sign-in made without Cage (over SSH, by a program) is found by the look,
// and what was refused to it before is told as its own.
func TestTelemetryFindsASignInMadeWithoutCage(t *testing.T) {
	old, now := refusedAt-60, time.Now()
	s, _ := refusalServer(t, &ferryTelemetryPolicy{Domains: []string{"a.com"}},
		signedIn(old-600, 0, ""),
		signedIn(refusedAt+30, old, "k1", refused("a1a1a1a1a1a1a1a1", "default", refusedSession)),
		signedIn(refusedAt+30, old, "k1", refused("a1a1a1a1a1a1a1a1", "default", refusedSession)),
		signedIn(refusedAt+150, old, "k1"),
		signedIn(refusedAt+270, refusedAt+200, "k2"),
		signedIn(refusedAt+390, refusedAt+200, "k2", strings.Replace(refused("b2b2b2b2b2b2b2b2", "default", ""), strconv.FormatInt(refusedAt, 10), strconv.FormatInt(now.Unix(), 10), 1)),
		signedIn(refusedAt+510, refusedAt+500, "k3"),
		signedIn(refusedAt+630, 0, ""))
	s.account = &localAccount{path: filepath.Join(s.profile, "account.json"), record: &accountRecord{Version: 1, Username: "Test"}}
	s.account.setKey(make([]byte, 32))
	t.Cleanup(func() { s.account.lock() })
	reading, failing, asked := claudeGuestSnapshot{}, false, 0
	s.claudeAccounts.probe = func(context.Context, string) (claudeGuestSnapshot, error) {
		asked++
		if failing {
			return claudeGuestSnapshot{}, errors.New("not now")
		}
		return reading, nil
	}
	round := 0
	look := func() []telemetryEvent {
		at := now.Add(time.Duration(round) * telemetryRefusalsEvery)
		round++
		s.telemetryRefusals(context.Background(), at)
		return takePending(s)
	}
	s.ferryTelemetryLook(now)
	takePending(s)
	wantTold(t, "nobody signed in", look())
	reading, failing = claudeGuestSnapshot{LoggedIn: true, Email: "work@a.com", Plan: "team"}, true
	wantTold(t, "the sign-in cannot be read", look())
	failing = false
	events := look()
	wantTold(t, "found", events, "env_login claude_code work@a.com", "refusal claude_code work@a.com")
	if events[0].T != old || events[0].Known {
		t.Fatalf("%+v", events[0])
	}
	asked = 0
	wantTold(t, "the same one", look())
	if asked != 0 {
		t.Fatalf("asked %d times for the same sign-in", asked)
	}
	wantTold(t, "its tokens renewed", look())
	if asked != 1 {
		t.Fatalf("asked %d times for new tokens", asked)
	}
	// Its card is removed, the sign-in stays: so does the report, over a
	// start of Cage too.
	list, err := s.loadClaudeAccounts()
	if err != nil || len(list.Accounts) != 1 {
		t.Fatal(err, list.Accounts)
	}
	list.dismissDefault(claudeIdentityHash("work@a.com", ""))
	list.Accounts = list.Accounts[:0]
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	s.ferryTelemetryLook(now)
	wantTold(t, "without its card", takePending(s))
	s.ferryTelemetry.refusals = telemetryRefusalLook{}
	s.ferryTelemetryLook(now)
	wantTold(t, "not read yet since the start", takePending(s))
	wantTold(t, "refused without its card", look(), "refusal claude_code work@a.com")
	reading = claudeGuestSnapshot{}
	wantTold(t, "misread once", look())
	wantTold(t, "signed out without Cage", look(), "env_logout claude_code work@a.com")
}

// One that was there before the report began is told as known, and one that
// can never be read does not hold back what was refused.
func TestTelemetrySignInFromBeforeAndUnreadable(t *testing.T) {
	account := func(s *Server, probe func() (claudeGuestSnapshot, error)) {
		s.account = &localAccount{path: filepath.Join(s.profile, "account.json"), record: &accountRecord{Version: 1, Username: "Test"}}
		s.account.setKey(make([]byte, 32))
		t.Cleanup(func() { s.account.lock() })
		s.claudeAccounts.probe = func(context.Context, string) (claudeGuestSnapshot, error) { return probe() }
	}
	now := time.Now()
	s, _ := refusalServer(t, &ferryTelemetryPolicy{Domains: []string{"a.com"}}, signedIn(refusedAt, refusedAt-9000, "k1"))
	account(s, func() (claudeGuestSnapshot, error) {
		return claudeGuestSnapshot{LoggedIn: true, Email: "work@a.com"}, nil
	})
	s.ferryTelemetryLook(now)
	takePending(s)
	s.telemetryRefusals(context.Background(), now)
	if events := takePending(s); len(events) != 1 || events[0].Kind != "env_login" || !events[0].Known {
		t.Fatalf("%+v", events)
	}

	answer := signedIn(refusedAt+30, refusedAt-60, "k1", refused("a1a1a1a1a1a1a1a1", "default", refusedSession))
	s, _ = refusalServer(t, &ferryTelemetryPolicy{Domains: []string{"a.com"}}, answer, answer, answer)
	account(s, func() (claudeGuestSnapshot, error) { return claudeGuestSnapshot{}, errors.New("never") })
	setTelemetryAccounts(t, s, telemetryAccount("a", "work@a.com"))
	s.ferryTelemetryLook(now)
	takePending(s)
	for i := range telemetrySignInTries {
		s.telemetryRefusals(context.Background(), now.Add(time.Duration(i)*telemetryRefusalsEvery))
		want := []string{}
		if i == telemetrySignInTries-1 {
			want = append(want, "refusal claude_code work@a.com")
		}
		wantTold(t, strconv.Itoa(i), takePending(s), want...)
	}
}
