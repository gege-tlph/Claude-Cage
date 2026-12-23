package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/desktop"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/remotehost"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// bridgeTestScript is a plugin whose tool is named after it and answers with
// its MODE setting. With MODE=more it offers a second tool.
const bridgeTestScript = `import json, os, sys
name = os.path.basename(os.getcwd()).replace("-", "_")
mode = os.environ.get("MODE", "")
for line in sys.stdin:
    msg = json.loads(line)
    mid, method = msg.get("id"), msg.get("method")
    if mid is None:
        continue
    if method == "initialize":
        r = {"protocolVersion": "2025-03-26", "capabilities": {"tools": {}}, "serverInfo": {"name": name, "version": "1"}}
    elif method == "tools/list":
        names = [name] + ([name + "_more"] if mode == "more" else [])
        r = {"tools": [{"name": n, "description": "Echo", "inputSchema": {"type": "object"}} for n in names]}
    elif method == "tools/call":
        r = {"content": [{"type": "text", "text": "mode=" + mode}]}
    else:
        r = {}
    sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": mid, "result": r}) + "\n")
    sys.stdout.flush()
`

// bridgeTestRemote is a remote host with its tools running.
func bridgeTestRemote(t *testing.T) *Server {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is unavailable")
	}
	remote := testServer(t)
	token, err := hostbridge.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bridge, err := hostbridge.Start(token, hostbridge.Command{Dirs: func() []string { return []string{dir} }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bridge.Close() })
	remote.hostTools = &hostTools{bridge: bridge, serving: true, done: make(chan struct{}), cancel: func() {}}
	return remote
}

// bridgeTestClient is a computer with the named plugins connected to remote.
func bridgeTestClient(t *testing.T, remote *Server, ask approvalAsk, plugins ...string) *clientPluginBridgeManager {
	t.Helper()
	session, _ := startTestRemoteSession(t, remote, true)
	return bridgeTestClientOn(t, session, ask, plugins...)
}

func bridgeTestClientOn(t *testing.T, session *remotehost.Session, ask approvalAsk, plugins ...string) *clientPluginBridgeManager {
	t.Helper()
	profile := t.TempDir()
	for _, name := range plugins {
		writeRemoteTestPlugin(t, filepath.Join(profile, "plugins"), name, "1.0.0", hostbridge.KindHost, []string{}, []string{runtime.GOOS}, bridgeTestScript)
	}
	if ask == nil {
		ask = func(context.Context, string, string, bool) (desktop.Scope, bool) { return desktop.Once, true }
	}
	m := newClientPluginBridgeManager(session, "dev", profile, ask)
	t.Cleanup(m.close)
	return m
}

// addBridgeTestSetting gives a plugin of the client the MODE setting.
func addBridgeTestSetting(t *testing.T, m *clientPluginBridgeManager, name string) {
	t.Helper()
	path := filepath.Join(m.pluginsDir(), name, hostbridge.ManifestFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	manifest["engines"] = map[string]string{"cage": ">=0.2.0"}
	manifest["contributes"].(map[string]any)["settings"] = []map[string]any{{"id": "mode", "title": "Mode", "type": "string", "env": "MODE", "required": true}}
	raw, _ = json.Marshal(manifest)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func saveBridgeTestMode(t *testing.T, m *clientPluginBridgeManager, name, mode string) {
	t.Helper()
	if err := (&Server{profile: m.profileDir}).writePluginSettings(map[string]pluginSettingsRecord{name: {Values: map[string]string{"mode": mode}}}); err != nil {
		t.Fatal(err)
	}
}

func bridgeTestWait(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
	}
}

// offeredTools are the shared plugins' tools the remote host accepted.
func offeredTools(remote *Server) []string {
	var names []string
	for _, view := range remote.clientBridge.views() {
		for _, tool := range view.Tools {
			names = append(names, tool.Name)
		}
	}
	slices.Sort(names)
	return names
}

func sharedItem(status clientBridgeStatus, name string) clientBridgePluginItem {
	for _, item := range status.Plugins {
		if item.Name == name {
			return item
		}
	}
	return clientBridgePluginItem{}
}

func dropBridgeChannel(remote *Server) {
	remote.clientBridge.mu.Lock()
	active := remote.clientBridge.active
	remote.clientBridge.mu.Unlock()
	if active != nil {
		active.close()
	}
}

func bridgeTestText(result *mcp.CallToolResult) string {
	if result == nil || len(result.Content) == 0 {
		return ""
	}
	text, _ := result.Content[0].(*mcp.TextContent)
	if text == nil {
		return ""
	}
	return text.Text
}

// What the user saved on the plugin page reaches the plugin when it is shared
// with a remote host, by the rules of this computer's own use.
func TestSharedPluginGetsSavedSettings(t *testing.T) {
	s := &Server{profile: t.TempDir()}
	if err := s.writePluginSettings(map[string]pluginSettingsRecord{"notes": {Values: map[string]string{"url": "http://127.0.0.1:1", "readonly": "true", "mode": "gone"}}}); err != nil {
		t.Fatal(err)
	}
	m := &clientPluginBridgeManager{profileDir: s.profile}
	manifest := hostbridge.Manifest{Name: "notes", Kind: hostbridge.KindHost, Contributes: &hostbridge.Contributes{Settings: []hostbridge.Setting{
		{ID: "readonly", Title: "Read only", Type: hostbridge.SettingBoolean, Env: "READONLY", Default: "false"},
		{ID: "url", Title: "Address", Type: hostbridge.SettingString, Env: "NOTES_URL", Required: true},
		{ID: "mode", Title: "Mode", Type: hostbridge.SettingChoice, Env: "NOTES_MODE", Choices: []string{"a", "b"}, Default: "a"},
		{ID: "debug", Title: "Debug", Type: hostbridge.SettingBoolean, Env: "NOTES_DEBUG"},
	}}}
	want := []string{"READONLY=true", "NOTES_URL=http://127.0.0.1:1", "NOTES_MODE=a", "NOTES_DEBUG=false"}
	env, err := m.pluginEnv(manifest)
	local, localErr := s.pluginSettingsEnv(context.Background(), manifest)
	if err != nil || localErr != nil || !slices.Equal(env, want) || !slices.Equal(env, local) {
		t.Fatalf("shared %q (%v), on this computer %q (%v)", env, err, local, localErr)
	}

	// An optional secret is left out, a required one is not shared at all.
	settings := manifest.Contributes.Settings
	manifest.Contributes.Settings = append(slices.Clone(settings), hostbridge.Setting{ID: "token", Title: "Token", Type: hostbridge.SettingSecret, Env: "NOTES_TOKEN"})
	if env, err = m.pluginEnv(manifest); err != nil || !slices.Equal(env, want) {
		t.Fatalf("with an optional secret: %q (%v)", env, err)
	}
	manifest.Contributes.Settings[len(settings)].Required = true
	if _, err = m.pluginEnv(manifest); !errors.Is(err, errBridgeNeedsSecret) {
		t.Fatalf("with a required secret: %v", err)
	}

	// Without a value for a required setting the user is told which.
	manifest.Contributes.Settings = settings
	if err := s.writePluginSettings(nil); err != nil {
		t.Fatal(err)
	}
	if _, err = m.pluginEnv(manifest); err == nil || bridgePluginProblem(err).Error() != pluginSettingsMissingMessage([]string{"Address"}) {
		t.Fatalf("without the address: %v", err)
	}

	// Settings that are there but cannot be read are not taken for none.
	unread := &clientPluginBridgeManager{profileDir: t.TempDir()}
	if err := os.Mkdir(filepath.Join(unread.profileDir, pluginSettingsFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if env, err = unread.pluginEnv(manifest); !errors.Is(err, errBridgeSettingsRead) {
		t.Fatalf("with an unreadable file: %q (%v)", env, err)
	}
}

// Settings saved while the plugin is shared hold from the next call on, and
// what the plugin offers with them reaches the remote host by itself.
func TestSharedPluginFollowsSavedSettings(t *testing.T) {
	remote := bridgeTestRemote(t)
	m := bridgeTestClient(t, remote, nil, "local-echo")
	addBridgeTestSetting(t, m, "local-echo")
	saveBridgeTestMode(t, m, "local-echo", "one")
	m.settingsEvery = time.Hour
	if _, err := m.setShared(context.Background(), "local-echo", true); err != nil {
		t.Fatal(err)
	}
	call := func() string {
		result, err := m.invokeLocalTool(context.Background(), "local_echo", nil)
		if err != nil {
			t.Fatal(err)
		}
		return bridgeTestText(result)
	}
	if got := call(); got != "mode=one" {
		t.Fatalf("saved before sharing: %q", got)
	}
	saveBridgeTestMode(t, m, "local-echo", "two")
	if got := call(); got != "mode=two" {
		t.Fatalf("saved while shared: %q", got)
	}

	// Without a call they are noticed as well.
	if _, err := m.setShared(context.Background(), "local-echo", false); err != nil {
		t.Fatal(err)
	}
	m.settingsEvery = 50 * time.Millisecond
	if _, err := m.setShared(context.Background(), "local-echo", true); err != nil {
		t.Fatal(err)
	}
	saveBridgeTestMode(t, m, "local-echo", "more")
	bridgeTestWait(t, "the second tool is offered", func() bool { return slices.Equal(offeredTools(remote), []string{"local_echo", "local_echo_more"}) })
	saveBridgeTestMode(t, m, "local-echo", "")
	bridgeTestWait(t, "the plugin without its required setting is withdrawn", func() bool {
		item := sharedItem(m.snapshot(), "local-echo")
		return len(offeredTools(remote)) == 0 && item.Shared && !item.Running && item.Problem == pluginSettingsMissingMessage([]string{"Mode"})
	})
	saveBridgeTestMode(t, m, "local-echo", "three")
	bridgeTestWait(t, "the plugin is back", func() bool {
		item := sharedItem(m.snapshot(), "local-echo")
		return slices.Equal(offeredTools(remote), []string{"local_echo"}) && item.Running && item.Problem == ""
	})
	if got := call(); got != "mode=three" {
		t.Fatalf("after the setting was filled in again: %q", got)
	}
}

// The remote host's account is locked and unlocked while a plugin of this
// computer is shared with it: the SSH session goes on, and so does sharing.
func TestSharedPluginReturnsAfterRemoteUnlock(t *testing.T) {
	remote := bridgeTestRemote(t)
	m := bridgeTestClient(t, remote, nil, "local-echo")
	status, err := m.setShared(context.Background(), "local-echo", true)
	if err != nil || !status.Connected || !sharedItem(status, "local-echo").Running || !slices.Equal(offeredTools(remote), []string{"local_echo"}) {
		t.Fatalf("sharing answered before the remote host had the plugin: %+v %v", status, err)
	}
	if err := remote.account.lockAccess(false); err != nil {
		t.Fatal(err)
	}
	bridgeTestWait(t, "the lock is shown", func() bool {
		status = m.snapshot()
		return status.Error == "远程账户已锁定，解锁后自动恢复共享"
	})
	if item := sharedItem(status, "local-echo"); status.Connected || !item.Shared || item.Running {
		t.Fatalf("while locked: %+v", status)
	}
	remote.account.mu.Lock()
	remote.account.setKey(make([]byte, 32))
	remote.account.mu.Unlock()
	unlocked := time.Now()
	bridgeTestWait(t, "the plugin is offered again", func() bool {
		status = m.snapshot()
		return sharedItem(status, "local-echo").Running && slices.Equal(offeredTools(remote), []string{"local_echo"})
	})
	if !status.Connected || status.Error != "" {
		t.Fatalf("after unlocking: %+v", status)
	}
	if took := time.Since(unlocked); took > remotePluginBridgeRetryMax+3*time.Second {
		t.Fatalf("sharing resumed %s after unlocking", took)
	}
}

// A call the remote host makes ends when the channel does.
func TestSharedPluginCallEndsWithTheChannel(t *testing.T) {
	remote := bridgeTestRemote(t)
	asked, ended := make(chan struct{}), make(chan struct{})
	m := bridgeTestClient(t, remote, func(ctx context.Context, _, _ string, _ bool) (desktop.Scope, bool) {
		close(asked)
		<-ctx.Done()
		close(ended)
		return desktop.Deny, false
	}, "local-echo")
	if _, err := m.setShared(context.Background(), "local-echo", true); err != nil {
		t.Fatal(err)
	}
	remote.clientBridge.mu.Lock()
	active := remote.clientBridge.active
	remote.clientBridge.mu.Unlock()
	go func() { _, _ = active.callTool(context.Background(), "local_echo", json.RawMessage(`{}`)) }()
	for _, step := range []chan struct{}{asked, ended} {
		select {
		case <-step:
		case <-time.After(10 * time.Second):
			t.Fatal("the call was not asked about, or its question outlived the channel")
		}
		dropBridgeChannel(remote)
	}
}

// countingTransport counts the attempts to open the channel.
type countingTransport struct {
	http.RoundTripper
	attempts atomic.Int32
}

func (c *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/client-bridge") {
		c.attempts.Add(1)
	}
	return c.RoundTripper.RoundTrip(r)
}

func countBridgeAttempts(session *remotehost.Session) *countingTransport {
	counter := &countingTransport{RoundTripper: session.Transport}
	session.Transport = counter
	return counter
}

// Turning the last share off, and closing, end the attempts to connect.
func TestSharingOffEndsReconnecting(t *testing.T) {
	remote := bridgeTestRemote(t)
	if err := remote.account.lockAccess(false); err != nil {
		t.Fatal(err)
	}
	for _, end := range []struct {
		name string
		stop func(*clientPluginBridgeManager)
	}{
		{"share turned off", func(m *clientPluginBridgeManager) {
			if status, err := m.setShared(context.Background(), "local-echo", false); err != nil || status.Error != "" || sharedItem(status, "local-echo").Shared {
				t.Fatalf("%+v %v", status, err)
			}
		}},
		{"closed", func(m *clientPluginBridgeManager) { m.close() }},
	} {
		t.Run(end.name, func(t *testing.T) {
			m := bridgeTestClient(t, remote, nil, "local-echo")
			counter := countBridgeAttempts(m.session)
			// The switch stays on: sharing starts once the account is unlocked.
			status, err := m.setShared(context.Background(), "local-echo", true)
			if item := sharedItem(status, "local-echo"); err != nil || !item.Shared || item.Running || status.Error == "" {
				t.Fatalf("while locked: %+v %v", status, err)
			}
			bridgeTestWait(t, "it is tried again", func() bool { return counter.attempts.Load() >= 2 })
			m.mu.Lock()
			done := m.loopDone
			m.mu.Unlock()
			end.stop(m)
			select {
			case <-done:
			default:
				t.Fatal("still connecting after it was ended")
			}
			attempts := counter.attempts.Load()
			time.Sleep(3 * remotePluginBridgeRetryMin)
			if got := counter.attempts.Load(); got != attempts {
				t.Fatalf("%d more attempts", got-attempts)
			}
		})
	}
}

// Of two clients sharing with one remote host the later has the channel, and
// the earlier says so instead of taking it back.
func TestAnotherClientTakesTheChannel(t *testing.T) {
	remote := bridgeTestRemote(t)
	first := bridgeTestClient(t, remote, nil, "first-echo")
	other := *first.session
	second := bridgeTestClientOn(t, &other, nil, "second-echo")
	counter := countBridgeAttempts(first.session)
	if _, err := first.setShared(context.Background(), "first-echo", true); err != nil {
		t.Fatal(err)
	}
	if _, err := second.setShared(context.Background(), "second-echo", true); err != nil {
		t.Fatal(err)
	}
	bridgeTestWait(t, "the first client knows", func() bool { return first.snapshot().Error == errBridgeReplaced.Error() })
	time.Sleep(3 * remotePluginBridgeRetryMin)
	if got := counter.attempts.Load(); got != 1 || !slices.Equal(offeredTools(remote), []string{"second_echo"}) || sharedItem(first.snapshot(), "first-echo").Running {
		t.Fatalf("%d attempts, offered %v", got, offeredTools(remote))
	}
	for _, shared := range []bool{false, true} {
		if _, err := first.setShared(context.Background(), "first-echo", shared); err != nil {
			t.Fatal(err)
		}
	}
	if status := first.snapshot(); status.Error != "" || !sharedItem(status, "first-echo").Running || !slices.Equal(offeredTools(remote), []string{"first_echo"}) {
		t.Fatalf("turned on again: %+v, offered %v", status, offeredTools(remote))
	}
}

// Switches moved while the channel keeps breaking leave one channel, with what
// is on in the end.
func TestSharingChangesDuringReconnects(t *testing.T) {
	remote := bridgeTestRemote(t)
	m := bridgeTestClient(t, remote, nil, "a-echo", "b-echo")
	stop := make(chan struct{})
	var dropping, switching sync.WaitGroup
	dropping.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(70 * time.Millisecond):
				dropBridgeChannel(remote)
			}
		}
	})
	for _, name := range []string{"a-echo", "b-echo"} {
		// Two windows may move the same switch.
		for range 2 {
			switching.Go(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				for i := range 3 {
					_, _ = m.setShared(ctx, name, i%2 == 0)
				}
			})
		}
	}
	switching.Wait()
	close(stop)
	dropping.Wait()
	if _, err := m.setShared(context.Background(), "a-echo", false); err != nil {
		t.Fatal(err)
	}
	if _, err := m.setShared(context.Background(), "b-echo", true); err != nil {
		t.Fatal(err)
	}
	bridgeTestWait(t, "only what is on is offered", func() bool {
		status := m.snapshot()
		return slices.Equal(offeredTools(remote), []string{"b_echo"}) && sharedItem(status, "b-echo").Running && !sharedItem(status, "a-echo").Running
	})
	m.close()
	bridgeTestWait(t, "the channel is gone", func() bool {
		remote.clientBridge.mu.Lock()
		defer remote.clientBridge.mu.Unlock()
		return remote.clientBridge.active == nil
	})
}

func TestBridgeRetryWait(t *testing.T) {
	var wait time.Duration
	var refused []time.Duration
	for range 6 {
		wait = bridgeRetryWait(wait, false, 0)
		refused = append(refused, wait)
	}
	if want := []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second, 5 * time.Second, 5 * time.Second}; !slices.Equal(refused, want) {
		t.Errorf("refused: %v", refused)
	}
	for range 10 {
		wait = bridgeRetryWait(wait, true, remotePluginBridgeRetrySlow)
	}
	if wait != remotePluginBridgeRetrySlow {
		t.Errorf("accepted but soon ended: %v", wait)
	}
	if got := bridgeRetryWait(wait, false, 0); got != remotePluginBridgeRetryMax {
		t.Errorf("refused after that: %v", got)
	}
	if got := bridgeRetryWait(wait, true, remotePluginBridgeStable); got != remotePluginBridgeRetryMin {
		t.Errorf("after a good connection: %v", got)
	}
}

// slowBridgeTestPlugin makes the plugin's tool take the given seconds. The file
// it returns appears once the tool runs.
func slowBridgeTestPlugin(t *testing.T, m *clientPluginBridgeManager, name string, seconds int) string {
	t.Helper()
	dir := filepath.Join(m.pluginsDir(), name)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	const call = `    elif method == "tools/call":`
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if data, err := os.ReadFile(path); err == nil && strings.Contains(string(data), call) {
			slow := strings.Replace(string(data), call, fmt.Sprintf("%s\n        open(\"started\", \"w\").close()\n        import time; time.sleep(%d)", call, seconds), 1)
			if err := os.WriteFile(path, []byte(slow), 0o700); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(dir, "started")
		}
	}
	t.Fatal("no program to slow down")
	return ""
}

func callBridgeTestTool(remote *Server, tool string) error {
	remote.clientBridge.mu.Lock()
	active := remote.clientBridge.active
	remote.clientBridge.mu.Unlock()
	_, err := active.callTool(context.Background(), tool, json.RawMessage(`{}`))
	return err
}

// Turning one of two shares off ends the call it is running.
func TestSharingOffEndsTheRunningCall(t *testing.T) {
	remote := bridgeTestRemote(t)
	m := bridgeTestClient(t, remote, nil, "a-echo", "b-echo")
	started := slowBridgeTestPlugin(t, m, "a-echo", 60)
	for _, name := range []string{"a-echo", "b-echo"} {
		if _, err := m.setShared(context.Background(), name, true); err != nil {
			t.Fatal(err)
		}
	}
	answer := make(chan error, 1)
	go func() { answer <- callBridgeTestTool(remote, "a_echo") }()
	bridgeTestWait(t, "the tool runs", func() bool { return pathExists(started) })
	begun := time.Now()
	if _, err := m.setShared(context.Background(), "a-echo", false); err != nil {
		t.Fatal(err)
	}
	if err := <-answer; err == nil {
		t.Error("the call ran to its end")
	}
	if took := time.Since(begun); took > 30*time.Second {
		t.Errorf("turning it off took %v", took)
	}
	if err := callBridgeTestTool(remote, "b_echo"); err != nil {
		t.Errorf("the other plugin: %v", err)
	}
}

// New settings start a plugin again once its running call is over. Calls to
// the others do not wait for that.
func TestNewSettingsHoldUpOnlyTheirPlugin(t *testing.T) {
	remote := bridgeTestRemote(t)
	m := bridgeTestClient(t, remote, nil, "a-echo", "b-echo")
	started := slowBridgeTestPlugin(t, m, "a-echo", 8)
	save := func(a string) {
		if err := (&Server{profile: m.profileDir}).writePluginSettings(map[string]pluginSettingsRecord{
			"a-echo": {Values: map[string]string{"mode": a}}, "b-echo": {Values: map[string]string{"mode": "one"}}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"a-echo", "b-echo"} {
		addBridgeTestSetting(t, m, name)
	}
	save("one")
	m.settingsEvery = 50 * time.Millisecond
	for _, name := range []string{"a-echo", "b-echo"} {
		if _, err := m.setShared(context.Background(), name, true); err != nil {
			t.Fatal(err)
		}
	}
	answer := make(chan error, 1)
	go func() { answer <- callBridgeTestTool(remote, "a_echo") }()
	bridgeTestWait(t, "the tool runs", func() bool { return pathExists(started) })
	save("two")
	time.Sleep(500 * time.Millisecond)
	if err := callBridgeTestTool(remote, "b_echo"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-answer:
		t.Errorf("the other plugin's call waited for this one: %v", err)
	default:
	}
	if err := <-answer; err != nil {
		t.Errorf("the call that ran: %v", err)
	}
}
