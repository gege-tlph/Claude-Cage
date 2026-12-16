package workbench

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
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
