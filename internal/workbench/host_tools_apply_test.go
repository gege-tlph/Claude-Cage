package workbench

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// Host mode that never reached the environment's clients must not read as
// on, here or after a restart (upstream 3d54e640, for our own switch).
func TestFailedHostModeEnableTurnsItBackOff(t *testing.T) {
	s := testServer(t)
	s.ready = true
	s.preferences.HostTools = true
	s.preferences.HostModeOn = false
	if err := os.Mkdir(filepath.Join(s.profile, "host-tools.token"), 0o700); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	s.setHostTools(response, trustedPluginRequest(s, "POST", "/api/host-tools", `{"plugin":"commands","on":true}`))
	if response.Code == 200 || s.preferences.HostModeOn {
		t.Fatalf("failed switch left host mode on: %d", response.Code)
	}
	if response.Header().Get("X-Cage-Failure") == "" {
		t.Fatal("the failure has no three-part card")
	}
	if s.hostGrantStore().allowed(hostGrantPlugin+hostCommandsPlugin, hostCommandsPermissions) {
		t.Fatal("failed switch left host mode allowed")
	}
	data, err := os.ReadFile(filepath.Join(s.profile, "workbench.json"))
	var prefs Preferences
	if err != nil || json.Unmarshal(data, &prefs) != nil || prefs.HostModeOn || !prefs.HostTools {
		t.Fatalf("a restart would bring back the failed switch: %v %+v", err, prefs)
	}
}

// Turning the tools off takes back host mode's "always allow"; host mode's
// own switch stays as the user left it.
func TestTurningHostToolsOffTakesBackHostModeAlwaysAllow(t *testing.T) {
	s := testServer(t)
	s.preferences.HostTools = true
	s.preferences.HostModeOn = true
	grants := s.hostGrantStore()
	for _, key := range []string{hostGrantPlugin + hostCommandsPlugin, hostGrantProject + "/p/a", hostGrantPlugin + "clock"} {
		if err := grants.grant(key, hostCommandsPermissions); err != nil {
			t.Fatal(err)
		}
	}
	response := httptest.NewRecorder()
	s.setHostTools(response, trustedPluginRequest(s, "POST", "/api/host-tools", `{"enabled":false}`))
	if response.Code != 200 {
		t.Fatalf("turning the tools off: %d %s", response.Code, response.Body)
	}
	if grants.allowed(hostGrantPlugin+hostCommandsPlugin, hostCommandsPermissions) || len(grants.projects()) != 0 {
		t.Fatal("host mode is still allowed without asking")
	}
	if !grants.allowed(hostGrantPlugin+"clock", hostCommandsPermissions) {
		t.Fatal("another plugin's grant was taken back")
	}
	if s.preferences.HostTools || !s.preferences.HostModeOn {
		t.Fatalf("switches after turning the tools off: %+v", s.preferences)
	}
}

func TestHostToolsApplyFailureNamesTheStep(t *testing.T) {
	on, off := true, false
	config := hostToolsConfigError{errors.New("exit status 1")}
	start := errors.New("listen: address in use")
	for _, tc := range []struct {
		enabled        *bool
		plugin         string
		pluginOn       *bool
		err            error
		action, reason string
	}{
		{nil, hostCommandsPlugin, &on, config, "打开主机模式", "原因是没能写入环境里的 Claude Code 配置"},
		{nil, hostCommandsPlugin, &off, config, "关闭主机模式", "原因是没能写入环境里的 Claude Code 配置"},
		{&on, "", nil, start, "打开主机工具", "原因是主机工具没能启动"},
		{&off, "", nil, errors.Join(nil, config), "关闭主机工具", "原因是没能写入环境里的 Claude Code 配置"},
		{nil, "clock", &on, start, "应用插件设置", "原因是主机工具没能启动"},
	} {
		f := hostToolsApplyFailure(tc.enabled, tc.plugin, tc.pluginOn, tc.err)
		got, ok := usererror.AsFailure(f)
		if !ok || got.Lead != usererror.LeadOf(tc.action) || got.Reason != tc.reason {
			t.Errorf("%s/%s: got %+v", tc.action, tc.reason, got)
		}
	}
}
