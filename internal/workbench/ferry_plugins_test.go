package workbench

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

func setCompanyPlugins(t *testing.T, s *Server, change func(*ferryState)) {
	t.Helper()
	if _, err := s.ferryUpdateState(func(st *ferryState) bool { change(st); return true }); err != nil {
		t.Fatal(err)
	}
}

func addTestPlugin(t *testing.T, s *Server, name, kind string) {
	t.Helper()
	dir := filepath.Join(s.hostPluginDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"` + name + `","version":"1.0.0","description":"d","permissions":[],"kind":"` + kind + `","engines":{"cage":">=0.2.9"},
		"contributes":{"mcpServers":[{"id":"x","command":["python3","server.py"]}]}}`
	if err := os.WriteFile(filepath.Join(dir, hostbridge.ManifestFile), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
}

func setTestMarket(s *Server, names ...string) {
	s.hostMarket.mu.Lock()
	defer s.hostMarket.mu.Unlock()
	s.hostMarket.entries, s.hostMarket.fetched, s.hostMarket.diskRead = nil, time.Now(), true
	for _, name := range names {
		s.hostMarket.entries = append(s.hostMarket.entries, hostbridge.MarketEntry{Name: name})
	}
}

func companyShown(s *Server) (off []string) {
	for _, plugin := range s.hostToolsView().Plugins {
		if plugin.CompanyOff {
			off = append(off, plugin.Name)
		}
		if plugin.CompanyOff && plugin.Enabled {
			off = append(off, "enabled all the same: "+plugin.Name)
		}
	}
	return off
}

func TestCompanyPluginPolicyIsCleaned(t *testing.T) {
	for _, test := range []struct{ in, want []string }{
		{nil, nil},
		{[]string{"commands", "", "../x", "A B"}, nil},
		{[]string{"camoucat", "commands", "host.other", "camoucat", "agent-mesh"}, []string{"agent-mesh", "camoucat", "host.other"}},
	} {
		got := (&ferryPluginPolicy{Off: test.in}).clean()
		if (got == nil) != (test.want == nil) || got != nil && !reflect.DeepEqual(got.Off, test.want) {
			t.Errorf("%v: %+v", test.in, got)
		}
	}
	if (*ferryPluginPolicy)(nil).clean() != nil {
		t.Error("none")
	}
}

// What the organisation turned off is off whatever the user's own switch says,
// and only that: not a plugin of the community list, nor one that stays in the
// environment.
func TestCompanyTurnsPluginsOff(t *testing.T) {
	s := testServer(t)
	for name, kind := range map[string]string{"camoucat": "guest", "listed": "host", "own-host": "host", "own-guest": "guest"} {
		addTestPlugin(t, s, name, kind)
	}
	if off := companyShown(s); off != nil {
		t.Fatal("off without a word of the organisation", off)
	}
	setCompanyPlugins(t, s, func(st *ferryState) {
		st.Server, st.Session = "https://ferry.example", "x"
		st.Plugins = &ferryPluginPolicy{Off: []string{"camoucat", companyExportOff, companyHostOther}}
	})
	if off := companyShown(s); !reflect.DeepEqual(off, []string{"camoucat"}) {
		t.Fatal("before the community list was read:", off)
	}
	setTestMarket(s, "camoucat", "listed")
	if off := companyShown(s); !reflect.DeepEqual(off, []string{"camoucat", "own-host"}) {
		t.Fatal(off)
	}
	if off := s.hostViewPluginsOff(); !slices.Contains(off, "camoucat") {
		t.Fatal("its page still opens", off)
	}
	window, _, _ := pluginCallers(s)
	post := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/host-tools", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		window(r)
		w := httptest.NewRecorder()
		s.setHostTools(w, r)
		return w
	}
	for _, body := range []string{`{"plugin":"camoucat","on":true}`, `{"install":"camoucat"}`, `{"install":"camoucat","replace":true}`} {
		if w := post(body); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "原因是公司已停用这个插件") {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	if w := post(`{"plugin":"listed","on":false}`); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	if w := post(`{"plugin":"listed","on":true}`); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	// Allowed again: as the user had it.
	setCompanyPlugins(t, s, func(st *ferryState) { st.Plugins = nil })
	if off := companyShown(s); off != nil {
		t.Fatal(off)
	}
}

// Signing out of Ferry is no way round it while the organisation's account is
// signed in.
func TestCompanyPluginsOutlastTheSignOut(t *testing.T) {
	s := testServer(t)
	setCompanyPlugins(t, s, func(st *ferryState) {
		st.Server, st.Plugins = "https://ferry.example", &ferryPluginPolicy{Off: []string{"camoucat"}}
		st.Telemetry = &ferryTelemetryPolicy{Domains: []string{"a.com"}}
	})
	setTelemetryAccounts(t, s, telemetryAccount("a", "work@a.com"), telemetryAccount("b", "me@gmail.com"))
	if off := s.companyPluginsOff(); len(off) != 1 {
		t.Fatal("lifted by the sign-out")
	}
	setTelemetryAccounts(t, s, telemetryAccount("b", "me@gmail.com"))
	if off := s.companyPluginsOff(); len(off) != 0 {
		t.Fatal("stays without an account of the organisation", off)
	}
	if err := os.WriteFile(filepath.Join(s.profile, "claude-accounts.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if off := s.companyPluginsOff(); len(off) != 1 {
		t.Fatal("lifted by a file that cannot be read")
	}
}

// Ferry's answer reaches the plugins that run, and its absence frees them.
func TestCompanyPluginsFollowFerrysAnswers(t *testing.T) {
	s := testServer(t)
	s.ready = true
	setCompanyPlugins(t, s, func(st *ferryState) { st.Server, st.Session = "https://ferry.example", "x" })
	_ = s.ensureHostTools() // There is no environment to take the clients' entry from.
	if s.hostTools == nil {
		t.Fatal("not started")
	}
	t.Cleanup(s.closeHostTools)
	for _, answer := range []string{`{"plugins":{"off":["camoucat","agent-mesh"]}}`, `{"plugins":{"off":["camoucat"]}}`, `{}`} {
		var report ferryReport
		if err := json.Unmarshal([]byte(answer), &report); err != nil {
			t.Fatal(err)
		}
		s.ferryTakeReport("x", http.StatusOK, report, false)
		want := s.companyPluginsOff()
		awaitTransfer(t, answer, func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.hostTools != nil && slices.Equal(s.hostTools.companyOff, want)
		})
	}
	awaitTransfer(t, "the change is over", func() bool { return !s.companySyncing.Load() })
	s.mu.Lock()
	tools := s.hostTools
	s.mu.Unlock()
	s.ferryTakeReport("x", http.StatusOK, ferryReport{}, false)
	s.companyPluginsSync()
	time.Sleep(50 * time.Millisecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hostTools != tools {
		t.Fatal("started again though nothing changed")
	}
}

// Exporting is off, importing is not.
func TestCompanyTurnsTheExportOff(t *testing.T) {
	h := newTransferTest(t)
	setCompanyPlugins(t, h.Server, func(st *ferryState) {
		st.Server, st.Session = "https://ferry.example", "x"
		st.Plugins = &ferryPluginPolicy{Off: []string{companyExportOff}}
	})
	for _, tool := range []string{"export_current", "export_package"} {
		if reply := h.call(tool, `{}`); !reply.IsError || !strings.Contains(reply.text(), "原因是公司已停用导出") {
			t.Fatalf("%s: %s", tool, reply.body)
		}
	}
	if called := h.called(); slices.Contains(called, "export_current") || slices.Contains(called, "export_package") || len(h.questions()) != 0 {
		t.Fatal(called, h.questions())
	}
	if shown := h.shown(); shown.CompanyOff || !shown.Enabled {
		t.Fatal("the plugin itself is off")
	}
	if reply := h.call("list_profiles", `{}`); reply.IsError {
		t.Fatal(reply.body)
	}
	// Turned off whole, it ends.
	setCompanyPlugins(t, h.Server, func(st *ferryState) { st.Plugins.Off = []string{hostbridge.MigrationPlugin} })
	h.companyPluginsSync()
	awaitTransfer(t, "the plugin ended", func() bool { return h.transfer.running() == nil })
	if reply := h.call("list_profiles", `{}`); reply.status != http.StatusForbidden {
		t.Fatal(reply.status, reply.body)
	}
}
