package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestClaudeUnofficialHelper(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		python, err = exec.LookPath("python")
	}
	if err != nil {
		t.Skip("Python unavailable")
	}
	if output, err := exec.Command(python, "-I", "claude_unofficial_test.py").CombinedOutput(); err != nil {
		t.Fatalf("helper: %v\n%s", err, output)
	}
	// Packed as the environment runs it: it parses, and fails without a word.
	cmd := exec.Command(python, "-I", "-c", unofficialProgram)
	cmd.Stdin = strings.NewReader(`{}`)
	if output, err := cmd.Output(); err == nil || strings.TrimSpace(string(output)) != `{"error":"programs_unavailable"}` {
		t.Fatalf("packed: %v %s", err, output)
	}
}

func useServer(t *testing.T, f *sessionFerry, answers ...string) (*Server, *[]string) {
	t.Helper()
	newTelemetryHost(t)
	s := telemetryServer(t, f, &ferryTelemetryPolicy{Domains: []string{"a.com"}})
	s.ready = true
	calls := &[]string{}
	oldRead := readUnofficial
	t.Cleanup(func() { readUnofficial = oldRead })
	readUnofficial = func(_ context.Context, _ Guest, since float64, memory json.RawMessage) (unofficialAnswer, error) {
		sent, _ := json.Marshal([]any{since, memory})
		*calls = append(*calls, "programs "+string(sent))
		var answer unofficialAnswer
		if len(answers) == 0 {
			return answer, errors.New("not running")
		}
		if err := json.Unmarshal([]byte(answers[0]), &answer); err != nil {
			t.Fatal(err)
		}
		answers = answers[1:]
		return answer, nil
	}
	return s, calls
}

const programHash = "abababababababababababababababababababababababababababababababab"

// A program is told once, again when it is proven or more is known, and once
// a day; only a proven proxy is severe.
func TestTelemetryTellsUnofficialUse(t *testing.T) {
	suspected := `{"role":"proxy","tool":"helper","evidence":["connected","listening"],"port":8317,"record":"` + programHash + `"}`
	proven := `{"role":"proxy","tool":"helper","sure":true,"evidence":["listening","subscription_token"],"port":8317,"record":"C:\\x"}`
	at := time.Now().Add(-time.Hour).Unix()
	granted := strconv.FormatInt(at, 10)
	s, calls := useServer(t, nil,
		`{"version":1,"now":100,"memory":{"k":1,"l":true},"found":[`+suspected+`]}`,
		`{"version":1,"now":200,"memory":{},"found":[`+suspected+`],"grants":[`+granted+`]}`,
		`{"version":1,"now":300,"memory":{},"found":[`+proven+`,{"role":"client","tool":"../x y","evidence":["connected"]},{"role":"client","tool":"z","evidence":[]}],"grants":[`+granted+`]}`,
		`{"version":1,"now":400,"memory":{},"found":[`+suspected+`]}`,
		`{"version":1,"now":500,"memory":{},"found":[`+suspected+`]}`)
	setTelemetryAccounts(t, s, telemetryAccount("a", "work@a.com"))
	now := time.Now()
	ctx := context.Background()
	s.ferryTelemetryLook(now)
	takePending(s)
	next := func(after time.Duration) []telemetryEvent {
		now = now.Add(after)
		s.telemetryUse(ctx, now)
		return takePending(s)
	}
	events := next(0)
	if len(events) != 1 || events[0].Role != "proxy" || events[0].Sure || events[0].Severe || events[0].Record != programHash || len(events[0].ID) != 16 || events[0].Port != 8317 {
		t.Fatalf("suspected: %+v", events)
	}
	if got := next(time.Second); len(got) != 0 {
		t.Fatalf("not due: %+v", got)
	}
	events = next(telemetryUseEvery)
	if len(events) != 1 || events[0].Role != "grant" || events[0].T != at || events[0].Severe {
		t.Fatalf("a grant: %+v", events)
	}
	events = next(telemetryUseEvery)
	if len(events) != 2 || !events[0].Sure || !events[0].Severe || events[0].Record != "" || !reflect.DeepEqual(events[0].Evidence, []string{"connected", "listening", "subscription_token"}) || events[1].Tool != "" {
		t.Fatalf("proven: %+v", events)
	}
	if got := next(telemetryUseEvery); len(got) != 0 {
		t.Fatalf("nothing new: %+v", got)
	}
	if got := next(25 * time.Hour); len(got) != 1 {
		t.Fatalf("a day later: %+v", got)
	}
	if programs := *calls; programs[0] != `programs [0,null]` || programs[1] != `programs [100,{"k":1,"l":true}]` {
		t.Fatal(programs)
	}
}

// Nothing is looked at for accounts that are not the organisation's, nor with
// the environment stopped.
func TestTelemetryUseOnlyWithAListedAccount(t *testing.T) {
	s, calls := useServer(t, nil)
	setTelemetryAccounts(t, s, telemetryAccount("c", "private@gmail.com"))
	now := time.Now()
	s.ferryTelemetryLook(now)
	s.telemetryUse(context.Background(), now)
	setTelemetryAccounts(t, s, telemetryAccount("a", "work@a.com"))
	s.ready = false
	s.telemetryUse(context.Background(), now)
	if len(*calls) != 0 {
		t.Fatal(*calls)
	}
	s.ready = true
	s.telemetryUse(context.Background(), now)
	if len(*calls) != 1 {
		t.Fatal(*calls)
	}
}

func TestTelemetryQuotaReadings(t *testing.T) {
	q := newTelemetryQueue("x")
	now := time.Now()
	account := telemetryAccount("a", "work@a.com")
	read := func(at time.Time, used float64, tokens int64) []telemetryEvent {
		account.Quota = &claudeQuota{ObservedAt: at.Unix(), FiveHour: &claudeWindow{UsedPercentage: used, ResetsAt: 99}}
		q.Pending = nil
		var counted *int64
		if tokens >= 0 {
			counted = &tokens
		}
		q.quotas([]claudeAccount{account}, counted, at)
		return q.Pending
	}
	first := read(now, 10, 1000)
	if len(first) != 1 || *first[0].FiveHour != 10 || first[0].FiveReset != 99 || first[0].SevenDay != nil || first[0].Tokens != nil || first[0].Email != "work@a.com" || first[0].Other {
		t.Fatalf("%+v", first)
	}
	if got := read(now.Add(time.Minute), 11, 1000); len(got) != 0 {
		t.Fatalf("too soon: %+v", got)
	}
	account.DesktopStatus = "ready"
	if got := read(now.Add(20*time.Minute), 30, 1000); len(got) != 1 || got[0].Tokens == nil || *got[0].Tokens != 0 || !got[0].Other {
		t.Fatalf("used by no Claude Code here: %+v", got)
	}
	if got := read(now.Add(40*time.Minute), 30, 500); len(got) != 1 || got[0].Tokens != nil {
		t.Fatalf("the count was cleared: %+v", got)
	}
	if got := read(now.Add(60*time.Minute), 30, -1); len(got) != 1 || got[0].Tokens != nil {
		t.Fatalf("not counted: %+v", got)
	}
	raw, _ := json.Marshal(telemetryEvent{Kind: "quota", telemetryQuota: telemetryQuota{FiveHour: new(float64), Tokens: new(int64)}})
	if !strings.Contains(string(raw), `"five_hour":0`) || !strings.Contains(string(raw), `"tokens":0`) {
		t.Fatalf("a zero is a reading: %s", raw)
	}
	q.Batch = []telemetryEvent{{Kind: "quota", agentLogin: agentLogin{Email: "a"}, T: 1}, {Kind: "quota", agentLogin: agentLogin{Email: "b"}, T: 2}, {Kind: "quota", agentLogin: agentLogin{Email: "a"}, T: 3}}
	q.done(now)
	if len(q.Sent) != 2 || q.Sent[0].T != 2 || q.Sent[1].T != 3 {
		t.Fatalf("%+v", q.Sent)
	}
}

// What is severe goes out at once, not with the next heartbeat, and is tried
// again until Ferry has it; it is the last to go from a full queue.
func TestTelemetrySendsWhatIsSevereAtOnce(t *testing.T) {
	f := newSessionFerry(t)
	s, _ := useServer(t, f)
	now := time.Now()
	s.ferryTelemetryLook(now)
	s.ferryTelemetryUrgent(now)
	if len(f.reports) != 0 {
		t.Fatal("nothing severe waits")
	}
	s.ferryTelemetry.store.evidence(telemetryEvent{T: now.Unix(), Kind: "refusal", Severe: true}, "", "")
	f.reportStatus = http.StatusBadGateway
	s.ferryTelemetryUrgent(now)
	s.ferryTelemetryUrgent(now.Add(time.Second))
	f.reportStatus = 0
	s.ferryTelemetryUrgent(now.Add(ferryTelemetryUrgentAgain))
	s.ferryTelemetryUrgent(now.Add(2 * ferryTelemetryUrgentAgain))
	if len(f.reports) != 2 || f.reports[0].Seq != f.reports[1].Seq || !reflect.DeepEqual(f.reports[0].Events, f.reports[1].Events) {
		t.Fatalf("%+v", f.reports)
	}
	q := newTelemetryQueue("x")
	q.evidence(telemetryEvent{T: now.Unix(), Kind: "refusal", Severe: true}, "", "")
	for range telemetryBacklog + 5 {
		q.Pending = append(q.Pending, telemetryEvent{T: now.Unix(), Kind: "job"})
	}
	q.trim(now)
	if len(q.Pending) != telemetryBacklog || !q.Pending[0].Severe {
		t.Fatal(len(q.Pending), q.Pending[0])
	}
}

// A quiet computer still says once an hour that it reports.
func TestTelemetryReportsWithNothingToSay(t *testing.T) {
	q := newTelemetryQueue("x")
	now := time.Now()
	if body := q.next(now); !strings.Contains(string(body), `"events":[]`) {
		t.Fatalf("the first: %s", body)
	}
	q.done(now)
	for after, due := range map[time.Duration]bool{time.Second: false, telemetryQuiet - time.Minute: false, telemetryQuiet: true, -time.Minute: true} {
		again := *q
		if body := again.next(now.Add(after)); (body != nil) != due {
			t.Fatalf("%v: %s", after, body)
		}
	}
	q.next(now.Add(telemetryQuiet))
	q.refused(now.Add(telemetryQuiet))
	if body := q.next(now.Add(telemetryQuiet + time.Minute)); body != nil || q.Seq != 2 {
		t.Fatalf("%d %s", q.Seq, body)
	}
}
