package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/remotehost"
)

// pluginCallers are who may reach the plugin endpoints: the window, a remote
// host's desktop client, and the agent channel coming with either cookie.
func pluginCallers(s *Server) (window, remoteClient func(*http.Request), agent func(func(*http.Request)) func(*http.Request)) {
	window = func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: s.cookieName() + "-desktop", Value: trustedViewProof(s.token)})
	}
	remoteClient = func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: s.cookieName() + "-remote-desktop", Value: remoteDesktopProof(s.token)})
	}
	agent = func(by func(*http.Request)) func(*http.Request) {
		return func(r *http.Request) {
			by(r)
			r.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
		}
	}
	return window, remoteClient, agent
}

// refusedToAgent says the reply is the agent channel's three-part refusal,
// naming where to do it instead.
func refusedToAgent(t *testing.T, w *httptest.ResponseRecorder, what, next string) {
	t.Helper()
	if w.Code != http.StatusForbidden {
		t.Fatalf("the agent could %s: %d %s", what, w.Code, w.Body.String())
	}
	if w.Header().Get("X-Cage-Failure") == "" || !strings.Contains(w.Body.String(), "原因是 Agent 通道") || !strings.Contains(w.Body.String(), next) {
		t.Fatalf("refusal to %s is not in three parts: %q", what, w.Body.String())
	}
}

// Widening what Claude may do on this computer (the host tools switch, host
// mode, "always allow") takes the window or a remote host's desktop client.
// The agent channel carries the window's cookie but may only narrow it:
// turning things off and taking grants back.
func TestHostToolsAgentMayOnlyNarrow(t *testing.T) {
	s := testServer(t)
	writeRemoteTestPlugin(t, s.hostPluginDir(), "clock", "1.0.0", hostbridge.KindHost, []string{"network"}, nil, "")
	window, remoteClient, agent := pluginCallers(s)
	post := func(by func(*http.Request), body string) int {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/host-tools", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		by(r)
		w := httptest.NewRecorder()
		s.setHostTools(w, r)
		return w.Code
	}
	state := func() (bool, bool, bool, bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		grants := s.hostGrantStore()
		return s.preferences.HostTools, s.preferences.HostModeOn, grants.has(hostGrantPlugin + "clock"), grants.has(hostGrantPlugin + hostCommandsPlugin)
	}
	widening := []string{`{"enabled":true}`, `{"plugin":"commands","on":true}`, `{"plugin":"clock","always":true}`, `{"plugin":"commands","always":true}`}
	narrowing := []string{`{"revoke_grant":"plugin:clock"}`, `{"plugin":"commands","always":false}`, `{"plugin":"clock","always":false}`, `{"plugin":"commands","on":false}`, `{"enabled":false}`}

	// The agent, on this computer or through a remote host's desktop client.
	for _, by := range []func(*http.Request){agent(window), agent(remoteClient)} {
		for _, body := range widening {
			if code := post(by, body); code != http.StatusForbidden {
				t.Fatalf("the agent widened %s: %d", body, code)
			}
		}
	}
	if tools, hostMode, clock, commands := state(); tools || hostMode || clock || commands {
		t.Fatalf("refused requests changed something: %v %v %v %v", tools, hostMode, clock, commands)
	}

	// The window and a remote host's desktop client widen as before.
	for _, by := range []func(*http.Request){window, remoteClient} {
		for _, body := range widening {
			if code := post(by, body); code != http.StatusOK {
				t.Fatalf("%s refused: %d", body, code)
			}
		}
		if tools, hostMode, clock, commands := state(); !tools || !hostMode || !clock || !commands {
			t.Fatalf("not widened: %v %v %v %v", tools, hostMode, clock, commands)
		}
		// Anyone allowed here narrows, the agent included.
		for _, body := range narrowing {
			if code := post(agent(by), body); code != http.StatusOK {
				t.Fatalf("the agent could not narrow with %s: %d", body, code)
			}
		}
		if tools, hostMode, clock, commands := state(); tools || hostMode || clock || commands {
			t.Fatalf("not narrowed: %v %v %v %v", tools, hostMode, clock, commands)
		}
	}

	// What is already on is not widened again: the agent may say so.
	if code := post(window, `{"enabled":true}`); code != http.StatusOK {
		t.Fatal(code)
	}
	if code := post(agent(window), `{"enabled":true}`); code != http.StatusOK {
		t.Fatalf("the agent restating a switch already on: %d", code)
	}
}

// Turning a plugin on, installing one from the market, restoring a default
// one and saving a plugin's settings widen what runs: a plugin turned on or
// installed starts its own program before anything is asked. Only the window
// and a remote host's desktop client may; the agent channel may turn off and
// remove.
func TestPluginWideningIsRefusedToTheAgent(t *testing.T) {
	s := testServer(t)
	writeRemoteTestPlugin(t, s.hostPluginDir(), "clock", "1.0.0", hostbridge.KindHost, []string{"network"}, nil, "")
	installSettingsPlugin(t, s, hostbridge.KindGuest)
	// The market list is at hand, so nothing here reaches the network.
	s.hostMarket.entries, s.hostMarket.fetched = []hostbridge.MarketEntry{{Name: "elsewhere", Version: "1.0.0"}}, time.Now()
	window, remoteClient, agent := pluginCallers(s)
	post := func(by func(*http.Request), body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/host-tools", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		by(r)
		w := httptest.NewRecorder()
		s.setHostTools(w, r)
		return w
	}
	clockOff := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return slices.Contains(hostPluginsOff(s.preferences), "clock")
	}
	restored := filepath.Join(s.hostPluginDir(), "cage-plugin")
	_, err := os.Lstat(restored)
	hadDefault := err == nil

	// Turning a plugin off narrows: the agent may.
	if w := post(agent(window), `{"plugin":"clock","on":false}`); w.Code != http.StatusOK || !clockOff() {
		t.Fatalf("the agent could not turn a plugin off: %d %s", w.Code, w.Body.String())
	}
	for _, by := range []func(*http.Request){agent(window), agent(remoteClient)} {
		refusedToAgent(t, post(by, `{"plugin":"clock","on":true}`), "turn a plugin on", "在 Cage lite 窗口打开")
		refusedToAgent(t, post(by, `{"install":"elsewhere"}`), "install from the market", "插件市场里安装")
		refusedToAgent(t, post(by, `{"restore_default":"cage-plugin","replace":true}`), "restore a default plugin", "在 Cage lite 窗口恢复")
		refusedToAgent(t, post(by, `{"plugin":"notes","settings":{"url":"https://notes.example"}}`), "save settings", "插件设置里保存")
		refusedToAgent(t, post(by, `{"plugin":"notes","settings":{"token":"secret"},"confirm_guest_secrets":true}`), "give a secret to a plugin in the environment", "插件设置里保存")
		refusedToAgent(t, post(by, `{"plugin":"notes","settings":{"url":null}}`), "change settings", "插件设置里保存")
	}
	if !clockOff() {
		t.Fatal("a refused request turned the plugin on")
	}
	if record := s.readPluginSettings()["notes"]; len(record.Values) != 0 {
		t.Fatalf("a refused request saved settings: %+v", record)
	}
	if _, err := os.Lstat(restored); (err == nil) != hadDefault {
		t.Fatal("a refused request restored the default plugin")
	}

	// The window and a remote host's desktop client widen as before.
	for i, by := range []func(*http.Request){window, remoteClient} {
		if w := post(by, `{"plugin":"clock","on":true}`); w.Code != http.StatusOK || clockOff() {
			t.Fatalf("could not turn the plugin on: %d %s", w.Code, w.Body.String())
		}
		value := []string{"https://a.example", "https://b.example"}[i]
		if w := post(by, `{"plugin":"notes","settings":{"url":"`+value+`"}}`); w.Code != http.StatusOK || s.readPluginSettings()["notes"].Values["url"] != value {
			t.Fatalf("could not save settings: %d %s", w.Code, w.Body.String())
		}
		// Past the check: the market list is asked, and has no such plugin.
		if w := post(by, `{"install":"nope"}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "插件市场里没有这个插件") {
			t.Fatalf("install did not reach the market list: %d %s", w.Code, w.Body.String())
		}
		if w := post(by, `{"restore_default":"cage-plugin","replace":true}`); w.Code != http.StatusOK {
			t.Fatalf("could not restore the default plugin: %d %s", w.Code, w.Body.String())
		}
		if _, err := os.Lstat(restored); err != nil {
			t.Fatalf("default plugin not restored: %v", err)
		}
		// Saying a plugin that is on is on widens nothing; turning it off
		// narrows. The agent may do both.
		if w := post(agent(by), `{"plugin":"clock","on":true}`); w.Code != http.StatusOK {
			t.Fatalf("the agent restating a plugin already on: %d %s", w.Code, w.Body.String())
		}
		if w := post(agent(by), `{"plugin":"clock","on":false}`); w.Code != http.StatusOK || !clockOff() {
			t.Fatalf("the agent could not turn the plugin off: %d %s", w.Code, w.Body.String())
		}
	}

	// Removing narrows: the agent may.
	if w := post(agent(window), `{"remove":"clock"}`); w.Code != http.StatusOK {
		t.Fatalf("the agent could not remove a plugin: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Lstat(filepath.Join(s.hostPluginDir(), "clock")); !os.IsNotExist(err) {
		t.Fatalf("plugin not removed: %v", err)
	}
}

// Claude writes drafts; the person at the window installs them. The agent
// channel may discard a draft but not install it.
func TestDraftInstallIsRefusedToTheAgent(t *testing.T) {
	s := testServer(t)
	store := t.TempDir()
	s.draftStoreOverride = store
	writeTestSubmission(t, store, "my-helper", "workspace", nil, "print('one')\n")
	writeTestSubmission(t, store, "other-helper", "workspace", nil, "print('two')\n")
	writeTestSubmission(t, store, "spare-helper", "workspace", nil, "print('three')\n")
	rec := httptest.NewRecorder()
	s.getHostPluginDrafts(rec, httptest.NewRequest(http.MethodGet, "/api/host-tools/drafts", nil))
	var list pluginDraftsListView
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Drafts) != 3 {
		t.Fatalf("drafts: %v %s", err, rec.Body.String())
	}
	digest := map[string]string{}
	for _, draft := range list.Drafts {
		digest[draft.Name] = draft.Digest
	}
	window, remoteClient, agent := pluginCallers(s)
	send := func(by func(*http.Request), path string, handle http.HandlerFunc, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		by(r)
		w := httptest.NewRecorder()
		handle(w, r)
		return w
	}
	install := func(by func(*http.Request), name string) *httptest.ResponseRecorder {
		t.Helper()
		return send(by, "/api/host-tools/drafts/install", s.installHostPluginDraft, `{"id":"`+name+`","kind":"guest","digest":"`+digest[name]+`"}`)
	}
	installed := func(name string) bool {
		_, err := os.Lstat(filepath.Join(s.hostPluginDir(), name))
		return err == nil
	}

	for _, by := range []func(*http.Request){agent(window), agent(remoteClient)} {
		refusedToAgent(t, install(by, "my-helper"), "install a draft", "在 Cage lite 窗口的「待审核草稿」里安装")
	}
	if installed("my-helper") {
		t.Fatal("a refused request installed the draft")
	}
	if w := install(window, "my-helper"); w.Code != http.StatusOK || !installed("my-helper") {
		t.Fatalf("the window could not install the draft: %d %s", w.Code, w.Body.String())
	}
	if w := install(remoteClient, "other-helper"); w.Code != http.StatusOK || !installed("other-helper") {
		t.Fatalf("the desktop client could not install the draft: %d %s", w.Code, w.Body.String())
	}
	// Discarding narrows: the agent may.
	if w := send(agent(window), "/api/host-tools/drafts/discard", s.discardHostPluginDraft, `{"id":"spare-helper"}`); w.Code != http.StatusOK {
		t.Fatalf("the agent could not discard a draft: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Lstat(filepath.Join(store, "spare-helper")); !os.IsNotExist(err) {
		t.Fatalf("draft not discarded: %v", err)
	}
}

// A desktop client sends its plugins to the remote host itself. The agent
// channel carries the window's cookie but may not send an archive of its own.
func TestPluginSyncUploadIsRefusedToTheAgent(t *testing.T) {
	s := testServer(t)
	source := t.TempDir()
	writeRemoteTestPlugin(t, source, "echo", "1.0.0", hostbridge.KindHost, []string{}, nil, "")
	archive, _, err := hostbridge.ArchivePlugin(filepath.Join(source, "echo"), "echo")
	if err != nil {
		t.Fatal(err)
	}
	window, remoteClient, agent := pluginCallers(s)
	upload := func(by func(*http.Request)) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/host-tools/sync?name=echo", bytes.NewReader(archive))
		r.Header.Set("Content-Type", "application/gzip")
		by(r)
		w := httptest.NewRecorder()
		s.syncHostPlugin(w, r)
		return w
	}
	target := filepath.Join(s.hostPluginDir(), "echo")
	for _, by := range []func(*http.Request){agent(window), agent(remoteClient)} {
		refusedToAgent(t, upload(by), "send a plugin archive", "Cage lite 窗口同步")
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("a refused upload installed the plugin: %v", err)
	}
	for _, by := range []func(*http.Request){remoteClient, window} {
		if w := upload(by); w.Code != http.StatusOK {
			t.Fatalf("sync upload refused: %d %s", w.Code, w.Body.String())
		}
		if _, err := os.Lstat(target); err != nil {
			t.Fatalf("plugin not synced: %v", err)
		}
	}
}

// Sharing one of this computer's plugins with a remote host starts its
// program here, even one turned off here. Only the window may; the agent
// channel may stop sharing.
func TestSharingALocalPluginIsRefusedToTheAgent(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonReply(w, map[string]any{"plugins": []any{}})
	}))
	defer upstream.Close()
	s := testServer(t)
	s.desktopEntry = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	session := &remotehost.Session{
		Origin:    upstream.URL,
		Client:    upstream.Client(),
		Transport: upstream.Client().Transport,
		Context:   ctx,
		Manifest:  remotehost.PublicManifest{Platform: "linux", InstanceID: strings.Repeat("c", 64), Capabilities: map[string]bool{"client_plugin_bridge": true}},
	}
	s.remote = newDesktopGateway(s.profile, &gatewayLocalFixture{endpoint: upstream})
	t.Cleanup(s.remote.close)
	d := s.remote.desktop
	d.mu.Lock()
	d.active = &desktopTarget{id: "conn-remote-1", mode: "remote", ctx: ctx, cancel: cancel, session: session}
	d.generation = "conn-remote-1"
	d.mu.Unlock()

	window, _, agent := pluginCallers(s)
	share := func(by func(*http.Request), body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/client/plugins/bridge", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(connectionHeader, "conn-remote-1")
		by(r)
		w := httptest.NewRecorder()
		s.clientPluginsRequest(w, r, "plugins/bridge")
		return w
	}
	refusedToAgent(t, share(agent(window), `{"plugin":"clock","shared":true}`), "share a local plugin", "在 Cage lite 窗口共享")
	// Past the check: this computer has no such plugin.
	if w := share(window, `{"plugin":"clock","shared":true}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "本机没有找到这个插件") {
		t.Fatalf("the window's share did not reach the plugin: %d %s", w.Code, w.Body.String())
	}
	if w := share(agent(window), `{"plugin":"clock","shared":false}`); w.Code != http.StatusOK {
		t.Fatalf("the agent could not stop sharing: %d %s", w.Code, w.Body.String())
	}
}
