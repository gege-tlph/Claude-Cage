package workbench

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// runFerryUpdate starts the update Ferry's report asks for and waits for it.
func runFerryUpdate(t *testing.T, s *Server, sourceID string, urgent bool) {
	t.Helper()
	before := s.jobs.snapshot().ID
	if !ferryUpdateNow(s, sourceID, urgent) {
		t.Fatal("the update did not start")
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if job := s.jobs.snapshot(); job.ID != before && !job.Running {
			s.op.Lock()
			s.op.Unlock()
			return
		}
	}
	t.Fatal("the update job did not finish")
}

// quietFerryServer is quietRefreshServer with its source recorded as the
// Ferry source, and the core in use.
func quietFerryServer(t *testing.T, subscription string) (*Server, *cage.EgressGate, *int, string) {
	t.Helper()
	s, gate, starts, _ := quietRefreshServer(t, subscription)
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveFerryState(s.profile, ferryState{Source: p.Sources[0].ID}); err != nil {
		t.Fatal(err)
	}
	return s, gate, starts, p.Sources[0].ID
}

// Ferry's exits_rev changes with any node of the department. An update for
// it that leaves the exit in use as it is waits until the core is idle, as a
// scheduled update does: no core restart, no closed network on every
// signed-in computer (audit 12-12 H1).
func TestFerryNewExitsWaitWhileTheExitInUseIsTheSame(t *testing.T) {
	s, gate, starts, id := quietFerryServer(t, spareNodeAdded)
	before := gate.Status()
	runFerryUpdate(t, s, id, false)
	if *starts != 0 {
		t.Fatal("a new node nobody uses restarted the core")
	}
	if after := gate.Status(); after.Mode != cage.GateOpen || after.Epoch != before.Epoch {
		t.Fatalf("a new node nobody uses closed the network: %+v", after)
	}
	if s.deferredProxyRefreshes[id] == nil {
		t.Fatal("the new nodes were not kept for when the core is idle")
	}
	if job := s.jobs.snapshot(); job.Error != "" {
		t.Fatal(job.Error)
	}
}

// When Ferry dropped the exit in use the route follows it at once.
func TestFerryNewExitsApplyAtOnceWhenTheExitInUseWasDropped(t *testing.T) {
	s, _, starts, id := quietFerryServer(t, `proxies: [{name: qb, type: socks5, server: 192.0.2.3, port: 1}]`)
	runFerryUpdate(t, s, id, false)
	if *starts != 1 || len(s.deferredProxyRefreshes) != 0 {
		t.Fatalf("a dropped exit waited for the core to be idle: %d core starts", *starts)
	}
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	if n, ok := p.Find(p.Selected); !ok || n.Name != "qb" {
		t.Fatalf("the route did not follow Ferry's new exit: %q", p.Selected)
	}
}

// The exit watcher's update (the exit failed twice) does not wait.
func TestFerryWatcherUpdateAppliesAtOnce(t *testing.T) {
	s, _, starts, id := quietFerryServer(t, spareNodeAdded)
	runFerryUpdate(t, s, id, true)
	if *starts != 1 || len(s.deferredProxyRefreshes) != 0 {
		t.Fatalf("the watcher's update waited: %d core starts", *starts)
	}
}

// A new version of the exits heard while a job runs is not lost: it is kept
// only once its update started, so the next answer tries again (audit L1).
func TestFerryNewExitsHeardWhileBusyAreTriedAgain(t *testing.T) {
	s, _ := ferryChainProfile(t)
	state := loadFerryState(s.profile)
	state.Server, state.Session, state.ExitsRev = "https://ferry.example", "session-1", "aaaa"
	if err := saveFerryState(s.profile, state); err != nil {
		t.Fatal(err)
	}
	old := ferryUpdateNow
	t.Cleanup(func() { ferryUpdateNow = old })
	updated := 0
	ferryUpdateNow = func(*Server, string, bool) bool { updated++; return true }
	s.setJobForTest(Job{ID: "other", Kind: "proxy", Running: true})
	s.ferryTakeReport("session-1", http.StatusOK, ferryReport{ExitsRev: "bbbb"}, true)
	if updated != 0 || loadFerryState(s.profile).ExitsRev != "aaaa" {
		t.Fatalf("busy: %d updates, rev %q", updated, loadFerryState(s.profile).ExitsRev)
	}
	s.setJobForTest(Job{})
	s.ferryTakeReport("session-1", http.StatusOK, ferryReport{ExitsRev: "bbbb"}, true)
	if updated != 1 || loadFerryState(s.profile).ExitsRev != "bbbb" {
		t.Fatalf("idle: %d updates, rev %q", updated, loadFerryState(s.profile).ExitsRev)
	}
}

// Cage's own connections to Ferry (the long poll, almost always open) do not
// count as the core carrying connections, or a put-off update would never go
// in while signed in (audit 12-12 M2). The user's own traffic still counts,
// even to the Ferry host.
func TestFerryOwnConnectionsLeaveTheCoreIdle(t *testing.T) {
	// Keep the socket path within the Windows AF_UNIX length limit.
	profile, err := os.MkdirTemp("", "cage-conn-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(profile) })
	p, err := managedproxy.Load(profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Import(ferrySourceName, "https://sub.ferry.example/s/abc?f=cage", []byte(`proxies: [{name: e, type: socks5, server: 192.0.2.2, port: 1}]`), "ferry", ferryRefreshHours, ""); err != nil {
		t.Fatal(err)
	}
	if err := p.Save(profile); err != nil {
		t.Fatal(err)
	}
	if err := saveFerryState(profile, ferryState{Server: "https://Ferry.example:8443", Source: "ferry", Session: "s"}); err != nil {
		t.Fatal(err)
	}
	reply := ""
	serveDelayCore(t, profile, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/connections" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(reply))
	})
	const (
		poll  = `{"metadata":{"host":"ferry.example","destinationPort":"8443","inboundUser":"node-abc"}}`
		sub   = `{"metadata":{"host":"sub.ferry.example","destinationPort":"443"}}`
		user  = `{"metadata":{"host":"claude.ai","destinationPort":"443","inboundUser":"cage"}}`
		panel = `{"metadata":{"host":"ferry.example","destinationPort":"8443","inboundUser":"cage"}}`
	)
	for _, tc := range []struct {
		name, connections string
		want              bool
	}{
		{"none", ``, false},
		{"Ferry's long poll and download", poll + "," + sub, false},
		{"the user's traffic", poll + "," + user, true},
		{"the user opening the Ferry panel", panel, true},
	} {
		reply = `{"connections":[` + tc.connections + `]}`
		if got := proxyCarriesConnections(context.Background(), profile); got != tc.want {
			t.Errorf("%s: carries %v, want %v", tc.name, got, tc.want)
		}
	}
	// Ferry at an IP address: the metadata has no host name, only the IP.
	if err := saveFerryState(profile, ferryState{Server: "https://192.0.2.80:9443", Session: "s"}); err != nil {
		t.Fatal(err)
	}
	reply = `{"connections":[{"metadata":{"host":"","destinationIP":"192.0.2.80","destinationPort":"9443","inboundUser":"node-abc"}}]}`
	if proxyCarriesConnections(context.Background(), profile) {
		t.Error("Ferry's long poll to its IP address counted as in use")
	}
}

// Ferry requests share one transport per relay hop: the long poll, the
// heartbeat and the sign-in no longer leave a connection open each, through
// the relay and on Ferry, all day (audit 12-12 H2). A new hop closes the old
// one's idle connections.
func TestFerryRequestsReuseOneConnectionPerHop(t *testing.T) {
	var mu sync.Mutex
	opened, closed := 0, 0
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		mu.Lock()
		defer mu.Unlock()
		switch state {
		case http.StateNew:
			opened++
		case http.StateClosed:
			closed++
		}
	}
	server.Start()
	t.Cleanup(server.Close)
	counts := func() (int, int) {
		mu.Lock()
		defer mu.Unlock()
		return opened, closed
	}
	s, _ := ferryChainProfile(t)
	a, err := s.ferryHopClient()
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.ferryHopClient()
	if err != nil {
		t.Fatal(err)
	}
	if a == b || a.Transport != b.Transport {
		t.Fatal("the same hop does not share one transport (or callers share one client)")
	}
	if tr, ok := a.Transport.(*http.Transport); !ok || tr.IdleConnTimeout <= 0 {
		t.Fatal("connections to Ferry never time out when idle")
	}

	direct := func() (ferryDial, error) { return (&net.Dialer{}).DialContext, nil }
	var cache ferryHopCache
	for range 20 {
		tr, err := cache.transportFor("hop-1", direct)
		if err != nil {
			t.Fatal(err)
		}
		status, _, err := ferryRequest(context.Background(), &http.Client{Transport: tr}, server.URL, "s", []byte("{}"))
		if err != nil || status != http.StatusOK {
			t.Fatal(status, err)
		}
	}
	if o, _ := counts(); o != 1 {
		t.Fatalf("20 Ferry requests opened %d connections", o)
	}
	if _, err := cache.transportFor("hop-2", direct); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, c := counts(); c == 1 {
			return
		}
	}
	t.Fatal("the old hop's idle connection stayed open")
}

// A first import of the exits whose apply committed but whose network check
// failed still records the Ferry source, so the watcher, the follow and the
// revoke cleanup know it without a new sign-in (audit 12-12 M3).
func TestFerryFirstImportIsRecordedWhenTheCheckAfterItFails(t *testing.T) {
	s, _, _, _ := quietRefreshServer(t, `proxies: [{name: "🇦🇺 AU", type: socks5, server: 192.0.2.9, port: 1}]`)
	check := safetyCheckAfterApply
	t.Cleanup(func() { safetyCheckAfterApply = check })
	safetyCheckAfterApply = func(*Server) error { return errors.New("出口检测失败") }
	s.mu.Lock()
	pauseVersion := s.safety.pauseVersion
	s.mu.Unlock()
	input := proxyInput{Name: ferrySourceName, URL: ferryTestSub, Interval: ferryRefreshHours}
	before := s.jobs.snapshot().ID
	if _, err := s.submitJob("proxy", func() error { return s.ferrySaveExits(input, &pauseVersion) }); err != nil {
		t.Fatal(err)
	}
	var job Job
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if job = s.jobs.snapshot(); job.ID != before && !job.Running {
			break
		}
	}
	if job.Running || job.Error == "" {
		t.Fatalf("the import did not fail as set up: %+v", job)
	}
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(p.Sources, func(src managedproxy.Source) bool { return src.Name == ferrySourceName })
	if index < 0 {
		t.Skip("the store was not saved: nothing to record")
	}
	if got := loadFerryState(s.profile).Source; got != p.Sources[index].ID {
		t.Fatalf("the Ferry source was not recorded: %q", got)
	}
}

// A sign-in that did not reach Ferry says why, and through which 前置:
// the certificate, the local core, the 前置's own failure, a timeout (audit
// 12-12 I2). The page tells these from Ferry's answers by X-Cage-Recovery.
func TestFerryReachFailureSaysWhy(t *testing.T) {
	socks := &net.OpError{Op: "socks connect", Net: "tcp", Err: errors.New("host unreachable")}
	for _, tc := range []struct {
		name     string
		err      error
		timedOut bool
		hop      string
		want     string
	}{
		{"certificate", &url.Error{Op: "Post", URL: "https://ferry.example", Err: x509.UnknownAuthorityError{}}, false, "香港 01", "无法连接 Ferry：Ferry 的证书验证未通过"},
		{"core", &url.Error{Op: "Post", Err: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}}, false, "", "无法连接 Ferry：连不上本机代理核心"},
		{"relay", &url.Error{Op: "Post", Err: socks}, false, "香港 01", "无法连接 Ferry：经前置 香港 01 连不上 Ferry 服务器"},
		{"relay, no name", &url.Error{Op: "Post", Err: socks}, false, "", "无法连接 Ferry：经前置连不上 Ferry 服务器"},
		{"timeout", &url.Error{Op: "Post", Err: context.DeadlineExceeded}, true, "香港 01", "无法连接 Ferry：经前置 香港 01 连接 Ferry 超时"},
		{"dropped", &url.Error{Op: "Post", Err: io.EOF}, false, "", "无法连接 Ferry：Ferry 中途断开了连接"},
	} {
		if got := ferryReachFailure(tc.err, tc.timedOut, tc.hop).Error(); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// The sign-in's refusals the page acts on carry a code, not only words: the
// English page cannot match the Chinese text (audit 12-12 UI M1).
func TestFerrySignInRefusalsCarryACode(t *testing.T) {
	s, _ := ferryChainProfile(t)
	old := ferryClientFor
	t.Cleanup(func() { ferryClientFor = old })
	ferryClientFor = func(*Server) (*http.Client, error) { return nil, errors.New("尚未应用代理节点") }
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/ferry/login", strings.NewReader(`{"server":"https://ferry.example","username":"张三","password":"correct horse"}`))
	req.Header.Set("Content-Type", "application/json")
	s.ferryLogin(rec, req)
	if rec.Code != http.StatusConflict || rec.Header().Get("X-Cage-Recovery") != ferryUnreachableRecovery {
		t.Fatalf("no route: %d %q %s", rec.Code, rec.Header().Get("X-Cage-Recovery"), rec.Body.String())
	}

	// The 前置订阅 is Ferry's own link.
	f := newSessionFerry(t)
	t.Cleanup(s.ferryEventsStop)
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := url.Parse(ferryTestSub)
	p.Sources[0].URL = "https://" + sub.Host + "/relay"
	if err := p.Save(s.profile); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/ferry/login", strings.NewReader(`{"server":"`+f.URL+`","username":"张三","password":"correct horse"}`))
	req.Header.Set("Content-Type", "application/json")
	s.ferryLogin(rec, req)
	if rec.Code != http.StatusConflict || rec.Header().Get("X-Cage-Recovery") != ferryRelayIsFerryRecovery {
		t.Fatalf("relay is Ferry: %d %q %s", rec.Code, rec.Header().Get("X-Cage-Recovery"), rec.Body.String())
	}
}

// The relay subscription is recorded by ID at the sign-in: renamed, it is
// still the fallback of a one-node Ferry route after a revoke (audit 12-12
// I3), and GET /api/ferry names it for the card.
func TestFerryRelayIsKnownByIDAfterARename(t *testing.T) {
	s, p := ferryChainProfile(t)
	p.Sources[0].URL = "https://airport.example.net/link/x"
	none := func(string) string { return "" }
	if got := ferryRelaySourceID(p, "", none); got != "relay" {
		t.Fatalf("relay source %q", got)
	}
	s.ferryRememberRelay("relay")
	if status := ferryStatusOf(t, s); status["relay_source"] != "relay" {
		t.Fatalf("%v", status)
	}
	p.Sources[0].Name = "我的机场"
	p.Chain = nil // the Ferry exit alone
	if got := ferryFallbackNode(p, p.Sources[1], "relay", none); got != p.Sources[0].Nodes[0].ID {
		t.Fatalf("renamed relay not used as the fallback: %q", got)
	}
	if got := ferryFallbackNode(p, p.Sources[1], "", none); got != "" {
		t.Fatalf("without the ID: %q", got)
	}
}

// A damaged ferry.json is kept aside and the state starts afresh, so a
// sign-in can keep its session; one that cannot be read now is not written
// over (audit 12-12 L8, review #6).
func TestFerryDamagedStateIsKeptAsideAndStartedAfresh(t *testing.T) {
	s := &Server{profile: t.TempDir()}
	path := filepath.Join(s.profile, "ferry.json")
	if err := os.WriteFile(path, []byte(`{"session":"session-1","source":"fer`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ferryUpdateState(func(state *ferryState) bool { state.LastUser = "张三"; return true }); err != nil {
		t.Fatal("a damaged ferry.json blocks every write:", err)
	}
	if got := loadFerryState(s.profile); got.LastUser != "张三" {
		t.Fatalf("not started afresh: %+v", got)
	}
	kept, _ := filepath.Glob(path + ".bad-*")
	if len(kept) != 1 {
		t.Fatal("the damaged file was not kept aside:", kept)
	}
	if raw, _ := os.ReadFile(kept[0]); !strings.Contains(string(raw), "session-1") {
		t.Fatal("the copy is not the damaged file")
	}
}

// A sign-in whose session cannot be stored here does not say it worked. A
// place Ferry says it newly gave goes back with {}; with ferry.json not
// readable and an older Ferry (no seat_reused) the place may be this
// computer's own, so nothing is signed out (review 12-12 #6, #1).
func TestFerrySignInThatCannotBeStoredFails(t *testing.T) {
	// The computer's ID comes from a machine ID here, on every system: a host
	// without one takes it from ferry.json, which this test makes unusable,
	// and then the sign-in stops before Ferry is asked at all.
	old := ferryDeviceRaw
	t.Cleanup(func() { ferryDeviceRaw = old })
	ferryDeviceRaw = func() string { return "4c4c4544-0042-3510-8052-b4c04f564433" }
	f := newSessionFerry(t)
	s := &Server{profile: t.TempDir()}
	// A ferry.json that cannot be read at all (here a folder).
	if err := os.Mkdir(filepath.Join(s.profile, "ferry.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ferrySignIn(context.Background(), f.URL, "张三", "correct horse"); err == nil || !strings.Contains(err.Error(), "未能保存") {
		t.Fatal("a sign-in that could not be stored reported success:", err)
	}
	if f.logouts != 0 {
		t.Fatalf("an older Ferry was told to free a place this computer may hold: %v", f.logoutBodies)
	}
	fresh := false
	f.seatReused = &fresh
	if _, err := s.ferrySignIn(context.Background(), f.URL, "张三", "correct horse"); err == nil {
		t.Fatal("a sign-in that could not be stored reported success")
	}
	if f.logouts != 1 || f.logoutBodies[0] != "application/json {}" {
		t.Fatalf("the new place was not given back: %d %v", f.logouts, f.logoutBodies)
	}
}

// Without a machine ID, a seed that could not be kept gives no ID rather
// than a new one each time (review 12-12 #2).
func TestFerryDeviceWithoutAKeptSeedIsNone(t *testing.T) {
	old := ferryDeviceRaw
	t.Cleanup(func() { ferryDeviceRaw = old })
	ferryDeviceRaw = func() string { return "" }
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// The read finds nothing; the write cannot make the folder.
	s := &Server{profile: filepath.Join(dir, "file", "profile")}
	if a, b := s.ferryDevice(), s.ferryDevice(); a != "" || b != "" {
		t.Fatalf("device IDs from a seed never kept: %q %q", a, b)
	}
}

// What a sign-in may keep (300 exits with long names) reads back as it was
// saved, not as a damaged file (review 12-12 #3).
func TestFerryStateHoldsTheLargestAcceptedAnswer(t *testing.T) {
	s := &Server{profile: t.TempDir()}
	exits := make([]ferryExit, ferryMaxExits)
	for i := range exits {
		exits[i] = ferryExit{Name: strings.Repeat("<&>", 80), Region: "HK"}
	}
	if err := (ferryLoginReply{SubURL: "https://ferry.example/sub/x?f=cage", Exits: exits}).check(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ferryUpdateState(func(st *ferryState) bool { st.Session, st.Exits = "s1", exits; return true }); err != nil {
		t.Fatal(err)
	}
	if got, err := readFerryState(s.profile); err != nil || got.Session != "s1" || len(got.Exits) != ferryMaxExits {
		t.Fatalf("read back: %v, session %q", err, got.Session)
	}
}

// The relay recorded by ID is found wherever it sits among the sources: not
// first, and last (review 12-12 #1: the reorder dropped it, so a revoke found
// no fallback and the cleanup waited with the user offline).
func TestFerryFallbackFindsTheRecordedRelayAnywhere(t *testing.T) {
	none := func(string) string { return "" }
	for _, order := range [][]string{{"ferry", "relay"}, {"ferry", "relay", "other"}, {"other", "ferry", "relay"}} {
		p, err := managedproxy.Load(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range order {
			name, url, nodes := "我的机场", "https://airport.example/"+id, `proxies: [{name: "HK `+id+`", type: socks5, server: 192.0.2.10, port: 1}]`
			if id == "ferry" {
				name, url, nodes = ferrySourceName, ferryTestSub, `proxies: [{name: "🇯🇵 JP", type: socks5, server: 192.0.2.9, port: 1}]`
			}
			if err := p.Import(name, url, []byte(nodes), id, 24, ""); err != nil {
				t.Fatal(err)
			}
		}
		ferry := p.Sources[slices.Index(order, "ferry")]
		relay := p.Sources[slices.Index(order, "relay")]
		p.Selected = ferry.Nodes[0].ID
		if got := ferryFallbackNode(p, ferry, "relay", none); got != relay.Nodes[0].ID {
			t.Errorf("%v: fallback %q, want the recorded relay's node", order, got)
		}
	}
}

// The old session's long poll can hear its end (Ferry replaced it at this
// very sign-in) before the sign-in keeps the new one: the new one is kept all
// the same (review 12-12 #4).
func TestFerryKeepsTheNewSessionAfterTheOldOneEnded(t *testing.T) {
	s := &Server{profile: t.TempDir()}
	t.Cleanup(s.ferryEventsStop)
	if err := saveFerryState(s.profile, ferryState{Server: "https://ferry.example", User: "u", Session: "session-1", Source: "ferry", MaxDevices: 2}); err != nil {
		t.Fatal(err)
	}
	s.ferryTakeReport("session-1", http.StatusUnauthorized, ferryReport{Error: "session_ended"}, true)
	s.ferryKeepSession("session-1", ferryLoginReply{Session: "session-2", MaxDevices: 2})
	if got := loadFerryState(s.profile); got.Session != "session-2" || got.SessionEnded {
		t.Fatalf("the new session was dropped: %+v", got)
	}
	// Signed out by the person meanwhile: nothing is kept.
	_ = saveFerryState(s.profile, ferryState{Server: "https://ferry.example", User: "u"})
	s.ferryKeepSession("session-2", ferryLoginReply{Session: "session-3"})
	if got := loadFerryState(s.profile); got.Session != "" {
		t.Fatalf("a session was kept after a sign-out: %+v", got)
	}
}

// Another spelling of the same Ferry address is the same server: the local
// rule must not take this computer's place for a new one (review 12-12 #8).
func TestFerryHeldSeatReadsTheSameServerSpelledOtherwise(t *testing.T) {
	state := ferryState{Server: "https://Ferry.Example:8443/", User: "张三", Session: "s"}
	for _, server := range []string{"https://ferry.example:8443", " https://FERRY.example:8443/ "} {
		if !ferryHeldSeat(state, server, " 张三 ") {
			t.Errorf("%q read as another server", server)
		}
	}
	if ferryHeldSeat(state, "https://ferry.example:9443", "张三") || ferryHeldSeat(state, "https://other.example:8443", "张三") {
		t.Error("another server read as this one")
	}
}

// The relay subscription the page will chain with is checked too, when the
// sign-in itself goes through another relay (review 12-12, hardening).
func TestFerrySignInChecksTheRelayThePageWillUse(t *testing.T) {
	f := newSessionFerry(t)
	s, _ := ferryChainProfile(t)
	t.Cleanup(s.ferryEventsStop)
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := url.Parse(ferryTestSub)
	if err := p.Import("前置订阅", "https://"+sub.Host+"/pasted", []byte(`proxies: [{name: "HK 09", type: socks5, server: 192.0.2.30, port: 1}]`), "pasted", 24, ""); err != nil {
		t.Fatal(err)
	}
	if err := p.Save(s.profile); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/ferry/login", strings.NewReader(`{"server":"`+f.URL+`","username":"张三","password":"correct horse","relay_source":"pasted"}`))
	req.Header.Set("Content-Type", "application/json")
	s.ferryLogin(rec, req)
	if rec.Code != http.StatusConflict || rec.Header().Get("X-Cage-Recovery") != ferryRelayIsFerryRecovery {
		t.Fatalf("%d %q %s", rec.Code, rec.Header().Get("X-Cage-Recovery"), rec.Body.String())
	}
}

// The relay the page chains with is the one recorded, not one left over from
// a try before, imported later and used by nothing.
func TestFerrySignInRecordsTheRelayThePageUses(t *testing.T) {
	f := newSessionFerry(t)
	s, _ := ferryChainProfile(t)
	t.Cleanup(s.ferryEventsStop)
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	node := []byte(`proxies: [{name: "HK 09", type: socks5, server: 192.0.2.30, port: 1}]`)
	for _, id := range []string{"mine", "used", "left"} {
		if err := p.Import("Clash · "+id, "", node, id, 0, ""); err != nil {
			t.Fatal(err)
		}
		p.Sources[len(p.Sources)-1].Relay = id != "mine"
	}
	// The route goes through a node of the user's own.
	p.Chain, p.Selected = nil, ferryNodeID(t, p, "mine", "HK 09")
	if err := p.Save(s.profile); err != nil {
		t.Fatal(err)
	}
	for sent, want := range map[string]string{"used": "used", "mine": "left", "gone": "left", "": "left"} {
		if _, err := s.ferryUpdateState(func(state *ferryState) bool { state.RelaySource = ""; return true }); err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/ferry/login", strings.NewReader(`{"server":"`+f.URL+`","username":"张三","password":"correct horse","relay_source":"`+sent+`"}`))
		req.Header.Set("Content-Type", "application/json")
		s.ferryLogin(rec, req)
		if got := loadFerryState(s.profile).RelaySource; got != want {
			t.Errorf("sent %q: recorded %q, want %q (%d %s)", sent, got, want, rec.Code, rec.Body.String())
		}
		awaitJobIdle(t, &s.jobs)
	}
}

// On Windows, ferry.json cannot be replaced while another read has it open
// (the card's, the long poll's): the write waits for it instead of losing
// the change (review 12-12: the long poll's next state was lost).
func TestFerryStateWriteWaitsForAReadThatHoldsTheFile(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows refuses to replace an open file")
	}
	profile := t.TempDir()
	if err := saveFerryState(profile, ferryState{Events: "state-1"}); err != nil {
		t.Fatal(err)
	}
	held, err := os.Open(filepath.Join(profile, "ferry.json"))
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = held.Close()
	}()
	if err := saveFerryState(profile, ferryState{Events: "state-2"}); err != nil {
		t.Fatal("the write was lost while a read held the file:", err)
	}
	if got := loadFerryState(profile); got.Events != "state-2" {
		t.Fatalf("events %q", got.Events)
	}
}
