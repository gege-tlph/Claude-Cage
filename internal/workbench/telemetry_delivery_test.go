package workbench

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// unreliableFerry takes batches as Ferry does, each run and seq once, over a
// line and on a server that fail in every way they can.
type unreliableFerry struct {
	*httptest.Server
	fail  func() int // 0: none; 1: the request is lost; 2: taken, the answer lost; 3: 500
	taken map[string]bool
	got   []telemetryEvent
}

func newUnreliableFerry(t *testing.T) *unreliableFerry {
	t.Helper()
	f := &unreliableFerry{taken: map[string]bool{}, fail: func() int { return 0 }}
	f.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		how := f.fail()
		cut := func() {
			conn, _, _ := w.(http.Hijacker).Hijack()
			_ = conn.Close()
		}
		switch how {
		case 1:
			cut()
			return
		case 3:
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var report ferryTestReport
		if json.NewDecoder(r.Body).Decode(&report) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if key := report.Run + strconv.FormatInt(report.Seq, 10); !f.taken[key] {
			f.taken[key] = true
			for _, event := range report.Events {
				f.got = append(f.got, event)
			}
		}
		if how == 2 {
			cut()
			return
		}
		_, _ = w.Write([]byte(`{"seq":` + strconv.FormatInt(report.Seq, 10) + `}`))
	}))
	t.Cleanup(f.Close)
	old := ferryClientFor
	t.Cleanup(func() { ferryClientFor = old })
	ferryClientFor = func(*Server) (*http.Client, error) { return f.Client(), nil }
	return f
}

// Whatever fails on the way and wherever Cage ends, each event arrives once,
// what is severe and what is not each in its order.
func TestTelemetryDeliversEachEventOnce(t *testing.T) {
	newTelemetryHost(t)
	for seed := range uint64(8) {
		random := rand.New(rand.NewPCG(seed, 1))
		f := newUnreliableFerry(t)
		policy := &ferryTelemetryPolicy{Domains: []string{"a.com"}}
		s := telemetryServer(t, nil, policy)
		state := loadFerryState(s.profile)
		state.Server = f.URL
		if err := saveFerryState(s.profile, state); err != nil {
			t.Fatal(err)
		}
		f.fail = func() int { return random.IntN(5) }
		now := time.Now()
		start := func() {
			s = &Server{profile: s.profile} // As after a crash: only what is on the disk is left.
			s.ferryTelemetryLook(now)
		}
		start()
		var want []telemetryEvent
		m := func() *ferryTelemetryState { return &s.ferryTelemetry }
		for range 120 {
			now = now.Add(time.Duration(random.IntN(40)) * time.Minute) // Empty batches go out as well.
			switch random.IntN(4) {
			case 0, 1:
				m().mu.Lock()
				m().store.evidence(telemetryEvent{T: now.Unix(), Kind: "refusal", Severe: random.IntN(2) == 0}, "", programHash)
				want = append(want, m().store.Pending[len(m().store.Pending)-1])
				m().save(s.profile)
				m().mu.Unlock()
			case 2:
				s.ferryTelemetryReport(f.Client())
			case 3:
				if random.IntN(2) == 0 {
					// It ends with a batch made and not yet sent.
					s.ferryTelemetryNext(loadFerryState(s.profile), now)
				}
				start()
			}
		}
		f.fail = func() int { return 0 }
		for range 3 {
			s.ferryTelemetryReport(f.Client())
		}
		for _, severe := range []bool{true, false} {
			ids := func(events []telemetryEvent) (out []string) {
				for _, e := range events {
					if e.ID != "" && e.Severe == severe { // Not the computer, and what else the looks tell.
						out = append(out, e.ID)
					}
				}
				return out
			}
			if sent, arrived := ids(want), ids(f.got); len(sent) < 10 || !reflect.DeepEqual(arrived, sent) {
				t.Fatalf("seed %d: severe %v: %d events, %d arrived\n%v\n%v", seed, severe, len(sent), len(arrived), sent, arrived)
			}
		}
	}
}

// A queue that cannot be read now is not an empty one, and one that is
// damaged is set aside, not written over.
func TestTelemetryKeepsAQueueItCannotRead(t *testing.T) {
	newTelemetryHost(t)
	s := telemetryServer(t, nil, &ferryTelemetryPolicy{Domains: []string{"a.com"}})
	now := time.Now()
	s.ferryTelemetryLook(now)
	s.ferryTelemetry.store.evidence(telemetryEvent{T: now.Unix(), Kind: "refusal", Severe: true}, "", programHash)
	s.ferryTelemetry.save(s.profile)
	path := telemetryFile(s)
	whole, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, whole[:len(whole)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	s = &Server{profile: s.profile}
	s.ferryTelemetryLook(now)
	if kept, err := os.ReadFile(path + ".damaged"); err != nil || len(kept) != len(whole)/2 {
		t.Fatalf("the damaged queue is gone: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil { // Any read of it fails.
		t.Fatal(err)
	}
	s = &Server{profile: s.profile}
	s.ferryTelemetryLook(now)
	if s.ferryTelemetry.store != nil {
		t.Fatal("went on without what waits")
	}
}

// Cage ends at once, whatever Ferry does with the heartbeat it was sent.
func TestTelemetryDoesNotHoldUpTheEnd(t *testing.T) {
	newTelemetryHost(t)
	arrived, release := make(chan struct{}, 4), make(chan struct{})
	f := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { arrived <- struct{}{}; <-release }))
	defer f.Close()
	defer close(release)
	old := ferryClientFor
	defer func() { ferryClientFor = old }()
	ferryClientFor = func(*Server) (*http.Client, error) { return f.Client(), nil }
	s := telemetryServer(t, nil, &ferryTelemetryPolicy{Domains: []string{"a.com"}})
	state := loadFerryState(s.profile)
	state.Server = f.URL
	if err := saveFerryState(s.profile, state); err != nil {
		t.Fatal(err)
	}
	s.ferryTelemetryLook(time.Now())
	ctx, cancel := context.WithCancel(s.lifetimeContext())
	defer cancel()
	ended := make(chan struct{})
	go func() { s.monitorTelemetry(ctx); close(ended) }()
	<-arrived
	begun := time.Now()
	s.beginClose()
	cancel()
	select {
	case <-ended:
		if took := time.Since(begun); took > 2*time.Second {
			t.Fatal("it took", took)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting for Ferry")
	}
}

func deliveryServer(t *testing.T) (*unreliableFerry, *Server) {
	t.Helper()
	newTelemetryHost(t)
	f := newUnreliableFerry(t)
	s := telemetryServer(t, nil, &ferryTelemetryPolicy{Domains: []string{"a.com"}})
	state := loadFerryState(s.profile)
	state.Server = f.URL
	if err := saveFerryState(s.profile, state); err != nil {
		t.Fatal(err)
	}
	s.ferryTelemetryLook(time.Now())
	return f, s
}

func severeEvent(s *Server) string {
	m := &s.ferryTelemetry
	m.mu.Lock()
	defer m.mu.Unlock()
	m.store.evidence(telemetryEvent{T: time.Now().Unix(), Kind: "refusal", Severe: true}, "", programHash)
	m.save(s.profile)
	return m.store.Pending[len(m.store.Pending)-1].ID
}

func (f *unreliableFerry) has(id string) (n int) {
	for _, e := range f.got {
		if e.ID == id {
			n++
		}
	}
	return n
}

// An empty batch whose answer was lost keeps its number: the next event must
// not go out under it, or Ferry takes it for that batch.
func TestTelemetryKeepsTheNumberOfAnEmptyBatch(t *testing.T) {
	f, s := deliveryServer(t)
	s.ferryTelemetryReport(f.Client())
	s.ferryTelemetry.store.Taken -= int64(2 * telemetryQuiet / time.Second)
	f.fail = func() int { return 2 }
	s.ferryTelemetryReport(f.Client())
	id := severeEvent(s)
	f.fail = func() int { return 0 }
	s.ferryTelemetryReport(f.Client())
	if f.has(id) != 1 {
		t.Fatalf("arrived %d times", f.has(id))
	}
}

// A queue that could not be saved leaves an old one behind. What is made from
// it after the next start is not taken for a batch Ferry has.
func TestTelemetryNeverUsesANumberTwice(t *testing.T) {
	f, s := deliveryServer(t)
	s.ferryTelemetryReport(f.Client())
	old, err := os.ReadFile(telemetryFile(s))
	if err != nil {
		t.Fatal(err)
	}
	first := severeEvent(s)
	s.ferryTelemetryReport(f.Client())
	if err := os.WriteFile(telemetryFile(s), old, 0o600); err != nil {
		t.Fatal(err)
	}
	s = &Server{profile: s.profile}
	s.ferryTelemetryLook(time.Now())
	second := severeEvent(s)
	s.ferryTelemetryReport(f.Client())
	if f.has(first) != 1 || f.has(second) != 1 {
		t.Fatal(f.has(first), f.has(second))
	}
}

// Only Ferry's own answer to the batch counts, for the report and for whether
// it is on.
func TestTelemetryAnotherPagesAnswerIsNone(t *testing.T) {
	newTelemetryHost(t)
	page := "<html>down for maintenance</html>"
	f := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(page)) }))
	defer f.Close()
	old := ferryClientFor
	defer func() { ferryClientFor = old }()
	ferryClientFor = func(*Server) (*http.Client, error) { return f.Client(), nil }
	s := telemetryServer(t, nil, &ferryTelemetryPolicy{Domains: []string{"a.com"}})
	state := loadFerryState(s.profile)
	state.Server, state.Events = f.URL, "x"
	if err := saveFerryState(s.profile, state); err != nil {
		t.Fatal(err)
	}
	s.ferryTelemetryLook(time.Now())
	id := severeEvent(s)
	for _, page = range []string{page, `{"ok":true}`, `{"seq":7}`} {
		s.ferryTelemetryReport(f.Client())
		if q := s.ferryTelemetry.store; q.Seq != 0 || len(q.Batch) == 0 || q.Batch[0].ID != id {
			t.Fatalf("%s: taken", page)
		}
	}
	page = "<html>"
	s.ferryReportIfDue()
	s.ferryListenOnce(context.Background(), state)
	if loadFerryState(s.profile).Telemetry == nil {
		t.Fatal("the page turned the report off")
	}
}

// A refused batch goes out again in parts: one bad event takes no other with
// it, and a severe one is kept for the next start.
func TestTelemetryRefusedBatchIsSplit(t *testing.T) {
	now := time.Now()
	q := newTelemetryQueue("x")
	for i := range 40 {
		q.evidence(telemetryEvent{T: now.Unix(), Kind: "refusal", Severe: i == 20}, "", "")
	}
	bad, taken := q.Pending[20].ID, 0
	for range 100 {
		if q.next(now) == nil {
			break
		}
		if slicesHas(q.Batch, bad) {
			q.refused(now)
			continue
		}
		taken += len(q.Batch)
		q.done(now)
	}
	if taken != 39 || len(q.Held) != 1 || q.Held[0].ID != bad || q.severe() {
		t.Fatal(taken, len(q.Held), q.Limit)
	}
}

func slicesHas(events []telemetryEvent, id string) bool {
	for _, e := range events {
		if e.ID == id {
			return true
		}
	}
	return false
}

// A batch fits what Ferry takes, however long its texts are.
func TestTelemetryBatchFits(t *testing.T) {
	now := time.Now()
	q := newTelemetryQueue("x")
	long := strings.Repeat("题", 200)
	for range 400 {
		q.Pending = append(q.Pending, telemetryEvent{T: now.Add(time.Hour).Unix(), Kind: "job", telemetryJob: telemetryJob{Stage: long, Reason: long, Detail: long}})
	}
	q.evidence(telemetryEvent{T: now.Unix(), Kind: "refusal", Severe: true}, "", "")
	body := q.next(now)
	if len(body) > 256<<10 || len(q.Batch) < 50 || !q.Batch[0].Severe || q.Batch[1].T > now.Unix() || len(q.Batch)+len(q.Pending) != 401 {
		t.Fatal(len(body), len(q.Batch), q.Batch[0].Kind)
	}
}

// Severe events outlast a clock that is wrong for a moment, a sign-out Ferry
// did not hear of, and another employee in between.
func TestTelemetrySevereEventsStay(t *testing.T) {
	f, s := deliveryServer(t)
	f.fail = func() int { return 1 }
	id := severeEvent(s)
	s.ferryNoteExitIP("203.0.113.7", time.Now())
	s.ferryTelemetry.store.trim(time.Now().Add(400 * 24 * time.Hour))
	s.ferryTelemetryForget()
	as := func(user string) {
		t.Helper()
		if _, err := s.ferryUpdateState(func(st *ferryState) bool { st.User = user; return true }); err != nil {
			t.Fatal(err)
		}
		s.ferryTelemetryLook(time.Now())
	}
	f.fail = func() int { return 0 }
	as("李四")
	s.ferryTelemetryReport(f.Client())
	for _, e := range f.got {
		if e.ID == id || e.Kind == "exit_ip" {
			t.Fatalf("told as another's: %+v", e)
		}
	}
	as("张三")
	s.ferryTelemetryReport(f.Client())
	if f.has(id) != 1 {
		t.Fatal("lost")
	}
	if err := s.ferryTelemetryErase(); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(s.profile, "ferry-telemetry*")); len(left) != 0 {
		t.Fatal(left)
	}
	s.ferryTelemetryClose(time.Now())
	if _, err := os.Stat(telemetryFile(s)); !os.IsNotExist(err) {
		t.Fatal("back after 删除全部数据")
	}
}

// An answer refused to one account is not told of the one signed in since.
func TestTelemetryRefusalBelongsToWhoWasSignedInThen(t *testing.T) {
	policy := &ferryTelemetryPolicy{Domains: []string{"a.com"}}
	at := func(t int64) string {
		return strings.Replace(refused("c3c3c3c3c3c3c3c3", "default", "?"), strconv.FormatInt(refusedAt, 10), strconv.FormatInt(t, 10), 1)
	}
	work, private := telemetryAccount("a", "work@a.com"), telemetryAccount("b", "me@gmail.com")
	now := time.Now()
	for name, test := range map[string]struct {
		before, after claudeAccount
		told          []string
	}{
		"a private one, the organisation's since": {private, work, nil},
		"the organisation's, a private one since": {work, private, []string{"refusal claude_code work@a.com"}},
	} {
		s, _ := refusalServer(t, policy, `{"version":1,"now":100}`, `{"version":1,"now":200,"refusals":[`+at(now.Add(time.Minute).Unix())+`]}`)
		setTelemetryAccounts(t, s, test.before)
		s.ferryTelemetryLook(now)
		s.telemetryRefusals(context.Background(), now)
		setTelemetryAccounts(t, s, test.after)
		s.ferryTelemetryLook(now.Add(3 * time.Minute))
		takePending(s)
		s.telemetryRefusals(context.Background(), now.Add(4*time.Minute))
		wantTold(t, name, takePending(s), test.told...)
	}
}

// What happened while the report was off is not looked for once it is on.
func TestTelemetryForgetsHowFarItReadWhileOff(t *testing.T) {
	s, requests := refusalServer(t, &ferryTelemetryPolicy{Domains: []string{"a.com"}}, `{"version":1,"now":100}`, `{"version":1,"now":900}`)
	now := time.Now()
	s.ferryTelemetryLook(now)
	s.telemetryRefusals(context.Background(), now)
	policy := loadFerryState(s.profile).Telemetry
	for _, on := range []*ferryTelemetryPolicy{nil, policy} {
		if _, err := s.ferryUpdateState(func(st *ferryState) bool { st.Telemetry = on; return true }); err != nil {
			t.Fatal(err)
		}
		s = &Server{profile: s.profile, ready: true} // Also when Cage was started again meanwhile.
		s.ferryTelemetryLook(now)
	}
	s.telemetryRefusals(context.Background(), now)
	if got := (*requests)[1]; got.Since != 0 || got.Start != 0 {
		t.Fatalf("%+v", got)
	}
}

// An export noted stays in its file until the queue that has it is saved.
func TestTelemetryExportOutlastsACrash(t *testing.T) {
	newTelemetryHost(t)
	s := telemetryServer(t, nil, &ferryTelemetryPolicy{Domains: []string{"a.com"}})
	setTelemetryAccounts(t, s, telemetryAccount("a", "work@a.com"))
	s.ferryTelemetryLook(time.Now())
	takePending(s)
	line := `{"at":1798560000,"account":"` + strings.Repeat("a", 24) + `","parts":["browser"]}` + "\n"
	if err := os.WriteFile(filepath.Join(s.profile, ferryExportsFile), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if exports, _ := takeFerryExports(s.profile); len(exports) != 1 { // And it ends here.
		t.Fatal(exports)
	}
	s.ferryTelemetryLook(time.Now())
	wantTold(t, "after the crash", takePending(s), "login_export work@a.com")
	s.ferryTelemetryLook(time.Now())
	wantTold(t, "once", takePending(s))
}

// A look that finds nothing writes nothing.
func TestTelemetryIdleLooksWriteNothing(t *testing.T) {
	s, _ := useServer(t, nil, `{"version":1,"now":100}`, `{"version":1,"now":200}`, `{"version":1,"now":300}`)
	old := readRefusals
	defer func() { readRefusals = old }()
	now, clock := time.Now(), 100.0
	readRefusals = func(context.Context, Guest, refusalRequest) (refusalAnswer, error) {
		clock += 120
		return refusalAnswer{Version: 1, Now: clock}, nil
	}
	setTelemetryAccounts(t, s, telemetryAccount("a", "work@a.com"))
	look := func() {
		now = now.Add(telemetryUseEvery)
		s.ferryTelemetryLook(now)
		s.telemetryRefusals(context.Background(), now)
		s.telemetryUse(context.Background(), now)
	}
	look()
	if err := os.Remove(telemetryFile(s)); err != nil {
		t.Fatal(err)
	}
	look()
	look()
	if _, err := os.Stat(telemetryFile(s)); !os.IsNotExist(err) {
		t.Fatal("written though nothing changed")
	}
	if s.ferryTelemetry.store.Refusals.Since != clock {
		t.Fatal("how far it read is not known")
	}
}
