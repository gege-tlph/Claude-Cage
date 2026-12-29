package workbench

import (
	"context"
	"encoding/json"
	"errors"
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
	list := func(accounts ...claudeAccount) claudeAccountList { return claudeAccountList{Accounts: accounts} }
	sessions := map[string]claudeSelection{
		"s-dev":     {ID: other.ID, Subject: claudeIdentityHash(other.Email, other.Organization)},
		"s-private": {ID: private.ID},
	}
	for name, test := range map[string]struct {
		list            claudeAccountList
		source, session string
		email           string
		told            bool
	}{
		"its own directory":               {list(work, private), work.ID, "", "work@a.com", true},
		"a private one's directory":       {list(work, private), private.ID, "", "", false},
		"a session Cage opened":           {list(work, other, private), "default", "s-dev", "dev@a.com", true},
		"a private session":               {list(work, other, private), "default", "s-private", "", false},
		"the only account":                {list(work), "default", "?", "work@a.com", true},
		"the only account, private":       {list(private), "default", "?", "", false},
		"one of the organisation's":       {list(work, other), "default", "?", "", true},
		"one of several, a private among": {list(work, private), "default", "?", "", false},
		"nobody signed in":                {list(), "default", "?", "", false},
	} {
		q := newTelemetryQueue("x")
		q.present(environmentLogins(test.list), nil, policy, true, time.Now())
		login, ok := refusedAccount(test.list, sessions, test.source, test.session, policy, q.presentAt(refusedAt))
		if ok != test.told || ok && login.Email != test.email {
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
