package workbench

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// The plugin settings page lists every "always allow", host mode first, and
// says which allow nothing now; each is taken back by its key.
func TestHostGrantViewsListEveryAlwaysAllow(t *testing.T) {
	s := testServer(t)
	plugins := s.hostPluginDir()
	writeRemoteTestPlugin(t, plugins, "clock", "1.0.0", hostbridge.KindHost, []string{"network"}, nil, "")
	writeRemoteTestPlugin(t, plugins, "screen", "1.0.0", hostbridge.KindHost, []string{"screen", "input"}, nil, "")
	grants := s.hostGrantStore()
	for key, permissions := range map[string][]string{
		hostGrantPlugin + hostCommandsPlugin: hostCommandsPermissions,
		hostGrantPlugin + "clock":            {"network"},
		hostGrantPlugin + "screen":           {"screen"},
		hostGrantPlugin + "gone":             {},
		hostGrantRemotePlugin + "clock":      {"network"},
		hostGrantProject + "/p/app":          {"commands"},
	} {
		if err := grants.grant(key, permissions); err != nil {
			t.Fatal(err)
		}
	}
	view := s.hostToolsView()
	var got []string
	for _, grant := range view.Grants {
		got = append(got, grant.Kind+":"+grant.Name+":"+grant.State)
	}
	want := []string{"host-mode:commands:", "plugin:clock:", "plugin:gone:missing", "plugin:screen:stale", "remote-plugin:clock:", "project:/p/app:legacy"}
	if !slices.Equal(got, want) {
		t.Fatalf("grants\n%v\nwant\n%v", got, want)
	}
	// The plugin pages read the same store.
	for _, plugin := range view.Plugins {
		if plugin.Name == "clock" && !plugin.Always || plugin.Name == "screen" && plugin.Always {
			t.Fatalf("plugin %s always %v", plugin.Name, plugin.Always)
		}
	}

	if err := s.revokeHostGrant(hostGrantRemotePlugin + "clock"); err != nil {
		t.Fatal(err)
	}
	if !grants.allowed(hostGrantPlugin+"clock", []string{"network"}) || grants.has(hostGrantRemotePlugin+"clock") {
		t.Fatal("taking back a remote host's use touched this computer's grant")
	}
	if err := s.revokeHostGrant(hostGrantProject + "/p/app"); err != nil || len(grants.projects()) != 0 {
		t.Fatalf("a project's grant: %v", err)
	}
	if err := s.revokeHostGrant(hostGrantPlugin + "nothing"); err == nil || err.Error() != "没有找到这项授权" {
		t.Fatalf("an unknown grant: %v", err)
	}

	// From the window, by its key.
	rec := httptest.NewRecorder()
	s.setHostTools(rec, trustedPluginRequest(s, http.MethodPost, "/api/host-tools", `{"revoke_grant":"plugin:commands"}`))
	if rec.Code != http.StatusOK || grants.has(hostGrantPlugin+hostCommandsPlugin) {
		t.Fatalf("revoke from the window: %d %s", rec.Code, rec.Body.String())
	}
}

// While a remote host is selected, the page lists the remote hosts' use of
// this computer's plugins from this computer's own record, and takes it back
// only from the window.
func TestClientPluginGrantsListOnlyRemoteUse(t *testing.T) {
	s := testServer(t)
	writeRemoteTestPlugin(t, filepath.Join(s.hostViewProfile(), "plugins"), "clock", "1.0.0", hostbridge.KindHost, []string{"network"}, nil, "")
	grants := s.hostGrantStore()
	for _, key := range []string{hostGrantPlugin + "clock", hostGrantRemotePlugin + "clock"} {
		if err := grants.grant(key, []string{"network"}); err != nil {
			t.Fatal(err)
		}
	}
	rec := httptest.NewRecorder()
	s.clientPluginGrants(rec, httptest.NewRequest(http.MethodGet, "/api/client/plugins/grants", nil))
	var listed struct {
		Grants []hostGrantView `json:"grants"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil || len(listed.Grants) != 1 || listed.Grants[0].Key != hostGrantRemotePlugin+"clock" {
		t.Fatalf("listed %s (%v)", rec.Body.String(), err)
	}
	rec = httptest.NewRecorder()
	s.clientPluginGrants(rec, httptest.NewRequest(http.MethodPost, "/api/client/plugins/grants", strings.NewReader(`{"revoke":"remote-plugin:clock"}`)))
	if rec.Code != http.StatusForbidden || !grants.has(hostGrantRemotePlugin+"clock") {
		t.Fatalf("revoked without the window: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	s.clientPluginGrants(rec, trustedPluginRequest(s, http.MethodPost, "/api/client/plugins/grants", `{"revoke":"plugin:clock"}`))
	if rec.Code != http.StatusNotFound || !grants.has(hostGrantPlugin+"clock") {
		t.Fatalf("revoked this computer's own use: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	s.clientPluginGrants(rec, trustedPluginRequest(s, http.MethodPost, "/api/client/plugins/grants", `{"revoke":"remote-plugin:clock"}`))
	if rec.Code != http.StatusOK || grants.has(hostGrantRemotePlugin+"clock") {
		t.Fatalf("revoke: %d %s", rec.Code, rec.Body.String())
	}
}
