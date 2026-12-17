package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// The market page opens with the kept list at once, after a restart too; a
// list past its max age is read again in the background and shown when in;
// 刷新 waits for the list. Pictures are read once per plugin version.
func TestHostMarketKeptListOpensAtOnceAndRefreshesInBackground(t *testing.T) {
	var version atomic.Value
	version.Store("1.0.0")
	var indexReads, iconReads atomic.Int32
	gate := make(chan struct{})
	var gated atomic.Bool
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.json":
			indexReads.Add(1)
			if gated.Load() {
				select {
				case <-gate:
				case <-r.Context().Done():
					return
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"version": 1, "plugins": []hostbridge.MarketEntry{{
				Name: "clock", Version: version.Load().(string), Description: "Tells time.", Permissions: []string{},
				Archive: server.URL + "/dist/clock.tar.gz", SHA256: strings.Repeat("a", 64), Bytes: 128,
				Icon: server.URL + "/plugins/clock/icon.png",
			}}})
		case "/plugins/clock/icon.png":
			iconReads.Add(1)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("\x89PNG picture"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	previous := hostbridge.CommunityMarket
	hostbridge.CommunityMarket = hostbridge.Market{IndexURL: server.URL + "/index.json", ArchivePrefix: server.URL + "/dist/", IconPrefix: server.URL + "/plugins/"}
	defer func() { hostbridge.CommunityMarket = previous }()
	wait := hostMarketWait
	hostMarketWait = 50 * time.Millisecond
	defer func() { hostMarketWait = wait }()

	type view struct {
		Fetched    string                `json:"fetched"`
		Error      string                `json:"error"`
		Refreshing bool                  `json:"refreshing"`
		Entries    []hostMarketEntryView `json:"entries"`
	}
	list := func(s *Server, query string) view {
		t.Helper()
		rec := httptest.NewRecorder()
		s.getHostMarket(rec, httptest.NewRequest(http.MethodGet, "/api/host-tools/market"+query, nil))
		var v view
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			t.Fatalf("market reply %s: %v", rec.Body.String(), err)
		}
		return v
	}
	icon := func(s *Server) string {
		t.Helper()
		rec := httptest.NewRecorder()
		s.hostPluginIcon(rec, httptest.NewRequest(http.MethodGet, "/api/host-tools/icon?name=clock&market=1", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("picture: %d %s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}

	// state is a link to the environment's storage after that storage moved
	// (a junction on Windows); the list is kept all the same.
	profile := t.TempDir()
	linkState(t, filepath.Join(profile, "state"), t.TempDir())
	first := &Server{profile: profile}
	if v := list(first, ""); len(v.Entries) != 1 || v.Entries[0].Version != "1.0.0" || v.Refreshing || indexReads.Load() != 1 {
		t.Fatalf("first open: %+v, %d reads", v, indexReads.Load())
	}
	if got := icon(first); got != "\x89PNG picture" || iconReads.Load() != 1 {
		t.Fatalf("picture %q after %d reads", got, iconReads.Load())
	}
	if _, err := os.Stat(first.hostMarketFilePath()); err != nil {
		t.Fatalf("the list was not kept: %v", err)
	}

	// After a restart: the kept list and picture, without the network.
	gated.Store(true)
	restarted := &Server{profile: profile}
	start := time.Now()
	if v := list(restarted, ""); len(v.Entries) != 1 || v.Entries[0].Version != "1.0.0" || v.Refreshing || indexReads.Load() != 1 {
		t.Fatalf("after a restart: %+v, %d reads", v, indexReads.Load())
	}
	if icon(restarted); iconReads.Load() != 1 {
		t.Fatalf("the kept picture was read again: %d reads", iconReads.Load())
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("the kept list took %v", elapsed)
	}

	// Past its max age: the kept list at once, the new one in the background.
	version.Store("2.0.0")
	restarted.hostMarket.mu.Lock()
	restarted.hostMarket.fetched = time.Now().Add(-hostMarketMaxAge - time.Minute)
	restarted.hostMarket.mu.Unlock()
	if v := list(restarted, ""); len(v.Entries) != 1 || v.Entries[0].Version != "1.0.0" || !v.Refreshing {
		t.Fatalf("stale list: %+v", v)
	}
	close(gate)
	deadline := time.Now().Add(5 * time.Second)
	for {
		v := list(restarted, "")
		if !v.Refreshing && v.Entries[0].Version == "2.0.0" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the background read did not arrive: %+v", v)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The new version's picture is read again; the old one is removed.
	if icon(restarted); iconReads.Load() != 2 {
		t.Fatalf("new version's picture: %d reads", iconReads.Load())
	}
	if names, _ := os.ReadDir(restarted.hostMarketIconDir()); len(names) != 1 {
		t.Fatalf("kept pictures: %v", names)
	}

	// 刷新 reads now.
	reads := indexReads.Load()
	if v := list(restarted, "?refresh=1"); v.Refreshing || indexReads.Load() != reads+1 {
		t.Fatalf("refresh: %+v, %d reads", v, indexReads.Load())
	}

	// A kept file that does not read as a list is left alone; the list is read.
	if err := os.WriteFile(restarted.hostMarketFilePath(), []byte(`{"fetched":"2026-12-01T00:00:00Z","index":{"version":9}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	reads = indexReads.Load()
	if v := list(&Server{profile: profile}, ""); len(v.Entries) != 1 || indexReads.Load() != reads+1 {
		t.Fatalf("unreadable kept list: %+v, %d reads", v, indexReads.Load())
	}
}

// marketServer answers the plugin list with the version set at the moment a
// request arrives; hold makes the next request wait before it answers, with
// status in place of the list when status is set.
type marketServer struct {
	*httptest.Server
	mu        sync.Mutex
	version   string
	hold      chan struct{}
	status    int
	body      string
	arrived   chan struct{}
	reads     atomic.Int32
	iconReads atomic.Int32
}

func newMarketServer(t *testing.T) *marketServer {
	t.Helper()
	m := &marketServer{version: "1.0.0", arrived: make(chan struct{}, 16)}
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.json":
			m.reads.Add(1)
			m.mu.Lock()
			version, hold, status, body := m.version, m.hold, m.status, m.body
			m.hold, m.status, m.body = nil, 0, ""
			m.mu.Unlock()
			m.arrived <- struct{}{}
			if hold != nil {
				select {
				case <-hold:
				case <-r.Context().Done():
					return
				}
			}
			if status != 0 {
				w.WriteHeader(status)
				return
			}
			if body != "" {
				_, _ = w.Write([]byte(body))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"version": 1, "plugins": []hostbridge.MarketEntry{{
				Name: "clock", Version: version, Description: "Tells time.", Permissions: []string{},
				Archive: m.URL + "/dist/clock.tar.gz", SHA256: strings.Repeat("a", 64), Bytes: 128,
				Icon: m.URL + "/plugins/clock/icon.png",
			}}})
		case "/plugins/clock/icon.png":
			m.iconReads.Add(1)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("\x89PNG picture"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(m.Close)
	previous := hostbridge.CommunityMarket
	hostbridge.CommunityMarket = hostbridge.Market{IndexURL: m.URL + "/index.json", ArchivePrefix: m.URL + "/dist/", IconPrefix: m.URL + "/plugins/"}
	t.Cleanup(func() { hostbridge.CommunityMarket = previous })
	wait := hostMarketWait
	hostMarketWait = 50 * time.Millisecond
	t.Cleanup(func() { hostMarketWait = wait })
	return m
}

func (m *marketServer) set(version string) {
	m.mu.Lock()
	m.version = version
	m.mu.Unlock()
}

// holdNext makes the next list request wait until the returned channel is
// closed, then answer status (0: the list).
func (m *marketServer) holdNext(status int) chan struct{} {
	gate := make(chan struct{})
	m.mu.Lock()
	m.hold, m.status = gate, status
	m.mu.Unlock()
	return gate
}

// failNext makes the next list request answer status at once.
func (m *marketServer) failNext(status int) {
	m.mu.Lock()
	m.status = status
	m.mu.Unlock()
}

// answerNext makes the next list request answer body in place of the list.
func (m *marketServer) answerNext(body string) {
	m.mu.Lock()
	m.body = body
	m.mu.Unlock()
}

type marketView struct {
	Fetched    string                `json:"fetched"`
	Error      string                `json:"error"`
	Failure    *usererror.Failure    `json:"failure"`
	Refreshing bool                  `json:"refreshing"`
	Entries    []hostMarketEntryView `json:"entries"`
}

func listMarket(t *testing.T, s *Server, query string) marketView {
	t.Helper()
	rec := httptest.NewRecorder()
	s.getHostMarket(rec, httptest.NewRequest(http.MethodGet, "/api/host-tools/market"+query, nil))
	var v marketView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("market reply %s: %v", rec.Body.String(), err)
	}
	return v
}

func marketIcon(t *testing.T, s *Server) string {
	t.Helper()
	rec := httptest.NewRecorder()
	s.hostPluginIcon(rec, httptest.NewRequest(http.MethodGet, "/api/host-tools/icon?name=clock&market=1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("picture: %d %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// staleMarket makes the list in memory older than its max age.
func staleMarket(s *Server) {
	s.hostMarket.mu.Lock()
	s.hostMarket.fetched = time.Now().Add(-hostMarketMaxAge - time.Minute)
	s.hostMarket.mu.Unlock()
}

// A background read that took the old list and ends after 刷新 read the new
// one changes nothing: not the list in memory or on disk, not its error, not
// the new version's picture.
func TestHostMarketOlderReadEndingAfterRefreshChangesNothing(t *testing.T) {
	market := newMarketServer(t)
	profile := t.TempDir()
	s := &Server{profile: profile}
	if v := listMarket(t, s, ""); len(v.Entries) != 1 || v.Entries[0].Version != "1.0.0" {
		t.Fatalf("first open: %+v", v)
	}
	<-market.arrived

	// A: the background read of a stale list takes the old list and holds it.
	staleMarket(s)
	releaseA := market.holdNext(0)
	if v := listMarket(t, s, ""); !v.Refreshing || v.Entries[0].Version != "1.0.0" {
		t.Fatalf("stale list: %+v", v)
	}
	<-market.arrived
	s.hostMarket.mu.Lock()
	readA := s.hostMarket.reading
	s.hostMarket.mu.Unlock()
	if readA == nil {
		t.Fatal("no background read runs")
	}

	// B: 刷新 reads the new list while A still holds the old one.
	market.set("2.0.0")
	v := listMarket(t, s, "?refresh=1")
	<-market.arrived
	if v.Refreshing || v.Error != "" || len(v.Entries) != 1 || v.Entries[0].Version != "2.0.0" {
		t.Fatalf("refresh: %+v", v)
	}
	fetched := v.Fetched
	if got := marketIcon(t, s); got != "\x89PNG picture" || market.iconReads.Load() != 1 {
		t.Fatalf("new version's picture %q after %d reads", got, market.iconReads.Load())
	}

	// A ends now with the old list.
	close(releaseA)
	<-readA.done
	reads := market.reads.Load()
	if v := listMarket(t, s, ""); v.Refreshing || v.Error != "" || v.Entries[0].Version != "2.0.0" || v.Fetched != fetched || market.reads.Load() != reads {
		t.Fatalf("after the older read ended: %+v, %d reads", v, market.reads.Load()-reads)
	}
	restarted := &Server{profile: profile}
	if v := listMarket(t, restarted, ""); v.Entries[0].Version != "2.0.0" || v.Fetched != fetched || market.reads.Load() != reads {
		t.Fatalf("kept list after the older read ended: %+v", v)
	}
	if marketIcon(t, restarted); market.iconReads.Load() != 1 {
		t.Fatalf("the new version's picture was removed: %d reads", market.iconReads.Load())
	}

	// C fails after D, a later 刷新, read the list: the failure is not shown.
	staleMarket(s)
	releaseC := market.holdNext(http.StatusServiceUnavailable)
	if v := listMarket(t, s, ""); !v.Refreshing {
		t.Fatalf("stale list: %+v", v)
	}
	<-market.arrived
	s.hostMarket.mu.Lock()
	readC := s.hostMarket.reading
	s.hostMarket.mu.Unlock()
	market.set("3.0.0")
	if v := listMarket(t, s, "?refresh=1"); v.Error != "" || v.Entries[0].Version != "3.0.0" {
		t.Fatalf("refresh: %+v", v)
	}
	<-market.arrived
	close(releaseC)
	<-readC.done
	if v := listMarket(t, s, ""); v.Refreshing || v.Error != "" || v.Entries[0].Version != "3.0.0" {
		t.Fatalf("after the older read failed: %+v", v)
	}
}

// marketRead is the read that runs now, if any.
func marketRead(s *Server) *hostMarketRead {
	s.hostMarket.mu.Lock()
	defer s.hostMarket.mu.Unlock()
	return s.hostMarket.reading
}

// marketRetryAt is when a stale list is next read for the page.
func marketRetryAt(s *Server) time.Time {
	s.hostMarket.mu.Lock()
	defer s.hostMarket.mu.Unlock()
	return s.hostMarket.retryAt
}

// retryDue lets the wait after a failed read end now.
func retryDue(s *Server) {
	s.hostMarket.mu.Lock()
	s.hostMarket.retryAt = time.Now().Add(-time.Second)
	s.hostMarket.mu.Unlock()
}

// failMarketRead opens the page on a stale list while the next list request
// fails, and returns the page's answers: the first while the read runs, the
// page asking again after it failed.
func failMarketRead(t *testing.T, market *marketServer, s *Server) (marketView, marketView) {
	t.Helper()
	staleMarket(s)
	release := market.holdNext(http.StatusServiceUnavailable)
	first := listMarket(t, s, "")
	<-market.arrived
	read := marketRead(s)
	if read == nil {
		t.Fatalf("no read runs: %+v", first)
	}
	close(release)
	<-read.done
	return first, listMarket(t, s, "?poll=1")
}

// Reads that fail one after another: the page keeps the last list with the
// failure and stops asking; asking again does not read the list again, the
// page and its pictures wait longer after every failure, 刷新 reads at once.
func TestHostMarketFailedReadsKeepTheListAndWait(t *testing.T) {
	market := newMarketServer(t)
	s := &Server{profile: t.TempDir()}
	if v := listMarket(t, s, ""); len(v.Entries) != 1 {
		t.Fatalf("first open: %+v", v)
	}
	<-market.arrived

	first, again := failMarketRead(t, market, s)
	fetched := first.Fetched
	if !first.Refreshing || first.Error != "" || first.Entries[0].Version != "1.0.0" {
		t.Fatalf("while the read runs: %+v", first)
	}
	reads := market.reads.Load()
	if again.Refreshing || again.Error == "" || len(again.Entries) != 1 || again.Fetched != fetched || market.reads.Load() != reads {
		t.Fatalf("asked again after the read failed: %+v, %d new reads", again, market.reads.Load()-reads)
	}
	if v := listMarket(t, s, "?poll=1"); v.Refreshing || v.Error == "" || market.reads.Load() != reads {
		t.Fatalf("asked again once more: %+v, %d new reads", v, market.reads.Load()-reads)
	}
	if v := listMarket(t, s, ""); v.Refreshing || v.Error == "" || v.Fetched != fetched || market.reads.Load() != reads {
		t.Fatalf("opened again at once: %+v, %d new reads", v, market.reads.Load()-reads)
	}
	if marketIcon(t, s); market.reads.Load() != reads {
		t.Fatalf("a picture read the list again: %d new reads", market.reads.Load()-reads)
	}
	firstWait := time.Until(marketRetryAt(s))
	if firstWait <= 0 || firstWait > hostMarketRetry {
		t.Fatalf("wait after one failure: %v", firstWait)
	}

	// Once the wait is over the page reads again; it fails again and the
	// next wait is longer.
	retryDue(s)
	release := market.holdNext(http.StatusServiceUnavailable)
	if v := listMarket(t, s, ""); !v.Refreshing {
		t.Fatalf("after the wait: %+v", v)
	}
	<-market.arrived
	read := marketRead(s)
	close(release)
	<-read.done
	if v := listMarket(t, s, "?poll=1"); v.Refreshing || v.Error == "" || v.Fetched != fetched {
		t.Fatalf("second failure: %+v", v)
	}
	if wait := time.Until(marketRetryAt(s)); wait <= hostMarketRetry || wait > 2*hostMarketRetry {
		t.Fatalf("wait after two failures: %v", wait)
	}

	// 刷新 reads at once, and fails with the list kept.
	reads = market.reads.Load()
	market.failNext(http.StatusServiceUnavailable)
	if v := listMarket(t, s, "?refresh=1"); v.Refreshing || v.Error == "" || len(v.Entries) != 1 || v.Fetched != fetched || market.reads.Load() != reads+1 {
		t.Fatalf("refresh after failures: %+v, %d new reads", v, market.reads.Load()-reads)
	}
	<-market.arrived
	if wait := time.Until(marketRetryAt(s)); wait <= 2*hostMarketRetry {
		t.Fatalf("wait after three failures: %v", wait)
	}
}

// A failed read, then a good one: the failure goes, the new list shows, and
// the next stale list is read without waiting.
func TestHostMarketRecoversAfterAFailedRead(t *testing.T) {
	market := newMarketServer(t)
	s := &Server{profile: t.TempDir()}
	listMarket(t, s, "")
	<-market.arrived

	// 刷新 after the failure.
	if _, again := failMarketRead(t, market, s); again.Error == "" || again.Refreshing {
		t.Fatalf("after the failure: %+v", again)
	}
	market.set("2.0.0")
	v := listMarket(t, s, "?refresh=1")
	<-market.arrived
	if v.Refreshing || v.Error != "" || v.Entries[0].Version != "2.0.0" {
		t.Fatalf("refresh after the failure: %+v", v)
	}
	if !marketRetryAt(s).IsZero() {
		t.Fatalf("still waiting after a good read: %v", marketRetryAt(s))
	}
	reads := market.reads.Load()
	staleMarket(s)
	release := market.holdNext(0)
	if v := listMarket(t, s, ""); !v.Refreshing || market.reads.Load() != reads+1 {
		t.Fatalf("stale list after a good read: %+v, %d new reads", v, market.reads.Load()-reads)
	}
	<-market.arrived
	read := marketRead(s)
	close(release)
	<-read.done

	// The page itself, once the wait after the failure is over.
	if _, again := failMarketRead(t, market, s); again.Error == "" {
		t.Fatalf("after the failure: %+v", again)
	}
	retryDue(s)
	market.set("3.0.0")
	release = market.holdNext(0)
	if v := listMarket(t, s, ""); !v.Refreshing || v.Error == "" {
		t.Fatalf("read again after the wait: %+v", v)
	}
	<-market.arrived
	read = marketRead(s)
	close(release)
	<-read.done
	if v := listMarket(t, s, "?poll=1"); v.Refreshing || v.Error != "" || v.Entries[0].Version != "3.0.0" {
		t.Fatalf("recovered: %+v", v)
	}
}

// A failed read says what failed: the market's answer with its status code,
// a list that does not read as one, no connection, no answer in time; the
// page keeps the list read at fetched, or has none yet.
func TestHostMarketFailureSaysWhatFailed(t *testing.T) {
	market := newMarketServer(t)
	s := &Server{profile: t.TempDir()}

	// No list yet.
	market.failNext(http.StatusServiceUnavailable)
	v := listMarket(t, s, "")
	<-market.arrived
	if v.Failure == nil || v.Failure.Lead != "读取插件市场失败" || v.Failure.Reason != "原因是插件市场返回 HTTP 503" || v.Failure.Next != "稍后重试" ||
		v.Fetched != "" || len(v.Entries) != 0 || v.Error != v.Failure.Error() {
		t.Fatalf("no list yet: %+v %+v", v, v.Failure)
	}
	v = listMarket(t, s, "?refresh=1")
	<-market.arrived
	if v.Failure != nil || v.Error != "" || len(v.Entries) != 1 {
		t.Fatalf("first list: %+v", v)
	}
	fetched := v.Fetched

	market.answerNext(`{"version":2,"plugins":[]}`)
	v = listMarket(t, s, "?refresh=1")
	<-market.arrived
	if v.Failure == nil || v.Failure.Reason != "原因是插件列表无法识别" || v.Failure.Next != "稍后重试" || v.Fetched != fetched || len(v.Entries) != 1 {
		t.Fatalf("a list that does not read: %+v %+v", v, v.Failure)
	}
	market.answerNext(`<html>`)
	v = listMarket(t, s, "?refresh=1")
	<-market.arrived
	if v.Failure == nil || v.Failure.Reason != "原因是插件列表无法识别" {
		t.Fatalf("not a list: %+v %+v", v, v.Failure)
	}

	market.Close()
	v = listMarket(t, s, "?refresh=1")
	if v.Failure == nil || v.Failure.Reason != "原因是连不上插件市场" || v.Failure.Next != "检查主机网络或代理后重试" || v.Fetched != fetched || len(v.Entries) != 1 {
		t.Fatalf("no connection: %+v %+v", v, v.Failure)
	}
	if f := hostMarketFailure(fmt.Errorf("read index: %w", context.DeadlineExceeded)); f.Reason != "原因是插件市场 30 秒内没有响应" || f.Next != "检查主机网络或代理后重试" {
		t.Fatalf("no answer in time: %+v", f)
	}
}

// linkState makes link point at target: a directory junction on Windows
// (what a moved environment storage leaves), a symbolic link elsewhere.
func linkState(t *testing.T, link, target string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd.exe", "/d", "/v:off", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("create directory junction: %v, %s", err, out)
		}
		return
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// Read ahead: nothing while the environment is not ready; once it is, the
// list and its picture, so the page then opens without a read; the list again
// a tick before it would be stale, a new version's picture, the old one gone;
// a failed read waits like the page's; a picture that failed is not read again
// on the next tick.
func TestHostMarketPreReadsWhileTheEnvironmentIsReady(t *testing.T) {
	market := newMarketServer(t)
	s := &Server{profile: t.TempDir()}
	failed := map[string]time.Time{}
	s.preReadHostMarketOnce(failed)
	if market.reads.Load() != 0 {
		t.Fatalf("read ahead while the environment is not ready: %d reads", market.reads.Load())
	}
	s.mu.Lock()
	s.ready = true
	s.mu.Unlock()
	s.preReadHostMarketOnce(failed)
	if market.reads.Load() != 1 || market.iconReads.Load() != 1 {
		t.Fatalf("first read ahead: %d list reads, %d picture reads", market.reads.Load(), market.iconReads.Load())
	}
	if _, err := os.Stat(s.hostMarketFilePath()); err != nil {
		t.Fatalf("list not kept: %v", err)
	}
	if v := listMarket(t, s, ""); v.Refreshing || len(v.Entries) != 1 || market.reads.Load() != 1 {
		t.Fatalf("open after the read ahead: %+v, %d reads", v, market.reads.Load())
	}
	if marketIcon(t, s); market.iconReads.Load() != 1 {
		t.Fatalf("the page read a picture read ahead again: %d", market.iconReads.Load())
	}
	s.preReadHostMarketOnce(failed)
	if market.reads.Load() != 1 || market.iconReads.Load() != 1 {
		t.Fatalf("a fresh list was read ahead again: %d, %d", market.reads.Load(), market.iconReads.Load())
	}

	nearStale := func() {
		s.hostMarket.mu.Lock()
		s.hostMarket.fetched = time.Now().Add(-hostMarketMaxAge + hostMarketPreReadTick)
		s.hostMarket.mu.Unlock()
	}
	market.set("1.1.0")
	nearStale()
	s.preReadHostMarketOnce(failed)
	if market.reads.Load() != 2 || market.iconReads.Load() != 2 {
		t.Fatalf("a tick before max age: %d list reads, %d picture reads", market.reads.Load(), market.iconReads.Load())
	}
	if v := listMarket(t, s, ""); v.Refreshing || v.Entries[0].Version != "1.1.0" {
		t.Fatalf("open after the new version was read ahead: %+v", v)
	}
	if names, _ := os.ReadDir(s.hostMarketIconDir()); len(names) != 1 {
		t.Fatalf("kept pictures after the new version: %d", len(names))
	}

	market.failNext(http.StatusServiceUnavailable)
	nearStale()
	s.preReadHostMarketOnce(failed)
	s.preReadHostMarketOnce(failed)
	if market.reads.Load() != 3 {
		t.Fatalf("a failed read was not waited for: %d list reads", market.reads.Load())
	}
	retryDue(s)
	market.answerNext(`{"version":1,"plugins":[{"name":"gone","version":"1.0.0","description":"No picture.","permissions":[],"archive":"` + market.URL + `/dist/gone.tar.gz","sha256":"` + strings.Repeat("b", 64) + `","bytes":64,"icon":"` + market.URL + `/plugins/gone/icon.png"}]}`)
	s.preReadHostMarketOnce(failed)
	if market.reads.Load() != 4 || len(failed) != 1 {
		t.Fatalf("after the wait: %d list reads, %d failed pictures", market.reads.Load(), len(failed))
	}
	for key, at := range failed {
		if time.Until(at) < hostMarketIconRetry-time.Minute {
			t.Fatalf("picture %s may be read again in %v", key, time.Until(at))
		}
	}
}
